package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRemoteCloseGroupConnectionsFastPathAndFallback(t *testing.T) {
	t.Run("fast-path-and-cache-invalidation", func(t *testing.T) {
		var closeCalls, connReads atomic.Int32
		_, r := uxController(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch {
			case req.Method == http.MethodGet && req.URL.Path == "/connections":
				n := connReads.Add(1)
				if n == 1 {
					_, _ = w.Write([]byte(`{"connections":[{"id":"1","chains":["Select","DIRECT"]}]}`))
					return
				}
				_, _ = w.Write([]byte(`{"connections":[]}`))
			case req.Method == http.MethodPost && req.URL.Path == "/gopurr/connections/close-group":
				closeCalls.Add(1)
				if ct := req.Header.Get("Content-Type"); ct != "application/json" {
					t.Errorf("Content-Type = %q", ct)
				}
				var in struct {
					Group string `json:"group"`
				}
				if err := json.NewDecoder(req.Body).Decode(&in); err != nil || in.Group != "Select" {
					t.Errorf("unexpected body: %+v err=%v", in, err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"closed":12}`))
			default:
				http.NotFound(w, req)
			}
		}))

		rows, err := r.CachedConnections(context.Background())
		if err != nil || len(rows) != 1 {
			t.Fatalf("initial CachedConnections = %d, %v", len(rows), err)
		}

		closed, supported, err := r.CloseGroupConnections(context.Background(), "Select")
		if err != nil || !supported || closed != 12 {
			t.Fatalf("CloseGroupConnections = (%d, %v, %v), want (12, true, nil)", closed, supported, err)
		}
		if closeCalls.Load() != 1 || !r.recentlyAlive() {
			t.Fatalf("closeCalls=%d recentlyAlive=%v", closeCalls.Load(), r.recentlyAlive())
		}

		rows, err = r.CachedConnections(context.Background())
		if err != nil || len(rows) != 0 || connReads.Load() != 2 {
			t.Fatalf("connection cache not invalidated: rows=%d reads=%d err=%v", len(rows), connReads.Load(), err)
		}
	})

	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(fmt.Sprintf("fallback-%d", status), func(t *testing.T) {
			var calls atomic.Int32
			_, r := uxController(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/gopurr/connections/close-group" {
					calls.Add(1)
					w.WriteHeader(status)
					return
				}
				http.NotFound(w, req)
			}))

			for i := 0; i < 2; i++ {
				closed, supported, err := r.CloseGroupConnections(context.Background(), "Select")
				if err != nil || supported || closed != 0 {
					t.Fatalf("call %d: got (%d, %v, %v), want (0, false, nil)", i+1, closed, supported, err)
				}
			}
			if calls.Load() != 1 {
				t.Fatalf("unsupported capability probed %d times, want 1", calls.Load())
			}

			r.resetTransport()
			closed, supported, err := r.CloseGroupConnections(context.Background(), "Select")
			if err != nil || supported || closed != 0 || calls.Load() != 2 {
				t.Fatalf("after resetTransport: (%d, %v, %v) calls=%d", closed, supported, err, calls.Load())
			}
		})
	}

	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprintf("no-fallback-%d", status), func(t *testing.T) {
			var calls atomic.Int32
			_, r := uxController(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				calls.Add(1)
				w.WriteHeader(status)
			}))

			for i := 0; i < 2; i++ {
				_, supported, err := r.CloseGroupConnections(context.Background(), "Select")
				if err == nil || !supported {
					t.Fatalf("call %d on HTTP %d: got supported=%v err=%v", i+1, status, supported, err)
				}
			}
			if calls.Load() != 2 {
				t.Fatalf("transient/auth status %d cached as unsupported: calls=%d", status, calls.Load())
			}
		})
	}

	t.Run("empty-group-and-canceled-ctx", func(t *testing.T) {
		var calls atomic.Int32
		_, r := uxController(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		if _, _, err := r.CloseGroupConnections(context.Background(), ""); err == nil || calls.Load() != 0 {
			t.Fatalf("empty group should fail locally: err=%v calls=%d", err, calls.Load())
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, _, err := r.CloseGroupConnections(ctx, "Select"); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled ctx err = %v", err)
		}
	})
}

func TestKernelCloseGroupConnections(t *testing.T) {
	mgr, _ := uxController(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/gopurr/connections/close-group" {
			_, _ = w.Write([]byte(`{"closed":7}`))
			return
		}
		http.NotFound(w, req)
	}))
	k := New(mgr)
	closed, supported, err := k.CloseGroupConnections(context.Background(), "Select")
	if err != nil || !supported || closed != 7 {
		t.Fatalf("Kernel.CloseGroupConnections = (%d, %v, %v), want (7, true, nil)", closed, supported, err)
	}
}

type closeGroupBenchmarkTransport struct{}

func (closeGroupBenchmarkTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/gopurr/connections/close-group":
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"closed":5000}`)), Header: make(http.Header)}, nil
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections/"):
		return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	default:
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	}
}

func BenchmarkRemoteCloseGroupConnections(b *testing.B) {
	ids := make([]string, 5000)
	for i := range ids {
		ids[i] = fmt.Sprintf("conn-%05d", i)
	}

	b.Run("close-group-endpoint", func(b *testing.B) {
		r := NewRemote("unused", "secret")
		r.call = &http.Client{Transport: closeGroupBenchmarkTransport{}}
		ctx := context.Background()
		b.ReportAllocs()
		for b.Loop() {
			closed, supported, err := r.CloseGroupConnections(ctx, "Select")
			if err != nil || !supported || closed != 5000 {
				b.Fatalf("got (%d, %v, %v)", closed, supported, err)
			}
		}
	})

	b.Run("legacy-per-connection", func(b *testing.B) {
		r := NewRemote("unused", "secret")
		r.call = &http.Client{Transport: closeGroupBenchmarkTransport{}}
		ctx := context.Background()
		b.ReportAllocs()
		for b.Loop() {
			for _, id := range ids {
				if err := r.CloseConnectionContext(ctx, id); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
}
