package app

import (
	"net"
	"strings"
	"testing"
	"time"

	"gopurr/internal/diagnostic"
	"gopurr/internal/patch"
	"gopurr/internal/sysproxy"
)

func TestDiagnosticReportIncludesCommonSitesWithoutURLs(t *testing.T) {
	SetLocaleFunc(func() string { return LanguageChinese })
	t.Cleanup(func() { SetLocaleFunc(func() string { return LanguageChinese }) })
	steps := diagnostic.Steps()
	steps[0].State, steps[0].Detail = diagnostic.Passed, "内核已响应，控制接口可用"
	sites := diagnostic.SiteSteps()
	sites[0].State, sites[0].Detail, sites[0].Duration = diagnostic.Passed, "收到 HTTP 204 响应", 218*time.Millisecond
	sites[3].State, sites[3].Detail, sites[3].Duration = diagnostic.Restricted, "站点返回 HTTP 403；线路已连通，但站点限制或拒绝了请求", 310*time.Millisecond
	report := diagnosticReport(steps, sites)
	for _, want := range []string{"常用站点", "Google: 通过", "218 ms", "ChatGPT: 受限", "HTTP 403"} {
		if !strings.Contains(report, want) {
			t.Fatalf("report missing %q:\n%s", want, report)
		}
	}
	for _, leak := range []string{"https://", "google.com", "chatgpt.com"} {
		if strings.Contains(report, leak) {
			t.Fatalf("report leaked target %q:\n%s", leak, report)
		}
	}
}

func TestLocalizedDiagnosticStepsKeepStableStates(t *testing.T) {
	SetLocaleFunc(func() string { return LanguageEnglish })
	t.Cleanup(func() { SetLocaleFunc(func() string { return LanguageChinese }) })
	steps := []diagnostic.Step{
		{Name: "Google", State: diagnostic.Passed, Detail: "收到 HTTP 204 响应", Duration: 120 * time.Millisecond},
		{Name: "ChatGPT", State: diagnostic.Restricted, Detail: "站点返回 HTTP 403；线路已连通，但站点限制或拒绝了请求"},
	}
	out := localizedDiagnosticSteps(steps)
	if out[0].Name != "Google" || out[0].State != diagnostic.Passed || out[0].Detail != "Received HTTP 204 response" {
		t.Fatalf("passed site localized incorrectly: %+v", out[0])
	}
	if out[1].State != diagnostic.Restricted || out[1].Detail != "Site returned HTTP 403; the connection works, but the site restricted or refused the request" {
		t.Fatalf("restricted site localized incorrectly: %+v", out[1])
	}
	if steps[0].State != diagnostic.Passed || steps[0].Detail != "收到 HTTP 204 响应" {
		t.Fatalf("source diagnostics mutated: %+v", steps[0])
	}
	report := diagnosticReport(nil, steps)
	for _, want := range []string{"Common sites", "Google: Passed · 120 ms", "ChatGPT: Restricted"} {
		if !strings.Contains(report, want) {
			t.Fatalf("English report missing %q:\n%s", want, report)
		}
	}
}

func TestDiagnosticSummaryCountsRestrictedSites(t *testing.T) {
	SetLocaleFunc(func() string { return LanguageChinese })
	t.Cleanup(func() { SetLocaleFunc(func() string { return LanguageChinese }) })
	steps := diagnostic.Steps()
	for i := range steps {
		steps[i].State = diagnostic.Passed
	}
	sites := diagnostic.SiteSteps()
	sites[0].State, sites[1].State, sites[2].State = diagnostic.Passed, diagnostic.Restricted, diagnostic.Failed
	summary := diagnosticSummary(steps, sites, false)
	if !strings.Contains(summary, "1 项受限") || !strings.Contains(summary, "1 项失败") {
		t.Fatalf("summary = %q", summary)
	}
}

func TestStartDiagnosticsRunsCommonSites(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	a := &App{prefs: defaultPrefs(), ov: patch.Default(), cfgText: demoConfig}
	a.ov.MixedPort = port
	a.diagURL = "https://127.0.0.1:1/"
	a.proxyObservation = func() (sysproxy.State, error) { return sysproxy.State{}, nil }
	a.startDiagnostics()
	deadline := time.Now().Add(3 * time.Second)
	for {
		steps, sites, running := a.diagnosticSnapshot()
		if !running {
			if len(steps) != 7 || len(sites) != 6 {
				t.Fatalf("diagnostic snapshot = %d steps, %d sites", len(steps), len(sites))
			}
			if sites[0].Name != "Google" || sites[0].State != diagnostic.Failed || !strings.Contains(sites[0].Detail, "本地代理端口") {
				t.Fatalf("common site result not wired: %+v", sites[0])
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("diagnostics did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
