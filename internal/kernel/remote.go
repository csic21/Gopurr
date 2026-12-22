// Package kernel is the client side of the app: the kernel runs in its own
// process (root when TUN is on), and this package speaks the standard mihomo
// controller protocol to it over a unix socket.
//
// No private protocol, no fd passing, no route code of our own: the daemon is
// mihomo, and the wire format is the one every Clash dashboard already speaks.
package kernel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gopurr/internal/core"
	"gopurr/internal/localize"
)

// Remote is an HTTP client bound to a unix socket.
type Remote struct {
	socket string
	secret string

	stream *http.Client // no timeout: traffic and logs are long-lived
	call   *http.Client // short timeout for request/response

	mu        sync.Mutex
	logs      []core.LogLine
	traffic   core.Sample
	trafficAt time.Time
	connsAt   time.Time
	conns     int
	lastErr   string
	quiet     atomic.Bool
	lastSeen  atomic.Int64 // successful authenticated responses or fresh traffic
	pollWake  chan struct{}
	// streamMu guards the shared stream-session context. Both stream
	// goroutines ride one cancellable context so SetUIActive(false) can
	// tear down both connections at once; streamWake is closed (and
	// recreated) to broadcast a wakeup to every parked goroutine.
	streamMu                   sync.Mutex
	streamCtx                  context.Context
	streamCancel               context.CancelFunc
	streamWake                 chan struct{}
	stopMu                     sync.Mutex
	stopCtx                    context.Context
	stopCancel                 context.CancelFunc
	watchStarted               bool
	closed                     bool
	watchWG                    sync.WaitGroup
	countUnsupported           atomic.Bool
	countsUnsupported          atomic.Bool
	closeGroupUnsupported      atomic.Bool
	connectionsMu              sync.Mutex
	connectionRows             []core.Conn
	connectionRowsAt           time.Time
	connectionRead             chan struct{}
	connectionError            error
	connectionGeneration       uint64
	connectionResultGeneration uint64
}

type httpStatusError struct {
	method, path, message string
	code                  int
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("%s %s: HTTP %d %s", e.method, e.path, e.code, e.message)
}

func NewRemote(socket, secret string) *Remote {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}
	stopCtx, stopCancel := context.WithCancel(context.Background())
	return &Remote{
		socket:     socket,
		secret:     secret,
		pollWake:   make(chan struct{}, 1),
		stopCtx:    stopCtx,
		stopCancel: stopCancel,
		stream: &http.Client{Transport: &http.Transport{
			DialContext:           dial,
			MaxIdleConns:          4,
			IdleConnTimeout:       0,
			ResponseHeaderTimeout: 5 * time.Second,
		}},
		call: &http.Client{
			Transport: &http.Transport{DialContext: dial},
			Timeout:   6 * time.Second,
		},
	}
}

func (r *Remote) request(method, path string, body io.Reader, out any) error {
	return r.requestContext(context.Background(), r.call, method, path, body, out)
}

func (r *Remote) requestContext(ctx context.Context, client *http.Client, method, path string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, body)
	if err != nil {
		return err
	}
	if r.secret != "" {
		req.Header.Set("Authorization", "Bearer "+r.secret)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &httpStatusError{method: method, path: path, code: resp.StatusCode, message: strings.TrimSpace(string(msg))}
	}
	if out == nil {
		_, err := io.Copy(io.Discard, resp.Body)
		if err == nil {
			r.markAlive()
		}
		return err
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return err
	}
	r.markAlive()
	return nil
}

// Probe reports whether a daemon answers on the socket.
func (r *Remote) Probe(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/version", nil)
	if err != nil {
		return err
	}
	if r.secret != "" {
		req.Header.Set("Authorization", "Bearer "+r.secret)
	}
	resp, err := r.call.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("controller answered HTTP %d", resp.StatusCode)
	}
	r.markAlive()
	return nil
}

func (r *Remote) markAlive() { r.lastSeen.Store(time.Now().UnixNano()) }

func (r *Remote) recentlyAlive() bool {
	seen := r.lastSeen.Load()
	return seen != 0 && time.Since(time.Unix(0, seen)) < 10*time.Second
}

// resetTransport drops idle connections so a restarted daemon at the same
// socket path is not reached through a dead keep-alive to the previous process.
func (r *Remote) resetTransport() {
	if r == nil {
		return
	}
	r.lastSeen.Store(0)
	r.countUnsupported.Store(false)
	r.countsUnsupported.Store(false)
	r.closeGroupUnsupported.Store(false)
	r.invalidateConnections()
	if t, ok := r.stream.Transport.(*http.Transport); ok {
		t.CloseIdleConnections()
	}
	if t, ok := r.call.Transport.(*http.Transport); ok {
		t.CloseIdleConnections()
	}
}

// ---------- streams ----------

// Watch starts the traffic and log streams. Safe to call once. The streams
// exist to feed a visible UI: while SetUIActive(false) has parked the UI
// (window hidden), both goroutines cancel their connections and wait on a
// channel — no reconnect sleeps, no per-second traffic pushes, no log-line
// wakeups — and reconnect when the UI returns. Sample already reports the
// resulting traffic gap as stale, and the sample loop drops its history
// across it, so nothing downstream needs to special-case the break.
func (r *Remote) ensureStopContext() context.Context {
	r.stopMu.Lock()
	defer r.stopMu.Unlock()
	if r.stopCtx == nil {
		r.stopCtx, r.stopCancel = context.WithCancel(context.Background())
	}
	return r.stopCtx
}

func (r *Remote) Watch() {
	r.stopMu.Lock()
	if r.closed || r.watchStarted {
		r.stopMu.Unlock()
		return
	}
	if r.stopCtx == nil {
		r.stopCtx, r.stopCancel = context.WithCancel(context.Background())
	}
	r.watchStarted = true
	r.watchWG.Add(3)
	r.stopMu.Unlock()
	go func() { defer r.watchWG.Done(); r.watchTraffic() }()
	go func() { defer r.watchWG.Done(); r.watchLogs() }()
	go func() { defer r.watchWG.Done(); r.pollConnections() }()
}

// Close cancels background Watch goroutines, closes idle transport connections,
// and waits for the goroutines to exit. Safe to call multiple times or on nil.
func (r *Remote) Close() {
	if r == nil {
		return
	}
	r.stopMu.Lock()
	if r.closed {
		r.stopMu.Unlock()
		r.watchWG.Wait()
		return
	}
	r.closed = true
	cancel := r.stopCancel
	r.stopMu.Unlock()
	if cancel != nil {
		cancel()
	}
	r.cancelStreams()
	r.broadcastStreamWake()
	select {
	case r.pollWake <- struct{}{}:
	default:
	}
	if r.stream != nil {
		if t, ok := r.stream.Transport.(*http.Transport); ok {
			t.CloseIdleConnections()
		}
	}
	if r.call != nil {
		if t, ok := r.call.Transport.(*http.Transport); ok {
			t.CloseIdleConnections()
		}
	}
	r.watchWG.Wait()
}

// streamContext returns the shared cancellable context for stream sessions,
// creating it on first use. It returns nil when the UI is parked or Remote is
// closed; the caller then waits for reactivation (or exits) instead of connecting.
// The re-check after creation closes the race with a concurrent SetUIActive(false),
// whose cancelStreams either cancels this context or runs before it exists (in
// which case this re-check observes quiet and tears it down here).
func (r *Remote) streamContext() context.Context {
	stopCtx := r.ensureStopContext()
	if stopCtx.Err() != nil {
		return nil
	}
	r.streamMu.Lock()
	if r.streamCtx == nil {
		r.streamCtx, r.streamCancel = context.WithCancel(stopCtx)
	}
	ctx := r.streamCtx
	r.streamMu.Unlock()
	if r.quiet.Load() || stopCtx.Err() != nil {
		r.cancelStreams()
		return nil
	}
	return ctx
}

func (r *Remote) cancelStreams() {
	r.streamMu.Lock()
	defer r.streamMu.Unlock()
	if r.streamCancel != nil {
		r.streamCancel()
	}
	r.streamCtx, r.streamCancel = nil, nil
}

// streamWakeChan returns the current wakeup channel, creating it if needed.
// broadcastStreamWake closes it; the next call after a broadcast hands out a
// fresh channel, so one wakeup releases every parked goroutine.
func (r *Remote) streamWakeChan() chan struct{} {
	r.streamMu.Lock()
	defer r.streamMu.Unlock()
	if r.streamWake == nil {
		r.streamWake = make(chan struct{})
	}
	return r.streamWake
}

// parkWhileQuiet blocks until the UI is active again. It re-checks quiet
// after grabbing the wake channel: an activation broadcast that lands
// between the first check and the grab closes a channel nobody is listening
// on yet, and without the re-check this goroutine would sleep through it
// until the next visibility toggle.
func (r *Remote) parkWhileQuiet() bool {
	stopCtx := r.ensureStopContext()
	for r.quiet.Load() {
		if stopCtx.Err() != nil {
			return false
		}
		ch := r.streamWakeChan()
		if !r.quiet.Load() {
			return stopCtx.Err() == nil
		}
		select {
		case <-ch:
		case <-stopCtx.Done():
			return false
		}
	}
	return stopCtx.Err() == nil
}

func (r *Remote) broadcastStreamWake() {
	r.streamMu.Lock()
	defer r.streamMu.Unlock()
	if r.streamWake != nil {
		close(r.streamWake)
		r.streamWake = nil
	}
}

// waitStreamRetry sleeps between stream attempts, ending early on
// reactivation or when the session context is cancelled by parking.
func (r *Remote) waitStreamRetry(ctx context.Context, d time.Duration) {
	stopCtx := r.ensureStopContext()
	if stopCtx.Err() != nil || (ctx != nil && ctx.Err() != nil) {
		return
	}
	var done <-chan struct{}
	if ctx != nil {
		done = ctx.Done()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-r.streamWakeChan():
	case <-done:
	case <-stopCtx.Done():
	}
}

func (r *Remote) streamGet(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+path, nil)
	if err != nil {
		return nil, err
	}
	if r.secret != "" {
		req.Header.Set("Authorization", "Bearer "+r.secret)
	}
	return r.stream.Do(req)
}

func (r *Remote) watchTraffic() {
	stopCtx := r.ensureStopContext()
	for {
		if !r.parkWhileQuiet() {
			return
		}
		ctx := r.streamContext()
		if ctx == nil {
			if stopCtx.Err() != nil {
				return
			}
			continue
		}
		resp, err := r.streamGet(ctx, "/traffic")
		if err != nil {
			r.waitStreamRetry(ctx, 2*time.Second)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			r.waitStreamRetry(ctx, 2*time.Second)
			continue
		}
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 64*1024), 1<<20)
		for scanner.Scan() {
			var t struct {
				Up        int64 `json:"up"`
				Down      int64 `json:"down"`
				UpTotal   int64 `json:"upTotal"`
				DownTotal int64 `json:"downTotal"`
			}
			if json.Unmarshal(scanner.Bytes(), &t) != nil {
				continue
			}
			r.mu.Lock()
			r.markAlive()
			r.trafficAt = time.Now()
			r.traffic.UpNow = t.Up
			r.traffic.DownNow = t.Down
			r.traffic.UpTotal = t.UpTotal
			r.traffic.DownTotal = t.DownTotal
			r.mu.Unlock()
		}
		resp.Body.Close()
		if !r.quiet.Load() {
			r.waitStreamRetry(ctx, time.Second)
		}
	}
}

func (r *Remote) watchLogs() {
	stopCtx := r.ensureStopContext()
	for {
		if !r.parkWhileQuiet() {
			return
		}
		ctx := r.streamContext()
		if ctx == nil {
			if stopCtx.Err() != nil {
				return
			}
			continue
		}
		resp, err := r.streamGet(ctx, "/logs?level=info")
		if err != nil {
			r.waitStreamRetry(ctx, 2*time.Second)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			r.waitStreamRetry(ctx, 2*time.Second)
			continue
		}
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 64*1024), 1<<20)
		for scanner.Scan() {
			var ev struct {
				Type    string `json:"type"`
				Payload string `json:"payload"`
			}
			if json.Unmarshal(scanner.Bytes(), &ev) != nil || ev.Payload == "" {
				continue
			}
			r.mu.Lock()
			r.logs = append(r.logs, core.LogLine{At: time.Now(), Level: ev.Type, Text: ev.Payload})
			if len(r.logs) > 400 {
				extra := len(r.logs) - 400
				copy(r.logs, r.logs[extra:])
				clear(r.logs[400:])
				r.logs = r.logs[:400]
			}
			r.mu.Unlock()
		}
		resp.Body.Close()
		if !r.quiet.Load() {
			r.waitStreamRetry(ctx, time.Second)
		}
	}
}

// pollConnections keeps a live count without hammering the controller.
func (r *Remote) pollConnections() {
	stopCtx := r.ensureStopContext()
	for {
		if stopCtx.Err() != nil {
			return
		}
		if count, err := r.connectionCountContext(stopCtx); err == nil {
			r.mu.Lock()
			r.conns = count
			r.connsAt = time.Now()
			r.mu.Unlock()
		}
		if stopCtx.Err() != nil {
			return
		}
		timer := time.NewTimer(r.connectionPollInterval())
		select {
		case <-timer.C:
		case <-r.pollWake:
		case <-stopCtx.Done():
			timer.Stop()
			return
		}
		timer.Stop()
	}
}

func (r *Remote) connectionCount() (int, error) {
	return r.connectionCountContext(context.Background())
}

func (r *Remote) connectionCountContext(ctx context.Context) (int, error) {
	r.connectionsMu.Lock()
	if !r.connectionRowsAt.IsZero() && time.Since(r.connectionRowsAt) < r.connectionPollInterval() {
		count := len(r.connectionRows)
		r.connectionsMu.Unlock()
		return count, nil
	}
	r.connectionsMu.Unlock()
	if !r.countUnsupported.Load() {
		var out struct {
			Count int `json:"count"`
		}
		err := r.requestContext(ctx, r.call, http.MethodGet, "/gopurr/connections/count", nil, &out)
		if err == nil {
			return out.Count, nil
		}
		var status *httpStatusError
		if !errors.As(err, &status) || (status.code != http.StatusNotFound && status.code != http.StatusForbidden) {
			return 0, err
		}
		// Existing compatible services keep working without a reinstall.
		r.countUnsupported.Store(true)
	}
	var out struct {
		Connections []json.RawMessage `json:"connections"`
	}
	err := r.requestContext(ctx, r.call, http.MethodGet, "/connections", nil, &out)
	return len(out.Connections), err
}

func (r *Remote) connectionPollInterval() time.Duration {
	if r.quiet.Load() {
		return 15 * time.Second
	}
	return 2 * time.Second
}

func (r *Remote) SetUIActive(active bool) {
	r.quiet.Store(!active)
	if active {
		// Release parked stream goroutines; they reconnect immediately.
		r.broadcastStreamWake()
	} else {
		// Tear down both stream connections so the kernel stops pushing
		// traffic samples and log lines nobody will render. The
		// goroutines park on the stream wake channel until reactivation.
		r.cancelStreams()
	}
	select {
	case r.pollWake <- struct{}{}:
	default:
	}
}

// ---------- reads ----------

func (r *Remote) Sample() core.Sample {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.traffic
	s.Conns = r.conns
	s.TrafficAt = r.trafficAt
	s.TrafficStale = r.trafficAt.IsZero() || time.Since(r.trafficAt) > 5*time.Second
	s.ConnectionsStale = r.connsAt.IsZero() || time.Since(r.connsAt) > 2*r.connectionPollInterval()+time.Second
	if s.TrafficStale {
		s.UpNow, s.DownNow = 0, 0
	}
	if s.ConnectionsStale {
		s.Conns = 0
	}
	return s
}

func (r *Remote) Connections(limit int) []core.Conn {
	conns, err := r.ConnectionsWithError()
	if err != nil {
		r.setErr(err)
		return nil
	}
	if limit > 0 && len(conns) > limit {
		return conns[:limit]
	}
	return conns
}

func (r *Remote) readConnections(ctx context.Context) ([]core.Conn, error) {
	var out struct {
		Connections []struct {
			ID       string `json:"id"`
			Metadata struct {
				Host        string `json:"host"`
				DstIP       string `json:"destinationIP"`
				DstPort     string `json:"destinationPort"`
				SrcIP       string `json:"sourceIP"`
				SrcPort     string `json:"sourcePort"`
				Net         string `json:"network"`
				Process     string `json:"process"`
				ProcessPath string `json:"processPath"`
			} `json:"metadata"`
			Rule        string    `json:"rule"`
			RulePayload string    `json:"rulePayload"`
			Chains      []string  `json:"chains"`
			Upload      int64     `json:"upload"`
			Download    int64     `json:"download"`
			Start       time.Time `json:"start"`
		} `json:"connections"`
	}
	if err := r.requestContext(ctx, r.call, http.MethodGet, "/connections", nil, &out); err != nil {
		return nil, err
	}
	conns := make([]core.Conn, 0, len(out.Connections))
	for _, c := range out.Connections {
		host := c.Metadata.Host
		if host == "" {
			host = c.Metadata.DstIP
		}
		conns = append(conns, core.Conn{
			ID: c.ID, Host: host, Network: c.Metadata.Net, Process: c.Metadata.Process,
			ProcessPath: c.Metadata.ProcessPath, SourceIP: c.Metadata.SrcIP,
			SourcePort: c.Metadata.SrcPort, DestinationIP: c.Metadata.DstIP,
			DestinationPort: c.Metadata.DstPort, Rule: c.Rule, RulePayload: c.RulePayload,
			Chains: c.Chains, Chain: strings.Join(c.Chains, " » "), Up: c.Upload, Down: c.Download, Start: c.Start,
		})
	}
	sort.SliceStable(conns, func(i, j int) bool { return conns[i].Start.After(conns[j].Start) })
	return conns, nil
}

func (r *Remote) CloseConnection(id string) error {
	return r.CloseConnectionContext(context.Background(), id)
}

func (r *Remote) CloseConnectionContext(ctx context.Context, id string) error {
	if id == "" {
		return fmt.Errorf("%s", localize.Text("连接缺少标识，请刷新后重试"))
	}
	err := r.requestContext(ctx, r.call, http.MethodDelete, "/connections/"+url.PathEscape(id), nil, nil)
	if err == nil {
		r.invalidateConnections()
	}
	return err
}

func (r *Remote) CloseAllConnections() error {
	err := r.request(http.MethodDelete, "/connections", nil, nil)
	if err == nil {
		r.invalidateConnections()
	}
	return err
}

func (r *Remote) CloseGroupConnections(ctx context.Context, group string) (closed int, supported bool, err error) {
	if group == "" {
		return 0, true, errors.New("group is required")
	}
	if r.closeGroupUnsupported.Load() {
		return 0, false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	payload, err := json.Marshal(struct {
		Group string `json:"group"`
	}{Group: group})
	if err != nil {
		return 0, true, err
	}
	var out struct {
		Closed int `json:"closed"`
	}
	err = r.requestContext(ctx, r.call, http.MethodPost, "/gopurr/connections/close-group", bytes.NewReader(payload), &out)
	if err == nil {
		r.invalidateConnections()
		return out.Closed, true, nil
	}
	var status *httpStatusError
	if errors.As(err, &status) && (status.code == http.StatusForbidden || status.code == http.StatusNotFound || status.code == http.StatusMethodNotAllowed) {
		// Existing compatible services keep working without a reinstall.
		r.closeGroupUnsupported.Store(true)
		return 0, false, nil
	}
	return 0, true, err
}

func (r *Remote) Groups() []core.Group {
	var out struct {
		Proxies map[string]struct {
			Name    string   `json:"name"`
			Type    string   `json:"type"`
			Now     string   `json:"now"`
			All     []string `json:"all"`
			Hidden  bool     `json:"hidden"`
			History []struct {
				Delay int `json:"delay"`
			} `json:"history"`
		} `json:"proxies"`
	}
	if err := r.request(http.MethodGet, "/proxies", nil, &out); err != nil {
		r.setErr(err)
		return nil
	}

	groups := make([]core.Group, 0, 4)
	for name, p := range out.Proxies {
		if p.All == nil {
			continue // a plain proxy, not a group
		}
		g := core.Group{Name: name, Type: p.Type, Now: p.Now, Members: p.All, Hidden: p.Hidden,
			Delays: map[string]uint16{}, MemberTypes: map[string]string{}}
		for _, member := range p.All {
			if node, ok := out.Proxies[member]; ok {
				g.MemberTypes[member] = node.Type
				if n := len(node.History); n > 0 {
					d := node.History[n-1].Delay
					if d >= 0 && d <= 65535 {
						g.Delays[member] = uint16(d)
					}
				}
			}
		}
		groups = append(groups, g)
	}
	// Mihomo's generated GLOBAL retains the subscription's group order.
	sortGroups(groups, out.Proxies["GLOBAL"].All)
	return groups
}

func (r *Remote) Rules() []core.Rule {
	var out struct {
		Rules []struct {
			Type    string `json:"type"`
			Payload string `json:"payload"`
			Proxy   string `json:"proxy"`
		} `json:"rules"`
	}
	if err := r.request(http.MethodGet, "/rules", nil, &out); err != nil {
		r.setErr(err)
		return nil
	}
	rules := make([]core.Rule, 0, len(out.Rules))
	for _, ru := range out.Rules {
		rules = append(rules, core.Rule{Type: ru.Type, Payload: ru.Payload, Adapter: ru.Proxy})
	}
	return rules
}

func (r *Remote) Mode() string {
	var out struct {
		Mode string `json:"mode"`
	}
	if err := r.request(http.MethodGet, "/configs", nil, &out); err != nil {
		r.setErr(err)
		return "rule"
	}
	return strings.ToLower(out.Mode)
}

func (r *Remote) Counts() (proxies, rules, listeners int) {
	if !r.countsUnsupported.Load() {
		var out struct {
			Proxies   int `json:"proxies"`
			Rules     int `json:"rules"`
			Listeners int `json:"listeners"`
		}
		err := r.request(http.MethodGet, "/gopurr/counts", nil, &out)
		if err == nil {
			return out.Proxies, out.Rules, out.Listeners
		}
		var status *httpStatusError
		if !errors.As(err, &status) || (status.code != http.StatusForbidden && status.code != http.StatusNotFound && status.code != http.StatusMethodNotAllowed) {
			r.setErr(err)
			return 0, 0, 0
		}
		// Existing compatible services keep working without a reinstall.
		r.countsUnsupported.Store(true)
	}
	var p struct {
		Proxies map[string]json.RawMessage `json:"proxies"`
	}
	if err := r.request(http.MethodGet, "/proxies", nil, &p); err == nil {
		proxies = len(p.Proxies)
	} else {
		r.setErr(err)
	}
	return proxies, len(r.Rules()), 0
}

func (r *Remote) Delay(name, testURL string) (uint16, error) {
	return r.DelayContext(context.Background(), name, testURL, 5000)
}

// DelayContext uses the caller's measurement timeout and cancellation, without
// changing the shared timeout used for ordinary controller requests.
func (r *Remote) DelayContext(ctx context.Context, name, testURL string, timeoutMS int) (uint16, error) {
	if timeoutMS <= 0 {
		timeoutMS = 6000
	}
	if testURL == "" {
		testURL = "https://www.gstatic.com/generate_204"
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS+1000)*time.Millisecond)
	defer cancel()
	q := url.Values{}
	q.Set("url", testURL)
	q.Set("timeout", fmt.Sprint(timeoutMS))
	path := "/proxies/" + url.PathEscape(name) + "/delay?" + q.Encode()

	var out struct {
		Delay   uint16 `json:"delay"`
		Message string `json:"message"`
	}
	client := *r.call
	client.Timeout = 0
	if err := r.requestContext(ctx, &client, http.MethodGet, path, nil, &out); err != nil {
		return 0, err
	}
	if out.Delay == 0 && out.Message != "" {
		return 0, fmt.Errorf("%s", out.Message)
	}
	return out.Delay, nil
}

// ---------- writes ----------

func (r *Remote) Select(group, member string) error {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(struct {
		Name string `json:"name"`
	}{Name: member}); err != nil {
		return err
	}
	return r.request(http.MethodPut, "/proxies/"+url.PathEscape(group), bytes.NewReader(buf.Bytes()), nil)
}

func (r *Remote) SetMode(mode string) error {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(struct {
		Mode string `json:"mode"`
	}{Mode: mode}); err != nil {
		return err
	}
	return r.request(http.MethodPatch, "/configs", bytes.NewReader(buf.Bytes()), nil)
}

// Reload sends the saved configuration through mihomo's payload API. The
// runtime file lives next to the kernel home, so passing its path would fail
// mihomo's safe-path check.
func (r *Remote) Reload(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf(localize.Text("读取运行配置: %w"), err)
	}
	var buf bytes.Buffer
	buf.Grow(len(raw) + 64)
	if err := json.NewEncoder(&buf).Encode(struct {
		Payload string `json:"payload"`
	}{Payload: string(raw)}); err != nil {
		return err
	}
	// Large subscriptions re-parse and re-bind listeners; the shared 6s client
	// timeout made Start fail even after the daemon was already healthy.
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	client := *r.call
	client.Timeout = 0
	return r.requestContext(ctx, &client, http.MethodPut, "/configs?force=true", bytes.NewReader(buf.Bytes()), nil)
}

// ---------- logs ----------

// QueryDNS checks the active kernel resolver without changing its settings.
func (r *Remote) QueryDNS(ctx context.Context, name string) error {
	for _, kind := range []string{"A", "AAAA"} {
		var response struct {
			Status int
			Answer []struct {
				Type int `json:"type"`
			}
		}
		if err := r.requestContext(ctx, r.call, http.MethodGet, "/dns/query?"+url.Values{"name": {name}, "type": {kind}}.Encode(), nil, &response); err != nil {
			return err
		}
		if response.Status != 0 {
			return fmt.Errorf(localize.Text("DNS 返回状态 %d"), response.Status)
		}
		for _, answer := range response.Answer {
			if answer.Type == 1 || answer.Type == 28 {
				return nil
			}
		}
	}
	return fmt.Errorf("%s", localize.Text("DNS 未返回地址"))
}

func (r *Remote) Logs() []core.LogLine {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]core.LogLine, len(r.logs))
	copy(out, r.logs)
	return out
}

func (r *Remote) ClearLogs() {
	r.mu.Lock()
	r.logs = nil
	r.mu.Unlock()
}

func (r *Remote) setErr(err error) {
	r.mu.Lock()
	r.lastErr = err.Error()
	r.mu.Unlock()
}

func (r *Remote) LastError() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastErr
}
