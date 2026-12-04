package mesh

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopurr/internal/localize"
)

// SetClipboardCallbacks registers the inbound clipboard session handler and
// device-revocation callback invoked when a peer is blocked locally.
func (b *Embedded) SetClipboardCallbacks(onConn func(peer Device, conn net.Conn), onRevoke func(deviceID string)) {
	b.mu.Lock()
	b.clipHandler = onConn
	b.clipRevoke = onRevoke
	b.mu.Unlock()
}

// SetClipboardAccess opens or closes the internal userspace clipboard channel
// without permitting any user-configured local service forwarding.
func (b *Embedded) SetClipboardAccess(ctx context.Context, allow bool) error {
	if !allow {
		b.mu.Lock()
		toClose := b.closeClipboardLocked("")
		n := b.node
		shields := !(b.allow || b.clipAllow)
		b.mu.Unlock()
		for _, c := range toClose {
			_ = c.Close()
		}
		if n == nil || n.lc == nil {
			return nil
		}
		_, _ = n.lc.EditPrefs(ctx, safePrefs(true, shields))
		b.mu.Lock()
		wantShields := b.node == n && !(b.allow || b.clipAllow)
		b.mu.Unlock()
		if b.node == n && wantShields != shields {
			_, _ = n.lc.EditPrefs(ctx, safePrefs(true, wantShields))
		}
		return nil
	}

	b.mu.Lock()
	if ctx.Err() != nil {
		b.mu.Unlock()
		return ctx.Err()
	}
	if b.initErr != nil {
		err := b.initErr
		b.mu.Unlock()
		return err
	}
	n := b.node
	if n == nil || n.lc == nil {
		b.mu.Unlock()
		return errors.New(localize.Text("请先连接内置组网"))
	}
	epoch := b.clipEpoch
	b.mu.Unlock()

	status, err := n.lc.Status(ctx)
	if err != nil || status.BackendState != "Running" {
		return errors.New(localize.Text("组网尚未连接，剪贴板共享保持关闭"))
	}
	prefs, err := n.lc.EditPrefs(ctx, safePrefs(true, false))
	if err != nil || prefs.ShieldsUp {
		return errors.New(localize.Text("内置组网设置未确认，剪贴板共享保持关闭"))
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.node != n {
		return errors.New(localize.Text("组网已断开"))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.clipEpoch != epoch {
		return errors.New(localize.Text("剪贴板访问已取消，请重新开启"))
	}
	n.running = true
	b.clipAllow = true
	return nil
}

// DialClipboard connects directly over userspace tsnet to a peer's reserved
// internal clipboard port. It never dials host LAN/loopback addresses.
func (b *Embedded) DialClipboard(ctx context.Context, deviceID string) (net.Conn, Device, error) {
	b.mu.Lock()
	n := b.node
	allowed := n != nil && b.clipAllow && deviceID != "" && !slices.Contains(b.policy.Blocked, deviceID)
	var d Device
	var ok bool
	if allowed {
		d, ok = n.devices[deviceID]
	}
	var dial func(context.Context, string, string) (net.Conn, error)
	if allowed && ok {
		dial = n.dial
	}
	b.mu.Unlock()

	if !allowed || !ok || dial == nil {
		return nil, Device{}, errors.New(localize.Text("目标设备不可用或已被封禁"))
	}
	ip := d.IP()
	addr, err := netip.ParseAddr(ip)
	if err != nil || !TailnetIP(addr) {
		return nil, Device{}, errors.New(localize.Text("目标设备缺少有效的组网虚拟 IP"))
	}
	conn, err := dial(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(int(ClipboardPort))))
	if err != nil {
		return nil, Device{}, err
	}
	wc := &trackedClipConn{Conn: conn, backend: b}
	b.mu.Lock()
	stillOK := b.node == n && b.clipAllow && !slices.Contains(b.policy.Blocked, deviceID)
	if stillOK {
		b.clipConns[wc] = deviceID
	}
	b.mu.Unlock()
	if !stillOK {
		_ = conn.Close()
		return nil, Device{}, errors.New(localize.Text("剪贴板通道已关闭或设备已被封禁"))
	}
	return wc, d, nil
}

// ClipboardPeers returns the current local node identity, known peers, running
// state, and locally blocked device IDs.
func (b *Embedded) ClipboardPeers() (self Device, peers []Device, running bool, blocked []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	blocked = slices.Clone(b.policy.Blocked)
	n := b.node
	if n == nil {
		return Device{}, nil, false, blocked
	}
	self = n.selfDev
	running = n.running
	peers = make([]Device, 0, len(n.devices))
	for _, d := range n.devices {
		peers = append(peers, d)
	}
	sort.Slice(peers, func(i, j int) bool {
		if peers[i].Online != peers[j].Online {
			return peers[i].Online
		}
		return peers[i].Name < peers[j].Name
	})
	return self, peers, running, blocked
}

func (b *Embedded) handleClipboardInbound(n *nodeSession, src, dst netip.AddrPort, remote net.Conn) {
	wc := &trackedClipConn{Conn: remote, backend: b}
	defer wc.Close()

	select {
	case b.pending <- struct{}{}:
		defer func() { <-b.pending }()
	default:
		return
	}

	b.mu.Lock()
	eligible := b.node == n && b.clipAllow && n.self[dst.Addr()] && len(b.clipConns) < 64 && b.clipHandler != nil
	b.mu.Unlock()
	if !eligible {
		return
	}

	ctx, cancel := context.WithTimeout(n.ctx, 3*time.Second)
	who, err := n.lc.WhoIs(ctx, src.String())
	cancel()
	if err != nil || who.Node == nil || who.UserProfile == nil || (who.UserProfile.LoginName == "" && len(who.Node.Tags) == 0) {
		return
	}
	id := string(who.Node.StableID)
	peer := Device{
		ID:     id,
		Name:   clean(strings.TrimSuffix(who.Node.Name, ".")),
		Owner:  clean(who.UserProfile.DisplayName),
		Login:  clean(who.UserProfile.LoginName),
		IPs:    []netip.Addr{src.Addr()},
		Tags:   who.Node.Tags,
		Online: true,
	}
	if len(who.Node.Tags) > 0 {
		peer.Owner, peer.Login = localize.Text("带标签的设备"), ""
	}
	if peer.Name == "" {
		peer.Name = peer.IP()
	}

	b.mu.Lock()
	permitted := b.node == n && b.clipAllow && n.self[dst.Addr()] && id != "" &&
		!slices.Contains(b.policy.Blocked, id) && len(b.clipConns) < 64 && b.clipHandler != nil
	handler := b.clipHandler
	if permitted {
		b.clipConns[wc] = id
	}
	b.mu.Unlock()
	if !permitted || handler == nil {
		return
	}
	handler(peer, wc)
}

type trackedClipConn struct {
	net.Conn
	backend *Embedded
	once    sync.Once
}

func (c *trackedClipConn) Close() error {
	var err error
	c.once.Do(func() {
		err = c.Conn.Close()
		c.backend.mu.Lock()
		delete(c.backend.clipConns, c)
		c.backend.mu.Unlock()
	})
	return err
}
