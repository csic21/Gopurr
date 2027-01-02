package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"gopurr/internal/app"
	"gopurr/internal/applications"
	"gopurr/internal/autostart"
	"gopurr/internal/buildinfo"
	"gopurr/internal/clipboard"
	"gopurr/internal/clock"
	"gopurr/internal/hotkeys"
	"gopurr/internal/instance"
	"gopurr/internal/mainloop"
	"gopurr/internal/nativehost"
	"gopurr/internal/patch"
	"gopurr/internal/rotatelog"
	"gopurr/internal/securefs"
	"gopurr/internal/shell"
	"gopurr/internal/shortcuts"
)

// applyBackendMemoryLimit bounds the Go heap so long-running backends return
// churned pages instead of holding a high-water footprint indefinitely. The
// limit is soft (live heap may exceed it briefly) and can be tuned or disabled
// with GOPURR_BACKEND_MEM_LIMIT_MB=0 for measurement.
func applyBackendMemoryLimit() {
	mb := 96
	if v := strings.TrimSpace(os.Getenv("GOPURR_BACKEND_MEM_LIMIT_MB")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			mb = n
		}
	}
	if mb > 0 {
		debug.SetMemoryLimit(int64(mb) << 20)
	}
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(50)
	}
}

// runNativeBackend keeps the proven desktop business layer, privileged helpers
// and core process, while the only window is the NSH frontend. No legacy window
// or editor is constructed in this mode.
func runNativeBackend(args []string) error {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		return errors.New("NSH desktop backend requires macOS, Windows or Linux")
	}
	// The macOS hotkey run loop occupies the main OS thread at the end of
	// startup; pin this goroutine to it now.
	mainloop.LockMainThread()
	applyBackendMemoryLimit()
	fs := flag.NewFlagSet("native-backend", flag.ContinueOnError)
	stdio := fs.Bool("stdio", false, "packaged desktop over inherited stdin/stdout")
	home := fs.String("home", "", "private application directory")
	socket := fs.String("socket", "", "private native socket")
	tokenFile := fs.String("token-file", "", "session authentication file")
	frontend := fs.String("frontend", "", "NSH application executable")
	parent := fs.Int("parent", 0, "frontend PID")
	waitForFrontend := fs.Bool("wait-for-frontend-exit", false, "keep the bundle alive until the NSH host exits")
	frontendTray := fs.Bool("frontend-tray", false, "native frontend owns the macOS status item")
	productionHome := fs.Bool("production-home", false, "reuse and snapshot the established desktop data")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var token string
	var err error
	out := os.Stdout
	if *stdio {
		if *waitForFrontend {
			return errors.New("stdio does not support --wait-for-frontend-exit")
		}
		var isProduction bool
		*home, isProduction, err = resolveStdioHome(*home, *productionHome, os.UserConfigDir, os.Getenv)
		if err != nil {
			return err
		}
		*productionHome = isProduction
		*parent = os.Getppid()
		if *parent <= 1 {
			return errors.New("missing frontend process")
		}
		if *frontend != "" {
			if !filepath.IsAbs(*frontend) {
				return errors.New("absolute frontend path is required")
			}
		} else {
			*frontend, err = resolveStdioFrontend(*parent)
			if err != nil {
				return err
			}
		}
		out, err = isolateStdioStdout()
		if err != nil {
			return err
		}
		defer out.Close()
	} else {
		if !filepath.IsAbs(*home) || !filepath.IsAbs(*socket) || !filepath.IsAbs(*tokenFile) || !filepath.IsAbs(*frontend) || *parent <= 1 {
			return errors.New("absolute home, socket, token-file, frontend and parent are required")
		}
		token, err = nativehost.ReadToken(*tokenFile)
		if err != nil {
			return err
		}
	}
	// The staged updater opens the frontend with these arguments. Backend
	// socket and authentication values describe this session only.
	os.Args = []string{*frontend, "--gopurr-home", *home}
	var lockWait, lockStep time.Duration
	if *stdio {
		lockWait, lockStep = stdioLockRetryWindow, stdioLockRetryStep
	}
	homeLock, err := lockHomeWithRetry(*home, nativehost.LockHome, lockWait, lockStep)
	if *stdio && errors.Is(err, nativehost.ErrHomeInUse) {
		// Only hand off known URLs. Never pass backend or termination flags
		// from the second frontend to the running desktop.
		var links []string
		for _, arg := range fs.Args() {
			if strings.HasPrefix(arg, "gopurr://") || strings.HasPrefix(arg, "clash://") {
				links = append(links, arg)
			}
		}
		if e := instance.Signal(*home, links); e != nil {
			return fmt.Errorf("activate existing desktop: %w", e)
		}
		return err // main maps a successful handoff to exit code 23.
	}
	if err != nil {
		return err
	}
	defer homeLock.Close()
	if *productionHome {
		if err = nativehost.PrepareDesktopMigration(*home); err != nil {
			return fmt.Errorf("prepare desktop data migration: %w", err)
		}
	}
	if *productionHome {
		// The original desktop's default port is part of its behavior. Only
		// isolated previews reserve a random port; a release keeps defaults.
		err = securefs.PrivateDir(*home)
		if path := filepath.Join(*home, "overrides.json"); err == nil {
			if _, e := os.Lstat(path); e == nil {
				err = securefs.PrivateFile(path)
			} else if !errors.Is(e, os.ErrNotExist) {
				err = e
			}
		}
	} else {
		err = prepareNativeHome(*home)
	}
	if err != nil {
		return err
	}
	showWindowOnLaunch := nativehost.ConsumeRelaunchShow(*home)
	// A Finder-launched frontend gives this process /dev/null stderr, which
	// made detached-mode behaviour undebuggable after the frontend exited.
	// Mirror the log into a rotating file inside the data directory.
	if backendLog, err := rotatelog.Open(filepath.Join(*home, "backend.log")); err == nil {
		log.SetOutput(io.MultiWriter(os.Stderr, backendLog))
		defer backendLog.Close()
	} else {
		log.Printf("backend log file: %v", err)
	}
	if err = os.Setenv("GOPURR_HOME", *home); err != nil {
		return err
	}
	a := app.New()
	a.SetNativeShowWindowOnLaunch(showWindowOnLaunch)
	a.NativeSetAutoLaunchHandler(func(enabled bool) error { return autostart.SetExecutable(enabled, *frontend) })
	app.ConfigureLanguages(a.Prefs())
	events := &nativehost.Events{}
	// The frontend process lives for the whole session and owns the window
	// and the menu-bar tray; lightweight mode only releases its view. The
	// backend therefore never relaunches or reattaches a frontend, and its
	// lifetime stays tied to the spawning frontend (parent monitor below).
	show := func() {
		a.SetWindowVisible(true)
		events.Add("show", map[string]any{"page": a.NativePage()})
	}
	importURL := func(raw string) error {
		payload, err := a.NativeImportURL(raw)
		if err != nil {
			return err
		}
		a.NativeSetPage("subs")
		events.Add("import", payload)
		show()
		return nil
	}
	var stopInstance func()
	trayNotify := make(chan struct{}, 1)
	notifyTray := func() {
		select {
		case trayNotify <- struct{}{}:
		default:
		}
	}
	trayWatchCtx, stopTrayWatch := context.WithCancel(context.Background())
	var (
		serverMu    sync.Mutex
		server      *nativehost.Server
		cleanupOnce sync.Once
	)
	cleanupSession := func() {
		cleanupOnce.Do(func() {
			stopTrayWatch()
			serverMu.Lock()
			s := server
			server = nil
			serverMu.Unlock()
			if s != nil {
				_ = s.Close()
				_ = nativehost.CleanupSession(*socket, *tokenFile, token)
			}
			if stopInstance != nil {
				stopInstance()
			}
			_ = homeLock.Close()
		})
	}
	defer cleanupSession()
	a.SetPrefsHook(func(p app.Prefs) {
		app.ConfigureLanguages(p)
		events.Add("prefs", p)
		notifyTray()
	})
	var quitOnce sync.Once
	stopped := make(chan struct{})
	stop := func() {
		cleanupSession()
		select {
		case <-stopped:
		default:
			close(stopped)
		}
	}
	scheduleQuit := func() {
		quitOnce.Do(func() {
			relaunch := a.RelaunchRequested()
			log.Printf("native shutdown ready; frontend=%d relaunch=%v", *parent, relaunch)
			if relaunch {
				if err := nativehost.MarkRelaunchShow(*home); err != nil {
					log.Printf("native relaunch: remember visible window: %v", err)
				}
			}
			events.Add("quit", map[string]bool{"relaunch": false})
			go func() {
				if *waitForFrontend {
					for nativeParentAlive(*parent) {
						time.Sleep(50 * time.Millisecond)
					}
				} else {
					time.Sleep(500 * time.Millisecond)
				}
				app.RunOnMain(func() {
					log.Printf("native frontend exited; finishing shutdown (relaunch=%v)", relaunch)
					cleanupSession()
					stop()
				})
			}()
		})
	}
	var shutdownWaiters []chan error
	shutdownPending := false
	beginShutdown := func(done chan error) {
		if a.ShutdownReady() {
			done <- nil
			return
		}
		shutdownWaiters = append(shutdownWaiters, done)
		if shutdownPending {
			return
		}
		shutdownPending = true
		a.ShutdownAsync(func(err error) {
			shutdownPending = false
			if err == nil {
				a.CloseShortcuts()
				_ = homeLock.Close()
				scheduleQuit()
			} else {
				mainloop.CancelTerminate()
				events.Add("error", err.Error())
			}
			for _, waiter := range shutdownWaiters {
				waiter <- err
			}
			shutdownWaiters = nil
		})
	}
	requestStop := func() {
		go func() {
			done := make(chan error, 1)
			app.RunOnMain(func() { beginShutdown(done) })
			if err := <-done; err != nil {
				log.Printf("native quit canceled: %v", err)
				mainloop.CancelTerminate()
				events.Add("error", err.Error())
				app.RunOnMain(show)
			}
		}()
	}
	activate := func(args []string) {
		app.RunOnMain(func() {
			for _, arg := range args {
				if arg == "--native-quit" {
					a.SetQuitHandler(nil)
					requestStop()
					return
				}
			}
			for _, arg := range args {
				if strings.HasPrefix(arg, "gopurr://") || strings.HasPrefix(arg, "clash://") {
					if err := importURL(arg); err != nil {
						events.Add("error", err.Error())
					}
				}
			}
			for _, arg := range args {
				if arg == "--autostart" {
					return
				}
			}
			show()
		})
	}
	stopInstance, err = instance.Listen(*home, activate)
	if err != nil {
		return err
	}
	mainloop.SetTerminateHandler(requestStop)
	defer mainloop.SetTerminateHandler(nil)
	a.SetQuitHandler(requestStop)
	shutdown := func(ctx context.Context) error {
		done := make(chan error, 1)
		app.RunOnMain(func() { beginShutdown(done) })
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	_ = *frontendTray
	trayMenu := app.NewNativeTrayMenu(func() *app.Menu { return a.TrayMenu(show) })
	// Global hotkeys are registered by the backend itself on macOS (Carbon on
	// the main loop), so bindings work in lightweight mode too. Registration
	// waits for the loop that WaitMainLoop is about to run.
	if runtime.GOOS == "darwin" {
		go func() {
			<-mainloop.LoopReady()
			a.ConfigureShortcuts(hotkeys.New(), show)
		}()
	}
	a.StartBackground()
	if *stdio {
		go runTraySignatureWatcher(trayWatchCtx, 8*time.Second, trayNotify, func(ctx context.Context) (bool, error) {
			if a.ShuttingDown() {
				return false, nil
			}
			s := a.ReadTrayKernel()
			if a.ShuttingDown() {
				return false, nil
			}
			return trayMenu.ObserveSignature(ctx, func() (string, bool) {
				if a.ShuttingDown() {
					return "", false
				}
				_, sig := a.TrayMenuFor(s, show)
				return sig, true
			})
		}, func() {
			events.Add("tray", nil)
		})
	}
	dispatch := func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if a.ShuttingDown() && method != "host.ping" && method != "host.events" && method != "host.shutdown" {
			return nil, errors.New("desktop application is shutting down")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch method {
		case "desktop.applications.scan":
			if *stdio && standaloneApps != nil {
				return standaloneApps(ctx)
			}
			return a.NativeCall(ctx, method, params)
		case "host.tray.available":
			return runtime.GOOS != "linux" || (standaloneTrayAvailable != nil && standaloneTrayAvailable()), nil
		case "host.startup":
			startup := map[string]any{
				"showWindow":  showWindowOnLaunch,
				"silentStart": a.Prefs().SilentStart,
			}
			if *stdio && *productionHome {
				if size := legacyWindowSize(*home); size != nil {
					startup["legacySize"] = size
				}
			}
			return startup, nil
		case "host.tray.menu":
			return trayMenu.Snapshot(ctx)
		case "host.tray.activate":
			var p struct {
				Command string `json:"command"`
			}
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, err
			}
			res, err := trayMenu.Activate(ctx, p.Command)
			if *stdio {
				notifyTray()
			}
			return res, err
		case "host.ping":
			return map[string]any{"ready": true, "version": buildinfo.Version}, nil
		case "host.importURL":
			var p struct {
				URL string `json:"url"`
			}
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, err
			}
			done := make(chan error, 1)
			app.RunOnMain(func() { done <- importURL(p.URL) })
			select {
			case err := <-done:
				if *stdio && err == nil {
					notifyTray()
				}
				return nil, err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		case "host.events.subscribe":
			return nil, errors.New("event subscription requires stdio transport")
		case "host.events":
			var p struct {
				After  uint64 `json:"after"`
				WaitMs int    `json:"waitMs"`
			}
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, err
			}
			if p.WaitMs > 0 {
				wait := time.Duration(p.WaitMs) * time.Millisecond
				if wait > 20*time.Second {
					wait = 20 * time.Second
				}
				return events.WaitSince(ctx, p.After, wait), nil
			}
			return events.Since(p.After), nil
		case "host.shutdown":
			var p struct {
				Relaunch bool `json:"relaunch"`
			}
			if len(params) > 0 && string(params) != "null" {
				if err := json.Unmarshal(params, &p); err != nil {
					return nil, err
				}
			}
			a.SetRelaunchIntent(p.Relaunch)
			if err := shutdown(ctx); err != nil {
				return nil, err
			}
			scheduleQuit()
			return map[string]bool{"ok": true}, nil
		case "host.lightReleased":
			// The frontend released its view for lightweight mode and stays
			// alive as the tray owner. Return heap pages so the resident
			// backend does not hold its high-water footprint; nothing else
			// changes hands.
			debug.FreeOSMemory()
			log.Printf("lightweight: frontend view released, backend resident")
			return map[string]bool{"ok": true}, nil
		case "host.visible":
			var p struct {
				Visible bool `json:"visible"`
			}
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, err
			}
			app.RunOnMain(func() { a.SetWindowVisible(p.Visible) })
			return true, nil
		case "host.activate":
			app.RunOnMain(show)
			return true, nil
		case "host.shortcut":
			var p struct {
				Action int `json:"action"`
			}
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, err
			}
			app.RunOnMain(func() { a.RunShortcut(shortcuts.Action(p.Action), show) })
			return map[string]bool{"ok": true}, nil
		case "host.profile.save":
			return saveProfileExport(params)
		case "host.file.open", "host.file.save":
			return nativeFileDialog(method, params)
		case "host.clipboard.write":
			return handleHostClipboardWrite(params, a.RemoteToken)
		case "host.openURL":
			var p struct {
				URL string `json:"url"`
			}
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, err
			}
			u, err := url.Parse(p.URL)
			if err != nil || !nativeURLScheme(u.Scheme) {
				return nil, errors.New("unsupported URL")
			}
			return map[string]bool{"ok": true}, shell.OpenExternal(p.URL)
		case "host.reveal":
			var p struct {
				Path string `json:"path"`
			}
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, err
			}
			if !filepath.IsAbs(p.Path) {
				return nil, errors.New("absolute path required")
			}
			return true, shell.ShowItem(p.Path)
		default:
			res, err := a.NativeCall(ctx, method, params)
			if *stdio && isTrayMutatingMethod(method) {
				notifyTray()
			}
			return res, err
		}
	}
	if *stdio {
		if fixtureRPC != nil {
			closeFixture, err := fixtureRPC(*home, *parent, dispatch)
			if err != nil {
				return err
			}
			defer closeFixture()
		}
		go func() {
			if err := serveStdioWithEvents(os.Stdin, out, dispatch, events); err != nil {
				log.Print(err)
			}
			requestStop()
		}()
	} else {
		srv, listenErr := nativehost.Listen(*socket, token, dispatch)
		if listenErr != nil {
			return listenErr
		}
		serverMu.Lock()
		server = srv
		serverMu.Unlock()
	}
	// Backends up to 0.6.111 left a native-session.json record behind so a
	// relaunched frontend could reattach after a lightweight exit. This
	// backend never reattaches; the home lock above guarantees any record
	// still present is stale, so drop it instead of letting a later launch
	// mistake it for a live backend.
	_ = os.Remove(nativehost.SessionPath(*home))
	go func() {
		// In stdio mode, stdin EOF detects parent exit immediately; poll less
		// often as a fallback to avoid waking idle backends every second.
		interval := time.Second
		if *stdio {
			interval = 5 * time.Second
		}
		for {
			time.Sleep(clock.Delay(interval))
			if !nativeParentAlive(*parent) {
				requestStop()
				return
			}
		}
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	go func() {
		<-sig
		requestStop()
	}()
	// On macOS this occupies the main OS thread with the AppKit run loop that
	// Carbon hotkeys need; elsewhere it waits for stop.
	mainloop.WaitMainLoop(stopped)
	return nil
}

var (
	writeHostClipboard          = shell.WriteClipboard
	writeHostSensitiveClipboard = clipboard.WriteSensitiveText
)

func handleHostClipboardWrite(params json.RawMessage, activeRemoteToken func() string) (any, error) {
	var p struct {
		Text      string `json:"text"`
		Sensitive bool   `json:"sensitive,omitempty"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	sensitive := p.Sensitive
	if !sensitive && activeRemoteToken != nil {
		if token := strings.TrimSpace(activeRemoteToken()); token != "" && strings.TrimSpace(p.Text) == token {
			sensitive = true
		}
	}
	if sensitive {
		err := writeHostSensitiveClipboard(p.Text)
		if errors.Is(err, clipboard.ErrUnsupported) {
			err = writeHostClipboard(p.Text)
		}
		if err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	}
	if err := writeHostClipboard(p.Text); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

func nativeURLScheme(s string) bool {
	switch strings.ToLower(s) {
	case "http", "https", "file", "ssh", "vnc", "smb", "rdp", "ms-rd":
		return true
	}
	return false
}

func nativeFileDialog(method string, params json.RawMessage) (any, error) {
	var p struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	var extensions []string
	switch p.Kind {
	case "backup":
		extensions = []string{"gopurr", "zip"}
	case "yaml", "profile":
		extensions = []string{"yaml", "yml"}
	case "logs":
		extensions = []string{"txt", "log"}
	case "application":
		if runtime.GOOS != "linux" {
			extensions = []string{"app", "exe"}
		}
	default:
		return nil, fmt.Errorf("unknown file kind %q", p.Kind)
	}
	path, err := shell.ChooseFile(method != "host.file.open", filepath.Base(p.Name), extensions)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return map[string]any{"path": nil}, nil
	}
	return map[string]string{"path": path}, nil
}

func prepareNativeHome(home string) error {
	if err := securefs.PrivateDir(home); err != nil {
		return err
	}
	path := filepath.Join(home, "overrides.json")
	if _, err := os.Lstat(path); err == nil {
		return securefs.PrivateFile(path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Reserve both protocols while choosing a port. A TCP-only probe can pick
	// an occupied UDP port and fail the first core startup.
	for attempt := 0; attempt < 8; attempt++ {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return err
		}
		port := listener.Addr().(*net.TCPAddr).Port
		packet, udpErr := net.ListenPacket("udp4", fmt.Sprintf("127.0.0.1:%d", port))
		listener.Close()
		if udpErr != nil {
			continue
		}
		packet.Close()
		ov := patch.Default()
		ov.MixedPort = port
		body, err := json.MarshalIndent(ov, "", "  ")
		if err != nil {
			return err
		}
		return securefs.WriteFile(path, body, 0600)
	}
	return errors.New("could not reserve a private desktop proxy port")
}

var standaloneTrayAvailable func() bool
var standaloneApps func(context.Context) ([]applications.Application, error)

var fixtureRPC func(string, int, nativehost.Handler) (func(), error)

// Set only in the production package. Lab builds keep their private home.
var standaloneProfile = "lab"

func resolveStdioHome(flagHome string, flagProduction bool, userConfigDir func() (string, error), getenv func(string) string) (string, bool, error) {
	isProduction := flagProduction || standaloneProfile == "production"
	if flagHome != "" {
		if !filepath.IsAbs(flagHome) {
			return "", false, errors.New("absolute home path is required")
		}
		return filepath.Clean(flagHome), isProduction, nil
	}
	if env := getenv("GOPURR_HOME"); env != "" {
		abs, err := filepath.Abs(env)
		if err != nil {
			return "", false, err
		}
		return abs, isProduction, nil
	}
	if env := getenv("GOPURR_NATIVE_HOME"); env != "" {
		if !filepath.IsAbs(env) {
			return "", false, errors.New("GOPURR_NATIVE_HOME must be an absolute path")
		}
		return filepath.Clean(env), isProduction, nil
	}
	configDir, err := userConfigDir()
	if err != nil {
		return "", false, err
	}
	name := "GopurrLab"
	if isProduction {
		name = "Gopurr"
	}
	return filepath.Join(configDir, name), isProduction, nil
}

func lockHomeWithRetry(home string, lock func(string) (io.Closer, error), wait, step time.Duration) (io.Closer, error) {
	deadline := time.Now().Add(wait)
	for {
		l, err := lock(home)
		if err == nil || !errors.Is(err, nativehost.ErrHomeInUse) || wait <= 0 || !time.Now().Before(deadline) {
			return l, err
		}
		time.Sleep(step)
	}
}

func runTraySignatureWatcher(ctx context.Context, interval time.Duration, notify <-chan struct{}, check func(context.Context) (bool, error), onChange func()) {
	if check == nil || onChange == nil {
		return
	}
	if _, err := check(ctx); err != nil && ctx.Err() != nil {
		return
	}
	if interval <= 0 {
		interval = time.Second
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-notify:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return
		}
		changed, err := check(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
		} else if changed {
			onChange()
		}
		timer.Reset(interval)
	}
}

func isTrayMutatingMethod(method string) bool {
	switch method {
	case "desktop.group.select",
		"desktop.kernel.reload",
		"desktop.kernel.toggle",
		"desktop.library.save",
		"desktop.mesh.action",
		"desktop.mesh.block",
		"desktop.mode.set",
		"desktop.network.save",
		"desktop.prefs.save",
		"desktop.profiles.activate",
		"desktop.profiles.aggregate",
		"desktop.profiles.createLocal",
		"desktop.profiles.delete",
		"desktop.profiles.edit",
		"desktop.profiles.import",
		"desktop.profiles.update",
		"desktop.profiles.updateAll",
		"desktop.proxies.save",
		"desktop.rules.save",
		"desktop.runtime.local.save",
		"desktop.service.install",
		"desktop.systemProxy.set",
		"desktop.tun.set":
		return true
	}
	return false
}

// Save the composed YAML only after the native picker has confirmed a destination.
func saveProfileExport(params json.RawMessage) (any, error) {
	var p struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(p.Path) || strings.TrimSpace(p.Content) == "" {
		return nil, errors.New("missing export path or profile content")
	}
	return nil, securefs.WriteFile(p.Path, []byte(p.Content), 0600)
}

func packagedFrontend(platform, exe string) (string, error) {
	clean := filepath.Clean(exe)
	assets := filepath.Dir(clean)
	nsh := filepath.Dir(assets)
	root := filepath.Dir(nsh)
	if filepath.Base(assets) == "assets" && filepath.Base(nsh) == "nsh" {
		switch platform {
		case "windows":
			return filepath.Join(root, "Gopurr.exe"), nil
		case "darwin":
			if filepath.Base(root) == "Resources" {
				return filepath.Join(filepath.Dir(root), "MacOS", "Gopurr"), nil
			}
		}
	}
	return "", errors.New("unexpected standalone backend location")
}
