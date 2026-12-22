package mesh

import "gopurr/internal/localize"

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/transport/shadowsocks/core"
	"github.com/metacubex/tailscale/client/local"
	"github.com/metacubex/tailscale/envknob"
	"github.com/metacubex/tailscale/ipn"
	"github.com/metacubex/tailscale/ipn/ipnstate"
	"github.com/metacubex/tailscale/tailcfg"
	"github.com/metacubex/tailscale/tsnet"
	"github.com/metacubex/tailscale/types/nettype"
	"gopurr/internal/securefs"
)

const controlURL = "https://controlplane.tailscale.com"

type accessPolicy struct {
	Services []Service
	Blocked  []string
}

// Embedded owns its node, authentication state, access gate and connections.
// It never discovers or executes an installed Tailscale application.
type Embedded struct {
	mu          sync.Mutex
	dir         string
	initErr     error
	policy      accessPolicy
	allow       bool   // never persisted; false before any network activity
	accessEpoch uint64 // invalidates pending grants whenever access is revoked
	clipAllow   bool
	clipDesired bool // survives Disconnect/reconnect until SetClipboardAccess(ctx, false)
	clipEpoch   uint64
	clipHandler func(peer Device, conn net.Conn)
	clipRevoke  func(deviceID string)
	clipConns   map[net.Conn]string
	node        *nodeSession
	visits      []Visit
	flows       map[*accessFlow]bool
	pending     chan struct{}
	// Gopurr's own proxy/control listeners may never be exposed as remote
	// services. The separately authenticated web console is the one explicit
	// exception: it is a browser-facing HTTP listener, never the kernel socket.
	reserved func(uint16) bool
}

type nodeSession struct {
	server   *tsnet.Server
	lc       *local.Client
	ctx      context.Context
	cancel   context.CancelFunc
	listener net.Listener
	password string
	peers    map[netip.Addr]bool
	routeIPs map[netip.Addr]bool // session-only guards, including temporarily unavailable peers
	devices  map[string]Device
	selfDev  Device
	running  bool
	self     map[netip.Addr]bool
	sockets  map[*trackedConn]bool
	packet   net.PacketConn
	cipher   core.Cipher
	dial     func(context.Context, string, string) (net.Conn, error)
}

type accessFlow struct {
	node          *nodeSession
	visit         Visit
	remote, local net.Conn
	cancel        context.CancelFunc
}

func NewEmbedded(dir string, reserved func(uint16) bool) *Embedded {
	b := &Embedded{dir: dir, flows: map[*accessFlow]bool{}, clipConns: map[net.Conn]string{}, pending: make(chan struct{}, 128), reserved: reserved}
	b.initErr = securefs.PrivateDir(dir)
	if b.initErr != nil {
		return b
	}
	path := filepath.Join(dir, "access.json")
	if err := securefs.PrivateFile(path); err == nil {
		info, statErr := os.Stat(path)
		if statErr != nil || info.Size() > 65536 {
			b.initErr = errors.New(localize.Text("组网访问设置无法读取"))
			return b
		}
		raw, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(raw, &b.policy) != nil {
			b.initErr = errors.New(localize.Text("组网访问设置损坏，访问保持关闭"))
			return b
		}
		validated, err := ParseServices(FormatServices(b.policy.Services))
		if err != nil || len(b.policy.Blocked) > 1000 {
			b.initErr = errors.New(localize.Text("组网访问设置无效，访问保持关闭"))
			return b
		}
		b.policy.Services = validated
	} else if !errors.Is(err, os.ErrNotExist) {
		b.initErr = err
	}
	return b
}

func (b *Embedded) Read(ctx context.Context) (Status, error) {
	b.mu.Lock()
	n := b.node
	s := Status{Installed: true, Official: true, State: "Stopped", ShieldsKnown: true, ShieldsUp: !b.allow,
		Services: slices.Clone(b.policy.Services), Blocked: slices.Clone(b.policy.Blocked)}
	initErr := b.initErr
	b.sessionRoutesLocked(n, &s)
	b.mu.Unlock()
	if initErr != nil {
		return s, initErr
	}
	if n == nil {
		return s, nil
	}
	rawStatus, err := n.lc.Status(ctx)
	if err != nil {
		b.mu.Lock()
		if b.node == n {
			n.peers = map[netip.Addr]bool{}
		}
		b.mu.Unlock()
		return s, errors.New(localize.Text("无法读取内置组网内核状态"))
	}
	s, peers, self, devices := statusFromIPN(s, rawStatus)
	var restoreClipboard bool
	b.mu.Lock()
	if b.node == n {
		if n.routeIPs == nil {
			n.routeIPs = map[netip.Addr]bool{}
		}
		for ip := range peers {
			if s.Running && TailnetIP(ip) {
				n.routeIPs[ip] = true
			}
		}
		if !s.Running {
			// Keep exact routes aimed at the authenticated bridge, but reject
			// new dials until the current network map is available again.
			peers = map[netip.Addr]bool{}
		}
		n.peers, n.self, n.devices, n.selfDev, n.running = peers, self, devices, s.Self, s.Running
		s.ShieldsUp = !b.allow
		b.sessionRoutesLocked(n, &s)
		restoreClipboard = s.Running && b.clipDesired && !b.clipAllow && b.initErr == nil
	}
	b.mu.Unlock()
	if restoreClipboard {
		b.restoreClipboardAccess(ctx, n)
	}
	return s, nil
}

func statusFromIPN(base Status, rawStatus *ipnstate.Status) (Status, map[netip.Addr]bool, map[netip.Addr]bool, map[string]Device) {
	s := base
	peers, self := map[netip.Addr]bool{}, map[netip.Addr]bool{}
	devices := map[string]Device{}
	if rawStatus == nil {
		return s, peers, self, devices
	}
	labels := peerLabels{
		tagged:    localize.Text("带标签的设备"),
		direct:    localize.Text("直连"),
		peerRelay: localize.Text("设备中继"),
		relay:     localize.Text("加密中继"),
	}
	s.State, s.Version, s.Running = rawStatus.BackendState, cleanText(rawStatus.Version), rawStatus.BackendState == "Running"
	s.Self, s.Health = deviceFromPeer(rawStatus.Self, rawStatus.User, labels), slices.Clone(rawStatus.Health)
	if rawStatus.CurrentTailnet != nil {
		s.Tailnet = cleanText(rawStatus.CurrentTailnet.Name)
	}
	if rawStatus.AuthURL != "" && ValidAuthURL(rawStatus.AuthURL) {
		s.AuthURL = rawStatus.AuthURL
	}
	if len(s.Self.IPs) > 0 {
		self = make(map[netip.Addr]bool, len(s.Self.IPs))
		for _, ip := range s.Self.IPs {
			self[ip] = true
		}
	}
	if len(rawStatus.Peer) > 0 {
		peers = make(map[netip.Addr]bool, len(rawStatus.Peer)*2)
		devices = make(map[string]Device, len(rawStatus.Peer))
		s.Peers = make([]Device, 0, len(rawStatus.Peer))
		for _, p := range rawStatus.Peer {
			if p == nil {
				continue
			}
			d := deviceFromPeer(p, rawStatus.User, labels)
			devices[d.ID] = d
			s.Peers = append(s.Peers, d)
			for _, ip := range d.IPs {
				peers[ip] = true
			}
		}
		if len(s.Peers) == 0 {
			s.Peers = nil
		} else {
			slices.SortFunc(s.Peers, func(a, b Device) int {
				if a.Online != b.Online {
					if a.Online {
						return -1
					}
					return 1
				}
				return strings.Compare(a.Name, b.Name)
			})
		}
	}
	return s, peers, self, devices
}

type peerLabels struct {
	tagged, direct, peerRelay, relay string
}

func deviceFromPeer(p *ipnstate.PeerStatus, users map[tailcfg.UserID]tailcfg.UserProfile, labels peerLabels) Device {
	if p == nil {
		return Device{}
	}
	var tags []string
	if p.Tags != nil && p.Tags.Len() > 0 {
		tags = p.Tags.AsSlice()
	}
	var owner, login string
	if len(tags) > 0 {
		owner = labels.tagged
	} else {
		u := users[p.UserID]
		owner = cleanText(u.DisplayName)
		login = cleanText(u.LoginName)
	}
	dnsName := strings.TrimSuffix(p.DNSName, ".")
	d := Device{
		ID:       string(p.ID),
		Name:     cleanText(p.HostName),
		DNSName:  cleanText(dnsName),
		OS:       cleanText(p.OS),
		Owner:    owner,
		Login:    login,
		IPs:      p.TailscaleIPs,
		Tags:     tags,
		Online:   p.Online,
		Active:   p.Active,
		LastSeen: p.LastSeen,
	}
	if d.Name == "" {
		d.Name = d.DNSName
	}
	if d.Name == "" {
		d.Name = d.IP()
	}
	if p.Active {
		switch {
		case p.CurAddr != "":
			d.Path = labels.direct
		case p.PeerRelay != "":
			d.Path = labels.peerRelay
		case p.Relay != "":
			d.Path = labels.relay
			if relay := cleanText(p.Relay); relay != "" {
				d.Path += " (" + relay + ")"
			}
		}
	}
	return d
}

// cleanText avoids clean's strings.Map and []rune allocations for already-safe
// printable ASCII strings while delegating all other inputs to clean.
func cleanText(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 256 && s[0] > ' ' && s[len(s)-1] > ' ' {
		asciiClean := true
		for i := 0; i < len(s); i++ {
			if s[i] < 0x20 || s[i] >= 0x7f {
				asciiClean = false
				break
			}
		}
		if asciiClean {
			return s
		}
	}
	return clean(s)
}

// Guards belong to the live node session, never to preferences or backups.
// Disconnect drops the session, restoring the application's ordinary routing.
func (b *Embedded) sessionRoutesLocked(n *nodeSession, s *Status) {
	if n == nil || b.node != n || n.listener == nil {
		return
	}
	s.ProxyAddress, s.ProxyPassword = n.listener.Addr().String(), n.password
	s.RouteIPs = make([]netip.Addr, 0, len(n.routeIPs))
	for ip := range n.routeIPs {
		s.RouteIPs = append(s.RouteIPs, ip)
	}
	slices.SortFunc(s.RouteIPs, func(a, b netip.Addr) int { return a.Compare(b) })
}

func (b *Embedded) Connect(ctx context.Context) (auth string, retErr error) {
	if err := b.Disconnect(ctx); err != nil {
		return "", err
	}
	b.mu.Lock()
	initErr := b.initErr
	b.mu.Unlock()
	if initErr != nil {
		return "", initErr
	}
	// Do not let ambient CLI credentials or debug flags enroll another identity,
	// select another control server, enable public serving or bypass safeguards.
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if value != "" && (strings.HasPrefix(key, "TS_") || strings.HasPrefix(key, "TSNET_")) && key != "TS_NO_LOGS_NO_SUPPORT" {
			return "", fmt.Errorf(localize.Text("请清除环境变量 %s 后连接内置组网"), clean(key))
		}
	}
	store, err := newPrivateStore(filepath.Join(b.dir, "identity.json"))
	if err != nil {
		return "", err
	}
	envknob.SetNoLogsNoSupport()
	host, _ := os.Hostname()
	nctx, cancel := context.WithCancel(context.Background())
	n := &nodeSession{ctx: nctx, cancel: cancel, peers: map[netip.Addr]bool{}, self: map[netip.Addr]bool{}, sockets: map[*trackedConn]bool{}}
	socketControl := func(network, address string, c syscall.RawConn) error {
		if hook := dialer.DefaultSocketHook; hook != nil {
			return hook(network, address, c)
		}
		return nil
	}
	n.server = &tsnet.Server{Dir: b.dir, Store: store, Hostname: clean(host) + "-gopurr", ControlURL: controlURL,
		// This userspace node has no system Tailscale interface to bypass.
		// Follow the system's working network (including Gopurr TUN) instead
		// of tsnet's default sockets bound to the physical interface, while
		// honoring Android's VpnService socket protection hook when set.
		SystemDialer:         (&net.Dialer{Control: socketControl}).DialContext,
		SystemPacketListener: (&net.ListenConfig{Control: socketControl}).ListenPacket,
		LookupHook: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
		Logf: func(string, ...any) {}, UserLogf: func(string, ...any) {}}
	n.server.RegisterFallbackTCPHandler(func(src, dst netip.AddrPort) (func(net.Conn), bool) {
		if dst.Port() == ClipboardPort {
			return func(c net.Conn) { b.handleClipboardInbound(n, src, dst, c) }, true
		}
		return func(c net.Conn) { b.forward(n, "tcp", src, dst, c) }, true
	})
	n.server.RegisterFallbackUDPHandler(func(src, dst netip.AddrPort) (func(nettype.ConnPacketConn), bool) {
		return func(c nettype.ConnPacketConn) { b.forward(n, "udp", src, dst, c) }, true
	})
	defer func() {
		if retErr != nil {
			cancel()
			_ = n.server.Close()
		}
	}()
	lc, err := n.server.LocalClient()
	if err != nil {
		return "", fmt.Errorf(localize.Text("内置组网内核启动失败：%w"), err)
	}
	n.lc = lc
	if _, err := lc.EditPrefs(ctx, safePrefs(true, true)); err != nil {
		return "", fmt.Errorf(localize.Text("内置组网防护初始化失败：%w"), err)
	}
	if err := waitForLogin(ctx, lc); err != nil {
		return "", err
	}
	n.dial = n.server.Dial
	if err := b.startBridge(n); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		_ = b.Disconnect(context.Background())
		return "", err
	}
	s, err := b.Read(ctx)
	if err != nil {
		_ = b.Disconnect(context.Background())
		return "", err
	}
	return s.AuthURL, nil
}

// HandleNetworkChange updates platform netmon hints and, when an active mesh
// session's sockets or DERP path may have been invalidated by a link/VPN
// transition, cleanly rebinds the embedded tsnet server.
func (b *Embedded) HandleNetworkChange(ctx context.Context, change NetworkChange) (bool, error) {
	updatePlatformNetwork(change.InterfaceName, change.Gateway)
	b.mu.Lock()
	n := b.node
	b.mu.Unlock()
	if n == nil || change.Reason == "network_lost" {
		return false, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	st, err := n.lc.Status(probeCtx)
	cancel()
	if err == nil && st.BackendState == "NeedsLogin" {
		return false, nil
	}
	if !change.ForceRebind && err == nil && st.BackendState == "Running" && st.Self != nil && st.Self.Online && len(st.Health) == 0 {
		b.mu.Lock()
		if b.node == n {
			n.running = true
		}
		b.mu.Unlock()
		b.restoreClipboardAccess(ctx, n)
		return false, nil
	}
	_, err = b.Connect(ctx)
	return err == nil, err
}

func safePrefs(running, shields bool) *ipn.MaskedPrefs {
	return &ipn.MaskedPrefs{Prefs: ipn.Prefs{ControlURL: controlURL, WantRunning: running, ShieldsUp: shields},
		ControlURLSet: true, WantRunningSet: true, ShieldsUpSet: true, CorpDNSSet: true, RouteAllSet: true,
		RunSSHSet: true, RunWebClientSet: true, RemoteConfigSet: true, ExitNodeIDSet: true, ExitNodeIPSet: true,
		AdvertiseRoutesSet: true, AdvertiseTagsSet: true, DriveSharesSet: true}
}

func (b *Embedded) SetIncoming(ctx context.Context, allow bool) error {
	b.mu.Lock()
	n := b.node
	if allow && ctx.Err() != nil {
		b.mu.Unlock()
		return ctx.Err()
	}
	if !allow {
		b.blockLocked("")
	} else {
		b.blockLocked("")
		if n == nil || len(b.policy.Services) == 0 || b.initErr != nil {
			b.mu.Unlock()
			return errors.New(localize.Text("请先连接组网并明确授权本机服务端口"))
		}
	}
	epoch := b.accessEpoch
	clipEpoch := b.clipEpoch
	shields := !(allow || b.clipAllow)
	b.mu.Unlock()
	if n == nil {
		return nil
	}
	if allow {
		status, err := n.lc.Status(ctx)
		if err != nil || status.BackendState != "Running" {
			return errors.New(localize.Text("组网尚未连接，访问保持关闭"))
		}
	}
	prefs, err := n.lc.EditPrefs(ctx, safePrefs(true, shields))
	if err != nil || prefs.ShieldsUp != shields {
		return errors.New(localize.Text("内置组网设置未确认，访问保持关闭"))
	}
	b.mu.Lock()
	if b.node != n {
		b.mu.Unlock()
		return errors.New(localize.Text("组网已断开"))
	}
	reconfirm := false
	if allow {
		if err := ctx.Err(); err != nil {
			b.mu.Unlock()
			return err
		}
		if b.accessEpoch != epoch {
			b.mu.Unlock()
			return errors.New(localize.Text("组网访问授权已撤销，请重新确认"))
		}
		b.allow = true
		reconfirm = b.clipEpoch != clipEpoch
	}
	wantShields := !(b.allow || b.clipAllow)
	b.mu.Unlock()
	if wantShields != shields || (reconfirm && !wantShields) {
		_, _ = n.lc.EditPrefs(ctx, safePrefs(true, wantShields))
		b.mu.Lock()
		sameNode := b.node == n
		finalShields := !(b.allow || b.clipAllow)
		b.mu.Unlock()
		if sameNode && finalShields != wantShields {
			_, _ = n.lc.EditPrefs(ctx, safePrefs(true, finalShields))
		}
	}
	return nil
}

// These gates are synchronous so a slow control operation cannot delay revocation.
func (b *Embedded) BlockNow() { b.mu.Lock(); b.blockLocked(""); b.mu.Unlock() }
func (b *Embedded) BlockDeviceNow(id string) {
	b.mu.Lock()
	if !slices.Contains(b.policy.Blocked, id) {
		b.policy.Blocked = append(b.policy.Blocked, id)
	}
	b.blockLocked(id)
	toClose := b.closeClipboardLocked(id)
	revoke := b.clipRevoke
	b.mu.Unlock()
	for _, c := range toClose {
		_ = c.Close()
	}
	if revoke != nil {
		revoke(id)
	}
}

func (b *Embedded) closeClipboardLocked(deviceID string) []net.Conn {
	b.clipEpoch++
	if deviceID == "" {
		b.clipAllow = false
	}
	var toClose []net.Conn
	for c, id := range b.clipConns {
		if deviceID == "" || id == deviceID {
			delete(b.clipConns, c)
			toClose = append(toClose, c)
		}
	}
	return toClose
}

func (b *Embedded) blockLocked(deviceID string) {
	b.accessEpoch++
	if deviceID == "" {
		b.allow = false
	}
	for f := range b.flows {
		if deviceID == "" || f.visit.DeviceID == deviceID {
			if f.cancel != nil {
				f.cancel()
			}
			f.remote.Close()
			if f.local != nil {
				f.local.Close()
			}
		}
	}
}

func (b *Embedded) Disconnect(context.Context) error {
	b.mu.Lock()
	n := b.node
	b.blockLocked("")
	toClose := b.closeClipboardLocked("")
	b.node = nil
	if n != nil {
		n.cancel()
		if n.listener != nil {
			n.listener.Close()
		}
		if n.packet != nil {
			n.packet.Close()
		}
		for c := range n.sockets {
			c.Conn.Close()
		}
	}
	b.mu.Unlock()
	for _, c := range toClose {
		_ = c.Close()
	}
	if n != nil && n.server != nil {
		return n.server.Close()
	}
	return nil
}

func (b *Embedded) SetServices(ctx context.Context, raw string) error {
	services, err := ParseServices(raw)
	if err != nil {
		return err
	}
	if err := b.SetIncoming(ctx, false); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range services {
		if b.reservedLocked(s.Port) {
			return errors.New(localize.Text("不能开放 Gopurr 自身的代理或控制端口"))
		}
	}
	next := b.policy
	next.Services = services
	return b.savePolicyLocked(next)
}

func (b *Embedded) SetDeviceBlocked(_ context.Context, id string, blocked bool) error {
	if id == "" || len(id) > 256 {
		return errors.New(localize.Text("无效的设备标识"))
	}
	b.mu.Lock()
	next := b.policy
	next.Blocked = slices.Clone(next.Blocked)
	var revoke func(string)
	var toClose []net.Conn
	if blocked {
		b.blockLocked(id)
		toClose = b.closeClipboardLocked(id)
		revoke = b.clipRevoke
		if !slices.Contains(next.Blocked, id) {
			next.Blocked = append(next.Blocked, id)
		}
	} else {
		next.Blocked = slices.DeleteFunc(next.Blocked, func(s string) bool { return s == id })
	}
	err := b.savePolicyLocked(next)
	if err != nil && blocked {
		b.policy.Blocked = next.Blocked // fail closed even if storage is unavailable
	}
	b.mu.Unlock()
	for _, c := range toClose {
		_ = c.Close()
	}
	if blocked && revoke != nil {
		revoke(id)
	}
	return err
}

func (b *Embedded) savePolicyLocked(next accessPolicy) error {
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := securefs.WriteFile(filepath.Join(b.dir, "access.json"), raw, 0600); err != nil {
		return errors.New(localize.Text("组网访问设置保存失败"))
	}
	b.policy = next
	b.initErr = nil
	return nil
}

func (b *Embedded) Accesses(context.Context) (Observation, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	visits := make([]Visit, 0, len(b.visits)+len(b.flows))
	for f := range b.flows {
		v := f.visit
		v.Active = true
		v.LastSeen = now
		visits = append(visits, v)
	}
	visits = append(visits, b.visits...)
	sort.Slice(visits, func(i, j int) bool {
		if visits[i].Active != visits[j].Active {
			return visits[i].Active
		}
		if visits[i].Active {
			return visits[i].FirstSeen.After(visits[j].FirstSeen)
		}
		return visits[i].LastSeen.After(visits[j].LastSeen)
	})
	if len(visits) > 100 {
		visits = visits[:100]
	}
	return Observation{Visits: visits, Scope: localize.Text("内置组网实际接收的 TCP / UDP 服务连接；账号来自加密网络的设备身份")}, nil
}

func (b *Embedded) ClearHistory() {
	b.mu.Lock()
	b.visits = nil
	b.mu.Unlock()
}

func (b *Embedded) permittedLocked(n *nodeSession, protocol string, src, dst netip.AddrPort, id string) bool {
	return b.node == n && b.allow && n.self[dst.Addr()] && id != "" && !slices.Contains(b.policy.Blocked, id) &&
		slices.Contains(b.policy.Services, Service{Protocol: protocol, Port: dst.Port()}) && !b.reservedLocked(dst.Port())
}

func (b *Embedded) reservedLocked(port uint16) bool {
	if port == ClipboardPort {
		return true
	}
	if b.reserved != nil && b.reserved(port) {
		return true
	}
	if b.node != nil && b.node.listener != nil {
		if addr, ok := b.node.listener.Addr().(*net.TCPAddr); ok && addr.Port == int(port) {
			return true
		}
	}
	return false
}

func (b *Embedded) forward(n *nodeSession, protocol string, src, dst netip.AddrPort, remote net.Conn) {
	defer remote.Close()
	select {
	case b.pending <- struct{}{}:
		defer func() { <-b.pending }()
	default:
		return
	}
	b.mu.Lock()
	eligible := b.node == n && b.allow && n.self[dst.Addr()] && len(b.flows) < 64 &&
		slices.Contains(b.policy.Services, Service{Protocol: protocol, Port: dst.Port()}) && !b.reservedLocked(dst.Port())
	b.mu.Unlock()
	if !eligible {
		return
	}
	ctx, cancel := context.WithTimeout(n.ctx, 3*time.Second)
	defer cancel()
	who, err := n.lc.WhoIs(ctx, src.String())
	if err != nil || who.Node == nil || who.UserProfile == nil || (who.UserProfile.LoginName == "" && len(who.Node.Tags) == 0) {
		return
	}
	id := string(who.Node.StableID)
	f := &accessFlow{node: n, remote: remote, cancel: cancel, visit: Visit{DeviceID: id, Device: clean(strings.TrimSuffix(who.Node.Name, ".")),
		Owner: clean(who.UserProfile.DisplayName), Login: clean(who.UserProfile.LoginName), Protocol: protocol,
		Remote: src.String(), Local: dst.String(), FirstSeen: time.Now(), LastSeen: time.Now()}}
	if len(who.Node.Tags) > 0 {
		f.visit.Owner, f.visit.Login = localize.Text("带标签的设备"), ""
	}
	f.visit.Key = fmt.Sprintf("%s/%s/%s/%d", protocol, src, dst, f.visit.FirstSeen.UnixNano())
	b.mu.Lock()
	if !b.permittedLocked(n, protocol, src, dst, id) || len(b.flows) >= 64 {
		b.mu.Unlock()
		return
	}
	b.flows[f] = true
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.flows, f)
		f.visit.LastSeen = time.Now()
		b.visits = append([]Visit{f.visit}, b.visits...)
		if len(b.visits) > 100 {
			b.visits = b.visits[:100]
		}
	}()
	localConn, err := (&net.Dialer{}).DialContext(ctx, protocol, net.JoinHostPort("127.0.0.1", fmt.Sprint(dst.Port())))
	if err != nil {
		return
	}
	defer localConn.Close()
	b.mu.Lock()
	f.local = localConn
	allowed := b.permittedLocked(n, protocol, src, dst, id)
	b.mu.Unlock()
	if !allowed {
		return
	}
	// UDP flows expire after 60 seconds of inactivity; packet boundaries are
	// preserved by one Read / one Write rather than io.Copy's stream fast paths.
	done := make(chan struct{}, 1)
	go func() {
		relay(localConn, remote, protocol == "udp")
		if protocol == "tcp" {
			closeWrite(localConn)
		} else {
			localConn.Close()
			remote.Close()
		}
		done <- struct{}{}
	}()
	relay(remote, localConn, protocol == "udp")
	if protocol == "tcp" {
		closeWrite(remote)
	} else {
		localConn.Close()
		remote.Close()
	}
	<-done
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	} else {
		_ = c.Close()
	}
}

func relay(dst, src net.Conn, datagram bool) {
	if !datagram {
		_, _ = io.Copy(dst, src)
		return
	}
	buf := make([]byte, 65535)
	for {
		_ = src.SetReadDeadline(time.Now().Add(time.Minute))
		n, err := src.Read(buf)
		if err != nil {
			return
		}
		if _, err := dst.Write(buf[:n]); err != nil {
			return
		}
	}
}

type trackedListener struct {
	net.Listener
	backend *Embedded
	node    *nodeSession
}
type trackedConn struct {
	net.Conn
	backend *Embedded
	node    *nodeSession
}

func (l *trackedListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		t := &trackedConn{Conn: c, backend: l.backend, node: l.node}
		l.backend.mu.Lock()
		current, full := l.backend.node == l.node, len(l.node.sockets) >= 128
		if current && !full {
			l.node.sockets[t] = true
		}
		l.backend.mu.Unlock()
		if !current {
			c.Close()
			return nil, net.ErrClosed
		}
		if full {
			c.Close()
			continue
		}
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		return t, nil
	}
}

func (c *trackedConn) Close() error {
	err := c.Conn.Close()
	c.backend.mu.Lock()
	delete(c.node.sockets, c)
	c.backend.mu.Unlock()
	return err
}
