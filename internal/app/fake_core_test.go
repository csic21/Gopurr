package app

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// startFakeCore serves the handful of mihomo endpoints the backend tests read.
func startFakeCore(t *testing.T, dir, secret string) {
	t.Helper()
	sock := filepath.Join(dir, "core.sock")
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	auth := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return false
		}
		return true
	}

	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"1.19.33","meta":true}`))
	})
	var selectionMu sync.Mutex
	selected := map[string]string{}
	mux.HandleFunc("/proxies", func(w http.ResponseWriter, r *http.Request) {
		nodes := []string{"香港 01", "日本 02", "新加坡 03", "美国 04"}
		proxies := map[string]any{
			"自动选择":   map[string]any{"type": "URLTest", "now": "日本 02", "all": nodes[:3]},
			"DIRECT": map[string]any{"type": "Direct"},
			"REJECT": map[string]any{"type": "Reject"},
		}
		regions := []string{"香港", "日本", "新加坡", "台湾", "美国", "德国"}
		for i := 0; i < 180; i++ {
			nodes = append(nodes, fmt.Sprintf("%s %02d · 高速专线", regions[i%len(regions)], i+5))
		}
		nodes[len(nodes)-1] = "德国 184 · 工作与家庭共用的低延迟优选线路 · 长名称示例"
		for _, node := range nodes {
			proxies[node] = map[string]any{"type": "Shadowsocks"}
		}
		proxies["节点选择"] = map[string]any{"type": "Selector", "now": "香港 01", "all": append(append([]string{}, nodes...), "DIRECT")}
		groups := []string{"节点选择", "自动选择", "Netflix", "Ⓜ️ Microsoft", "Telegram", "Apple", "BiliBili", "Direct", "Block", "漏网之鱼 · 工作与家庭共用的长名称策略组"}
		for _, group := range groups[2:] {
			members, now := []string{"节点选择", "DIRECT"}, "节点选择"
			if group == "Direct" {
				members, now = []string{"DIRECT"}, "DIRECT"
			} else if group == "Block" {
				members, now = []string{"REJECT", "DIRECT"}, "REJECT"
			} else if strings.HasPrefix(group, "漏网之鱼") {
				members, now = nodes, nodes[len(nodes)-1]
			}
			proxies[group] = map[string]any{"type": "Selector", "now": now, "all": members}
		}
		global := append([]string{"DIRECT", "REJECT"}, nodes...)
		global = append(global, groups...)
		proxies["GLOBAL"] = map[string]any{"type": "Selector", "now": "节点选择", "all": global}
		selectionMu.Lock()
		for name, member := range selected {
			if group, ok := proxies[name].(map[string]any); ok {
				group["now"] = member
			}
		}
		selectionMu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"proxies": proxies})
	})
	mux.HandleFunc("/proxies/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			var body struct {
				Name string `json:"name"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Name == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			selectionMu.Lock()
			selected[strings.TrimPrefix(r.URL.Path, "/proxies/")] = body.Name
			selectionMu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	activeRuntime := "mixed-port: 7890\n"
	mux.HandleFunc("/gopurr/runtime", func(w http.ResponseWriter, r *http.Request) {
		selectionMu.Lock()
		defer selectionMu.Unlock()
		_ = json.NewEncoder(w).Encode(fixtureRuntime(activeRuntime))
	})
	mux.HandleFunc("/configs", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			var request struct{ Payload string }
			if json.NewDecoder(r.Body).Decode(&request) != nil {
				w.WriteHeader(400)
				return
			}
			selectionMu.Lock()
			activeRuntime = request.Payload
			selectionMu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(`{"mixed-port":7890,"mode":"rule"}`))
	})
	mux.HandleFunc("/rules", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"rules":[
			{"index":0,"type":"DomainSuffix","payload":"local","proxy":"DIRECT"},
			{"index":1,"type":"DomainSuffix","payload":"github.com","proxy":"节点选择"},
			{"index":2,"type":"GeoSite","payload":"cn","proxy":"DIRECT"},
			{"index":3,"type":"Match","payload":"","proxy":"节点选择"}
		]}`))
	})
	mux.HandleFunc("/connections", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"downloadTotal":91234567,"uploadTotal":1234567,"connections":[
			{"id":"conn-github","metadata":{"host":"api.github.com","network":"tcp","process":"Browser","processPath":"/Applications/Browser.app/Contents/MacOS/Browser","sourceIP":"127.0.0.1","sourcePort":"52140","destinationIP":"140.82.112.6","destinationPort":"443"},"rule":"DomainSuffix","chains":["节点选择","香港 01"],"upload":12034,"download":884422,"start":"2026-10-27T13:00:00+08:00"},
			{"id":"conn-google","metadata":{"host":"www.google.com","network":"tcp","process":"Browser"},"rule":"Match","chains":["节点选择","香港 01"],"upload":3200,"download":55211,"start":"2026-10-27T13:00:02+08:00"},
			{"id":"conn-npm","metadata":{"host":"registry.npmjs.org","network":"tcp","process":"node"},"rule":"Match","chains":["节点选择","日本 02"],"upload":900,"download":2345111,"start":"2026-10-27T13:00:04+08:00"},
			{"id":"conn-long","metadata":{"host":"a-very-long-service-name.api.production.example.internal.example.com","network":"tcp","process":"Example Application With A Long Name"},"rule":"DomainSuffix","chains":["手动选择 · 工作与家庭共用的长名称策略组","香港 01 · 低延迟优选线路"],"upload":1234567,"download":98765432,"start":"2026-10-27T13:00:05+08:00"}
		]}`))
	})
	mux.HandleFunc("/gopurr/connections/count", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			_, _ = w.Write([]byte(`{"count":4}`))
		}
	})
	mux.HandleFunc("/traffic", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		for i := 0; i < 400; i++ {
			_, _ = w.Write([]byte(`{"up":92160,"down":921600,"upTotal":1234567,"downTotal":91234567}` + "\n"))
			flusher.Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(time.Second):
			}
		}
	})
	mux.HandleFunc("/logs", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		flusher, _ := w.(http.Flusher)
		for _, line := range []string{
			`{"type":"info","payload":"Mixed(http+socks) proxy listening at: 127.0.0.1:7890"}`,
			`{"type":"info","payload":"[TCP] 127.0.0.1:5412 --> api.github.com:443 match DomainSuffix(github.com) using 节点选择[香港 01]"}`,
			`{"type":"warning","payload":"[TCP] dial 美国 04 error: connection refused"}`,
			`{"type":"debug","payload":"[DNS] resolve api.github.com from udp://114.114.114.114:53"}`,
			`{"type":"error","payload":"[TCP] dial 节点选择 error: TLS handshake failed for a-very-long-service-name.api.production.example.internal.example.com:443; retry exhausted after 3 attempts; check the upstream certificate and DNS resolution. This complete diagnostic remains selectable and can be copied."}`,
		} {
			_, _ = w.Write([]byte(line + "\n"))
			flusher.Flush()
		}
		<-r.Context().Done()
	})

	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
}
