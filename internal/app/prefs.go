package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopurr/internal/autostart"
	"gopurr/internal/shortcuts"
)

// Prefs are the settings that belong to the window, not to the kernel. They
// live beside the profiles, but in their own file: a kernel config and a UI
// preference are different things and should not share a schema.
type Prefs struct {
	CloseToTrayAcknowledged bool             `json:"closeToTrayAcknowledged"`
	Shortcuts               shortcuts.Config `json:"shortcuts"`
	AutoLaunch              bool             `json:"autoLaunch"`
	SilentStart             bool             `json:"silentStart"`
	CloseOnSwitch           bool             `json:"closeOnSwitch"`
	CheckAppUpdates         bool             `json:"checkAppUpdates"`
	// Appearance controls both the native window and its content.
	Appearance string `json:"appearance"`
	// SidebarCollapsed moves the same destinations into the window toolbar.
	SidebarCollapsed bool `json:"sidebarCollapsed"`
	// Language follows the system by default; unavailable languages use English.
	Language string `json:"language"`
	// DockVisibility controls the macOS Dock independently of window release.
	DockVisibility string `json:"dockVisibility"`
	// LightMode releases the interface after the window is closed, the way
	// Magpie's 轻量模式 does: the kernel and the system proxy keep running.
	LightMode bool `json:"lightMode"`
	// LightDelay is how long the closed window stays in memory before it is
	// destroyed, in seconds.
	LightDelay int `json:"lightDelaySeconds"`
	// AutoUpdateHours refreshes subscription profiles every N hours; 0 is off.
	AutoUpdateHours int `json:"autoUpdateHours"`
	// LastAutoUpdate is when the last automatic refresh finished.
	LastAutoUpdate time.Time `json:"lastAutoUpdate"`
	// RestoreSystemProxy remembers the last explicit proxy state. Keep its JSON
	// name so existing installations migrate without changing their behavior.
	RestoreSystemProxy bool `json:"restoreSystemProxy"`
	// SystemProxyStartup is independent of the live overview/tray switch.
	SystemProxyStartup string `json:"systemProxyStartup"`
	// Test settings apply to manual node latency tests.
	TestURL         string `json:"testURL"`
	TestTimeoutMS   int    `json:"testTimeoutMS"`
	TestConcurrency int    `json:"testConcurrency"`
	// AutoFallback reverts a manual (Selector) group to its previous working
	// member when the current node stops answering latency probes. It is
	// opt-in: a pinned node normally stays pinned.
	AutoFallback bool `json:"autoFallback"`
	// AutoFallbackCheckSeconds is the watchdog probe interval for the
	// current selection of each manual group.
	AutoFallbackCheckSeconds int `json:"autoFallbackCheckSeconds"`
	// MCPEnabled starts the private local bridge that lets the `--mcp`
	// stdio server drive this app's model (system proxy, TUN, settings).
	// Without it the MCP server can still use the kernel controller
	// directly for node/mode/delay operations.
	MCPEnabled bool `json:"mcpEnabled"`
}

func defaultPrefs() Prefs {
	return Prefs{
		CheckAppUpdates:          true,
		CloseOnSwitch:            true,
		SystemProxyStartup:       proxyStartupLast,
		Appearance:               AppearanceSystem,
		Language:                 LanguageSystem,
		DockVisibility:           DockShown,
		LightDelay:               60,
		TestURL:                  "https://www.gstatic.com/generate_204",
		TestTimeoutMS:            6000,
		TestConcurrency:          8,
		AutoFallbackCheckSeconds: 30,
	}
}

func (a *App) loadPrefs() {
	a.prefs = defaultPrefs()
	if a.prefsPath == "" {
		return
	}
	b, err := os.ReadFile(a.prefsPath)
	if err != nil {
		return
	}
	// Decode over defaults: adding a preference must not erase settings from
	// an older file, or give a newly added field its unusable zero value.
	p := defaultPrefs()
	if json.Unmarshal(b, &p) != nil {
		return
	}
	p.SystemProxyStartup = normalizedProxyStartup(p.SystemProxyStartup)
	if !validAppearance(p.Appearance) {
		p.Appearance = AppearanceSystem
	}
	if !validLanguage(p.Language) {
		p.Language = LanguageSystem
	}
	if !validDockVisibility(p.DockVisibility) {
		p.DockVisibility = DockShown
	}
	if p.LightDelay <= 0 {
		p.LightDelay = defaultPrefs().LightDelay
	}
	if p.AutoUpdateHours < 0 {
		p.AutoUpdateHours = 0
	}
	p.TestURL = strings.TrimSpace(p.TestURL)
	if validateTestURL(p.TestURL) != nil {
		p.TestURL = defaultPrefs().TestURL
	}
	if p.TestTimeoutMS < 1000 || p.TestTimeoutMS > 30000 {
		p.TestTimeoutMS = defaultPrefs().TestTimeoutMS
	}
	if p.TestConcurrency < 1 || p.TestConcurrency > 32 {
		p.TestConcurrency = defaultPrefs().TestConcurrency
	}
	if p.AutoFallbackCheckSeconds <= 0 {
		p.AutoFallbackCheckSeconds = defaultPrefs().AutoFallbackCheckSeconds
	}
	p.AutoFallbackCheckSeconds = clampInt(p.AutoFallbackCheckSeconds, 10, 300)
	// Invalid bindings from an edited or older preference file must not stop
	// the application from opening its settings.
	if _, err := p.Shortcuts.Normalized(); err != nil {
		p.Shortcuts = shortcuts.Config{}
	}
	a.prefs = p
}

// Prefs returns a copy, safe to read from any goroutine.
func (a *App) Prefs() Prefs {
	a.pmu.Lock()
	defer a.pmu.Unlock()
	return a.prefs
}

// UpdatePrefs persists before publishing. A failed write leaves the current
// preferences and lifecycle hook untouched. Existing callers may ignore the
// returned error; settings controls display it to the user.
func (a *App) UpdatePrefs(p Prefs) error {
	return a.changePrefs(func(cur *Prefs) { *cur = p })
}

// changePrefs folds a set of edits into the latest value under one lock. In
// particular, UI edits must preserve the auto-update loop's latest timestamp.
func (a *App) changePrefs(edit func(*Prefs)) error {
	a.pmu.Lock()
	p := a.prefs
	edit(&p)
	p = normalizePrefs(p)
	if err := validatePrefs(p); err != nil {
		a.pmu.Unlock()
		return err
	}
	var keys *shortcuts.Change
	if a.shortcutManager != nil && p.Shortcuts != a.prefs.Shortcuts {
		var err error
		keys, err = a.shortcutManager.Prepare(p.Shortcuts)
		if err != nil {
			a.pmu.Unlock()
			return fmt.Errorf(tr("快捷键无法启用，请检查组合是否被占用：%w"), err)
		}
		defer keys.Rollback()
	}
	startupChanged := p.AutoLaunch != a.prefs.AutoLaunch
	applyStartup := a.applyAutoLaunch
	if applyStartup == nil {
		applyStartup = autostart.Set
	}
	if startupChanged {
		if err := applyStartup(p.AutoLaunch); err != nil {
			a.pmu.Unlock()
			return fmt.Errorf(tr("无法设置登录自启: %w"), err)
		}
	}
	if err := writeSettingsFile(a.prefsPath, p); err != nil {
		if startupChanged {
			err = errors.Join(err, applyStartup(a.prefs.AutoLaunch))
		}
		a.pmu.Unlock()
		return fmt.Errorf(tr("无法保存偏好: %w"), err)
	}
	a.prefs = p
	keys.Commit()
	hook := a.prefsHook
	a.pmu.Unlock()

	// The MCP bridge follows the saved preference; starting/stopping it is
	// idempotent and must not fail a preferences save that already landed.
	a.reconcileMCPBridge(p)
	if hook != nil {
		hook(p)
	}
	return nil
}

// Zero-valued new fields remain compatible with callers constructing Prefs
// literals. The settings form validates explicit inputs before this step.
func normalizePrefs(p Prefs) Prefs {
	d := defaultPrefs()
	p.SystemProxyStartup = normalizedProxyStartup(p.SystemProxyStartup)
	if p.Language == "" {
		p.Language = d.Language
	}
	if p.Appearance == "" {
		p.Appearance = d.Appearance
	}
	if p.DockVisibility == "" {
		p.DockVisibility = d.DockVisibility
	}
	if p.LightDelay <= 0 {
		p.LightDelay = d.LightDelay
	}
	p.TestURL = strings.TrimSpace(p.TestURL)
	if p.TestURL == "" {
		p.TestURL = d.TestURL
	}
	if p.TestTimeoutMS == 0 {
		p.TestTimeoutMS = d.TestTimeoutMS
	}
	if p.TestConcurrency == 0 {
		p.TestConcurrency = d.TestConcurrency
	}
	if p.AutoFallbackCheckSeconds == 0 {
		p.AutoFallbackCheckSeconds = d.AutoFallbackCheckSeconds
	}
	p.AutoFallbackCheckSeconds = clampInt(p.AutoFallbackCheckSeconds, 10, 300)
	return p
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func validatePrefs(p Prefs) error {
	if _, err := p.Shortcuts.Normalized(); err != nil {
		return fmt.Errorf(tr("快捷键格式无效或重复：%w"), err)
	}
	if !validLanguage(p.Language) {
		return fmt.Errorf("%s", tr("请选择跟随系统、简体中文或英文"))
	}
	if !validAppearance(p.Appearance) {
		return fmt.Errorf("%s", tr("请选择跟随系统、浅色或深色主题"))
	}
	if !validDockVisibility(p.DockVisibility) {
		return fmt.Errorf("%s", tr("请选择隐藏、跟随窗口或显示程序坞图标"))
	}
	if p.AutoUpdateHours < 0 {
		return fmt.Errorf("%s", tr("订阅更新间隔不能为负数"))
	}
	if p.AutoFallbackCheckSeconds < 10 || p.AutoFallbackCheckSeconds > 300 {
		return fmt.Errorf("%s", tr("自动回退检测间隔须在 10–300 秒之间"))
	}
	return validateTestSettings(p.TestURL, p.TestTimeoutMS, p.TestConcurrency)
}

func validateTestSettings(testURL string, timeoutMS, concurrency int) error {
	if err := validateTestURL(testURL); err != nil {
		return err
	}
	if timeoutMS < 1000 || timeoutMS > 30000 {
		return fmt.Errorf("%s", tr("测试超时须在 1000–30000 毫秒之间"))
	}
	if concurrency < 1 || concurrency > 32 {
		return fmt.Errorf("%s", tr("测试并发数须在 1–32 之间"))
	}
	return nil
}

func validateTestURL(raw string) error {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u == nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || strings.ContainsAny(raw, " \t\r\n") {
		return fmt.Errorf("%s", tr("请输入完整的 HTTP 或 HTTPS 测试地址，不含账号或片段"))
	}
	return nil
}

// Replace the file atomically so a failed or interrupted save cannot truncate
// the user's previous settings. Both preferences and network overrides use it.
func writeSettingsFile(path string, value any) error {
	if path == "" {
		return nil
	}
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".settings-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// SetPrefsHook lets the window side apply appearance, Dock visibility and the
// release timer after a preference is saved.
func (a *App) SetPrefsHook(fn func(Prefs)) {
	a.pmu.Lock()
	a.prefsHook = fn
	p := a.prefs
	a.pmu.Unlock()
	if fn != nil {
		fn(p)
	}
}

func prefsPathFor(dir string) string { return filepath.Join(dir, "prefs.json") }

// Auto-update choices, shared by the settings page and the loop.
var autoUpdateHours = []int{0, 6, 12, 24}

func autoUpdateIndex(hours int) int {
	for i, h := range autoUpdateHours {
		if h == hours {
			return i
		}
	}
	return 0
}
