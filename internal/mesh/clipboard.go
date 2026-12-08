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
		b.clipDesired = false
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
		sameNode := b.node == n
		wantShields := !(b.allow || b.clipAllow)
		b.mu.Unlock()
		if sameNode && wantShields != shields {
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
	// Status refresh wakes clipboard reconcile every few seconds. Access is
	// already open on this node; another EditPrefs churns ShieldsUp and can
	// stall the userspace node. Disconnect and BlockNow clear clipAllow, so
	// a reconnect still takes the full path below.
	if b.clipAllow && b.clipDesired {
		b.mu.Unlock()
		return nil
	}
	epoch := b.clipEpoch
	accEpoch := b.accessEpoch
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
	if b.node != n {
		b.mu.Unlock()
		return errors.New(localize.Text("组网已断开"))
	}
	var retErr error
	var reconfirm bool
	prevDesired := b.clipDesired
	switch {
	case ctx.Err() != nil:
		retErr = ctx.Err()
	case b.clipEpoch != epoch:
		retErr = errors.New(localize.Text("剪贴板访问已取消，请重新开启"))
	default:
		n.running = true
		b.clipAllow = true
		b.clipDesired = true
		reconfirm = b.accessEpoch != accEpoch
		accEpoch = b.accessEpoch
	}
	wantShields := !(b.allow || b.clipAllow)
	b.mu.Unlock()

	if retErr != nil {
		if wantShields {
			b.restoreShieldsBestEffort(n)
		}
		return retErr
	}
	if reconfirm {
		return b.reconfirmClipboardShields(ctx, n, epoch, accEpoch, true, prevDesired)
	}
	return nil
}

// restoreClipboardAccess reapplies ShieldsUp=false and clipAllow=true when a
// new or reconnected nodeSession reaches Running while clipDesired is true.
func (b *Embedded) restoreClipboardAccess(ctx context.Context, n *nodeSession) {
	if n == nil || n.lc == nil || ctx.Err() != nil {
		return
	}
	b.mu.Lock()
	if b.node != n || b.initErr != nil || !b.clipDesired || b.clipAllow {
		b.mu.Unlock()
		return
	}
	epoch := b.clipEpoch
	accEpoch := b.accessEpoch
	b.mu.Unlock()

	prefs, err := n.lc.EditPrefs(ctx, safePrefs(true, false))
	if err != nil || prefs.ShieldsUp {
		return
	}

	b.mu.Lock()
	if b.node == n && b.initErr == nil && b.clipDesired && b.clipEpoch == epoch && n.running && ctx.Err() == nil {
		b.clipAllow = true
		reconfirm := b.accessEpoch != accEpoch
		accEpoch = b.accessEpoch
		b.mu.Unlock()
		if reconfirm {
			_ = b.reconfirmClipboardShields(ctx, n, epoch, accEpoch, false, true)
		}
		return
	}
	sameNode := b.node == n
	wantShields := !(b.allow || b.clipAllow)
	b.mu.Unlock()

	if sameNode && wantShields {
		b.restoreShieldsBestEffort(n)
	}
}

// reconfirmClipboardShields re-issues ShieldsUp=false when SetIncoming(false)
// or BlockNow bumped accessEpoch while an initial clipboard EditPrefs was in
// flight, ensuring tsnet never remains ShieldsUp=true while clipAllow=true.
func (b *Embedded) reconfirmClipboardShields(ctx context.Context, n *nodeSession, clipEpoch, accEpoch uint64, strict, prevDesired bool) error {
	rollback := func(retErr error) error {
		toClose := b.closeClipboardLocked("")
		if strict {
			b.clipDesired = prevDesired
		}
		wantShields := !(b.allow || b.clipAllow)
		b.mu.Unlock()
		for _, c := range toClose {
			_ = c.Close()
		}
		if wantShields {
			b.restoreShieldsBestEffort(n)
		}
		return retErr
	}

	for range 4 {
		prefs, err := n.lc.EditPrefs(ctx, safePrefs(true, false))

		b.mu.Lock()
		if b.node != n {
			b.mu.Unlock()
			return errors.New(localize.Text("组网已断开"))
		}
		if b.clipEpoch != clipEpoch || !b.clipDesired || !b.clipAllow {
			wantShields := !(b.allow || b.clipAllow)
			b.mu.Unlock()
			if wantShields {
				b.restoreShieldsBestEffort(n)
			}
			return errors.New(localize.Text("剪贴板访问已取消，请重新开启"))
		}
		if err != nil || prefs.ShieldsUp {
			if ctx.Err() != nil {
				return rollback(ctx.Err())
			}
			return rollback(errors.New(localize.Text("内置组网设置未确认，剪贴板共享保持关闭")))
		}
		if ctx.Err() != nil {
			return rollback(ctx.Err())
		}
		if b.accessEpoch == accEpoch {
			b.mu.Unlock()
			return nil
		}
		accEpoch = b.accessEpoch
		b.mu.Unlock()
	}

	b.mu.Lock()
	if b.node != n {
		b.mu.Unlock()
		return errors.New(localize.Text("组网已断开"))
	}
	if b.clipEpoch != clipEpoch || !b.clipDesired || !b.clipAllow {
		wantShields := !(b.allow || b.clipAllow)
		b.mu.Unlock()
		if wantShields {
			b.restoreShieldsBestEffort(n)
		}
		return errors.New(localize.Text("剪贴板访问已取消，请重新开启"))
	}
	return rollback(errors.New(localize.Text("内置组网设置未确认，剪贴板共享保持关闭")))
}

func (b *Embedded) restoreShieldsBestEffort(n *nodeSession) {
	if n == nil || n.lc == nil {
		return
	}
	parent := n.ctx
	if parent == nil {
		parent = context.Background()
	}
	rctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	_, _ = n.lc.EditPrefs(rctx, safePrefs(true, true))
	b.mu.Lock()
	sameNode := b.node == n
	wantShields := !(b.allow || b.clipAllow)
	b.mu.Unlock()
	if sameNode && !wantShields {
		_, _ = n.lc.EditPrefs(rctx, safePrefs(true, false))
	}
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
	// tsnet's dial can ignore cancellation and block the clipboard send loop
	// until the process is replaced. Return when ctx ends and drop a late conn.
	type dialResult struct {
		c   net.Conn
		err error
	}
	done := make(chan dialResult, 1)
	go func() {
		c, err := dial(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(int(ClipboardPort))))
		done <- dialResult{c, err}
	}()
	var conn net.Conn
	select {
	case <-ctx.Done():
		go func() {
			if r := <-done; r.c != nil {
				_ = r.c.Close()
			}
		}()
		return nil, Device{}, ctx.Err()
	case r := <-done:
		if r.err != nil {
			return nil, Device{}, r.err
		}
		conn = r.c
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
