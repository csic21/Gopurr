//go:build cgo && !android

package main

/*
#include <stdint.h>
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"gopurr/internal/nativehost"
	"gopurr/internal/securefs"
)

type desktopProcess struct {
	dir, socket, token string
	stderrPath         string
	cmd                *exec.Cmd
	exitErr            error // published by closing done
	done               chan struct{}
	ctx                context.Context
	cancel             context.CancelFunc
	stopOnce           sync.Once
}

// bundleShortVersion reads CFBundleShortVersionString from the Info.plist
// beside the frontend executable. It returns "" when the plist is missing or
// unreadable (unbundled/dev runs), in which case version checks are skipped.
func bundleShortVersion(frontendPath string) string {
	path := filepath.Clean(filepath.Join(filepath.Dir(frontendPath), "..", "Info.plist"))
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	dec := xml.NewDecoder(file)
	wantValue := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "key":
			var key string
			if err := dec.DecodeElement(&key, &start); err == nil && key == "CFBundleShortVersionString" {
				wantValue = true
			}
		case "string":
			if wantValue {
				var value string
				if err := dec.DecodeElement(&value, &start); err == nil {
					return strings.TrimSpace(value)
				}
				return ""
			}
		}
	}
}

// retireStaleBackend asks a previous version's backend to shut down gracefully
// and waits until it stops answering, so Open can spawn the current version
// instead of attaching across versions.
func retireStaleBackend(sess nativehost.Session) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	_, _ = nativehost.Call(ctx, sess.Socket, sess.Token, "host.shutdown", nil)
	cancel()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		pingCtx, pingCancel := context.WithTimeout(context.Background(), time.Second)
		body, err := nativehost.Call(pingCtx, sess.Socket, sess.Token, "host.ping", nil)
		pingCancel()
		if err != nil {
			return
		}
		var reply struct {
			Result struct {
				Ready bool `json:"ready"`
			} `json:"result"`
		}
		var probe struct {
			Error *nativehost.Error `json:"error"`
		}
		_ = json.Unmarshal(body, &probe)
		_ = json.Unmarshal(body, &reply)
		if probe.Error != nil || !reply.Result.Ready {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// retireRecordedBackend retires a backend left resident by releases up to
// 0.6.111, whose frontend exited in lightweight mode instead of staying
// alive as the tray owner. Current backends never write a session record
// and never detach, so any record found here belongs to that older design:
// when it names a previous app version and still answers ping, ask it to
// shut down and wait for the home lock to free, then let Open spawn the
// current backend. A record for the current version (or a dead socket) is
// left alone; Open's home-lock preflight then reports already_running or
// proceeds exactly as it did before lightweight handover existed.
func retireRecordedBackend(home, frontend string, sess nativehost.Session) {
	if sess.Version == "" || sess.Version == "dev" {
		return
	}
	bundleVersion := bundleShortVersion(frontend)
	if bundleVersion == "" || bundleVersion == "dev" || bundleVersion == sess.Version {
		return
	}
	pingCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	b, err := nativehost.Call(pingCtx, sess.Socket, sess.Token, "host.ping", nil)
	cancel()
	if err != nil {
		return
	}
	var reply struct {
		Result struct {
			Ready bool `json:"ready"`
		} `json:"result"`
		Error *nativehost.Error `json:"error"`
	}
	if json.Unmarshal(b, &reply) != nil || reply.Error != nil || !reply.Result.Ready {
		return
	}
	retireStaleBackend(sess)
	nativehost.RemoveSession(home, sess.BackendPID)
}

var desktops = struct {
	sync.Mutex
	next  uint64
	items map[uint64]*desktopProcess
}{items: map[uint64]*desktopProcess{}}

//export GopurrDesktopOpen
func GopurrDesktopOpen(options *C.char) *C.char {
	return returnedString(func() []byte {
		var o struct {
			Home           string `json:"home"`
			Executable     string `json:"executable"`
			Frontend       string `json:"frontend"`
			ProductionHome bool   `json:"productionHome"`
			FrontendTray   bool   `json:"frontendTray"`
		}
		if options == nil || json.Unmarshal([]byte(C.GoString(options)), &o) != nil || !filepath.IsAbs(o.Home) || !filepath.IsAbs(o.Executable) || !filepath.IsAbs(o.Frontend) {
			return failure("invalid_params", "Absolute desktop paths are required")
		}
		register := func(p *desktopProcess) []byte {
			desktops.Lock()
			defer desktops.Unlock()
			desktops.next++
			id := desktops.next
			desktops.items[id] = p
			backendPID := 0
			if p.cmd != nil && p.cmd.Process != nil {
				backendPID = p.cmd.Process.Pid
			}
			tokenFile := ""
			if p.dir != "" {
				tokenFile = filepath.Join(p.dir, "auth")
			}
			b, _ := json.Marshal(map[string]any{"handle": id, "socket": p.socket, "tokenFile": tokenFile, "backendPID": backendPID, "frontendPID": os.Getpid()})
			return b
		}
		// A backend left running by the pre-0.6.112 lightweight handover
		// keeps its session record; retire that previous version first so
		// the spawn below can take the home lock.
		if sess, err := nativehost.ReadSession(o.Home); err == nil {
			retireRecordedBackend(o.Home, o.Frontend, sess)
		}
		if err := desktopHomeReady(o.Home); err != nil {
			if errors.Is(err, nativehost.ErrHomeInUse) {
				return desktopAlreadyRunning(o.Home)
			}
			return failure("open_failed", err.Error())
		}
		temporaryRoot := ""
		if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
			temporaryRoot = "/tmp"
		}
		dir, err := os.MkdirTemp(temporaryRoot, "gp-nsh-")
		if err != nil {
			return failure("open_failed", err.Error())
		}
		if err = securefs.PrivateDir(dir); err != nil {
			os.RemoveAll(dir)
			return failure("open_failed", err.Error())
		}
		cleanup := true
		defer func() {
			if cleanup {
				os.RemoveAll(dir)
			}
		}()
		key := make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return failure("open_failed", err.Error())
		}
		token := hex.EncodeToString(key)
		tokenFile := filepath.Join(dir, "auth")
		socket := filepath.Join(dir, "rpc")
		if err = os.WriteFile(tokenFile, []byte(token), 0600); err != nil {
			return failure("open_failed", err.Error())
		}
		cmd := exec.Command(o.Executable, "--native-backend", "--home", o.Home, "--socket", socket, "--token-file", tokenFile, "--frontend", o.Frontend, "--parent", fmt.Sprint(os.Getpid()))
		cmd.Args = append(cmd.Args, "--wait-for-frontend-exit")
		if o.FrontendTray {
			cmd.Args = append(cmd.Args, "--frontend-tray")
		}
		if o.ProductionHome {
			cmd.Args = append(cmd.Args, "--production-home")
		}
		cmd.Stdout = os.Stdout
		startupLog := &desktopStartupLog{}
		// On macOS the helper outlives the frontend during update/relaunch.
		// A writer makes os/exec insert a pipe owned by this frontend; once it
		// exits, the helper's next stderr write receives SIGPIPE before it can
		// mark the staged update for relaunch. Inherit the descriptor instead.
		// A regular file in the data home serves the same purpose and, unlike
		// the frontend's inherited stderr (often /dev/null for Finder
		// launches), preserves helper panics for diagnosis.
		cmd.Stderr = os.Stderr
		stderrPath := ""
		if runtime.GOOS == "windows" {
			cmd.Stderr = startupLog
		} else if file, path := desktopBackendStderrFile(o.Home); file != nil {
			cmd.Stderr = file
			stderrPath = path
			defer file.Close()
		}
		configureDesktopCommand(cmd)
		if err = cmd.Start(); err != nil {
			return failure("open_failed", err.Error())
		}
		processContext, processCancel := context.WithCancel(context.Background())
		p := &desktopProcess{dir: dir, socket: socket, token: token, stderrPath: stderrPath, cmd: cmd, done: make(chan struct{}), ctx: processContext, cancel: processCancel}
		// The waiter owns session cleanup from this point, including startup
		// failures and an unexpected backend exit. Never remove authentication
		// while a backend may still need to restore the OS proxy.
		cleanup = false
		go func() {
			p.exitErr = cmd.Wait()
			if p.exitErr != nil {
				appendDesktopBackendNote(p.stderrPath, fmt.Sprintf("desktop backend exited: %v\n", p.exitErr))
			}
			p.cancel()
			_ = os.RemoveAll(p.dir)
			close(p.done)
		}()
		ready := false
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			b, e := nativehost.Call(ctx, socket, token, "host.ping", nil)
			cancel()
			var reply struct {
				Result struct {
					Ready bool `json:"ready"`
				} `json:"result"`
				Error *nativehost.Error `json:"error"`
			}
			if e == nil && json.Unmarshal(b, &reply) == nil && reply.Error == nil && reply.Result.Ready {
				ready = true
				break
			}
			select {
			case <-p.done:
				var exited *exec.ExitError
				if errors.As(p.exitErr, &exited) && exited.ExitCode() == 23 {
					return desktopAlreadyRunning(o.Home)
				}
				if lock, err := nativehost.LockHome(o.Home); err == nil {
					lock.Close()
				} else if errors.Is(err, nativehost.ErrHomeInUse) {
					return desktopAlreadyRunning(o.Home)
				}
				message := "Desktop backend exited during startup"
				if detail := startupLog.String(); detail != "" {
					message += ": " + detail
				}
				return failure("open_failed", message)
			case <-time.After(50 * time.Millisecond):
			}
		}
		if !ready {
			p.stop()
			return failure("open_failed", "Desktop backend did not become ready")
		}
		cleanup = false
		return register(p)
	})
}

// GUI processes may have no stderr handle on Windows. Keep a bounded startup
// diagnostic for the frontend and tolerate an unavailable inherited console.
type desktopStartupLog struct {
	sync.Mutex
	text []byte
}

func (l *desktopStartupLog) Write(data []byte) (int, error) {
	const limit = 8192
	l.Lock()
	if len(data) >= limit {
		l.text = append(l.text[:0], data[len(data)-limit:]...)
	} else {
		if excess := len(l.text) + len(data) - limit; excess > 0 {
			l.text = l.text[excess:]
		}
		l.text = append(l.text, data...)
	}
	l.Unlock()
	_, _ = os.Stderr.Write(data)
	if path := os.Getenv("GOPURR_NATIVE_SESSION_OUTPUT"); path != "" {
		path = strings.TrimSuffix(path, filepath.Ext(path)) + ".backend.log"
		if file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
			_, _ = file.Write(data)
			_ = file.Close()
		}
	}
	return len(data), nil
}
func (l *desktopStartupLog) String() string {
	l.Lock()
	defer l.Unlock()
	return strings.TrimSpace(string(l.text))
}

// desktopBackendStderrCap bounds the helper stderr log; a crash dump is a
// few hundred KiB, so anything past the cap is stale noise worth dropping.
const desktopBackendStderrCap = 4 << 20

func desktopBackendStderrFile(home string) (*os.File, string) {
	path := filepath.Join(home, "backend-stderr.log")
	if info, err := os.Stat(path); err == nil && info.Size() > desktopBackendStderrCap {
		_ = os.Truncate(path, 0)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, ""
	}
	return file, path
}

func appendDesktopBackendNote(path, message string) {
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = file.WriteString(message)
	_ = file.Close()
}

func desktopAlreadyRunning(home string) []byte {
	body, _ := json.Marshal(map[string]any{"error": map[string]any{
		"code": "already_running", "message": nativehost.ErrHomeInUse.Error(),
		"activate": nativehost.IsCanonicalHome(home),
	}})
	return body
}

func (p *desktopProcess) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// A canceled dial means the backend process context is gone. The window must
// start a new helper; retrying the same socket only repeats this error.
// EOF after a request means the helper died before its reply; classify it as
// an exited backend so the next operation can recover instead of showing EOF.
// A deadline is a slow call, not a dead process.
func desktopCallError(p *desktopProcess, err error) []byte {
	if p.exited() || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(err.Error(), "use of closed network connection") {
		return failure("backend_exited", "Desktop backend exited")
	}
	return failure("transport", err.Error())
}

func desktopCallTimeout(method string, params json.RawMessage) time.Duration {
	if method != "host.events" {
		return 155 * time.Second
	}
	var p struct {
		WaitMs int `json:"waitMs"`
	}
	if len(params) > 0 && json.Unmarshal(params, &p) == nil && p.WaitMs > 0 {
		wait := time.Duration(p.WaitMs) * time.Millisecond
		if wait > 20*time.Second {
			wait = 20 * time.Second
		}
		return wait + 5*time.Second
	}
	// Short non-blocking polls never wait for UI/network work in the backend.
	return 2 * time.Second
}

//export GopurrDesktopCall
func GopurrDesktopCall(handle C.uint64_t, request *C.char) *C.char {
	return returnedString(func() []byte {
		desktops.Lock()
		p := desktops.items[uint64(handle)]
		desktops.Unlock()
		if p == nil {
			return failure("closed", "Desktop backend is closed")
		}
		var r nativehost.Request
		if request == nil || json.Unmarshal([]byte(C.GoString(request)), &r) != nil || r.Method == "" {
			return failure("invalid_request", "A desktop request is required")
		}
		if p.exited() {
			return failure("backend_exited", "Desktop backend exited")
		}
		timeout := desktopCallTimeout(r.Method, r.Params)
		ctx, cancel := context.WithTimeout(p.ctx, timeout)
		defer cancel()
		b, err := nativehost.Call(ctx, p.socket, p.token, r.Method, r.Params)
		if err != nil {
			return desktopCallError(p, err)
		}
		return b
	})
}

//export GopurrDesktopClose
func GopurrDesktopClose(handle C.uint64_t) {
	desktops.Lock()
	p := desktops.items[uint64(handle)]
	delete(desktops.items, uint64(handle))
	desktops.Unlock()
	if p == nil {
		return
	}
	p.stop()
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
		// The waiter retains the private session until graceful cleanup exits.
	}
}

func desktopHomeReady(home string) error {
	deadline := time.Now().Add(1500 * time.Millisecond)
	for {
		lock, err := nativehost.LockHome(home)
		if err == nil {
			return lock.Close()
		}
		if !errors.Is(err, nativehost.ErrHomeInUse) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// stop cancels client reads, then requests the same graceful cleanup as Quit.
// The graceful loop is bounded: a helper that ignores shutdown (hung startup,
// or parked waiting for a frontend that has already been replaced) is killed
// after the grace period so it cannot overlap its replacement indefinitely.
// A replacement backend re-adopts proxy state on startup, so terminating the
// superseded child we spawned is safer than leaving two backends resident.
func (p *desktopProcess) stop() {
	p.stopOnce.Do(func() {
		p.cancel()
		go func() {
			deadline := time.Now().Add(20 * time.Second)
			killed := false
			for {
				select {
				case <-p.done:
					return
				default:
				}
				ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				reply, err := nativehost.Call(ctx, p.socket, p.token, "host.shutdown", nil)
				cancel()
				select {
				case <-p.done:
					return
				default:
				}
				var response nativehost.Response
				if err != nil || json.Unmarshal(reply, &response) != nil || response.Error != nil {
					// Handles startup before the socket is listening. The
					// backend subscribes to SIGINT before entering its loop.
					_ = p.cmd.Process.Signal(os.Interrupt)
				}
				if !killed && time.Now().After(deadline) && p.cmd != nil && p.cmd.Process != nil {
					killed = true
					note := fmt.Sprintf("desktop bridge: helper pid %d ignored shutdown for 20s; terminating\n", p.cmd.Process.Pid)
					fmt.Fprint(os.Stderr, note)
					appendDesktopBackendNote(p.stderrPath, note)
					_ = p.cmd.Process.Kill()
				}
				select {
				case <-p.done:
					return
				case <-time.After(5 * time.Second):
				}
			}
		}()
	})
}
