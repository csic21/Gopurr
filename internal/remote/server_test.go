package remote

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type stubHost struct {
	mu       sync.Mutex
	selected string
	mode     string
	proxyOn  bool
	tunOn    bool
	closed   []string
	closeAll int
	cleared  int
	delayed  []string
	language string
	groups   []Group
	conns    []Connection
	logs     []LogEntry
	hasLogs  bool
}

func (h *stubHost) Status(context.Context) (Status, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return Status{
		Version: "test", Kernel: true, Mode: h.mode,
		SystemProxy: h.proxyOn, SystemProxyAvailable: true,
		Tun: h.tunOn, TunAvailable: true, TunInstalled: true,
		Traffic:     Traffic{Down: 12, Up: 3, DownTotal: 100, UpTotal: 50, At: time.Now().UnixMilli()},
		Connections: 2, Rules: 3, Proxies: 4,
	}, nil
}

func (h *stubHost) Groups(context.Context) ([]Group, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.groups != nil {
		return append([]Group(nil), h.groups...), nil
	}
	return []Group{{Name: "Proxy", Type: "Selector", Now: "A", Members: []Member{{Name: "A", Type: "Shadowsocks", Delay: intPtr(42), DelayKnown: true}}}}, nil
}

func (h *stubHost) Select(_ context.Context, group, member string) error {
	h.mu.Lock()
	h.selected = group + "/" + member
	h.mu.Unlock()
	return nil
}

func (h *stubHost) SetMode(_ context.Context, mode string) error {
	h.mu.Lock()
	h.mode = mode
	h.mu.Unlock()
	return nil
}

func (h *stubHost) SetSystemProxy(_ context.Context, on bool) error {
	h.mu.Lock()
	h.proxyOn = on
	h.mu.Unlock()
	return nil
}

func (h *stubHost) SetTun(_ context.Context, on bool) error {
	h.mu.Lock()
	h.tunOn = on
	h.mu.Unlock()
	return nil
}

func (h *stubHost) Connections(context.Context) ([]Connection, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns != nil {
		return append([]Connection(nil), h.conns...), nil
	}
	return []Connection{{ID: "c1", Host: "example.com", Chain: "Proxy » A", Start: time.Now()}}, nil
}

func (h *stubHost) CloseConnection(_ context.Context, id string) error {
	h.mu.Lock()
	h.closed = append(h.closed, id)
	h.mu.Unlock()
	return nil
}

func (h *stubHost) CloseAllConnections(context.Context) error {
	h.mu.Lock()
	h.closeAll++
	h.mu.Unlock()
	return nil
}

func (h *stubHost) Logs(context.Context) ([]LogEntry, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hasLogs {
		return append([]LogEntry(nil), h.logs...), nil
	}
	return []LogEntry{{At: time.Now(), Level: "info", Text: "hello"}}, nil
}

func (h *stubHost) ClearLogs(context.Context) error {
	h.mu.Lock()
	h.cleared++
	if h.hasLogs {
		h.logs = nil
	}
	h.mu.Unlock()
	return nil
}

func (h *stubHost) Delay(_ context.Context, group string, names []string) (map[string]DelayResult, error) {
	h.mu.Lock()
	h.delayed = append(append([]string(nil), names...), group)
	h.mu.Unlock()
	return map[string]DelayResult{"A": {Delay: 42}}, nil
}

func (h *stubHost) Language() string {
	if h.language != "" {
		return h.language
	}
	return "en"
}

func intPtr(value int) *int { return &value }

func newTestServer(t *testing.T) (*Server, *stubHost, *httptest.Server, *http.Client) {
	t.Helper()
	host := &stubHost{mode: "rule", language: "en"}
	srv := New(Config{Enabled: true, Bind: "127.0.0.1", Port: 7899, Token: "secret-token-123456"}, host)
	httpSrv := httptest.NewServer(srv.Handler())
	t.Cleanup(httpSrv.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return srv, host, httpSrv, &http.Client{Jar: jar}
}

func postJSON(t *testing.T, client *http.Client, url, body string, csrf string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func login(t *testing.T, client *http.Client, base string) string {
	t.Helper()
	resp := postJSON(t, client, base+"/api/login", `{"token":"secret-token-123456"}`, "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}
	var session struct {
		CSRF string `json:"csrf"`
		Lang string `json:"lang"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&session); err != nil {
		t.Fatal(err)
	}
	if session.CSRF == "" || session.Lang != "en" {
		t.Fatalf("login session = %+v", session)
	}
	return session.CSRF
}

func TestLoginAndMutationRequireSessionAndCSRF(t *testing.T) {
	_, host, httpSrv, client := newTestServer(t)
	base := httpSrv.URL

	resp := postJSON(t, client, base+"/api/login", `{"token":"wrong"}`, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d", resp.StatusCode)
	}

	csrf := login(t, client, base)
	resp = postJSON(t, client, base+"/api/select", `{"group":"Proxy","member":"A"}`, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing csrf status = %d", resp.StatusCode)
	}

	resp = postJSON(t, client, base+"/api/select", `{"group":"Proxy","member":"A"}`, csrf)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mutation status = %d", resp.StatusCode)
	}
	if host.selected != "Proxy/A" {
		t.Fatalf("host selected = %q", host.selected)
	}
}

func TestStatusAndRawControllerStaysHidden(t *testing.T) {
	_, _, httpSrv, client := newTestServer(t)
	base := httpSrv.URL
	login(t, client, base)

	resp, err := client.Get(base + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status code = %d", resp.StatusCode)
	}
	var status Status
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	if !status.Kernel || status.Mode != "rule" || status.Traffic.Down != 12 {
		t.Fatalf("status = %+v", status)
	}

	for _, path := range []string{"/proxies", "/configs", "/connections/raw"} {
		resp, err := client.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s status = %d, want not found", path, resp.StatusCode)
		}
	}
}

func TestSecurityHeadersAndI18n(t *testing.T) {
	_, _, httpSrv, client := newTestServer(t)
	resp, err := client.Get(httpSrv.URL + "/api/i18n")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("X-Frame-Options") != "DENY" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("security headers = %+v", resp.Header)
	}
	var dictionary map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&dictionary); err != nil {
		t.Fatal(err)
	}
	if dictionary["远程控制台"] != "Remote Console" {
		t.Fatalf("translation = %q", dictionary["远程控制台"])
	}
}

func TestLoginRateLimit(t *testing.T) {
	auth := newAuthState()
	for i := 0; i < 5; i++ {
		auth.loginFailed("127.0.0.1")
	}
	if ok, wait := auth.loginAllowed("127.0.0.1"); ok || wait <= 0 {
		t.Fatalf("limiter ok=%v wait=%v, want blocked", ok, wait)
	}
	auth.loginSucceeded("127.0.0.1")
	if ok, _ := auth.loginAllowed("127.0.0.1"); !ok {
		t.Fatal("successful login did not clear the limiter")
	}
}

func TestLogoutClearsSession(t *testing.T) {
	_, _, httpSrv, client := newTestServer(t)
	base := httpSrv.URL
	csrf := login(t, client, base)
	resp := postJSON(t, client, base+"/api/logout", `{}`, csrf)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status = %d", resp.StatusCode)
	}
	resp, err := client.Get(base + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status after logout = %d", resp.StatusCode)
	}
}

func TestServerStartStop(t *testing.T) {
	host := &stubHost{mode: "rule"}
	srv := New(Config{Enabled: true, Bind: "127.0.0.1", Port: 1, Token: "token-1234567890"}, host)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Serve(ln); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestConfigRoundTripAndAccessURLs(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/remote.json"
	cfg := Config{Enabled: true, Bind: "127.0.0.1", Port: 7899}
	if err := cfg.EnsureToken(); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Token != cfg.Token || got.Bind != cfg.Bind || got.Port != cfg.Port || !got.Enabled {
		t.Fatalf("round trip = %+v", got)
	}
	urls := AccessURLs(got)
	if len(urls) != 1 || urls[0] != "http://127.0.0.1:7899" {
		t.Fatalf("urls = %v", urls)
	}
}

func TestSessionCookieAttributes(t *testing.T) {
	_, _, httpSrv, client := newTestServer(t)
	resp := postJSON(t, client, httpSrv.URL+"/api/login", `{"token":"secret-token-123456"}`, "")
	defer resp.Body.Close()
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %+v", cookies)
	}
	cookie := cookies[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" {
		t.Fatalf("cookie = %+v", cookie)
	}
}

func TestLoginRateLimitOverHTTP(t *testing.T) {
	_, _, httpSrv, client := newTestServer(t)
	for i := 0; i < 4; i++ {
		resp := postJSON(t, client, httpSrv.URL+"/api/login", `{"token":"wrong"}`, "")
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d", i, resp.StatusCode)
		}
	}
	resp := postJSON(t, client, httpSrv.URL+"/api/login", `{"token":"wrong"}`, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("blocked status = %d", resp.StatusCode)
	}
}

func TestIndexAndAssetsAreServed(t *testing.T) {
	_, _, httpSrv, client := newTestServer(t)
	resp, err := client.Get(httpSrv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `<div id="root">`) {
		t.Fatalf("index status=%d body=%q", resp.StatusCode, body)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("index cache = %q", resp.Header.Get("Cache-Control"))
	}
	for _, name := range []string{"app.js", "app.css"} {
		resp, err := client.Get(httpSrv.URL + "/assets/" + name)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d", name, resp.StatusCode)
		}
		if resp.Header.Get("Cache-Control") != "no-cache" {
			t.Fatalf("%s cache = %q", name, resp.Header.Get("Cache-Control"))
		}
	}
}

func TestConfigValidation(t *testing.T) {
	if err := (Config{Bind: "example.com", Port: 7899}).Validate(); err == nil {
		t.Fatal("hostname bind accepted")
	}
	if err := (Config{Bind: "0.0.0.0", Port: 0}).Validate(); err == nil {
		t.Fatal("zero port accepted")
	}
	if cfg := (Config{}).Normalize(); cfg.Bind != DefaultBind || cfg.Port != DefaultPort {
		t.Fatalf("normalize = %+v", cfg)
	}
}

func TestDelayForwardsEveryNamedNode(t *testing.T) {
	_, host, httpSrv, client := newTestServer(t)
	base := httpSrv.URL
	csrf := login(t, client, base)

	names := make([]string, 101)
	for i := range names {
		names[i] = fmt.Sprintf("n-%03d", i+1)
	}
	body, err := json.Marshal(map[string]any{"group": "Proxy", "names": names})
	if err != nil {
		t.Fatal(err)
	}
	resp := postJSON(t, client, base+"/api/delay", string(body), csrf)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	host.mu.Lock()
	got := append([]string(nil), host.delayed...)
	host.mu.Unlock()
	if len(got) != 102 || got[100] != "n-101" || got[101] != "Proxy" {
		t.Fatalf("forwarded = %v", got)
	}

	for _, body := range []string{`{}`, `{"names":[" "]}`, `{"names":["` + strings.Repeat("a", 257) + `"]}`} {
		resp = postJSON(t, client, base+"/api/delay", body, csrf)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("body %s status = %d", body, resp.StatusCode)
		}
	}
}

func TestConfigFileIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Windows protection is an ACL, not a Unix permission bit.
		t.Skip("Unix permission bits are not meaningful on Windows")
	}
	path := filepath.Join(t.TempDir(), "remote.json")
	cfg := Config{Enabled: true, Bind: "0.0.0.0", Port: 7899}
	if err := cfg.EnsureToken(); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
}

func TestTrustProxyRateLimitAndSecureCookie(t *testing.T) {
	host := &stubHost{mode: "rule", language: "en"}
	srv := New(Config{Enabled: true, Bind: "127.0.0.1", Port: 7899, Token: "secret-token-123456", TrustProxy: true}, host)
	httpSrv := httptest.NewServer(srv.Handler())
	t.Cleanup(httpSrv.Close)
	client := &http.Client{}

	doLogin := func(token, xff, proto string) *http.Response {
		req, err := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/login", strings.NewReader(`{"token":"`+token+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		if proto != "" {
			req.Header.Set("X-Forwarded-Proto", proto)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// Exhaust attempts for client A even when it spoofs a different leftmost XFF hop.
	for i := 0; i < 4; i++ {
		resp := doLogin("wrong", fmt.Sprintf("198.51.100.%d, 203.0.113.10", i+1), "https")
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d", i, resp.StatusCode)
		}
	}
	resp := doLogin("wrong", "198.51.100.99, 203.0.113.10", "https")
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("client A 5th attempt status = %d, want 429", resp.StatusCode)
	}

	// Client B behind the same local reverse proxy is unaffected and receives Secure cookie over X-Forwarded-Proto: https.
	resp = doLogin("secret-token-123456", "203.0.113.20", "https")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("client B login status = %d, want 200", resp.StatusCode)
	}
	cookies := resp.Cookies()
	if len(cookies) != 1 || !cookies[0].Secure {
		t.Fatalf("expected Secure cookie behind trusted HTTPS proxy, got %+v", cookies)
	}
}

func TestUntrustedProxyIgnoresForwardedHeaders(t *testing.T) {
	_, _, httpSrv, client := newTestServer(t)
	req, err := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/login", strings.NewReader(`{"token":"secret-token-123456"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-For", "203.0.113.30")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	cookies := resp.Cookies()
	if len(cookies) != 1 || cookies[0].Secure {
		t.Fatalf("untrusted proxy should ignore X-Forwarded-Proto, got %+v", cookies)
	}
}

func TestTrustProxyMultiHeaderAndRightmostProto(t *testing.T) {
	host := &stubHost{mode: "rule", language: "en"}
	srv := New(Config{Enabled: true, Bind: "127.0.0.1", Port: 7899, Token: "secret-token-123456", TrustProxy: true}, host)
	httpSrv := httptest.NewServer(srv.Handler())
	t.Cleanup(httpSrv.Close)
	client := &http.Client{}

	// Multiple X-Forwarded-For headers: proxy appends its own header after a spoofed client header.
	for i := 0; i < 4; i++ {
		req, err := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/login", strings.NewReader(`{"token":"wrong"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Add("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i+1))
		req.Header.Add("X-Forwarded-For", "203.0.113.40")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d", i, resp.StatusCode)
		}
	}
	req, err := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/login", strings.NewReader(`{"token":"wrong"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Add("X-Forwarded-For", "198.51.100.250")
	req.Header.Add("X-Forwarded-For", "203.0.113.40")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("5th attempt status = %d, want 429", resp.StatusCode)
	}

	// XFF containing only loopback must not fall back to a spoofed X-Real-IP.
	req2, err := http.NewRequest(http.MethodGet, httpSrv.URL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req2.RemoteAddr = "127.0.0.1:12345"
	req2.Header.Set("X-Forwarded-For", "127.0.0.1")
	req2.Header.Set("X-Real-IP", "203.0.113.55")
	if got := clientIP(req2, true); got != "127.0.0.1" {
		t.Fatalf("clientIP with loopback XFF and X-Real-IP = %q, want 127.0.0.1", got)
	}

	// Rightmost X-Forwarded-Proto wins when earlier values are spoofed.
	req3, err := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/login", strings.NewReader(`{"token":"secret-token-123456"}`))
	if err != nil {
		t.Fatal(err)
	}
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("X-Forwarded-For", "203.0.113.41")
	req3.Header.Set("X-Forwarded-Proto", "https, http")
	resp3, err := client.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	resp3.Body.Close()
	if cookies := resp3.Cookies(); len(cookies) != 1 || cookies[0].Secure {
		t.Fatalf("expected non-Secure cookie for 'https, http', got %+v", cookies)
	}

	req4, err := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/login", strings.NewReader(`{"token":"secret-token-123456"}`))
	if err != nil {
		t.Fatal(err)
	}
	req4.Header.Set("Content-Type", "application/json")
	req4.Header.Set("X-Forwarded-For", "203.0.113.42")
	req4.Header.Add("X-Forwarded-Proto", "http")
	req4.Header.Add("X-Forwarded-Proto", "https")
	resp4, err := client.Do(req4)
	if err != nil {
		t.Fatal(err)
	}
	resp4.Body.Close()
	if cookies := resp4.Cookies(); len(cookies) != 1 || !cookies[0].Secure {
		t.Fatalf("expected Secure cookie for rightmost https header, got %+v", cookies)
	}
}

func readBodyMaybeGzip(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	if resp.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(resp.Body)
		if err != nil {
			t.Fatalf("gzip reader: %v", err)
		}
		defer zr.Close()
		b, err := io.ReadAll(zr)
		if err != nil {
			t.Fatalf("gzip read: %v", err)
		}
		return b
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return b
}

func TestGzipResponsesAndThreshold(t *testing.T) {
	_, host, httpSrv, client := newTestServer(t)
	base := httpSrv.URL
	login(t, client, base)

	members := make([]Member, 30)
	for i := range members {
		members[i] = Member{Name: fmt.Sprintf("node-%03d-long-name-padding", i), Type: "Shadowsocks", Delay: intPtr(20 + i), DelayKnown: true}
	}
	host.mu.Lock()
	host.groups = []Group{{Name: "Proxy", Type: "Selector", Now: members[0].Name, Members: members}}
	host.mu.Unlock()

	doReq := func(path, acceptEncoding string) *http.Response {
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if acceptEncoding != "" {
			req.Header.Set("Accept-Encoding", acceptEncoding)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// Large JSON payload compresses with gzip when requested.
	resp := doReq("/api/groups", "gzip")
	body := readBodyMaybeGzip(t, resp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("groups status = %d", resp.StatusCode)
	}
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("groups Content-Encoding = %q, want gzip", resp.Header.Get("Content-Encoding"))
	}
	if resp.Header.Get("Vary") != "Accept-Encoding" {
		t.Fatalf("groups Vary = %q, want Accept-Encoding", resp.Header.Get("Vary"))
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("groups headers = %+v", resp.Header)
	}
	var groupsPayload struct {
		Groups []Group `json:"groups"`
	}
	if err := json.Unmarshal(body, &groupsPayload); err != nil || len(groupsPayload.Groups) != 1 || len(groupsPayload.Groups[0].Members) != 30 {
		t.Fatalf("decoded groups failed: err=%v payload=%+v", err, groupsPayload)
	}

	// q=0 disables gzip.
	resp = doReq("/api/groups", "gzip;q=0")
	body = readBodyMaybeGzip(t, resp)
	resp.Body.Close()
	if resp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("q=0 Content-Encoding = %q, want empty", resp.Header.Get("Content-Encoding"))
	}
	if len(body) < gzipMinJSONBytes {
		t.Fatalf("expected large uncompressed body >= %d, got %d", gzipMinJSONBytes, len(body))
	}

	// Small JSON payload (<512 bytes) is NOT gzipped.
	resp = doReq("/api/status", "gzip")
	body = readBodyMaybeGzip(t, resp)
	resp.Body.Close()
	if len(body) >= gzipMinJSONBytes {
		t.Fatalf("status payload unexpectedly >= %d (%d bytes)", gzipMinJSONBytes, len(body))
	}
	if resp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("small status Content-Encoding = %q, want empty", resp.Header.Get("Content-Encoding"))
	}

	// Static HTML and assets compress while preserving Cache-Control and security headers.
	for _, tc := range []struct {
		path  string
		cache string
	}{
		{path: "/", cache: "no-store"},
		{path: "/assets/app.js", cache: "no-cache"},
		{path: "/assets/app.css", cache: "no-cache"},
		{path: "/assets/logo.svg", cache: "no-cache"},
	} {
		r := doReq(tc.path, "br, gzip;q=0.9")
		b := readBodyMaybeGzip(t, r)
		r.Body.Close()
		if r.StatusCode != http.StatusOK || len(b) == 0 {
			t.Fatalf("%s status=%d len=%d", tc.path, r.StatusCode, len(b))
		}
		if r.Header.Get("Content-Encoding") != "gzip" {
			t.Fatalf("%s Content-Encoding = %q, want gzip", tc.path, r.Header.Get("Content-Encoding"))
		}
		if r.Header.Get("Vary") != "Accept-Encoding" {
			t.Fatalf("%s Vary = %q, want Accept-Encoding", tc.path, r.Header.Get("Vary"))
		}
		if r.Header.Get("Cache-Control") != tc.cache {
			t.Fatalf("%s Cache-Control = %q, want %q", tc.path, r.Header.Get("Cache-Control"), tc.cache)
		}
		if r.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s missing nosniff header", tc.path)
		}
	}
}

func TestETagAnd304NotModified(t *testing.T) {
	_, host, httpSrv, client := newTestServer(t)
	base := httpSrv.URL
	csrf := login(t, client, base)

	now := time.Unix(1700000000, 0).UTC()
	host.mu.Lock()
	host.groups = []Group{{Name: "Proxy", Type: "Selector", Now: "A", Members: []Member{{Name: "A", Type: "Shadowsocks", Delay: intPtr(42), DelayKnown: true}}}}
	host.conns = []Connection{{ID: "c1", Host: "example.com", Chain: "Proxy » A", Start: now}}
	host.hasLogs = true
	host.logs = []LogEntry{{Seq: 1, At: now, Level: "info", Text: "booted"}}
	host.mu.Unlock()

	check304 := func(path, wantCache string) string {
		t.Helper()
		resp, err := client.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d", path, resp.StatusCode)
		}
		etag := resp.Header.Get("ETag")
		if !strings.HasPrefix(etag, `W/"`) {
			t.Fatalf("GET %s ETag = %q, want weak ETag", path, etag)
		}
		if resp.Header.Get("Cache-Control") != wantCache {
			t.Fatalf("GET %s Cache-Control = %q, want %q", path, resp.Header.Get("Cache-Control"), wantCache)
		}

		req, err := http.NewRequest(http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("If-None-Match", `"stale", `+etag)
		req.Header.Set("Accept-Encoding", "gzip")
		resp304, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body304, _ := io.ReadAll(resp304.Body)
		resp304.Body.Close()
		if resp304.StatusCode != http.StatusNotModified {
			t.Fatalf("conditional GET %s status = %d, want 304", path, resp304.StatusCode)
		}
		if len(body304) != 0 {
			t.Fatalf("304 body not empty: %d bytes", len(body304))
		}
		if resp304.Header.Get("ETag") != etag {
			t.Fatalf("304 ETag = %q, want %q", resp304.Header.Get("ETag"), etag)
		}
		if resp304.Header.Get("Content-Encoding") != "" {
			t.Fatalf("304 should not set Content-Encoding, got %q", resp304.Header.Get("Content-Encoding"))
		}
		if resp304.Header.Get("Cache-Control") != wantCache {
			t.Fatalf("304 Cache-Control = %q, want %q", resp304.Header.Get("Cache-Control"), wantCache)
		}
		if resp304.Header.Get("X-Frame-Options") != "DENY" {
			t.Fatalf("304 missing X-Frame-Options")
		}
		return etag
	}

	groupETag := check304("/api/groups", "no-store")
	check304("/api/connections", "no-store")
	check304("/api/logs?level=all&limit=300", "no-store")
	check304("/api/i18n", "no-store")
	check304("/assets/app.js", "no-cache")
	check304("/assets/app.css", "no-cache")
	check304("/assets/logo.svg", "no-cache")

	// Mutating groups changes the ETag and returns 200 instead of 304.
	host.mu.Lock()
	host.groups[0].Now = "B"
	host.mu.Unlock()
	_ = csrf
	req, err := http.NewRequest(http.MethodGet, base+"/api/groups", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("If-None-Match", groupETag)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stale ETag status = %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get("ETag") == groupETag {
		t.Fatal("ETag did not change after group mutation")
	}
}

func TestLogsIncrementalAfterAndReset(t *testing.T) {
	_, host, httpSrv, client := newTestServer(t)
	base := httpSrv.URL
	csrf := login(t, client, base)

	type logsResp struct {
		Logs   []LogEntry `json:"logs"`
		Cursor uint64     `json:"cursor"`
		Reset  bool       `json:"reset"`
	}
	getLogs := func(query string) (int, logsResp) {
		t.Helper()
		resp, err := client.Get(base + "/api/logs" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out logsResp
		if resp.StatusCode == http.StatusOK {
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				t.Fatal(err)
			}
		} else {
			_, _ = io.Copy(io.Discard, resp.Body)
		}
		return resp.StatusCode, out
	}

	// 1. Mock host compatibility when Seq == 0 (omitted after and after=0).
	for _, q := range []string{"?level=all", "?level=all&after=0"} {
		code, got := getLogs(q)
		if code != http.StatusOK || len(got.Logs) != 1 || got.Logs[0].Text != "hello" || got.Cursor != 0 || got.Reset {
			t.Fatalf("mock host %s: code=%d got=%+v", q, code, got)
		}
	}

	// 2. Sequenced logs with incremental ?after=<seq> and level filtering.
	t0 := time.Unix(1700000100, 0).UTC()
	host.mu.Lock()
	host.hasLogs = true
	host.logs = []LogEntry{
		{Seq: 1, At: t0, Level: "info", Text: "one"},
		{Seq: 2, At: t0.Add(time.Second), Level: "warning", Text: "two"},
		{Seq: 3, At: t0.Add(2 * time.Second), Level: "error", Text: "three"},
	}
	host.mu.Unlock()

	code, got := getLogs("?level=all")
	if code != http.StatusOK || len(got.Logs) != 3 || got.Cursor != 3 || got.Reset {
		t.Fatalf("initial sequenced logs: code=%d got=%+v", code, got)
	}

	code, got = getLogs("?level=all&after=1")
	if code != http.StatusOK || len(got.Logs) != 2 || got.Logs[0].Seq != 2 || got.Logs[1].Seq != 3 || got.Cursor != 3 || got.Reset {
		t.Fatalf("after=1: code=%d got=%+v", code, got)
	}

	code, got = getLogs("?level=all&after=3")
	if code != http.StatusOK || len(got.Logs) != 0 || got.Cursor != 3 || got.Reset {
		t.Fatalf("after=3: code=%d got=%+v", code, got)
	}

	// Level filter excludes newer info log while cursor advances without triggering reset.
	host.mu.Lock()
	host.logs = append(host.logs, LogEntry{Seq: 4, At: t0.Add(3 * time.Second), Level: "info", Text: "four"})
	host.mu.Unlock()
	code, got = getLogs("?level=error&after=3")
	if code != http.StatusOK || len(got.Logs) != 0 || got.Cursor != 4 || got.Reset {
		t.Fatalf("filtered after=3: code=%d got=%+v", code, got)
	}

	// 3. Clearing logs sets latestSeq=0 so after > latestSeq triggers reset: true.
	resp := func() *http.Response {
		req, err := http.NewRequest(http.MethodDelete, base+"/api/logs", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-CSRF-Token", csrf)
		r, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}()
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("clear logs status = %d", resp.StatusCode)
	}

	code, got = getLogs("?level=all&after=4")
	if code != http.StatusOK || len(got.Logs) != 0 || got.Cursor != 0 || !got.Reset {
		t.Fatalf("after clear: code=%d got=%+v", code, got)
	}

	// Sequence restart (after > latestSeq with new entries) returns reset: true and new entries.
	host.mu.Lock()
	host.logs = []LogEntry{{Seq: 1, At: t0.Add(4 * time.Second), Level: "info", Text: "restarted"}}
	host.mu.Unlock()
	code, got = getLogs("?level=all&after=4")
	if code != http.StatusOK || len(got.Logs) != 1 || got.Logs[0].Text != "restarted" || got.Cursor != 1 || !got.Reset {
		t.Fatalf("after sequence restart: code=%d got=%+v", code, got)
	}

	// Invalid after parameter returns 400.
	code, _ = getLogs("?after=not-a-number")
	if code != http.StatusBadRequest {
		t.Fatalf("invalid after status = %d, want 400", code)
	}
}

func newBenchServer(b *testing.B, host *stubHost) (http.Handler, *http.Cookie) {
	b.Helper()
	srv := New(Config{Enabled: true, Bind: "127.0.0.1", Port: 7899, Token: "secret-token-123456"}, host)
	handler := srv.Handler()

	loginReq := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"token":"secret-token-123456"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, loginReq)
	if rec.Code != http.StatusOK {
		b.Fatalf("bench login status = %d", rec.Code)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		b.Fatal("bench login returned no cookie")
	}
	return handler, cookies[0]
}

func BenchmarkHandleGroups(b *testing.B) {
	groups := make([]Group, 8)
	for g := range groups {
		members := make([]Member, 40)
		for m := range members {
			members[m] = Member{
				Name:       fmt.Sprintf("Region-%02d-Node-%03d", g, m),
				Type:       "Shadowsocks",
				Delay:      intPtr(30 + m),
				DelayKnown: true,
			}
		}
		groups[g] = Group{
			Name:    fmt.Sprintf("Group-%02d", g),
			Type:    "Selector",
			Now:     members[0].Name,
			Members: members,
		}
	}
	host := &stubHost{mode: "rule", language: "en", groups: groups}
	handler, cookie := newBenchServer(b, host)

	warmReq := httptest.NewRequest(http.MethodGet, "/api/groups", nil)
	warmReq.AddCookie(cookie)
	warmRec := httptest.NewRecorder()
	handler.ServeHTTP(warmRec, warmReq)
	etag := warmRec.Header().Get("ETag")

	b.Run("200-plain", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			req := httptest.NewRequest(http.MethodGet, "/api/groups", nil)
			req.AddCookie(cookie)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("status = %d", rec.Code)
			}
		}
	})

	b.Run("200-gzip", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			req := httptest.NewRequest(http.MethodGet, "/api/groups", nil)
			req.AddCookie(cookie)
			req.Header.Set("Accept-Encoding", "gzip")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("status = %d", rec.Code)
			}
		}
	})

	b.Run("304-etag", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			req := httptest.NewRequest(http.MethodGet, "/api/groups", nil)
			req.AddCookie(cookie)
			req.Header.Set("Accept-Encoding", "gzip")
			req.Header.Set("If-None-Match", etag)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotModified {
				b.Fatalf("status = %d", rec.Code)
			}
		}
	})
}

func BenchmarkHandleLogs(b *testing.B) {
	t0 := time.Unix(1700000000, 0).UTC()
	logs := make([]LogEntry, 300)
	for i := range logs {
		logs[i] = LogEntry{
			Seq:   uint64(i + 1),
			At:    t0.Add(time.Duration(i) * time.Millisecond * 100),
			Level: "info",
			Text:  fmt.Sprintf("[TCP] 127.0.0.1:%d --> api.example.com:443 match DomainSuffix(example.com) using Proxy", 10000+i),
		}
	}
	host := &stubHost{mode: "rule", language: "en", hasLogs: true, logs: logs}
	handler, cookie := newBenchServer(b, host)

	warmReq := httptest.NewRequest(http.MethodGet, "/api/logs?level=all&limit=300&after=300", nil)
	warmReq.AddCookie(cookie)
	warmRec := httptest.NewRecorder()
	handler.ServeHTTP(warmRec, warmReq)
	etag300 := warmRec.Header().Get("ETag")

	b.Run("full-plain", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			req := httptest.NewRequest(http.MethodGet, "/api/logs?level=all&limit=300", nil)
			req.AddCookie(cookie)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("status = %d", rec.Code)
			}
		}
	})

	b.Run("full-gzip", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			req := httptest.NewRequest(http.MethodGet, "/api/logs?level=all&limit=300", nil)
			req.AddCookie(cookie)
			req.Header.Set("Accept-Encoding", "gzip")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("status = %d", rec.Code)
			}
		}
	})

	b.Run("after-delta", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			req := httptest.NewRequest(http.MethodGet, "/api/logs?level=all&limit=300&after=298", nil)
			req.AddCookie(cookie)
			req.Header.Set("Accept-Encoding", "gzip")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("status = %d", rec.Code)
			}
		}
	})

	b.Run("304-etag", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			req := httptest.NewRequest(http.MethodGet, "/api/logs?level=all&limit=300&after=300", nil)
			req.AddCookie(cookie)
			req.Header.Set("Accept-Encoding", "gzip")
			req.Header.Set("If-None-Match", etag300)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotModified {
				b.Fatalf("status = %d", rec.Code)
			}
		}
	})
}
