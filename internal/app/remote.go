package app

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopurr/internal/mesh"
	"gopurr/internal/remote"
)

var remoteBindOptions = []string{"0.0.0.0", "127.0.0.1"}

func remoteBindValue(idx int) string {
	if idx >= 0 && idx < len(remoteBindOptions) {
		return remoteBindOptions[idx]
	}
	return remote.DefaultBind
}

func remoteBindIndex(bind string) int {
	switch strings.TrimSpace(bind) {
	case "127.0.0.1", "localhost", "::1":
		return 1
	default:
		return 0
	}
}

type remoteSettingsState struct {
	remoteCfg    remote.Config
	remoteBase   remote.Config
	remotePath   string
	remoteServer *remote.Server
	remoteMu     sync.Mutex

	remoteEnabled      bool
	remoteBindIdx      int
	remotePortDraft    string
	remoteToken        string
	remoteTrustProxy   bool
	remoteBusy         bool
	remoteError        string
	remoteStatus       string
}

func (a *App) loadRemoteSettings() {
	if a.remotePath == "" {
		return
	}
	cfg, err := remote.LoadConfig(a.remotePath)
	if err != nil {
		a.remoteError = tr("读取远程访问设置失败：") + err.Error()
	}
	cfg = cfg.Normalize()
	a.remoteCfg, a.remoteBase = cfg, cfg
	a.remoteEnabled = cfg.Enabled
	a.remoteBindIdx = remoteBindIndex(cfg.Bind)
	a.remotePortDraft = strconv.Itoa(cfg.Port)
	a.remoteToken = cfg.Token
	a.remoteTrustProxy = cfg.TrustProxy
}

func (a *App) remoteConfigSnapshot() remote.Config {
	a.remoteMu.Lock()
	defer a.remoteMu.Unlock()
	return a.remoteCfg
}

func (a *App) remoteServerSnapshot() *remote.Server {
	a.remoteMu.Lock()
	defer a.remoteMu.Unlock()
	return a.remoteServer
}

func (a *App) remoteDraft() (remote.Config, error) {
	port, err := strconv.Atoi(strings.TrimSpace(a.remotePortDraft))
	if err != nil || port < 1 || port > 65535 {
		return remote.Config{}, fmt.Errorf("%s", tr("远程访问端口须为 1–65535 的整数"))
	}
	bind := remoteBindValue(a.remoteBindIdx)
	if err := remote.ValidateBind(bind); err != nil {
		return remote.Config{}, fmt.Errorf("%s", tr("监听地址须为 IP 地址"))
	}
	if port == a.mixedPort() {
		return remote.Config{}, fmt.Errorf("%s", tr("远程访问端口不能与混合代理端口相同"))
	}
	cfg := remote.Config{Enabled: a.remoteEnabled, Bind: bind, Port: port, Token: a.remoteToken, TrustProxy: a.remoteTrustProxy}.Normalize()
	if err := cfg.Validate(); err != nil {
		return remote.Config{}, fmt.Errorf("%s", tr("远程访问设置无效"))
	}
	return cfg, nil
}

func (a *App) remoteSettingsDirty() bool {
	if a.remoteEnabled != a.remoteBase.Enabled {
		return true
	}
	if a.remoteTrustProxy != a.remoteBase.TrustProxy {
		return true
	}
	if !a.remoteEnabled {
		return false
	}
	if remoteBindValue(a.remoteBindIdx) != a.remoteBase.Bind {
		return true
	}
	port, err := strconv.Atoi(strings.TrimSpace(a.remotePortDraft))
	return err != nil || port != a.remoteBase.Port
}

func (a *App) requestRemoteSettings() {
	if a.remoteBusy || a.remotePath == "" || a.ShuttingDown() {
		return
	}
	cfg, err := a.remoteDraft()
	if err != nil {
		a.remoteError = err.Error()
		a.invalidate()
		return
	}
	if cfg.Enabled && cfg.Token == "" {
		if err := cfg.EnsureToken(); err != nil {
			a.remoteError = tr("无法生成访问令牌：") + err.Error()
			a.invalidate()
			return
		}
	}
	a.remoteBusy, a.remoteError, a.remoteStatus = true, "", ""
	a.invalidate()
	oldCfg := a.remoteConfigSnapshot()
	oldServer := a.remoteServerSnapshot()
	path := a.remotePath
	go func() {
		if oldServer != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = oldServer.Stop(ctx)
			cancel()
		}
		var srv *remote.Server
		if cfg.Enabled {
			srv = remote.New(cfg, webHost{a})
			srv.ErrorHandler = a.remoteRuntimeError
			if err := srv.Start(); err != nil {
				restored := a.restartRemote(oldCfg, oldServer != nil)
				a.finishRemoteChange(restored, oldCfg, fmt.Errorf(tr("远程访问服务启动失败：%w"), err))
				return
			}
		}
		if err := cfg.Save(path); err != nil {
			if srv != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = srv.Stop(ctx)
				cancel()
			}
			restored := a.restartRemote(oldCfg, oldServer != nil)
			a.finishRemoteChange(restored, oldCfg, fmt.Errorf(tr("无法保存远程访问设置：%w"), err))
			return
		}
		a.finishRemoteChange(srv, cfg, nil)
	}()
}

// restartRemote puts the previous listener back when a new configuration fails
// to bind or save. Returning nil is fine: the caller reports the failure.
func (a *App) restartRemote(cfg remote.Config, hadServer bool) *remote.Server {
	if !cfg.Enabled || !hadServer {
		return nil
	}
	srv := remote.New(cfg, webHost{a})
	srv.ErrorHandler = a.remoteRuntimeError
	if err := srv.Start(); err != nil {
		return nil
	}
	return srv
}

func (a *App) finishRemoteChange(srv *remote.Server, base remote.Config, err error) {
	runOnMain(func() {
		if err != nil {
			a.remoteBusy = false
			a.remoteError = err.Error()
			a.remoteStatus = ""
			a.remoteMu.Lock()
			a.remoteServer = srv
			a.remoteMu.Unlock()
			a.invalidate()
			return
		}
		a.remoteMu.Lock()
		a.remoteServer = srv
		a.remoteCfg = base
		a.remoteMu.Unlock()
		a.remoteBase = base
		a.remoteEnabled = base.Enabled
		a.remoteBindIdx = remoteBindIndex(base.Bind)
		a.remotePortDraft = strconv.Itoa(base.Port)
		a.remoteToken = base.Token
		a.remoteTrustProxy = base.TrustProxy
		a.remoteBusy = false
		a.remoteError = ""
		if base.Enabled {
			a.remoteStatus = tr("远程访问已开启")
		} else {
			a.remoteStatus = tr("远程访问已关闭")
		}
		a.invalidate()
	})
}

func (a *App) remoteRuntimeError(err error) {
	runOnMain(func() {
		a.remoteError = tr("远程访问服务异常退出：") + err.Error()
		a.invalidate()
	})
}

func (a *App) startRemoteAtBoot() {
	cfg := a.remoteConfigSnapshot()
	if !cfg.Enabled {
		return
	}
	runOnMain(func() { a.remoteBusy = true })
	var mixedPort int
	runOnMain(func() { mixedPort = a.mixedPort() })
	if cfg.Port == mixedPort {
		a.finishRemoteChange(nil, cfg, fmt.Errorf("%s", tr("远程访问端口不能与混合代理端口相同")))
		return
	}
	if cfg.Token == "" {
		if err := cfg.EnsureToken(); err != nil {
			a.finishRemoteChange(nil, cfg, fmt.Errorf(tr("无法生成访问令牌：%w"), err))
			return
		}
	}
	srv := remote.New(cfg, webHost{a})
	srv.ErrorHandler = a.remoteRuntimeError
	if err := srv.Start(); err != nil {
		a.finishRemoteChange(nil, cfg, fmt.Errorf(tr("远程访问服务启动失败：%w"), err))
		return
	}
	if err := cfg.Save(a.remotePath); err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Stop(ctx)
		cancel()
		a.finishRemoteChange(nil, cfg, fmt.Errorf(tr("无法保存远程访问设置：%w"), err))
		return
	}
	a.finishRemoteChange(srv, cfg, nil)
}

func (a *App) stopRemoteServer() {
	srv := a.remoteServerSnapshot()
	if srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Stop(ctx)
	a.remoteMu.Lock()
	a.remoteServer = nil
	a.remoteMu.Unlock()
}

func (a *App) regenerateRemoteToken() {
	if a.remoteBusy {
		return
	}
	token, err := remote.GenerateToken()
	if err != nil {
		a.remoteError = tr("无法生成访问令牌：") + err.Error()
		a.invalidate()
		return
	}
	a.remoteToken = token
	if a.remoteEnabled {
		a.requestRemoteSettings()
		return
	}
	cfg := a.remoteConfigSnapshot()
	cfg.Token = token
	go func() {
		err := cfg.Save(a.remotePath)
		runOnMain(func() {
			if err != nil {
				a.remoteError = tr("无法保存远程访问设置：") + err.Error()
			} else {
				a.remoteMu.Lock()
				a.remoteCfg = cfg
				a.remoteMu.Unlock()
				a.remoteBase.Token = token
				a.remoteStatus = tr("访问令牌已更新")
			}
			a.invalidate()
		})
	}()
}

func (a *App) remoteAccessURLs() []string {
	cfg := a.remoteConfigSnapshot()
	if !cfg.Enabled {
		return nil
	}
	urls := remote.AccessURLs(cfg)
	if len(urls) > 6 {
		urls = urls[:6]
	}
	if a.meshClient == nil {
		return urls
	}
	status := a.meshClient.Snapshot().Status
	if !status.Running {
		return urls
	}
	if ip := status.Self.IP(); ip != "" {
		u := "http://" + net.JoinHostPort(ip, strconv.Itoa(cfg.Port))
		if !slices.Contains(urls, u) {
			urls = append(urls, u)
		}
	}
	return urls
}

func (a *App) openRemotePortInMesh() {
	if a.meshClient == nil {
		a.remoteError = tr("当前版本没有内置组网")
		a.invalidate()
		return
	}
	snap := a.meshClient.Snapshot()
	if !snap.Status.Running {
		a.remoteError = tr("请先在组网页连接组网")
		a.invalidate()
		return
	}
	cfg := a.remoteConfigSnapshot()
	if !cfg.Enabled || cfg.Port < 1 {
		a.remoteError = tr("请先保存并开启远程访问")
		a.invalidate()
		return
	}
	if a.remoteServerSnapshot() == nil {
		a.remoteError = tr("远程访问服务尚未就绪")
		a.invalidate()
		return
	}
	services := append([]mesh.Service(nil), snap.Status.Services...)
	target := mesh.Service{Protocol: "tcp", Port: uint16(cfg.Port)}
	if !slices.Contains(services, target) {
		services = append(services, target)
	}
	if len(services) > 16 {
		a.remoteError = tr("组网服务端口最多 16 个")
		a.invalidate()
		return
	}
	a.meshClient.SetServices(mesh.FormatServices(services), true)
	a.remoteError = ""
	a.remoteStatus = tr("已请求在组网中开放端口；请确认组网状态")
	a.invalidate()
}

func (a *App) remoteSummary() string {
	if a.remoteBusy {
		return tr("正在应用…")
	}
	if a.remoteError != "" {
		return a.remoteError
	}
	if !a.remoteConfigSnapshot().Enabled {
		return tr("默认关闭；通过浏览器远程查看与调整")
	}
	port := a.remoteBase.Port
	if port == 0 {
		port = a.remoteConfigSnapshot().Port
	}
	if port == 0 {
		port = remote.DefaultPort
	}
	return fmt.Sprintf(tr("已开启 · 端口 %d"), port)
}
