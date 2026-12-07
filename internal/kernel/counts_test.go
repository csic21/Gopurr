package kernel

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRemoteCountsFastPathAndFallback(t *testing.T) {
	t.Run("fast-path", func(t *testing.T) {
		var countsCalls, fallbackCalls atomic.Int32
		_, r := uxController(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case "/gopurr/counts":
				countsCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"proxies":17,"rules":4200,"listeners":2}`))
			case "/proxies", "/rules":
				fallbackCalls.Add(1)
				http.Error(w, "legacy path should not be called", http.StatusInternalServerError)
			default:
				http.NotFound(w, req)
			}
		}))

		proxies, rules, listeners := r.Counts()
		if proxies != 17 || rules != 4200 || listeners != 2 {
			t.Fatalf("Counts() = (%d, %d, %d), want (17, 4200, 2)", proxies, rules, listeners)
		}
		if countsCalls.Load() != 1 || fallbackCalls.Load() != 0 {
			t.Fatalf("calls counts=%d fallback=%d", countsCalls.Load(), fallbackCalls.Load())
		}
		if !r.recentlyAlive() {
			t.Fatal("successful /gopurr/counts did not refresh liveness")
		}
	})

	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(fmt.Sprintf("fallback-%d", status), func(t *testing.T) {
			var countsCalls, proxiesCalls, rulesCalls atomic.Int32
			_, r := uxController(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case "/gopurr/counts":
					countsCalls.Add(1)
					w.WriteHeader(status)
				case "/proxies":
					proxiesCalls.Add(1)
					_, _ = w.Write([]byte(`{"proxies":{"A":{},"B":{},"DIRECT":{}}}`))
				case "/rules":
					rulesCalls.Add(1)
					_, _ = w.Write([]byte(`{"rules":[{"type":"Domain","payload":"a.test","proxy":"DIRECT"},{"type":"Match","payload":"","proxy":"A"}]}`))
				default:
					http.NotFound(w, req)
				}
			}))

			for i := 0; i < 2; i++ {
				proxies, rules, listeners := r.Counts()
				if proxies != 3 || rules != 2 || listeners != 0 {
					t.Fatalf("call %d: Counts() = (%d, %d, %d), want (3, 2, 0)", i+1, proxies, rules, listeners)
				}
			}
			if countsCalls.Load() != 1 || proxiesCalls.Load() != 2 || rulesCalls.Load() != 2 {
				t.Fatalf("calls counts=%d proxies=%d rules=%d", countsCalls.Load(), proxiesCalls.Load(), rulesCalls.Load())
			}

			r.resetTransport()
			proxies, rules, listeners := r.Counts()
			if proxies != 3 || rules != 2 || listeners != 0 || countsCalls.Load() != 2 {
				t.Fatalf("after resetTransport: (%d,%d,%d) countsCalls=%d", proxies, rules, listeners, countsCalls.Load())
			}
		})
	}

	for _, status := range []int{http.StatusUnauthorized, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprintf("no-fallback-%d", status), func(t *testing.T) {
			var fallbackCalls atomic.Int32
			_, r := uxController(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case "/gopurr/counts":
					w.WriteHeader(status)
				case "/proxies", "/rules":
					fallbackCalls.Add(1)
					http.NotFound(w, req)
				}
			}))

			proxies, rules, listeners := r.Counts()
			if proxies != 0 || rules != 0 || listeners != 0 {
				t.Fatalf("Counts() = (%d, %d, %d), want (0, 0, 0)", proxies, rules, listeners)
			}
			if fallbackCalls.Load() != 0 {
				t.Fatalf("unexpected fallback on HTTP %d: %d calls", status, fallbackCalls.Load())
			}
		})
	}
}

func TestKernelCountsCachesAndInvalidates(t *testing.T) {
	var calls atomic.Int32
	mgr, _ := uxController(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/gopurr/counts" {
			http.NotFound(w, req)
			return
		}
		n := calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]int{
			"proxies":   int(n) * 10,
			"rules":     int(n) * 100,
			"listeners": 2,
		})
	}))
	k := New(mgr)

	p, r, l := k.Counts()
	if p != 10 || r != 100 || l != 2 {
		t.Fatalf("first Counts() = (%d, %d, %d)", p, r, l)
	}
	p, r, l = k.Counts()
	if p != 10 || r != 100 || l != 2 || calls.Load() != 1 {
		t.Fatalf("cached Counts() = (%d, %d, %d), calls=%d", p, r, l, calls.Load())
	}

	k.invalidate()
	p, r, l = k.Counts()
	if p != 20 || r != 200 || l != 2 || calls.Load() != 2 {
		t.Fatalf("invalidated Counts() = (%d, %d, %d), calls=%d", p, r, l, calls.Load())
	}
	_ = time.Second
}

type countsBenchmarkTransport struct {
	proxiesBody string
	rulesBody   string
	countsBody  string
}

func (t countsBenchmarkTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.URL.Path {
	case "/gopurr/counts":
		if t.countsBody == "" {
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(t.countsBody)), Header: make(http.Header)}, nil
	case "/proxies":
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(t.proxiesBody)), Header: make(http.Header)}, nil
	case "/rules":
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(t.rulesBody)), Header: make(http.Header)}, nil
	default:
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	}
}

func BenchmarkRemoteCounts(b *testing.B) {
	proxies := map[string]any{
		"GLOBAL": map[string]any{"type": "Selector", "all": []string{"DIRECT"}},
	}
	rules := make([]map[string]any, 5000)
	for i := range rules {
		if i < 50 {
			proxies[fmt.Sprintf("Node-%03d", i)] = map[string]any{"type": "Shadowsocks"}
		}
		rules[i] = map[string]any{
			"index":   i,
			"type":    "DomainSuffix",
			"payload": fmt.Sprintf("domain-%06d.example.com", i),
			"proxy":   "DIRECT",
		}
	}
	proxiesJSON, _ := json.Marshal(map[string]any{"proxies": proxies})
	rulesJSON, _ := json.Marshal(map[string]any{"rules": rules})

	for _, fast := range []bool{false, true} {
		label := "legacy-proxies-plus-rules"
		tr := countsBenchmarkTransport{proxiesBody: string(proxiesJSON), rulesBody: string(rulesJSON)}
		if fast {
			label = "gopurr-counts"
			tr.countsBody = `{"proxies":51,"rules":5000,"listeners":2}`
		}
		b.Run(label, func(b *testing.B) {
			r := NewRemote("unused", "secret")
			r.countsUnsupported.Store(!fast)
			r.call = &http.Client{Transport: tr}
			b.ReportAllocs()
			for b.Loop() {
				p, ru, _ := r.Counts()
				if p != 51 || ru != 5000 {
					b.Fatalf("counts = (%d, %d)", p, ru)
				}
			}
		})
	}
}
