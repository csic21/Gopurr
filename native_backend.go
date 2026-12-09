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
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gopurr/internal/app"
	"gopurr/internal/autostart"
	"gopurr/internal/buildinfo"
	"gopurr/internal/clipboard"
	"gopurr/internal/hotkeys"
	"gopurr/internal/instance"
	"gopurr/internal/nativehost"
	"gopurr/internal/patch"
	"gopurr/internal/rotatelog"
	"gopurr/internal/securefs"
	"gopurr/internal/shell"
	"gopurr/internal/shortcuts"
	"gopurr/internal/trayhost"
	"gopurr/internal/update"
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
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return errors.New("NSH desktop backend requires macOS or Windows")
	}
	// The macOS tray/hotkey run loop occupies the main OS thread at the end of
	// startup; pin this goroutine to it now.
	trayhost.LockMainThread()
	applyBackendMemoryLimit()
	fs := flag.NewFlagSet("native-backend", flag.ContinueOnError)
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
	if !filepath.IsAbs(*home) || !filepath.IsAbs(*socket) || !filepath.IsAbs(*tokenFile) || !filepath.IsAbs(*frontend) || *parent <= 1 {
		return errors.New("absolute home, socket, token-file, frontend and parent are required")
	}
	token, err := nativehost.ReadToken(*tokenFile)
	if err != nil {
		return err
	}
	// The staged updater opens the frontend with these arguments. Backend
	// socket and authentication values describe this session only.
	os.Args = []string{*frontend, "--gopurr-home", *home}
	homeLock, err := nativehost.LockHome(*home)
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
	update.ConfigureHTTPClient(a.UpdateProxyURL)
	events := &nativehost.Events{}
	// Lightweight supervision: while detached, no frontend process exists and
	// the backend owns the tray; the PID below is whichever frontend currently
	// owns this backend (the spawner first, then each reattaching frontend).
	var supervisionPID atomic.Int32
	supervisionPID.Store(int32(*parent))
	var attachedOwner atomic.Int32
	attachedOwner.Store(int32(*parent))
	var detached atomic.Bool
	var frontendSpawned atomic.Bool
	// spawnFrontendForShow relaunches the frontend so its window actually
	// comes to the front. A raw exec creates the window but never activates
	// the app (it opens behind other windows, and the tray handover looks
	// like the icon simply vanished), so on macOS the bundle is opened via
	// LaunchServices instead, with the exec relaunch as fallback.
	spawnFrontendForShow := func() {
		if runtime.GOOS == "darwin" {
			bundle := filepath.Clean(filepath.Join(filepath.Dir(*frontend), "..", ".."))
			cmd := exec.Command("/usr/bin/open", "-n", bundle, "--args", "--gopurr-home", *home)
			if err := cmd.Start(); err == nil {
				_ = cmd.Process.Release()
				return
			} else {
				log.Printf("lightweight: open frontend failed, falling back to exec: %v", err)
			}
		}
		nativeRelaunch(*frontend, *home)
	}
	show := func() {
		if detached.Load() {
			// No frontend process is polling events; relaunch it and let the
			// new process attach to this backend and show its own window.
			if frontendSpawned.CompareAndSwap(false, true) {
				log.Printf("lightweight: relaunching frontend")
				go spawnFrontendForShow()
			}
			return
		}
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
	var requestStop func()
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
	stopInstance, err := instance.Listen(*home, activate)
	if err != nil {
		return err
	}
	defer stopInstance()
	a.SetPrefsHook(func(p app.Prefs) {
		app.ConfigureLanguages(p)
		events.Add("prefs", p)
	})
	var quitOnce sync.Once
	stopped := make(chan struct{})
	stop := func() {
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
					if relaunch {
						nativeRelaunch(*frontend, *home)
					}
					stop()
				})
			}()
		})
	}
	// stopBackendTray is replaced below once the tray-menu model exists; the
	// shutdown path calls it through this variable.
	var stopBackendTray = func() {}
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
				stopBackendTray()
				_ = homeLock.Close()
				scheduleQuit()
			} else {
				events.Add("error", err.Error())
			}
			for _, waiter := range shutdownWaiters {
				waiter <- err
			}
			shutdownWaiters = nil
		})
	}
	requestStop = func() {
		go func() {
			done := make(chan error, 1)
			app.RunOnMain(func() { beginShutdown(done) })
			if err := <-done; err != nil {
				log.Printf("native quit canceled: %v", err)
				events.Add("error", err.Error())
				app.RunOnMain(show)
			}
		}()
	}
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
	// Backend-owned tray for lightweight mode. The frontend hosts the tray
	// while it lives; after detach this process takes over the same menu so
	// the proxy entry point (and the Quit command inside it) survives the
	// frontend exiting. Unsupported platforms simply log and continue.
	var backendTrayMu sync.Mutex
	var backendTray *trayhost.Host
	stopBackendTray = func() {
		backendTrayMu.Lock()
		h := backendTray
		backendTray = nil
		backendTrayMu.Unlock()
		if h != nil {
			h.Stop()
		}
	}
	handleBackendTrayAction := func(action string) {
		switch action {
		case "show":
			app.RunOnMain(show)
		case "menu":
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				items, err := trayMenu.Snapshot(ctx)
				if err != nil {
					log.Printf("lightweight tray menu: %v", err)
					return
				}
				data, err := json.Marshal(items)
				if err != nil {
					return
				}
				backendTrayMu.Lock()
				h := backendTray
				backendTrayMu.Unlock()
				if h != nil {
					h.ShowMenu(string(data))
				}
			}()
		default:
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if _, err := trayMenu.Activate(ctx, action); err != nil {
					log.Printf("lightweight tray command %s: %v", action, err)
				}
			}()
		}
	}
	installBackendTray := func() {
		backendTrayMu.Lock()
		defer backendTrayMu.Unlock()
		if backendTray != nil {
			return
		}
		// The frontend executable lives in Contents/MacOS; the tray template
		// ships in Contents/Resources next to it.
		icon := filepath.Join(filepath.Dir(*frontend), "..", "Resources", "TrayTemplate.png")
		h, err := trayhost.Start(icon, handleBackendTrayAction)
		if err != nil {
			log.Printf("lightweight tray unavailable: %v", err)
			return
		}
		backendTray = h
		log.Printf("lightweight: backend tray installed")
	}
	// Global hotkeys are registered by the backend itself on macOS (Carbon on
	// the main loop), so bindings work in lightweight mode too. Registration
	// waits for the loop that WaitMainLoop is about to run.
	if runtime.GOOS == "darwin" {
		go func() {
			<-trayhost.LoopReady()
			a.ConfigureShortcuts(hotkeys.New(), show)
		}()
	}
	var server *nativehost.Server
	defer func() {
		if server != nil {
			_ = server.Close()
			_ = nativehost.CleanupSession(*socket, *tokenFile, token)
		}
	}()
	a.StartBackground()
	var listenErr error
	server, listenErr = nativehost.Listen(*socket, token, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if a.ShuttingDown() && method != "host.ping" && method != "host.events" && method != "host.shutdown" {
			return nil, errors.New("desktop application is shutting down")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch method {
		case "host.tray.menu":
			return trayMenu.Snapshot(ctx)
		case "host.tray.activate":
			var p struct {
				Command string `json:"command"`
			}
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, err
			}
			return trayMenu.Activate(ctx, p.Command)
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
				return nil, err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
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
			if err := shutdown(ctx); err != nil {
				return nil, err
			}
			scheduleQuit()
			return map[string]bool{"ok": true}, nil
		case "host.detach":
			// The frontend is about to exit (lightweight mode). Keep this
			// backend, its proxy state and resident services running: stop
			// parent supervision, take over the tray, and return heap pages
			// before the frontend disappears.
			detached.Store(true)
			installBackendTray()
			debug.FreeOSMemory()
			log.Printf("lightweight: frontend detached, backend resident")
			return map[string]bool{"detached": true}, nil
		case "host.attached":
			var p struct {
				PID int `json:"pid"`
			}
			if err := json.Unmarshal(params, &p); err != nil || p.PID <= 1 {
				return nil, errors.New("a frontend pid is required")
			}
			if owner := attachedOwner.Load(); owner != 0 && owner != int32(p.PID) && nativePIDAlive(int(owner)) {
				return nil, errors.New("another frontend process owns this backend")
			}
			attachedOwner.Store(int32(p.PID))
			supervisionPID.Store(int32(p.PID))
			detached.Store(false)
			frontendSpawned.Store(false)
			stopBackendTray()
			log.Printf("lightweight: frontend attached pid=%d", p.PID)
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
			return a.NativeCall(ctx, method, params)
		}
	})
	if listenErr != nil {
		return listenErr
	}
	// Record this session so a frontend relaunched after lightweight exit can
	// reattach here instead of spawning a second backend for the same home.
	if err := nativehost.WriteSession(*home, nativehost.Session{
		Socket: *socket, Token: token, BackendPID: os.Getpid(), FrontendPID: *parent, Version: buildinfo.Version,
	}); err != nil {
		log.Printf("lightweight session record: %v", err)
	} else {
		defer nativehost.RemoveSession(*home, os.Getpid())
	}
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if detached.Load() {
				continue
			}
			if pid := supervisionPID.Load(); pid <= 1 || !nativePIDAlive(int(pid)) {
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
	// the backend tray and Carbon hotkeys need; elsewhere it waits for stop.
	trayhost.WaitMainLoop(stopped)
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
		extensions = []string{"app", "exe"}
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
