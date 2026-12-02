//go:build darwin

package sysproxy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"gopurr/internal/localize"
)

const helperFlag = "--sysproxy-helper"

type helperRequest struct {
	Operation    string
	Port         int
	Previous     *State
	HandoffUntil int64 `json:",omitempty"`
}

type helperResponse struct {
	Error string
}

// The helper dials a private socket owned by the UI. Both ends verify the
// peer's kernel credentials; it accepts only typed proxy operations, never
// shell commands, paths to executables, or arbitrary network services.
type helperController struct {
	mu          sync.Mutex
	conn        net.Conn
	input       *bufio.Scanner
	open        func() (net.Conn, error)
	serviceOpen func() (net.Conn, error)
	// direct holds the changes when macOS lets the signed-in administrator
	// write them without an authorization prompt.
	direct         *proxyLeases
	journal        string
	watcherStarted bool
	watch          func(string) error
	observe        func() (State, error)
	command        commandRunner
}

func (c *helperController) commandRunner() commandRunner {
	if c.command != nil {
		return c.command
	}
	return run
}

func NewController() Controller { return &helperController{open: startProxyHelper} }

func NewControllerAt(journal string) Controller {
	c := &helperController{open: startProxyHelper, journal: journal}
	if journal != "" {
		dir := filepath.Dir(journal)
		c.serviceOpen = func() (net.Conn, error) { return connectProxyService(dir) }
	}
	return c
}

func (c *helperController) loadDirect() error {
	if c.direct != nil {
		return nil
	}
	var err error
	c.direct, err = loadLeases(c.journal, c.commandRunner())
	return err
}

func (c *helperController) Enable(port int, previous *State) error {
	if err := validateProxy("127.0.0.1", port); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	unlock, lockErr := lockJournal(c.journal)
	if lockErr != nil {
		return lockErr
	}
	defer unlock()
	// An installed service already holds the user's authorization. Reuse its
	// narrowly scoped proxy broker across app launches instead of elevating a
	// second helper. Ordinary proxy-only installs retain the direct path.
	if c.conn == nil && c.direct == nil && c.serviceOpen != nil {
		if conn, err := c.serviceOpen(); err == nil {
			c.conn, c.input = conn, helperScanner(conn)
		} else if !errors.Is(err, errServiceUnavailable) {
			return err
		}
	}
	if c.conn == nil {
		// Most macOS versions allow an administrator to change these settings
		// directly. Asking for the password only when that is refused keeps a
		// restart with the proxy already enabled silent.
		if c.direct == nil {
			if err := c.loadDirect(); err != nil {
				return err
			}
		}
		if c.journal != "" && !c.watcherStarted {
			watch := c.watch
			if watch == nil {
				watch = startLeaseWatcher
			}
			if err := watch(c.journal); err != nil {
				return err
			}
			c.watcherStarted = true
		}
		if err := c.direct.enable(port, previous); err == nil {
			return nil
		} else if len(c.direct.services) != 0 {
			// Keep a failed partial restore retryable; never discard its lease.
			return err
		}
		c.direct = nil
		conn, err := c.open()
		if err != nil {
			return err
		}
		c.conn, c.input = conn, helperScanner(conn)
	}
	return c.request(helperRequest{Operation: "enable", Port: port, Previous: previous})
}

func (c *helperController) Restore(port int, previous *State) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	unlock, lockErr := lockJournal(c.journal)
	if lockErr != nil {
		return lockErr
	}
	defer unlock()
	if c.conn != nil {
		return c.request(helperRequest{Operation: "restore"})
	}
	if c.journal != "" {
		if err := c.loadDirect(); err != nil {
			return err
		}
	}
	if c.direct != nil && len(c.direct.services) != 0 {
		err := c.direct.restore()
		if len(c.direct.services) == 0 {
			c.direct = nil
		}
		return err
	}
	// The helper only lives for one application session, so a proxy left over
	// from an earlier run has no session to restore it. The signed-in
	// administrator can still change these settings without a password, which
	// keeps quitting from deadlocking on a missing authorization.
	observe := c.observe
	if observe == nil {
		observe = Current
	}
	current, err := observe()
	if err != nil {
		return err
	}
	if !current.Enabled || (port > 0 && (current.Server != "127.0.0.1" || current.Port != port)) {
		return nil
	}
	return restoreDirect(run, current.Service, previous)
}

// restoreDirect writes the pre-Gopurr proxy settings back through
// networksetup. It never opens a helper, so it cannot prompt for a password.
func restoreDirect(command commandRunner, service string, previous *State) error {
	if previous != nil && previous.Enabled && previous.Server != "" && previous.Port > 0 {
		if err := validateProxy(previous.Server, previous.Port); err != nil {
			return err
		}
		for _, protocol := range proxyProtocols {
			if _, err := command("networksetup", "-set"+protocol+"proxy", service, previous.Server, strconv.Itoa(previous.Port)); err != nil {
				return err
			}
		}
		return nil
	}
	for _, protocol := range proxyProtocols {
		if _, err := command("networksetup", "-set"+protocol+"proxystate", service, "off"); err != nil {
			return err
		}
	}
	return nil
}

func (c *helperController) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil && (c.direct == nil || len(c.direct.services) == 0) && c.journal != "" {
		if _, err := os.Stat(c.journal); errors.Is(err, os.ErrNotExist) {
			return nil // no changes to restore, even if the data folder vanished
		}
	}
	unlock, lockErr := lockJournal(c.journal)
	if lockErr != nil {
		return lockErr
	}
	defer unlock()
	if c.conn == nil {
		if c.journal != "" {
			if err := c.loadDirect(); err != nil {
				return err
			}
		}
		if c.direct == nil {
			return nil
		}
		err := c.direct.restore()
		if len(c.direct.services) == 0 {
			c.direct = nil
		}
		return err
	}
	if err := c.request(helperRequest{Operation: "restore"}); err != nil {
		return err
	}
	err := c.conn.Close()
	c.conn, c.input = nil, nil
	return err
}

func (c *helperController) Handoff(until time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	unlock, lockErr := lockJournal(c.journal)
	if lockErr != nil {
		return lockErr
	}
	defer unlock()
	if c.conn != nil {
		if err := c.request(helperRequest{Operation: "handoff", HandoffUntil: until.Unix()}); err != nil {
			return err
		}
		c.disconnect()
		return nil
	}
	if c.direct != nil && len(c.direct.services) > 0 && c.journal != "" {
		c.direct.handoffUntil = until.Unix()
		if err := c.direct.persist(); err != nil {
			c.direct.handoffUntil = 0
			return err
		}
		c.direct = nil
		return nil
	}
	return ErrHandoffUnsupported
}

func (c *helperController) Adopt(port int) (bool, error) {
	if port < 1 || port > 65535 {
		return false, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	unlock, lockErr := lockJournal(c.journal)
	if lockErr != nil {
		return false, lockErr
	}
	defer unlock()
	if c.conn != nil {
		return true, nil
	}
	if c.direct == nil && c.serviceOpen != nil {
		if conn, err := c.serviceOpen(); err == nil {
			c.conn, c.input = conn, helperScanner(conn)
			if err := c.request(helperRequest{Operation: "adopt", Port: port}); err == nil {
				return true, nil
			}
			if c.conn != nil {
				c.disconnect()
			}
			return false, nil
		} else if !errors.Is(err, errServiceUnavailable) {
			return false, err
		}
	}
	if c.journal == "" {
		return false, nil
	}
	leases, err := loadLeases(c.journal, c.commandRunner())
	if err != nil {
		return false, err
	}
	if len(leases.services) == 0 || leases.handoffUntil <= 0 || !leases.ownsPort(port) {
		return false, nil
	}
	observe := c.observe
	if observe == nil {
		observe = Current
	}
	current, err := observe()
	if err != nil || !current.OwnedBy(port) {
		return false, nil
	}
	if !c.watcherStarted {
		watch := c.watch
		if watch == nil {
			watch = startLeaseWatcher
		}
		if err := watch(c.journal); err != nil {
			return false, err
		}
		c.watcherStarted = true
	}
	leases.owner = os.Getpid()
	leases.handoffUntil = 0
	if err := leases.persist(); err != nil {
		return false, err
	}
	c.direct = leases
	return true, nil
}

func (c *helperController) request(request helperRequest) error {
	_ = c.conn.SetDeadline(time.Now().Add(10 * time.Second))
	if err := json.NewEncoder(c.conn).Encode(request); err != nil {
		c.disconnect()
		return fmt.Errorf(localize.Text("系统代理助手连接中断: %w"), err)
	}
	if !c.input.Scan() {
		err := errors.Join(io.EOF, c.input.Err())
		c.disconnect()
		return fmt.Errorf(localize.Text("系统代理助手未响应: %w"), err)
	}
	var response helperResponse
	if err := json.Unmarshal(c.input.Bytes(), &response); err != nil {
		c.disconnect()
		return err
	}
	if response.Error != "" {
		return errors.New(response.Error)
	}
	return nil
}

func (c *helperController) disconnect() {
	_ = c.conn.Close()
	c.conn, c.input = nil, nil
}

func helperScanner(reader io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 1024), 16*1024)
	return scanner
}

func startProxyHelper() (net.Conn, error) {
	dir, err := os.MkdirTemp("/tmp", "gopurr-proxy-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "helper.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	defer listener.Close()
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	command := fmt.Sprintf("%s %s --socket %s --parent %d >/dev/null 2>&1 &",
		shellQuote(executable), helperFlag, shellQuote(path), os.Getpid())
	// Only starting the session is interactive. The helper retains root until
	// the UI disconnects, regardless of Authorization Services' cache expiry.
	apple := "do shell script " + strconv.Quote(command) + " with administrator privileges"
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "osascript", "-e", apple)
	output, err := cmd.CombinedOutput()
	if err != nil {
		if strings.Contains(strings.ToLower(string(output)), "cancel") || strings.Contains(string(output), "-128") {
			return nil, errors.New(localize.Text("已取消授权"))
		}
		return nil, fmt.Errorf(localize.Text("启动系统代理助手失败: %s: %w"), strings.TrimSpace(string(output)), err)
	}
	_ = listener.SetDeadline(time.Now().Add(5 * time.Second))
	conn, err := listener.AcceptUnix()
	if err != nil {
		return nil, fmt.Errorf(localize.Text("系统代理助手未连接: %w"), err)
	}
	if err := checkHelperPeer(conn, 0, 0); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func checkHelperPeer(conn *net.UnixConn, wantUID, wantPID int) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var peerErr error
	if err := raw.Control(func(fd uintptr) {
		credential, err := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if err != nil {
			peerErr = err
			return
		}
		if wantUID >= 0 && credential.Uid != uint32(wantUID) {
			peerErr = errors.New(localize.Text("系统代理助手身份验证失败"))
			return
		}
		if wantPID > 0 {
			pid, err := unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
			if err != nil || pid != wantPID {
				peerErr = errors.New(localize.Text("系统代理助手的应用进程不匹配"))
			}
		}
	}); err != nil {
		return err
	}
	return peerErr
}

// HandleCommand runs before AppKit or user configuration is initialized.
func HandleCommand(args []string) (bool, error) {
	if len(args) > 0 && args[0] == watcherFlag {
		return true, runLeaseWatcher(args[1:])
	}
	if len(args) == 0 || args[0] != helperFlag {
		return false, nil
	}
	fs := flag.NewFlagSet("sysproxy-helper", flag.ContinueOnError)
	path := fs.String("socket", "", "private application socket")
	parent := fs.Int("parent", 0, "application pid")
	if err := fs.Parse(args[1:]); err != nil {
		return true, err
	}
	if os.Geteuid() != 0 || *parent <= 1 || !filepath.IsAbs(*path) || fs.NArg() != 0 {
		return true, errors.New(localize.Text("系统代理助手需要管理员权限和有效的应用连接"))
	}
	conn, err := net.DialTimeout("unix", *path, 5*time.Second)
	if err != nil {
		return true, err
	}
	defer conn.Close()
	if err := checkHelperPeer(conn.(*net.UnixConn), -1, *parent); err != nil {
		return true, err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			conn.Close()
		case <-done:
		}
	}()
	return true, serveProxyHelper(conn, privilegedCommand)
}

func privilegedCommand(name string, args ...string) (string, error) {
	// Never search a user-controlled PATH in the elevated process.
	switch name {
	case "networksetup":
		return run("/usr/sbin/networksetup", args...)
	case "route":
		return run("/sbin/route", args...)
	default:
		return "", errors.New(localize.Text("不支持的系统代理命令"))
	}
}

func serveProxyHelper(conn net.Conn, command commandRunner) (result error) {
	leases := proxyLeases{command: command, services: make(map[string]*proxyLease)}
	return serveProxySession(conn, &leases)
}

func serveProxySession(conn net.Conn, leases *proxyLeases) error {
	_, err := serveProxySessionWithHandoff(conn, leases, false, time.Now)
	return err
}

func serveProxySessionWithHandoff(conn net.Conn, leases *proxyLeases, allowHandoff bool, now func() time.Time) (handedOff bool, result error) {
	if now == nil {
		now = time.Now
	}
	// EOF also covers crashes and force-quit: restore without involving AppKit
	// or asking a user who may no longer have an application window.
	defer func() {
		if !handedOff {
			result = errors.Join(result, leases.restore())
		}
	}()
	input := helperScanner(conn)
	for input.Scan() {
		var request helperRequest
		err := json.Unmarshal(input.Bytes(), &request)
		finishHandoff := false
		if err == nil {
			switch request.Operation {
			case "enable":
				err = leases.enable(request.Port, request.Previous)
			case "restore":
				err = leases.restore()
			case "handoff":
				if !allowHandoff {
					err = errors.New(localize.Text("不支持的系统代理操作"))
				} else if request.HandoffUntil <= now().Unix() || len(leases.services) == 0 {
					err = errors.New(localize.Text("系统代理移交参数无效"))
				} else {
					leases.handoffUntil = request.HandoffUntil
					if err = leases.persist(); err == nil {
						finishHandoff = true
					}
				}
			case "adopt":
				if !allowHandoff {
					err = errors.New(localize.Text("不支持的系统代理操作"))
				} else if len(leases.services) == 0 || leases.handoffUntil == 0 || !leases.ownsPort(request.Port) || now().Unix() >= leases.handoffUntil {
					err = errors.New("no active proxy handoff")
				} else {
					leases.handoffUntil = 0
					err = leases.persist()
				}
			default:
				err = errors.New(localize.Text("不支持的系统代理操作"))
			}
		}
		response := helperResponse{}
		if err != nil {
			response.Error = err.Error()
		}
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if writeErr := json.NewEncoder(conn).Encode(response); writeErr != nil {
			return false, writeErr
		}
		if finishHandoff {
			handedOff = true
			return true, nil
		}
	}
	return false, input.Err()
}
