package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"gopurr/internal/buildinfo"
	"gopurr/internal/clock"
	"gopurr/internal/configyaml"
	"gopurr/internal/controllerconfig"
	"gopurr/internal/geodata"
	"gopurr/internal/process"
	"gopurr/internal/securefs"

	"go.yaml.in/yaml/v3"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub"
	"github.com/metacubex/mihomo/hub/executor"
)

// DaemonOptions describe a kernel that owns itself: a process that runs one
// config, exposes the standard controller on a unix socket, and exits on
// SIGTERM.
type DaemonOptions struct {
	ConfigPath string // the YAML the app prepared
	Socket     string // unix socket for the mihomo controller
	Secret     string // bearer token for that controller
	SecretFile string // ...or read it from here (keeps it out of a plist)
	ParentPID  int    // exit when this process goes away
	Home       string // geoip/cache/providers live here
	StatusPath string // written once ready, read by the app
}

// DaemonStatus is what the app needs to know about a running daemon.
type DaemonStatus struct {
	SecurityVersion   int    `json:"securityVersion"`
	ControllerVersion int    `json:"controllerVersion"`
	Version           string `json:"version,omitempty"`
	PID               int    `json:"pid"`
	UID               int    `json:"uid"`
	Socket            string `json:"socket"`
	Home              string `json:"home"`
}

// SecurityVersion must bump when an installed privileged daemon is no longer
// safe to keep running (trust boundary, secret handling, etc.). A mismatch
// forces ServiceNeedsUpdate / reinstall even if marketing Version matches.
const SecurityVersion = 1

// ControllerVersion must bump when the UI needs controller endpoints absent
// from an older installed service. Mismatch forces reinstall; marketing
// Version skew alone does not (see kernel.ServiceVersionSkew).
const ControllerVersion = 3

// RunDaemon is the privileged side of the app. It is the same kernel code as
// before, just owned by a process that can legally create TUN devices.
// applyDaemonMemoryLimit bounds the kernel heap so a days-long core returns
// churned pages instead of holding its high-water footprint. The limit is
// soft and can be tuned or disabled with GOPURR_CORE_MEM_LIMIT_MB=0.
func applyDaemonMemoryLimit() {
	mb := 192
	if v := strings.TrimSpace(os.Getenv("GOPURR_CORE_MEM_LIMIT_MB")); v != "" {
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

func RunDaemon(opts DaemonOptions) error {
	applyDaemonMemoryLimit()
	// mihomo resolves a relative socket path against the home directory, which
	// is never what the caller meant.
	if abs, err := filepath.Abs(opts.Socket); err == nil {
		opts.Socket = abs
	}
	if opts.Home != "" {
		home, err := filepath.Abs(opts.Home)
		if err != nil {
			return err
		}
		opts.Home = home
		if err := os.MkdirAll(home, 0o755); err != nil {
			return err
		}
		C.SetHomeDir(home)
	}
	if err := geodata.Ensure(C.Path.HomeDir()); err != nil {
		return fmt.Errorf("准备规则数据库: %w", err)
	}

	raw, err := os.ReadFile(opts.ConfigPath)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("配置不是合法 YAML: %w", err)
	}
	if doc == nil {
		doc = map[string]any{}
	}

	backendDir, err := privateControllerDir()
	if err != nil {
		return err
	}
	defer os.RemoveAll(backendDir)
	if err := securefs.PrivateDir(backendDir); err != nil {
		return err
	}
	backend := filepath.Join(backendDir, "c.sock")
	controllerconfig.Strip(doc)
	geodata.Defaults(doc)
	doc["external-controller-unix"] = backend

	secret := opts.Secret
	if secret == "" && opts.SecretFile != "" {
		b, err := os.ReadFile(opts.SecretFile)
		if err != nil {
			return fmt.Errorf("读取 secret: %w", err)
		}
		secret = strings.TrimSpace(string(b))
	}
	if secret == "" {
		return errors.New("没有 controller secret")
	}
	doc["secret"] = secret

	merged, err := configyaml.Marshal(raw, doc)
	if err != nil {
		return err
	}

	if err := hub.Parse(merged); err != nil {
		return err
	}
	defer executor.Shutdown()
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := net.DialTimeout("unix", backend, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("内核控制接口未就绪: %w", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	geo := newGeoUpdater(C.Path.HomeDir())
	geo.configDigest = ConfigDigest(raw)
	restartRequested := make(chan struct{}, 1)
	var restart []func()
	if process.UID() == 0 && opts.ParentPID == 0 {
		restart = append(restart, func() {
			select {
			case restartRequested <- struct{}{}:
			default:
			}
		})
	}
	controller, err := serveController(opts.Socket, backend, secret, geo, restart...)
	if err != nil {
		return err
	}
	defer controller.Close()

	// Probe only hits the controller. Mixed-port (TCP+UDP) can still be absent
	// when UDP bind fails and mihomo closes the TCP listener — wait for the
	// traffic path before advertising ready via core.json / IsRoot.
	// mixed-port disabled or 0 skips this wait (no hang).
	if port := mixedPortFromDoc(doc); port > 0 {
		addr := net.JoinHostPort("127.0.0.1", fmt.Sprint(port))
		if err := waitLocalTCP(addr, 10*time.Second); err != nil {
			return fmt.Errorf("混合端口未就绪 (%s): %w", addr, err)
		}
		if err := ProbeMixed(context.Background(), port); err != nil {
			return err
		}
	}

	if opts.StatusPath != "" {
		status := DaemonStatus{SecurityVersion: SecurityVersion, ControllerVersion: ControllerVersion, Version: buildinfo.Version, PID: os.Getpid(), UID: process.UID(), Socket: opts.Socket, Home: opts.Home}
		if b, err := json.Marshal(status); err == nil {
			if err := securefs.WriteFile(opts.StatusPath, b, 0o644); err != nil {
				return err
			}
		}
	}

	sig := make(chan os.Signal, 1)
	stopSignals, err := process.NotifyStop(sig)
	if err != nil {
		return err
	}
	defer stopSignals()
	ctx, cancel := context.WithCancel(context.Background())
	geoDone := make(chan struct{})
	go func() {
		defer close(geoDone)
		geo.run(ctx)
	}()
	defer func() {
		cancel()
		<-geoDone
	}()
	done := make(chan struct{})
	defer close(done)

	// The controller publishes its socket as a symlink into a private
	// temporary directory. If system cleanup removes that directory, the
	// symlink dangles: every client fails while this process still looks
	// healthy to launchd. Exit so launchd (KeepAlive) or the app's watchdog
	// starts a clean copy with fresh sockets.
	go watchControllerSockets(done, sig, controller, backend)

	if opts.ParentPID > 0 {
		// A daemon spawned by the app must not outlive it, even if the app
		// crashes and never gets to send SIGTERM.
		go func() {
			for {
				time.Sleep(2 * time.Second)
				select {
				case <-done:
					return
				default:
				}
				if !process.Alive(opts.ParentPID) {
					select {
					case sig <- os.Interrupt:
					default:
					}
					return
				}
			}
		}()
	}

	select {
	case <-sig:
	case <-restartRequested:
	}

	if opts.StatusPath != "" {
		_ = os.Remove(opts.StatusPath)
	}
	return nil
}

// watchControllerSockets restarts the daemon when its published sockets stop
// resolving. A daemon that cannot be reached must not keep a TUN device, the
// mixed port and launchd's idea of a healthy process while the UI shows
// "core stopped".
//
// The interval is a variable so tests do not wait seconds for the first check.
var controllerWatchInterval = 5 * time.Second

func watchControllerSockets(done <-chan struct{}, stop chan<- os.Signal, controller *controllerServer, backend string) {
	// A config reload recreates mihomo's unix controller and unlinks its path
	// for a moment, so only a failure that survives two checks proves loss.
	misses := 0
	for {
		// Sleep to the next interval boundary (aligned across processes)
		// rather than ticking from this goroutine's start phase.
		timer := time.NewTimer(clock.Delay(controllerWatchInterval))
		select {
		case <-done:
			timer.Stop()
			return
		case <-timer.C:
		}
		reason := ""
		if _, err := os.Stat(backend); err != nil {
			reason = "private controller socket disappeared"
		} else if !controller.Intact() {
			reason = "published controller socket no longer resolves"
		}
		if reason == "" {
			misses = 0
			continue
		}
		misses++
		if misses < 2 {
			continue
		}
		log.Printf("gopurr: %s; restarting kernel", reason)
		select {
		case stop <- os.Interrupt:
		default:
		}
		return
	}
}

func mixedPortFromDoc(doc map[string]any) int {
	if doc == nil {
		return 0
	}
	switch v := doc["mixed-port"].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case uint64:
		return int(v)
	case float64:
		return int(v)
	case string:
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(v), "%d", &n); err == nil {
			return n
		}
		return 0
	default:
		return 0
	}
}

// waitLocalTCP polls until addr accepts TCP connections or timeout.
// timeout <= 0 returns immediately with a clear error (callers pass a positive budget).
func waitLocalTCP(addr string, timeout time.Duration) error {
	if timeout <= 0 {
		return fmt.Errorf("wait for %s: non-positive timeout", addr)
	}
	deadline := time.Now().Add(timeout)
	var last error
	for {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			return nil
		}
		last = err
		if time.Now().After(deadline) {
			if last != nil {
				return fmt.Errorf("timeout after %s waiting for %s: %w", timeout, addr, last)
			}
			return fmt.Errorf("timeout after %s waiting for %s", timeout, addr)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
