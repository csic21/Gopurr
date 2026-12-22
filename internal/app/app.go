package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ui "gopurr/internal/appui"
	"gopurr/internal/appui/chart"
	"gopurr/internal/clipboard"
	"gopurr/internal/core"
	"gopurr/internal/kernel"
	"gopurr/internal/mesh"
	"gopurr/internal/patch"
	"gopurr/internal/profile"
	"gopurr/internal/securefs"
	"gopurr/internal/service"
	"gopurr/internal/shell"
	"gopurr/internal/sysproxy"
)

const (
	bars = 72
)

type sample struct {
	up   int64
	down int64
}

type navItem struct {
	id    string
	label string
	icon  func() *ui.SVG
}

var navItems = []navItem{
	{"overview", "概览", lazyIcon(&iconOverview)},
	{"subs", "订阅", lazyIcon(&iconSubs)},
	{"proxies", "代理", lazyIcon(&iconProxies)},
	{"conns", "连接", lazyIcon(&iconConns)},
	{"mesh", "组网", lazyIcon(&iconNetwork)},
	{"rules", "规则", lazyIcon(&iconRules)},
	{"logs", "日志", lazyIcon(&iconLogs)},
	{"settings", "设置", lazyIcon(&iconSettings)},
}

// App is the whole UI state. Every field is read on the UI goroutine and
// written on it or under mu by the sampler.
type App struct {
	windowClose     windowCloseState
	shutdown        shutdownState
	shutdownPending atomic.Bool
	proxyState
	overviewState
	settingsState
	extensionState
	applicationRulesState
	featureState
	subscriptionEditState
	connectionState
	backupState
	meshState
	diagnosticState
	shortcutState
	aggregationState
	proxyEditorState
	overrideLibraryState

	mu   sync.Mutex
	hist []sample
	last core.Sample

	initErr    string
	page       string
	nativeShow bool
	proxyQuery string
	modeToken  string
	modePick   string
	cfgPath    string
	cfgText    string
	notice     string
	feedback   feedbackState

	// async-written state, guarded by bmu
	bmu     sync.Mutex
	delays  map[string]uint16
	testing string
	subBusy bool
	subErr  string
	// sysBusy is set while the OS proxy is being changed (which may sit on
	// an authorization prompt), so the kernel watchdog does not act on a
	// probe taken in the middle of it.
	sysBusy          bool
	sysErr           string
	sysState         sysproxy.State
	proxyObservation func() (sysproxy.State, error)

	svcInstalled bool
	svcBusy      bool
	svcErr       string
	kernelBusy   bool
	// tunWanted remembers that TUN was on before its service turned out to be
	// unusable, so a repaired service can pick the preference up again.
	tunWanted        bool
	overrideInFlight atomic.Int32
	tunInFlight      atomic.Int32

	confirmInstall   bool
	confirmUninstall bool

	pmu             sync.Mutex
	prefs           Prefs
	prefsPath       string
	prefsHook       func(Prefs)
	applyAutoLaunch func(bool) error
	subAttempts     map[string]time.Time

	lightOn       bool
	lightDelayIdx int
	autoIdx       int
	lanOn         bool
	ipv6On        bool

	ruleQuery    string
	ruleAdapter  string
	ruleList     ui.ListState
	ruleIdentity string

	logLevelIdx int
	logPaused   bool
	logFrozen   []core.LogLine
	logScroll   ui.ScrollState
	logQuery    string

	showRaw     bool
	rawDraft    string
	rawReadOnly bool
	rawPreview  bool
	rawError    string

	store    *profile.Store
	ov       patch.Overrides
	ovPath   string
	prevPath string
	prev     *sysproxy.State
	proxy    sysproxy.Controller

	sysOn      bool
	sysApplied bool
	// proxySuspendedByHealth is set when the kernel watchdog turned the
	// system proxy off (without touching prefs) and should turn it back on
	// once the core answers again. Read by the watchdog goroutine.
	proxySuspendedByHealth atomic.Bool
	// sysResumeSwitch backs the overview switch while a watchdog resume is
	// pending: it shows on, and flipping it off cancels the resume.
	sysResumeSwitch bool
	tunOn           bool

	deleteSubID   string
	deleteSubName string
	showDeleteSub bool

	subURL        string
	subName       string
	showAddSub    bool
	subAddPending bool

	dir string
	k   *kernel.Kernel
	mgr *kernel.Manager

	tunErr string

	smu          sync.Mutex
	svc          ui.Services
	bgCtx        context.Context
	stopBg       context.CancelFunc
	ticking      bool
	booted       bool
	windowHidden atomic.Bool

	offlinePreviewMu sync.Mutex
	offlinePreview   offlinePreviewCache
	snapshotRevMu    sync.Mutex
	rulesRevCache    rulesRevisionCache
	groupsRevCache   groupsRevisionCache
	networkState
	remoteSettingsState

	fb        autoFallbackState
	mcpBridge mcpBridgeState
}

// New builds the app with a built-in demo profile so the first launch does
// something visible without a subscription.
func New() *App {
	dir, _ := appDir()

	mgr, err := kernel.NewManager(dir)
	if err != nil {
		// Without a data directory there is no kernel client at all; show the
		// reason instead of dereferencing nil on the first frame.
		log.Printf("kernel manager: %v", err)
	}

	a := &App{
		dir:       dir,
		mgr:       mgr,
		page:      "overview",
		modeToken: "rule",
		modePick:  tr("规则"),
		cfgText:   demoConfig,
		cfgPath:   filepath.Join(dir, "local.yaml"),
		ov:        patch.Default(),
		delays:    map[string]uint16{},
	}
	embeddedMesh := mesh.NewEmbedded(filepath.Join(dir, "tailnet"), func(port uint16) bool { return uint32(port) == a.meshReservedPort.Load() })
	clipSvc := clipboard.New(filepath.Join(dir, "tailnet"), embeddedMesh, clipboard.NewSystemClipboard(), a.invalidate)
	a.clipboard = clipSvc
	a.meshClient = mesh.New(embeddedMesh, filepath.Join(dir, "mesh.json"), func() {
		_, _, running, _ := embeddedMesh.ClipboardPeers()
		clipSvc.OnMeshStateChanged(running)
		a.invalidate()
	})
	switch {
	case err != nil:
		a.initErr = tr("数据目录不可用: ") + err.Error()
	case mgr == nil:
		a.initErr = tr("内核客户端没有初始化")
	default:
		a.k = kernel.New(mgr)
	}

	if p := a.cfgPath; p != "" {
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			a.cfgText = string(b)
		} else if os.Getenv("GOPURR_HOME") == "" {
			if legacy, err := os.ReadFile(defaultConfigPath()); err == nil && len(legacy) > 0 {
				a.cfgText = string(legacy)
			}
		}
	}
	if page := os.Getenv("GOPURR_PAGE"); page != "" {
		a.page = page
	}
	if dir != "" {
		a.prefsPath = prefsPathFor(dir)
		a.loadPrefs()
		a.lightDelayIdx = delayIndexOf(a.prefs.LightDelay)
		a.lightOn = a.prefs.LightMode
		a.autoIdx = autoUpdateIndex(a.prefs.AutoUpdateHours)
		a.ruleAdapter = allAdapters
		a.ovPath = filepath.Join(dir, "overrides.json")
		a.prevPath = filepath.Join(dir, "sysproxy.json")
		a.remotePath = filepath.Join(dir, "remote.json")
		a.loadRemoteSettings()
		a.loadOverrides()
		a.lanOn, a.ipv6On = a.ov.AllowLAN, a.ov.IPv6
		a.modeToken = a.ov.Mode
		a.modePick = labelFor(a.modeToken)
		a.modeIdx = modeIndex(a.modeToken)
		a.loadPrevProxy()
		if st, err := profile.Open(dir); err == nil {
			a.store = st
			st.SetProxyURL(a.SubscriptionProxyURL)
			if url := os.Getenv("GOPURR_SUB_URL"); url != "" && len(st.List()) == 0 {
				if p, err := st.Add(url, ""); err == nil {
					_ = st.SetActive(p.ID)
				} else {
					log.Printf("seed subscription: %v", err)
				}
			}
		} else {
			log.Printf("profiles: %v", err)
		}
		if a.mgr != nil {
			a.proxy = sysproxy.NewControllerAt(filepath.Join(dir, "sysproxy-recovery.json"))
		}
	}
	a.meshReservedPort.Store(uint32(a.mixedPort()))
	return a
}

// DataDirectory is the desktop data folder, including the GOPURR_HOME override.
func DataDirectory() (string, error) { return appDir() }

// RemoteToken returns the currently configured remote console bearer token,
// or an empty string if none is set.
func (a *App) RemoteToken() string {
	if a == nil {
		return ""
	}
	return a.remoteConfigSnapshot().Token
}

func appDir() (string, error) {
	// GOPURR_HOME keeps profiles, overrides and logs next to the binary,
	// which is what the tests and a portable install want.
	if home := os.Getenv("GOPURR_HOME"); home != "" {
		abs, err := filepath.Abs(home)
		if err != nil {
			return home, os.MkdirAll(home, 0o700)
		}
		return abs, os.MkdirAll(abs, 0o700)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	// Capitalised, as other apps name their Application Support folder.
	dir := filepath.Join(base, "Gopurr")
	migrateLegacyDir(filepath.Join(base, "myclash"), dir)
	return dir, os.MkdirAll(dir, 0o700)
}

// migrateLegacyDir copies the old data directory once, so renaming the app does
// not lose profiles, overrides or the cached geo database.
func migrateLegacyDir(old, dir string) {
	if _, err := os.Stat(dir); err == nil {
		return // already there, nothing to migrate
	}
	if _, err := os.Stat(old); err != nil {
		return // no previous install
	}
	if err := copyTree(old, dir); err != nil {
		log.Printf("migrate %s: %v", old, err)
	}
}

func copyTree(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)

		if info.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if !info.Mode().IsRegular() {
			return nil // sockets and the like are not worth copying
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, body, info.Mode().Perm())
	})
}

func (a *App) loadOverrides() {
	b, err := os.ReadFile(a.ovPath)
	if err != nil {
		return
	}
	ov, changed, err := patch.NormalizeStoredOverrides(b, runtime.GOOS)
	if err != nil {
		return
	}
	a.ov = ov
	if changed {
		if err := writeSettingsFile(a.ovPath, ov); err != nil {
			log.Printf("save migrated tun stack: %v", err)
		}
	}
}

func (a *App) saveOverrides() {
	if a.ovPath == "" {
		return
	}
	if err := a.saveOverridesAtomic(); err != nil {
		a.errorNotice(tr("设置已应用，但保存失败: ") + err.Error())
	}
}

// configBytes is what the kernel actually runs: the active subscription, with
// this app's overrides applied on top.
func (a *App) configBytes() ([]byte, error) {
	return a.configBytesFor(a.runtimeOverrides())
}

func (a *App) configBytesFor(overrides patch.Overrides) ([]byte, error) {
	raw := []byte(a.cfgText)
	var local patch.ProfileOverrides
	if a.store != nil {
		if id := a.store.ActiveID(); id != "" {
			b, err := a.store.Content(id)
			if err != nil {
				return nil, err
			}
			raw = b
			p, err := a.store.Get(id)
			if err != nil {
				return nil, err
			}
			if p.Overrides != nil {
				local = *p.Overrides
			}
			local, err = a.persistPrunedGroupMembers(id, raw, local)
			if err != nil {
				return nil, err
			}
		}
	}
	if len(raw) == 0 {
		return nil, errors.New(tr("没有可用的配置"))
	}
	return patch.ApplyLayers(raw, overrides, local)
}

// View is the window's root.
func (a *App) View(c *ui.Context) {
	ensureUIIcons()
	if a.page == "settings" {
		a.reconcileSettings()
	}
	c.SetTheme(theme(appearanceDark(a.Prefs().Appearance, c.Theme().Dark)))
	if c.Preferences().ReduceMotion {
		c.DisableAnimations()
	}
	// Keep the overlay layer alive for inert dialog exit copies.
	ui.Overlay(c, func() {})
	pal := paletteFor(c)
	if a.initErr != "" {
		ui.Column(c).Fill().Background(pal.Bg).Padding(32).Justify(ui.Center).Gap(8).
			Children(func() {
				ui.Text(c, tr("无法启动内核客户端")).FontSize(16).Bold().TextColor(pal.Text)
				ui.Text(c, a.initErr).FontSize(11).TextColor(pal.Danger)
				ui.Text(c, tr("检查数据目录是否可写，或用 GOPURR_HOME 指定一个可写目录。")).
					FontSize(11.5).TextColor(pal.Muted)
			})
		return
	}

	a.setServices(c.Services())
	a.StartBackground()

	a.windowChrome(c)
	a.feedbackDialog(c)
	if a.shutdownPending.Load() || a.shutdown.err != "" {
		a.shutdownModal(c)
	} else {
		a.restoreDialog(c)
		a.shortcutDialog(c)
		a.aggregationDialog(c)
		a.proxyEditorDialog(c)
		a.overrideLibraryDialog(c)
		a.windowCloseDialog(c)
	}
}

func (a *App) backgroundContext() context.Context {
	a.bmu.Lock()
	defer a.bmu.Unlock()
	if a.bgCtx == nil || a.bgCtx.Err() != nil {
		a.bgCtx, a.stopBg = context.WithCancel(context.Background())
	}
	return a.bgCtx
}

func (a *App) stopBackgroundLoops() {
	a.bmu.Lock()
	stop := a.stopBg
	a.stopBg = nil
	a.bgCtx = nil
	a.bmu.Unlock()
	if stop != nil {
		stop()
	}
	a.stopMCPBridge()
	a.bmu.Lock()
	a.ticking = false
	a.bmu.Unlock()
}

// StartBackground starts the proxy and maintenance loops without creating a window.
func (a *App) StartBackground() {
	if a.shutdownPending.Load() || a.initErr != "" || a.k == nil {
		return
	}
	bgCtx := a.backgroundContext()
	a.bmu.Lock()
	startLoops := !a.ticking
	if startLoops {
		a.ticking = true
	}
	a.bmu.Unlock()
	if startLoops {
		go a.sampleLoop(bgCtx)
		go a.kernelHealthLoop(bgCtx)
		go a.autoFallbackLoop(bgCtx)
	}
	if !a.booted {
		a.booted = true
		if a.meshClient != nil && a.meshClient.Snapshot().Managed {
			a.meshClient.Start()
		}
		a.k.WatchLogs()
		go a.autoUpdateLoop(bgCtx)
		if err := sysproxy.Recover(a.proxyController()); err != nil {
			a.setSysErr(err.Error())
		}
		a.bmu.Lock()
		a.svcInstalled = service.ForDataDir(a.dir)
		a.bmu.Unlock()
		if st, err := a.currentSystemProxy(); err == nil && st.Supported {
			a.sysState = st
			a.sysApplied = ownsProxy(st, a.mixedPort())
			a.sysOn = a.sysApplied
		}
		// Update relaunch and crash recovery often leave mixed-port held by a
		// stale core, or OS proxy still pointing at a dead Gopurr port.
		a.prepareMixedPort()
		wantTUN := os.Getenv("GOPURR_TUN") == "1" || a.ov.TunEnable
		if wantTUN && a.k.IsRoot() {
			a.requestTun(true)
		} else {
			a.ov.TunEnable, a.tunOn = false, false
			if wantTUN {
				a.tunWanted = true
				a.setTunErr(tr("TUN 服务未就绪，请安装或修复服务后重新开启"))
			}
			if !a.k.RunningCached() && os.Getenv("GOPURR_AUTOSTART") != "0" {
				// Ensure/Reload can take tens of seconds on large profiles; keep
				// the UI thread free and finish mode/proxy restore in the callback.
				a.startKernelAsync(func(ok bool) {
					if ok {
						if a.tunWanted && a.k.IsRoot() {
							a.requestTun(true)
						} else {
							a.finishKernelBoot()
						}
					}
				})
			} else {
				a.finishKernelBoot()
			}
		}
		go a.startRemoteAtBoot()
		if a.Prefs().MCPEnabled {
			go a.reconcileMCPBridge(a.Prefs())
		}
		// Smoke-test hook: measure a group without a human clicking.
		if os.Getenv("GOPURR_TEST_DELAY") == "1" {
			go func() {
				time.Sleep(2 * time.Second)
				groups := a.k.Groups()
				if len(groups) == 0 {
					return
				}
				last := groups[len(groups)-1]
				a.testGroup(last.Name, last.Members)
			}()
		}
	}

}

func (a *App) StartupNeedsAttention() bool {
	return a.initErr != "" || a.k == nil || !a.k.RunningCached() || a.tunErrText() != "" || a.sysErrText() != "" || a.shortcutError != ""
}

func (a *App) sampleLoop(ctx context.Context) {
	tick := 0
	for {
		// While the window is hidden the only periodic work left is mesh
		// route reconciliation every 3s; sleeping straight to that boundary
		// (aligned with the other maintenance loops) keeps a parked-in-tray
		// backend from waking once a second to do nothing.
		period := time.Second
		if a.windowHidden.Load() {
			period = 3 * time.Second
		}
		if !waitAlignedTick(ctx, period) {
			return
		}
		if a.windowHidden.Load() {
			runOnMain(func() { a.reconcileMeshRoutes(); a.reconcileMeshPreparation() })
			continue
		}
		tick++
		if tick%3 == 0 {
			runOnMain(func() { a.reconcileMeshRoutes(); a.reconcileMeshPreparation() })
		}
		s := a.k.Sample()
		if os.Getenv("GOPURR_DEBUG") == "1" && tick%5 == 0 {
			log.Printf("rss=%.1fMiB conns=%d up=%d down=%d heap=%dMiB",
				float64(s.Mem)/1048576, s.Conns, s.UpNow, s.DownNow,
				readHeap()/1048576)
		}
		a.mu.Lock()
		if s.TrafficStale || a.last.TrafficStale {
			a.hist = nil // never draw a false live plateau or bridge a data gap
		}
		a.last = s
		if !s.TrafficStale {
			a.hist = append(a.hist, sample{up: s.UpNow, down: s.DownNow})
		}
		if len(a.hist) > bars {
			a.hist = a.hist[len(a.hist)-bars:]
		}
		a.mu.Unlock()
		a.invalidate()
	}
}

// SetWindowVisible stops UI sampling while parked in the tray, while kernel
// health checks and subscription maintenance continue independently.
func (a *App) SetWindowVisible(visible bool) {
	a.windowHidden.Store(!visible)
	if a.k != nil {
		a.k.SetUIActive(visible)
	}
	if a.meshClient != nil {
		if active, ok := a.meshClient.(interface{ SetUIActive(bool) }); ok {
			active.SetUIActive(visible)
		}
	}
	if visible {
		a.mu.Lock()
		a.hist = nil // do not join rates across a hidden interval
		a.mu.Unlock()
		a.invalidate()
	}
}

func readHeap() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

func (a *App) snapshot() (core.Sample, []sample) {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]sample, len(a.hist))
	copy(out, a.hist)
	return a.last, out
}

// ---------- chrome ----------

func (a *App) sidebar(c *ui.Context, progress float32, moving bool) {
	pal := paletteFor(c)
	ui.Column(c).Width(sidebarWidth).Shrink(0).FillHeight().Background(pal.Side).
		Translate(-sidebarWidth*progress, 0).
		BorderWidth(0, 1, 0, 0).BorderColor(pal.Border).Children(func() {
		brand := ui.Row(c).Padding(16, 20).AlignItems(ui.Center).Gap(8)
		if moving {
			brand.Opacity(0)
		}
		brand.Children(func() {
			ui.Image(c, loadBrandLogo()).Size(32, 32).Label(tr("Gopurr 蜷睡猫标记"))
			ui.Text(c, "Gopurr").FontSize(16).FontWeight(600).TextColor(pal.Text)
		})

		nav := softSidebar(c, &a.page)
		if moving {
			nav.Opacity(0)
		}

		ui.Spacer(c)

		ui.Column(c).FillWidth().Padding(16).Opacity(1 - progress).Children(func() {
			ui.Column(c).FillWidth().Padding(12, 0, 0, 0).Gap(6).Children(func() {
				running := a.k.RunningCached()
				busy := a.kernelBusyState()
				ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
					dot := pal.Faint
					if running {
						dot = pal.Success
					}
					ui.Box(c).Size(6, 6).Radius(3).Background(dot)
					label := tr("内核已停止")
					switch {
					case busy:
						label = tr("正在启动…")
					case running:
						label = tr("内核运行中")
					}
					ui.Text(c, label).FontSize(11.5).TextColor(pal.Muted)
				})
				proxies, rules, _ := a.k.Counts()
				ui.Text(c, fmt.Sprintf(tr("%d 代理 · %d 规则"), proxies, rules)).
					FontSize(11).TextColor(pal.Faint)
			})
		})
	})
}

func (a *App) main(c *ui.Context) {
	a.updateFeedback(c)
	paddingY := float32(20)
	if _, height := c.Size(); height < 660 {
		paddingY = 16
	}
	ui.Column(c).Grow(1).FillHeight().MinWidth(0).
		PaddingX(20).PaddingY(paddingY).
		Children(func() {
			// Only the arriving page moves; the previous page's controls and
			// polling leave immediately, so rapid navigation stays responsive.
			ui.Column(c).FillWidth().Grow(1).MinHeight(0).Gap(12).Key(a.page).
				Transition(pageMotion()).
				Children(func() {

					a.pageBody(c)
				})
		})
}

func (a *App) pageBody(c *ui.Context) {
	switch a.page {
	case "proxies":
		a.proxiesPage(c)
	case "conns":
		a.connsPage(c)
	case "mesh":
		a.meshPage(c)
	case "subs":
		a.subsPage(c)
	case "rules":
		a.rulesPage(c)
	case "logs":
		a.logsPage(c)
	case "settings":
		a.settingsPage(c)
	default:
		a.overviewPage(c)
	}
	if a.showDeleteSub {
		idx := softAlertDialog(c, &a.showDeleteSub, tr("删除订阅？"),
			tr("将从本机移除「")+a.deleteSubName+tr("」。如果正在使用此订阅，请先启用其他配置。"), tr("取消"), tr("删除"))
		if idx == 1 {
			a.removeSubscription(a.deleteSubID)
		}
	}
}

func (a *App) pageHeader(c *ui.Context, title, subtitle string, trailing func()) {
	a.updateFeedback(c)
	pal := paletteFor(c)
	color := pal.Faint
	if a.notice != "" {
		subtitle = a.notice
		color = pal.Muted
		if a.feedback.kind == noticeSuccess {
			color = pal.Success
		}
		if a.feedback.kind == noticeError {
			color = pal.Danger
		}
	}
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Row(c).FillWidth().Height(28).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, title).FontSize(22).FontWeight(650).TextColor(pal.Text)
				if a.notice != "" {
					ui.Spacer(c)
					if a.feedback.kind == noticeSuccess {
						softButton(c, tr("关闭提示")).OnClick(func() { a.notice = "" })
					} else {
						softButton(c, tr("提示详情")).OnClick(func() { a.feedback.showDetails = true })
					}
				}
			})
			if subtitle != "" {
				line := ui.Text(c, subtitle).FillWidth().SingleLine().Ellipsis("…").Tooltip(subtitle).FontSize(12).TextColor(color)
				if a.notice != "" {
					line.Role(ui.RoleStatus)
				}
			}
		})
		if trailing != nil {
			trailing()
		}
	})
}

func (a *App) kernelButton(c *ui.Context, running bool) {
	pal := paletteFor(c)
	if a.kernelBusyState() {
		softPrimaryButton(c, tr("正在启动…")).Disabled(true)
		return
	}
	if running {
		pill(c, tr("运行中"), pal.Success, pal.Success.Alpha(0.10))
		return
	}
	softPrimaryButton(c, tr("启动内核")).OnClick(a.toggle)
}

// ---------- overview ----------

func trafficPeak(hist []sample) int64 {
	var peak int64
	for _, s := range hist {
		if v := s.down + s.up; v > peak {
			peak = v
		}
	}
	return peak
}

func (a *App) chart(c *ui.Context, hist []sample) {
	pal := paletteFor(c)
	// All four network controls fit above the fold, including the minimum size.
	height := float32(76)
	if _, windowHeight := c.Size(); windowHeight < 660 {
		height = 48
	}

	if len(hist) < 2 {
		ui.Column(c).FillWidth().Height(height).AlignItems(ui.Center).Justify(ui.Center).
			Children(func() {
				ui.Text(c, tr("等待流量采样…")).FontSize(12).TextColor(pal.Faint)
			})
		return
	}

	scale := max(trafficPeak(hist), 48*1024)

	n := len(hist)
	xs := make([]float32, n)
	down := make([]float32, n)
	up := make([]float32, n)
	zero := make([]float32, n)
	graph := ui.Column(c).FillWidth().Height(height).Key("traffic-history").Label(tr("上下行流量趋势"))
	for i, s := range hist {
		xs[i] = float32(i) / float32(n-1)
		down[i] = graph.AnimateTo(2*i, float32(s.down)/float32(scale), gentleData)
		up[i] = graph.AnimateTo(2*i+1, float32(s.up)/float32(scale), gentleData)
	}

	graph.Draw(func(p *ui.Painter, r ui.Rect) {
		// Leave room for the latest sample's halo at every edge. All effects
		// stay inside the chart and use the same interpolated, real samples.
		plot := ui.Rect{X: r.X + 10, Y: r.Y + 8, W: r.W - 20, H: r.H - 16}
		p.Clip(r, 0, func() {
			for i := 0; i <= 2; i++ {
				y := plot.Y + plot.H*float32(i)/2
				p.Line(plot.X, y, plot.X+plot.W, y, 1, pal.Grid.Alpha(0.6))
			}
			for _, series := range []struct {
				values []float32
				color  ui.Color
			}{{down, pal.Down}, {up, pal.Up}} {
				values, color := series.values, series.color
				active := false
				for _, value := range values {
					if value > 0 {
						active = true
						break
					}
				}
				if !active {
					continue
				}
				area := chart.Area(plot, xs, zero, values, chart.CurveMonotone)
				p.FillPathGradient(area, ui.LinearGradient{From: color.Alpha(0.24), To: color.Alpha(0.01), Angle: 180})
				line := chart.Line(plot, xs, values, chart.CurveMonotone)
				p.StrokePath(line, 8, color.Alpha(0.04))
				p.StrokePath(line, 4, color.Alpha(0.10))
				p.StrokePathGradient(line, 1.8, ui.LinearGradient{From: color.Alpha(0.45), To: color, Angle: 90})
				if value := values[n-1]; value > 0 {
					dot := ui.Rect{X: plot.X + plot.W - 2.5, Y: chart.Y(plot, value) - 2.5, W: 5, H: 5}
					p.Shadow(dot, 2.5, 0, 0, 8, 2, color.Alpha(0.28))
					p.Fill(dot, color, 2.5)
					p.Fill(ui.Rect{X: dot.X + 1.5, Y: dot.Y + 1.5, W: 2, H: 2}, pal.Surface, 1)
				}
			}
		})
	})

}

// ---------- connections ----------

// ---------- settings ----------

func (a *App) configSource() string {
	if a.store != nil && a.store.ActiveID() != "" {
		return tr("当前由订阅生成")
	}
	return tr("当前使用本地配置")
}

func (a *App) revealDataDir() {
	command := "open"
	if runtime.GOOS == "windows" {
		command = "explorer.exe"
	}
	if runtime.GOOS == "linux" {
		command = "xdg-open"
	}
	if err := exec.Command(command, a.dir).Start(); err != nil {
		a.errorNotice(tr("打开文件夹失败: ") + err.Error())
	}
}

func (a *App) openRawConfig() {
	a.rawPreview = false
	a.showRaw = true
	a.rawError = ""
	a.rawReadOnly = a.store != nil && a.store.ActiveID() != ""
	if a.rawReadOnly {
		if b, err := os.ReadFile(a.mgr.ConfigPath()); err == nil {
			a.rawDraft = string(b)
		} else {
			b, err := a.configBytes()
			a.rawDraft = string(b)
			if err != nil {
				a.rawError = err.Error()
			}
		}
		return
	}
	a.rawDraft = a.cfgText
}

func (a *App) rawConfigModal(c *ui.Context) {
	pal := paletteFor(c)
	if !a.showRaw {
		return
	}
	width, height := c.Size()
	editorHeight := min(float32(360), height-240)

	softModal(c, "raw-config", &a.showRaw, func() {
		ui.Column(c).Width(min(float32(760), width-80)).Padding(20).Gap(12).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				title := tr("运行配置")
				if a.rawPreview {
					title = tr("最终配置预览")
				}
				ui.Text(c, title).FontSize(16).FontWeight(600).TextColor(pal.Text)
				ui.Spacer(c)
				if a.rawReadOnly {
					label := tr("只读 · 由订阅生成")
					if a.rawPreview {
						label = tr("只读 · 包含草稿")
					}
					pill(c, label, pal.Muted, pal.Muted.Alpha(0.10))
				}
			})

			hint := tr("本地配置可直接编辑；保存到本机并热重载内核。")
			if a.rawReadOnly {
				hint = tr("由订阅与覆写生成；需要修改时，前往「规则」添加额外规则或 YAML 覆写。")
			}
			if a.rawPreview {
				hint = tr("按所选范围合并当前草稿；预览不会保存或应用配置。")
			}
			ui.Text(c, hint).FontSize(11).TextColor(pal.Faint)

			ui.TextArea(c, &a.rawDraft).FillWidth().Height(editorHeight).Font("monospace").FontSize(12).
				ReadOnly(a.rawReadOnly).Label(tr("运行配置内容"))
			if a.rawError != "" {
				ui.Text(c, a.rawError).FillWidth().FontSize(11).TextColor(pal.Danger)
			}

			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				softButton(c, tr("复制")).OnClick(func() {
					a.services().WriteClipboard(a.rawDraft)
					a.successNotice(tr("配置已复制"))
				})
				ui.Spacer(c)
				softButton(c, tr("关闭")).OnClick(func() { a.showRaw = false })
				if !a.rawReadOnly {
					softPrimaryButton(c, tr("保存并应用")).OnClick(a.saveLocalConfig)
				}
			})
		})
	})
}

// Toggle starts or stops the kernel; the tray calls it too.
func (a *App) Toggle() { a.toggle() }

// Reload applies the current configuration while keeping the daemon available.
func (a *App) Reload() { a.restart() }

// UseMode switches routing mode from the tray menu.
func (a *App) UseMode(token string) {
	if a.k != nil && a.k.RunningForChange() {
		if a.hasMeshRoutes() {
			_ = a.applyMeshMode(token)
			return
		}
		if err := a.k.SetMode(token); err != nil {
			a.errorNotice(tr("切换模式失败: ") + err.Error())
			a.modePick = labelFor(a.modeToken)
			a.modeIdx = modeIndex(a.modeToken)
			return
		}
	}
	a.modeToken = token
	a.modePick = labelFor(token)
	a.modeIdx = modeIndex(token)
	a.ov.Mode = token
	a.notice = ""
	a.saveOverrides()
}

// applyMeshMode reloads the kernel when switching proxy mode while mesh routes
// are active, rolling back mode overrides if the reload fails. Must run on the main thread.
func (a *App) applyMeshMode(token string) error {
	prevMode, prevToken := a.ov.Mode, a.modeToken
	a.ov.Mode = token
	a.modeToken = token
	a.modePick = labelFor(token)
	a.modeIdx = modeIndex(token)
	if !a.startKernel() {
		msg := a.notice
		if msg == "" {
			msg = tr("操作失败")
		}
		a.ov.Mode = prevMode
		a.modeToken = prevToken
		a.modePick = labelFor(prevToken)
		a.modeIdx = modeIndex(prevToken)
		return errors.New(msg)
	}
	ips, addr, password := a.meshRuntimeRoutes()
	a.meshRouteKey, a.meshRouteError = strings.Join(ips, ",")+addr+password, ""
	a.notice = ""
	a.saveOverrides()
	return nil
}

func (a *App) toggle() {
	if a.kernelBusyState() {
		return
	}
	if a.k.RunningForChange() {
		a.kernelStopped = true
		// An explicit stop is the user's decision; do not bring a
		// watchdog-suspended proxy back if they start the core later, even
		// when the stop itself fails (for example a system-owned daemon).
		stop := func(err error) {
			if err != nil {
				a.errorNotice(tr("系统代理恢复失败，内核保持运行: ") + err.Error())
				return
			}
			a.cancelHealthResume()
			a.bmu.Lock()
			a.kernelBusy = true
			a.bmu.Unlock()
			go func() {
				err := a.k.Stop()
				runOnMain(func() {
					a.successNotice(tr("内核已停止。"))
					if err != nil {
						a.errorNotice(tr("停止失败: ") + err.Error())
					}
					a.bmu.Lock()
					a.kernelBusy = false
					a.bmu.Unlock()
					a.invalidate()
				})
			}()
		}
		if a.sysApplied {
			a.requestSystemProxy(false, true, false, stop)
		} else {
			stop(nil)
		}
		return
	}
	if a.ov.TunEnable {
		a.requestTun(true)
		return
	}
	a.startKernelAsync(func(ok bool) {
		switch {
		case !ok:
		case a.proxySuspendedByHealth.Load():
			// The user restarted a core that had exited: bring back the
			// proxy the watchdog handed back, without waiting for a tick.
			a.resumeProxyAfterKernelRecovery()
		case a.sysOn:
			a.setSystemProxy(true)
		}
	})
}

// syncObservedMode keeps the user's selected mode when mesh routes force
// mihomo into rule mode internally, and otherwise adopts readMode().
func (a *App) syncObservedMode(readMode func() string) {
	if a.hasMeshRoutes() && (a.ov.Mode == "direct" || a.ov.Mode == "global" || a.ov.Mode == "rule") {
		a.modeToken = a.ov.Mode
	} else {
		a.modeToken = readMode()
		a.ov.Mode = a.modeToken
	}
	a.modePick = labelFor(a.modeToken)
	a.modeIdx = modeIndex(a.modeToken)
}

// finishKernelBoot applies mode and restore-proxy preferences once a kernel is
// known to be running after launch.
func (a *App) finishKernelBoot() {
	if a.shutdownPending.Load() || a.k == nil || !a.k.RunningCached() {
		return
	}
	a.syncObservedMode(a.k.Mode)
	// A proxy that already points at this kernel keeps working across
	// restarts; re-applying it would only ask for the administrator
	// password again on every launch.
	if a.Prefs().SystemProxyStartup == proxyStartupOff && a.sysApplied {
		a.requestSystemProxy(false, false, false, nil)
	} else if a.sysApplied {
		a.adoptSystemProxyAsync()
	} else if !a.sysApplied && a.Prefs().systemProxyOnStartup() {
		a.requestSystemProxy(true, false, true, nil)
	}
}

func (a *App) adoptSystemProxyAsync() {
	if a.shutdownPending.Load() {
		return
	}
	proxy := a.proxyController()
	port := a.mixedPort()
	go func() {
		if a.shutdownPending.Load() {
			return
		}
		if _, err := sysproxy.Adopt(proxy, port); err != nil {
			log.Printf("adopt system proxy: %v", err)
		}
	}()
}

func (a *App) kernelBusyState() bool {
	a.bmu.Lock()
	defer a.bmu.Unlock()
	return a.kernelBusy
}

// startKernelAsync mirrors svcBusy: validation stays on the UI thread, while
// Ensure/Reload run off it so the window stays responsive.
func (a *App) startKernelAsync(after func(ok bool)) {
	a.startKernelAsyncWithForce(after, false)
}

func (a *App) startKernelAsyncWithForce(after func(ok bool), force bool) {
	a.bmu.Lock()
	if a.kernelBusy || a.svcBusy || a.sysBusy || a.shutdownPending.Load() {
		a.bmu.Unlock()
		return
	}
	a.kernelBusy = true
	a.kernelStopped = false
	a.networkGeneration.Add(1)
	a.bmu.Unlock()

	if !a.ensureMixedPortAvailable() {
		a.completeKernelStart(false, fmt.Sprintf(tr("端口 %d 已被占用（可能是另一个代理客户端），换一个端口再试"),
			a.mixedPort()), after)
		return
	}
	raw, err := a.configBytes()
	if err != nil {
		a.completeKernelStart(false, tr("配置无法使用: ")+err.Error(), after)
		return
	}
	a.notice = tr("正在启动…")
	go func() {
		start := a.k.Start
		if force {
			start = a.k.Reload
		}
		err := start(raw)
		if err != nil {
			runOnMain(func() { a.completeKernelStart(false, tr("启动失败: ")+err.Error(), after) })
			return
		}
		a.cancelDelayTest()
		// UI state (notice, sysOn, the proxy itself) belongs to the main
		// thread, and the watchdog must not see the core as idle until the
		// follow-up (such as re-enabling the system proxy) has run.
		runOnMain(func() {
			a.bmu.Lock()
			a.delays = map[string]uint16{}
			a.delayErrors = map[string]string{}
			a.bmu.Unlock()
			a.completeKernelStart(true, "", after)
		})
	}()
}

var mainGate sync.Mutex

// runOnMain serializes model mutations. Tests replace it with an inline call.
var runOnMain = func(fn func()) {
	mainGate.Lock()
	defer mainGate.Unlock()
	fn()
}

// RunOnMain runs fn on the desktop model thread.
func RunOnMain(fn func()) { runOnMain(fn) }

func (a *App) completeKernelStart(ok bool, notice string, after func(ok bool)) {
	a.bmu.Lock()
	a.kernelBusy = false
	a.bmu.Unlock()
	a.notice = notice
	if after != nil {
		after(ok)
	}
	a.invalidate()
}

// startKernel applies the active config; it returns false and sets the notice
// when the kernel refuses it. Callers that need a synchronous result (config
// transactions, tests) keep using this path; UI start/reload use startKernelAsync.
func (a *App) startKernel() bool {
	if busyNetwork(a) {
		a.notice = tr("网络操作进行中，请稍后重试")
		return false
	}
	a.networkGeneration.Add(1)
	if !a.ensureMixedPortAvailable() {
		a.notice = fmt.Sprintf(tr("端口 %d 已被占用（可能是另一个代理客户端），换一个端口再试"),
			a.mixedPort())
		return false
	}
	raw, err := a.configBytes()
	if err != nil {
		a.errorNotice(tr("配置无法使用: ") + err.Error())
		return false
	}
	if err := a.k.Start(raw); err != nil {
		a.errorNotice(tr("启动失败: ") + err.Error())
		return false
	}
	a.cancelDelayTest()
	a.bmu.Lock()
	a.delays = map[string]uint16{}
	a.delayErrors = map[string]string{}
	a.bmu.Unlock()
	a.notice = ""
	return true
}

// restart re-applies the config without touching the system proxy. With TUN
// on, the device is rebuilt first: mihomo closes the descriptor it adopted,
// so the old one cannot be reused.
func (a *App) restart() {
	a.startKernelAsyncWithForce(nil, true)
}

func portFree(port int) bool {
	address := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", address)
	if err != nil {
		return false
	}
	defer ln.Close()
	udp, err := net.ListenPacket("udp", address)
	if err != nil {
		return false
	}
	_ = udp.Close()
	return true
}

func waitPortFree(port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if portFree(port) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ensureMixedPortAvailable reclaims a stale same-app core before treating an
// occupied mixed-port as a foreign conflict. startKernel used to fail the
// portFree preflight before Ensure could reap, which surfaced as "端口已被占用"
// after updates when the previous process was slow to release listeners.
func (a *App) ensureMixedPortAvailable() bool {
	if a.mgr != nil && a.mgr.ServiceOwnsRuntime() {
		return true
	}
	if a.k != nil && a.k.Running() {
		return true
	}
	port := a.mixedPort()
	if portFree(port) {
		return true
	}
	if a.mgr != nil {
		a.mgr.ReclaimStale()
		if a.k != nil && a.k.Running() {
			return true
		}
	}
	return waitPortFree(port, 2*time.Second)
}

// prepareMixedPort runs once at boot: reclaim stale cores holding mixed-port,
// and clear OS proxy that still points at a dead Gopurr listener when the user
// did not ask to restore system proxy next launch.
func (a *App) prepareMixedPort() {
	if a.mgr == nil {
		return
	}
	if a.mgr.ServiceOwnsRuntime() {
		return
	}
	port := a.mixedPort()
	if a.k != nil && a.k.Running() {
		return
	}
	if !portFree(port) {
		a.mgr.ReclaimStale()
		_ = waitPortFree(port, 2*time.Second)
	}
	if !a.sysApplied || !portFree(port) || a.Prefs().RestoreSystemProxy {
		return
	}
	// Leftover OS proxy from a crashed session: nothing listens and the user
	// does not want auto-restore, so hand the setting back / turn it off.
	if err := a.restoreProxy(); err == nil {
		a.sysApplied, a.sysOn = false, false
		if st, err := a.currentSystemProxy(); err == nil {
			a.sysState = st
		}
	}
}

func (a *App) mixedPort() int {
	if a.ov.MixedPort > 0 {
		return a.ov.MixedPort
	}
	return 7890
}

// systemProxyAvailable is a seam so App logic tests can run where the OS
// proxy is unsupported (Linux CI boxes).
var systemProxyAvailable = sysproxy.Available

// restoreProxy hands the system proxy back to its previous owner, or turns it
// off when there was none.
func (a *App) restoreProxy() error {
	if err := a.proxyController().Restore(a.mixedPort(), a.prev); err != nil {
		return err
	}
	a.prev = nil
	a.savePrevProxy()
	return nil
}

func (a *App) proxyController() sysproxy.Controller {
	if a.proxy == nil {
		a.proxy = sysproxy.NewController()
	}
	return a.proxy
}

func ownsProxy(st sysproxy.State, port int) bool {
	return st.OwnedBy(port)
}

// persistRestoreSystemProxy remembers explicit live changes without editing
// the independent startup policy. Shutdown cleanup never changes this value.
func (a *App) persistRestoreSystemProxy(on bool) {
	if a.Prefs().RestoreSystemProxy == on {
		return
	}
	if err := a.changePrefs(func(p *Prefs) { p.RestoreSystemProxy = on }); err != nil && a.notice == "" {
		a.errorNotice(tr("系统代理偏好保存失败: ") + err.Error())
	}
}

func (a *App) loadPrevProxy() {
	if a.prevPath == "" {
		return
	}
	b, err := os.ReadFile(a.prevPath)
	if err != nil {
		return
	}
	var st sysproxy.State
	if json.Unmarshal(b, &st) == nil && (st.Enabled || st.WindowsOptions) {
		a.prev = &st
	}
}

func (a *App) savePrevProxy() {
	if a.prevPath == "" {
		return
	}
	if a.prev == nil {
		_ = os.Remove(a.prevPath)
		return
	}
	if b, err := json.MarshalIndent(a.prev, "", "  "); err == nil {
		_ = securefs.WriteFile(a.prevPath, b, 0o600)
	}
}

// Shutdown is the synchronous cleanup path for callers without an event loop.
// Native quit/relaunch handlers must use ShutdownAsync instead.
func (a *App) Shutdown() error {
	result := a.shutdownWork()()
	a.applyShutdownResult(result)
	return result.err
}

func (a *App) setSysErr(msg string) {
	a.bmu.Lock()
	a.sysErr = msg
	a.bmu.Unlock()
}

func (a *App) sysErrText() string {
	a.bmu.Lock()
	defer a.bmu.Unlock()
	return a.sysErr
}

// ---------- 系统服务（TUN 与可选的代理授权复用） ----------

func (a *App) svcState() (installed, busy bool, errText string) {
	a.bmu.Lock()
	defer a.bmu.Unlock()
	return a.svcInstalled, a.svcBusy, a.svcErr
}

// installService asks for administrator rights after the user explicitly
// confirms installing the persistent TUN service.
// ---------- TUN ----------

func (a *App) tunErrText() string {
	a.bmu.Lock()
	defer a.bmu.Unlock()
	return a.tunErr
}

func (a *App) setTunErr(msg string) {
	a.bmu.Lock()
	a.tunErr = msg
	a.bmu.Unlock()
}

// applyTun only edits the config. Whether a device can exist is decided by the
// daemon's privileges, and mihomo itself creates and routes it.
func (a *App) applyTun(on bool) {
	a.tunWanted = false
	if on && !a.k.IsRoot() {
		a.setTunErr(tr("TUN 需要系统服务：先在概览页点「安装服务…」"))
		a.ov.TunEnable = false
		a.tunOn = false
		a.saveOverrides()
		return
	}
	a.setTunErr("")
	previous := a.ov.TunEnable
	a.ov.TunEnable = on
	if !a.startKernel() {
		a.ov.TunEnable, a.tunOn = previous, previous
		a.setTunErr(a.notice)
		return
	}
	a.tunOn = on
	if err := a.saveOverridesAtomic(); err != nil {
		a.ov.TunEnable, a.tunOn = previous, previous
		message := tr("TUN 设置保存失败: ") + err.Error()
		if !a.startKernel() {
			// The kernel last accepted the requested state. Keep the switch
			// truthful and retryable if restoring the old config also fails.
			a.ov.TunEnable, a.tunOn = on, on
			message += tr("；恢复原内核配置失败: ") + a.notice
		} else {
			message += tr("；已恢复原设置")
		}
		a.setTunErr(message)
	}
}

func (a *App) tunHint() string {
	if !service.Available() {
		return tr("当前平台不支持 TUN 服务")
	}
	installed, busy, svcErr := a.svcState()
	if e := a.tunErrText(); e != "" {
		return tr("接管未完成 · 查看详情")
	}
	if svcErr != "" {
		return tr("服务需要处理 · 查看详情")
	}
	if busy {
		return tr("正在处理系统服务…")
	}
	if !installed {
		return tr("未安装服务 · 系统代理可独立使用")
	}
	if a.mgr.ServiceNeedsUpdate() {
		return tr("服务接口需要更新 · 确认后授权一次")
	}
	if a.ov.TunEnable {
		if a.kernelBusyState() {
			return tr("正在检查网卡与路由…")
		}
		if !a.networkFresh() {
			if a.networkErr != "" {
				return tr("接管状态未知 · 查看详情")
			}
			return tr("已请求开启 · 等待实际状态")
		}
		if !a.networkRuntime.TunReady {
			return tr("接管异常 · 查看详情")
		}
		if !a.networkRuntime.AutoRoute {
			return tr("网卡已就绪 · 自动路由未开启")
		}
		return tr("已接管 · 网卡与路由就绪")
	}
	if !a.k.IsRoot() {
		return tr("服务状态待确认 · 请重新检测")
	}
	return tr("未开启 · 可接管不遵循系统代理的应用")
}

// ---------- subscriptions ----------

func (a *App) setSubErr(msg string) {
	a.bmu.Lock()
	a.subErr = msg
	a.bmu.Unlock()
}

func (a *App) subState() (busy bool, errText string) {
	a.bmu.Lock()
	defer a.bmu.Unlock()
	return a.subBusy, a.subErr
}

func (a *App) addSubscription() {
	url := strings.TrimSpace(a.subURL)
	if url == "" {
		a.setSubErr(tr("先填订阅链接"))
		return
	}
	if a.store == nil {
		a.setSubErr(tr("订阅目录不可用"))
		return
	}

	a.bmu.Lock()
	if a.subBusy || a.shutdownPending.Load() {
		a.bmu.Unlock()
		return
	}
	a.subBusy = true
	a.bmu.Unlock()
	a.setSubErr("")

	name := strings.TrimSpace(a.subName)
	go func() {
		_, err := a.importManagedProfile(func(accept func(profile.Profile, []byte) error) (profile.Profile, error) {
			return a.store.AddChecked(url, name, accept)
		})
		runOnMain(func() {
			a.bmu.Lock()
			a.subBusy = false
			if err != nil {
				a.subErr = err.Error()
			}
			a.bmu.Unlock()
			if err == nil {
				a.subURL, a.subName = "", ""
			}
			a.invalidate()
		})
	}()
}

func (a *App) refreshSubscription(id string) {
	if a.store == nil || !a.beginProfileWork() {
		return
	}
	go func() {
		defer func() { a.endProfileWork(); a.invalidate() }()
		err := a.refreshManagedProfile(id)
		if err != nil {
			a.setSubErr(err.Error())
		} else {
			a.setSubErr("")
		}
		a.invalidate()
	}()
}

func (a *App) useSubscription(id string) {
	if a.store == nil || !a.beginProfileWork() {
		return
	}
	defer a.endProfileWork()
	a.setSubErr("")
	if err := a.activateManagedProfile(context.Background(), id); err != nil {
		a.errorNotice(err.Error())
		a.setSubErr(err.Error())
		return
	}
	a.proxyGroup = ""
	a.successNotice(tr("订阅已启用"))
}

func (a *App) removeSubscription(id string) {
	if a.store == nil || !a.beginProfileWork() {
		return
	}
	defer a.endProfileWork()
	if a.store.ActiveID() == id {
		a.setSubErr(tr("正在使用的订阅不能直接删除，请先启用其他配置"))
		return
	}
	if err := a.store.Remove(id); err != nil {
		a.setSubErr(err.Error())
		return
	}
	a.setSubErr("")
	a.successNotice(tr("订阅已删除"))
}

// ---------- helpers ----------

func (a *App) sysProxyHint() string {
	a.bmu.Lock()
	busy := a.sysBusy
	a.bmu.Unlock()
	if busy {
		return tr("正在更新系统代理…")
	}
	if e := a.sysErrText(); e != "" {
		return tr("系统代理需要处理 · 查看详情")
	}
	if a.healthResumePending() {
		return tr("内核恢复后自动重新开启 · 关闭开关可取消")
	}
	if a.proxyReadErr != "" {
		return tr("系统代理状态未知 · 查看详情")
	}
	if !sysproxy.Available() {
		return tr("当前平台暂不支持")
	}
	if a.sysApplied {
		if !a.networkFresh() {
			if a.networkErr != "" {
				return tr("已设置 · 无法验证本地代理")
			}
			return tr("已设置 · 等待本地代理检查")
		}
		if !a.networkRuntime.ProxyReady || a.networkRuntime.MixedPort != a.mixedPort() {
			return tr("已设置 · 本地代理不可用")
		}
		return tr("已开启 · 本地代理就绪")
	}
	if a.proxyChanged {
		return tr("系统代理已被其他程序更改")
	}
	if a.sysState.Enabled {
		return tr("当前由其他代理设置管理")
	}
	if !a.k.RunningCached() {
		return tr("未启用 · 内核未运行")
	}
	return tr("未开启 · 可代理遵循系统设置的应用")
}

func delayLabel(d uint16) string {
	if d == 0 {
		return tr("超时")
	}
	return fmt.Sprintf("%dms", d)
}

func delayColor(c *ui.Context, d uint16) ui.Color {
	pal := paletteFor(c)
	switch {
	case d == 0:
		return pal.Danger
	case d < 200:
		return pal.Down
	case d < 500:
		return pal.Warn
	default:
		return pal.Danger
	}
}

func (a *App) statusLine() string {
	if a.k.RunningCached() {
		return tr("内核运行中 · ") + a.modeLabel()
	}
	if e := a.k.LastError(); e != "" {
		return tr("上次启动失败 · ") + e
	}
	return tr("内核未启动 · 点右侧按钮加载配置")
}

func (a *App) modeLabel() string { return modeLabelFor(a.modeToken) }

func modeLabelFor(token string) string {
	switch token {
	case "global":
		return tr("全局模式")
	case "direct":
		return tr("直连模式")
	default:
		return tr("规则模式")
	}
}

var (
	modeLabels = []string{"规则", "全局", "直连"}
	modeTokens = []string{"rule", "global", "direct"}
)

func labelFor(token string) string {
	for i, t := range modeTokens {
		if t == token {
			return tr(modeLabels[i])
		}
	}
	return tr(modeLabels[0])
}

func tokenFor(label string) string {
	for i, l := range modeLabels {
		if l == label || tr(l) == label {
			return modeTokens[i]
		}
	}
	return "rule"
}

func onOff(b bool) string {
	if b {
		return tr("运行")
	}
	return tr("停止")
}

func fmtBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	v := float64(n) / float64(div)
	if v >= 100 || v == math.Trunc(v) {
		return fmt.Sprintf("%.0f %cB", v, "KMGTPE"[exp])
	}
	return fmt.Sprintf("%.1f %cB", v, "KMGTPE"[exp])
}

func fmtRate(n int64) string { return fmtBytes(n) + "/s" }

func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n || n < 1 {
		return s
	}
	return string(runes[:n-1]) + "…"
}

func defaultConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "config.yaml"
	}
	return strings.TrimRight(home, "/") + "/.config/gopurr/config.yaml"
}

const demoConfig = `# Gopurr 内置示例配置：只用内嵌内核跑通链路。
# 换成你自己的订阅内容（Clash / mihomo YAML）即可。
mixed-port: 7890
allow-lan: false
mode: rule
log-level: warning
ipv6: false

proxies: []

proxy-groups:
  - name: 节点选择
    type: select
    proxies:
      - DIRECT
  - name: 自动选择
    type: url-test
    url: http://www.gstatic.com/generate_204
    interval: 300
    proxies:
      - DIRECT

rules:
  - DOMAIN-SUFFIX,local,DIRECT
  - IP-CIDR,127.0.0.0/8,DIRECT,no-resolve
  - MATCH,节点选择
`

// ---------- 订阅自动更新 ----------

// autoUpdateLoop wakes on each minute boundary and refreshes subscriptions
// when their interval has passed, exiting cleanly when the app shuts down.
func (a *App) autoUpdateLoop(ctx context.Context) {
	for waitAlignedTick(ctx, time.Minute) {
		a.maybeAutoUpdate()
	}
}

func (a *App) maybeAutoUpdate() {
	if a.store == nil {
		return
	}
	a.bmu.Lock()
	if a.subBusy || a.shutdownPending.Load() {
		a.bmu.Unlock()
		return
	}
	a.subBusy = true
	if a.subAttempts == nil {
		a.subAttempts = map[string]time.Time{}
	}
	a.bmu.Unlock()
	defer func() { a.endProfileWork(); a.invalidate() }()
	p := a.Prefs()
	updated, inheritedAttempt := 0, false
	for _, item := range a.store.List() {
		if item.IsFile() || item.IsAggregate() {
			continue
		}
		hours := p.AutoUpdateHours
		since := p.LastAutoUpdate
		if item.UpdateHours != nil {
			hours = *item.UpdateHours
			since = item.Updated
		}
		if hours <= 0 || time.Since(since) < time.Duration(hours)*time.Hour {
			continue
		}
		a.bmu.Lock()
		attempted := a.subAttempts[item.ID]
		if !attempted.IsZero() && time.Since(attempted) < time.Duration(hours)*time.Hour {
			a.bmu.Unlock()
			continue
		}
		a.subAttempts[item.ID] = time.Now()
		a.bmu.Unlock()
		if item.UpdateHours == nil {
			inheritedAttempt = true
		}
		if err := a.refreshManagedProfile(item.ID); err != nil {
			a.setSubErr(item.Name + ": " + err.Error())
			continue
		}
		updated++
	}
	if inheritedAttempt {
		if err := a.changePrefs(func(cur *Prefs) { cur.LastAutoUpdate = time.Now() }); err != nil {
			a.setSubErr(err.Error())
		}
	}
	if updated > 0 {
		a.successNotice(fmt.Sprintf(tr("已自动更新 %d 个订阅"), updated))
	}
	a.invalidate()
}

func (a *App) autoUpdateDesc() string {
	p := a.Prefs()
	if p.AutoUpdateHours <= 0 {
		return tr("关闭；订阅只在手动点击时刷新")
	}
	last := tr("还没有更新过")
	if !p.LastAutoUpdate.IsZero() {
		last = tr("上次 ") + p.LastAutoUpdate.Format("01-02 15:04")
	}
	return fmt.Sprintf(tr("每 %d 小时刷新一次，更新后自动重载内核 · %s"), p.AutoUpdateHours, last)
}

// importLocalFile asks for a file and adds it as a profile.
func (a *App) importLocalFile() {
	go func() {
		path, err := shell.ChooseFile(false, "", []string{"yaml", "yml"})
		if err != nil || path == "" {
			return
		}
		paths := []string{path}
		if a.store == nil {
			a.setSubErr(tr("订阅目录不可用"))
			return
		}
		if !a.beginProfileWork() {
			a.setSubErr(tr("订阅正在更新，请稍后重试"))
			a.invalidate()
			return
		}
		defer func() { a.endProfileWork(); a.invalidate() }()
		var lastErr string
		for _, path := range paths {
			if _, err := a.importManagedProfile(func(accept func(profile.Profile, []byte) error) (profile.Profile, error) {
				return a.store.AddFileChecked(path, "", accept)
			}); err != nil {
				lastErr = err.Error()
			}
		}
		a.setSubErr(lastErr)
		a.invalidate()
	}()
}

// services and invalidate give goroutines a race-free handle on the frame's
// window services, which View replaces on every build.
func (a *App) setServices(s ui.Services) {
	a.smu.Lock()
	a.svc = s
	a.smu.Unlock()
}

func (a *App) services() ui.Services {
	a.smu.Lock()
	defer a.smu.Unlock()
	return a.svc
}

func (a *App) invalidate() { a.services().Invalidate() }

func (a *App) runtimeOverrides() patch.Overrides {
	ov := a.ov
	a.meshReservedPort.Store(uint32(a.mixedPort()))
	ov.MeshIPs, ov.MeshProxyAddress, ov.MeshProxyPassword = a.meshRuntimeRoutes()
	return ov
}
