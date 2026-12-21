package diagnostic

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Site is one public endpoint probed through the active mixed proxy port.
// Keep the list short and representative; names are shown in the UI while
// URLs stay out of reports.
type Site struct {
	Name string
	URL  string
}

const (
	siteConcurrency = 6
	siteTimeout     = 5 * time.Second
	siteUserAgent   = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var commonSites = []Site{
	{Name: "Google", URL: "https://www.google.com/generate_204"},
	{Name: "GitHub", URL: "https://github.com/"},
	{Name: "YouTube", URL: "https://www.youtube.com/"},
	{Name: "ChatGPT", URL: "https://chatgpt.com/"},
	{Name: "X", URL: "https://x.com/"},
	{Name: "Telegram", URL: "https://web.telegram.org/"},
}

// CommonSites returns a copy so callers cannot mutate the default list.
func CommonSites() []Site {
	return append([]Site(nil), commonSites...)
}

// SiteSteps returns the idle result list for the common sites.
func SiteSteps() []Step {
	steps := make([]Step, len(commonSites))
	for i, site := range commonSites {
		steps[i] = Step{Name: site.Name, State: Pending}
	}
	return steps
}

// RunSites probes each site through the local mixed proxy port. It preserves
// the input order, limits concurrency, publishes snapshots after each
// transition, and never exposes target URLs in results.
func RunSites(ctx context.Context, opt Options, sites []Site, publish func([]Step)) []Step {
	results := make([]Step, len(sites))
	for i, site := range sites {
		results[i] = Step{Name: site.Name, State: Pending}
	}
	var mu sync.Mutex
	snapshot := func() []Step {
		mu.Lock()
		defer mu.Unlock()
		return append([]Step(nil), results...)
	}
	emitLocked := func() {
		if publish != nil {
			publish(append([]Step(nil), results...))
		}
	}
	set := func(i int, state State, detail string, duration time.Duration) {
		mu.Lock()
		results[i].State, results[i].Detail, results[i].Duration = state, detail, duration
		emitLocked()
		mu.Unlock()
	}
	finishAll := func(state State, detail string) []Step {
		mu.Lock()
		for i := range results {
			results[i].State, results[i].Detail, results[i].Duration = state, detail, 0
		}
		emitLocked()
		mu.Unlock()
		return snapshot()
	}
	mu.Lock()
	emitLocked()
	mu.Unlock()
	if len(sites) == 0 {
		return snapshot()
	}
	if opt.Timeout <= 0 {
		opt.Timeout = siteTimeout
	}
	if opt.Port < 1 || opt.Port > 65535 {
		return finishAll(Skipped, "代理端口不可连接，请检查内核状态与端口设置")
	}
	if ctx.Err() != nil {
		return finishAll(Skipped, "已取消")
	}

	proxyHost := net.JoinHostPort("127.0.0.1", fmt.Sprint(opt.Port))
	dialCtx, cancel := context.WithTimeout(ctx, min(opt.Timeout, 2*time.Second))
	conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", proxyHost)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return finishAll(Skipped, "已取消")
		}
		return finishAll(Failed, "本地代理端口不可连接，请先启动内核")
	}
	conn.Close()

	sem := make(chan struct{}, min(siteConcurrency, len(sites)))
	var wg sync.WaitGroup
	for i := range sites {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				set(i, Skipped, "已取消", 0)
				return
			}
			defer func() { <-sem }()
			if ctx.Err() != nil {
				set(i, Skipped, "已取消", 0)
				return
			}
			set(i, Running, "", 0)
			started := time.Now()
			stepCtx, stepCancel := context.WithTimeout(ctx, opt.Timeout)
			state, detail := probeSite(stepCtx, sites[i].URL, proxyHost)
			stepCancel()
			elapsed := time.Since(started)
			if ctx.Err() != nil {
				state, detail = Skipped, "已取消"
			} else if elapsed < time.Millisecond {
				elapsed = time.Millisecond
			}
			set(i, state, detail, elapsed)
		}(i)
	}
	wg.Wait()
	return snapshot()
}

func probeSite(ctx context.Context, address, proxyHost string) (State, string) {
	proxyURL := &url.URL{Scheme: "http", Host: proxyHost}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(proxyURL)
	transport.DisableKeepAlives = true
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return Failed, "站点地址无效"
	}
	req.Header.Set("User-Agent", siteUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return classifySiteError(err)
	}
	defer resp.Body.Close()
	return classifySiteStatus(resp.StatusCode)
}

func classifySiteError(err error) (State, string) {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return Failed, "连接超时，请检查网络、节点或站点状态"
	}
	return Failed, "连接或 TLS 握手失败，请检查网络、节点或站点状态"
}

func classifySiteStatus(code int) (State, string) {
	switch {
	case code >= 200 && code < 400:
		return Passed, fmt.Sprintf("收到 HTTP %d 响应", code)
	case code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusTooManyRequests || code == http.StatusUnavailableForLegalReasons:
		return Restricted, fmt.Sprintf("站点返回 HTTP %d；线路已连通，但站点限制或拒绝了请求", code)
	case code >= 500:
		return Failed, fmt.Sprintf("站点返回 HTTP %d；站点服务暂时不可用", code)
	default:
		return Info, fmt.Sprintf("站点返回 HTTP %d；线路已连通，但响应异常", code)
	}
}
