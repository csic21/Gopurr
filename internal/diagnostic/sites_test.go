package diagnostic

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCommonSitesAreStableAndIdleStepsPending(t *testing.T) {
	sites := CommonSites()
	if len(sites) != 6 {
		t.Fatalf("common sites = %d, want 6", len(sites))
	}
	want := []string{"Google", "GitHub", "YouTube", "ChatGPT", "X", "Telegram"}
	for i, site := range sites {
		if site.Name != want[i] || !strings.HasPrefix(site.URL, "https://") {
			t.Fatalf("site %d = %+v", i, site)
		}
	}
	sites[0].Name = "changed"
	if CommonSites()[0].Name != "Google" {
		t.Fatal("CommonSites exposed the backing slice")
	}
	for i, step := range SiteSteps() {
		if step.Name != want[i] || step.State != Pending {
			t.Fatalf("idle step %d = %+v", i, step)
		}
	}
}

func TestRunSitesUsesProxyAndClassifiesResponses(t *testing.T) {
	var proxyCalls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCalls.Add(1)
		if r.URL.Hostname() != "site.test" {
			t.Errorf("request did not use the configured proxy: %s", r.URL)
		}
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusNoContent)
		case "/redirect":
			w.Header().Set("Location", "https://elsewhere.test/")
			w.WriteHeader(http.StatusFound)
		case "/forbidden":
			w.WriteHeader(http.StatusForbidden)
		case "/limited":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/unavailable":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/unexpected":
			w.WriteHeader(http.StatusNotFound)
		case "/slow":
			select {
			case <-r.Context().Done():
			case <-time.After(300 * time.Millisecond):
				w.WriteHeader(http.StatusOK)
			}
		default:
			t.Errorf("unexpected proxy path: %s", r.URL.Path)
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer proxy.Close()
	u, _ := url.Parse(proxy.URL)
	port, _ := strconv.Atoi(u.Port())
	sites := []Site{
		{Name: "OK", URL: "http://site.test/ok"},
		{Name: "Redirect", URL: "http://site.test/redirect"},
		{Name: "Forbidden", URL: "http://site.test/forbidden"},
		{Name: "Limited", URL: "http://site.test/limited"},
		{Name: "Unavailable", URL: "http://site.test/unavailable"},
		{Name: "Unexpected", URL: "http://site.test/unexpected"},
		{Name: "Slow", URL: "http://site.test/slow"},
	}
	var snapshots [][]Step
	results := RunSites(context.Background(), Options{Port: port, Timeout: 100 * time.Millisecond}, sites, func(steps []Step) {
		snapshots = append(snapshots, steps)
	})
	if len(results) != len(sites) {
		t.Fatalf("results = %d, want %d", len(results), len(sites))
	}
	wantStates := []State{Passed, Passed, Restricted, Restricted, Failed, Info, Failed}
	wantDetails := []string{
		"收到 HTTP 204 响应",
		"收到 HTTP 302 响应",
		"HTTP 403",
		"HTTP 429",
		"HTTP 503",
		"HTTP 404",
		"连接超时，请检查网络、节点或站点状态",
	}
	for i, result := range results {
		if result.Name != sites[i].Name || result.State != wantStates[i] || !strings.Contains(result.Detail, wantDetails[i]) {
			t.Fatalf("result %d = %+v, want %s / %q", i, result, wantStates[i], wantDetails[i])
		}
		if strings.Contains(result.Detail, "site.test") {
			t.Fatalf("result leaked target URL: %+v", result)
		}
		if result.Duration <= 0 {
			t.Fatalf("result %d missing duration: %+v", i, result)
		}
	}
	if got := proxyCalls.Load(); got != int32(len(sites)) {
		t.Fatalf("proxy calls = %d, want %d (redirects must not be followed)", got, len(sites))
	}
	if len(snapshots) == 0 {
		t.Fatal("no progress snapshots published")
	}
	for _, step := range snapshots[0] {
		if step.State != Pending {
			t.Fatalf("first snapshot was mutated: %+v", snapshots[0])
		}
	}
}

func TestRunSitesFailsFastWhenProxyPortIsUnavailable(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	started := time.Now()
	results := RunSites(context.Background(), Options{Port: port, Timeout: time.Second}, []Site{{Name: "Google", URL: "https://www.google.com/generate_204"}}, nil)
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("closed port took %s to fail", elapsed)
	}
	if len(results) != 1 || results[0].State != Failed || results[0].Detail != "本地代理端口不可连接，请先启动内核" {
		t.Fatalf("closed port result = %+v", results)
	}
}

func TestRunSitesCancellationSkipsEachSite(t *testing.T) {
	started := make(chan struct{}, 2)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer proxy.Close()
	u, _ := url.Parse(proxy.URL)
	port, _ := strconv.Atoi(u.Port())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan []Step, 1)
	go func() {
		done <- RunSites(ctx, Options{Port: port, Timeout: 5 * time.Second}, []Site{
			{Name: "Google", URL: "http://site.test/a"},
			{Name: "GitHub", URL: "http://site.test/b"},
		}, nil)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("site probe never started")
	}
	cancel()
	select {
	case results := <-done:
		for _, result := range results {
			if result.State != Skipped || result.Detail != "已取消" {
				t.Fatalf("canceled result = %+v", result)
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("site probes did not stop after cancellation")
	}
}

func TestRunSitesRejectsInvalidPortAndEmptyList(t *testing.T) {
	results := RunSites(context.Background(), Options{Port: 0}, []Site{{Name: "Google", URL: "https://www.google.com/generate_204"}}, nil)
	if len(results) != 1 || results[0].State != Skipped {
		t.Fatalf("invalid port result = %+v", results)
	}
	if results := RunSites(context.Background(), Options{Port: 7890}, nil, nil); len(results) != 0 {
		t.Fatalf("empty sites = %+v", results)
	}
}
