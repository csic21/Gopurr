package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"gopurr/internal/nativehost"
)

type stdioRequest struct {
	ID     uint64          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type stdioReply struct {
	ID     uint64 `json:"id"`
	Result any    `json:"result"`
	Error  string `json:"error,omitempty"`
}

type stdioEventFrame struct {
	Event nativehost.Event `json:"event"`
}

// The only peer is the spawning frontend. Keep long polls off the request
// reader, but serialize complete replies so their bytes cannot interleave.
func serveStdio(in io.Reader, out io.Writer, dispatch nativehost.Handler) error {
	return serveStdioWithEvents(in, out, dispatch, nil)
}

func serveStdioWithEvents(in io.Reader, out io.Writer, dispatch nativehost.Handler, events *nativehost.Events) error {
	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	var subMu sync.Mutex
	var subCancel context.CancelFunc
	defer func() {
		subMu.Lock()
		if subCancel != nil {
			subCancel()
			subCancel = nil
		}
		subMu.Unlock()
		cancel()
	}()
	var writeMu sync.Mutex
	var writeErr error
	writeRaw := func(payload any, onOversize func() any) {
		data, err := json.Marshal(payload)
		if err != nil || len(data) > nativehost.MaxMessage {
			if onOversize == nil {
				return
			}
			data, _ = json.Marshal(onOversize())
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if writeErr == nil {
			_, writeErr = out.Write(append(data, '\n'))
			if writeErr != nil {
				cancel()
			}
		}
	}
	write := func(reply stdioReply) {
		writeRaw(reply, func() any {
			return stdioReply{ID: reply.ID, Error: "invalid or oversized RPC response"}
		})
	}
	writeEvent := func(ev nativehost.Event) {
		writeRaw(stdioEventFrame{Event: ev}, nil)
	}
	slots := make(chan struct{}, 32)
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 4096), nativehost.MaxMessage+1)
readLoop:
	for lines.Scan() {
		var req stdioRequest
		if json.Unmarshal(lines.Bytes(), &req) != nil || req.ID == 0 || req.Method == "" {
			write(stdioReply{ID: req.ID, Error: "invalid request"})
			continue
		}
		if events != nil && req.Method == "host.events.subscribe" {
			var p struct {
				After uint64 `json:"after"`
			}
			if len(req.Params) > 0 && string(req.Params) != "null" {
				if err := json.Unmarshal(req.Params, &p); err != nil {
					write(stdioReply{ID: req.ID, Error: err.Error()})
					continue
				}
			}
			backlog := events.Since(p.After)
			cursor := p.After
			for _, ev := range backlog {
				if ev.ID > cursor {
					cursor = ev.ID
				}
			}
			// Reply before starting the push goroutine so the client observes
			// subscription confirmation ahead of any streamed event frames.
			write(stdioReply{ID: req.ID, Result: map[string]any{"subscribed": true, "events": backlog}})
			subMu.Lock()
			if subCancel != nil {
				subCancel()
			}
			subCtx, nextCancel := context.WithCancel(ctx)
			subCancel = nextCancel
			subMu.Unlock()
			workers.Add(1)
			go func(runCtx context.Context, start uint64) {
				defer workers.Done()
				c := start
				for {
					batch := events.WaitNext(runCtx, c)
					if runCtx.Err() != nil {
						return
					}
					for _, ev := range batch {
						if ev.ID <= c {
							continue
						}
						c = ev.ID
						writeEvent(ev)
						if runCtx.Err() != nil {
							return
						}
					}
				}
			}(subCtx, cursor)
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			break readLoop
		default:
			write(stdioReply{ID: req.ID, Error: "too many outstanding RPCs"})
			continue
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer func() { <-slots }()
			callCtx, done := context.WithTimeout(ctx, 150*time.Second)
			defer done()
			result, err := dispatch(callCtx, req.Method, req.Params)
			reply := stdioReply{ID: req.ID, Result: result}
			if err != nil {
				reply.Error = err.Error()
				reply.Result = nil
			}
			write(reply)
		}()
	}
	cancel()
	workers.Wait()
	return errors.Join(lines.Err(), writeErr)
}
