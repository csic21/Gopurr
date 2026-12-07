package mesh

import "gopurr/internal/localize"

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	N "github.com/metacubex/mihomo/common/net"
	"github.com/metacubex/mihomo/transport/shadowsocks/core"
	"github.com/metacubex/mihomo/transport/socks5"
)

const (
	maxUDPPacketSize = 64 << 10
	udpReadTimeout   = time.Minute
	udpWriteTimeout  = 5 * time.Second
)

var udpPacketPool = sync.Pool{
	New: func() any {
		return new([maxUDPPacketSize]byte)
	},
}

// The local bridge authenticates every TCP stream and UDP datagram using
// mihomo's existing AEAD implementation. A UDP port number is never a credential.
// The ephemeral key stays in private runtime configuration, outside backups.
func (b *Embedded) startBridge(n *nodeSession) error {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	n.password = hex.EncodeToString(secret[:])
	cipher, err := core.PickCipher("chacha20-ietf-poly1305", nil, n.password)
	if err != nil {
		return err
	}
	n.cipher = cipher
	for range 8 {
		n.listener, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		n.packet, err = net.ListenPacket("udp", n.listener.Addr().String())
		if err == nil {
			break
		}
		n.listener.Close()
	}
	if err != nil {
		return err
	}
	n.packet = cipher.PacketConn(N.NewEnhancePacketConn(n.packet))
	flows := map[udpFlowKey]*bridgeUDPFlow{}
	if n.sockets == nil {
		n.sockets = map[*trackedConn]bool{}
	}
	b.mu.Lock()
	b.node, b.allow = n, false
	b.mu.Unlock()
	go b.serveBridgeTCP(n)
	go b.serveBridgeUDP(n, flows)
	return nil
}

func (b *Embedded) dialPeer(n *nodeSession, ctx context.Context, network, address string) (net.Conn, error) {
	dst, err := netip.ParseAddrPort(address)
	if err != nil {
		return nil, errors.New(localize.Text("目标不是已知的组网设备"))
	}
	return b.dialPeerAddrPort(n, ctx, network, dst)
}

func (b *Embedded) dialPeerAddrPort(n *nodeSession, ctx context.Context, network string, dst netip.AddrPort) (net.Conn, error) {
	if dst.Addr().Is4In6() {
		dst = netip.AddrPortFrom(dst.Addr().Unmap(), dst.Port())
	}
	b.mu.Lock()
	allowed := b.node == n && n.peers[dst.Addr()]
	b.mu.Unlock()
	if !allowed || !dst.IsValid() || dst.Port() == 0 || (network != "tcp" && network != "udp") {
		return nil, errors.New(localize.Text("目标不是已知的组网设备"))
	}
	return n.dial(ctx, network, dst.String())
}

func (b *Embedded) serveBridgeTCP(n *nodeSession) {
	l := &trackedListener{Listener: n.listener, backend: b, node: n}
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			stream := n.cipher.StreamConn(c)
			addr, err := socks5.ReadAddr(stream, make([]byte, socks5.MaxAddrLen))
			if err != nil {
				return
			}
			_ = c.SetDeadline(time.Time{})
			dst, domain, _, ok := parseSOCKS5Addr(addr)
			if !ok || domain != "" {
				return
			}
			ctx, cancel := context.WithTimeout(n.ctx, 5*time.Second)
			peer, err := b.dialPeerAddrPort(n, ctx, "tcp", dst)
			cancel()
			if err != nil {
				return
			}
			defer peer.Close()
			done := make(chan struct{}, 1)
			go func() { relay(peer, stream, false); closeWrite(peer); done <- struct{}{} }()
			relay(stream, peer, false)
			closeWrite(c)
			<-done
		}()
	}
}

type udpFlowKey struct {
	src netip.AddrPort
	dst netip.AddrPort
}

type queuedUDPPacket struct {
	buf   *[maxUDPPacketSize]byte
	start int
	end   int
}

type bridgeUDPFlow struct {
	queue       chan queuedUDPPacket
	source      net.Addr
	destination netip.AddrPort
	respHeader  []byte
}

func addrPortFromNetAddr(addr net.Addr) (netip.AddrPort, bool) {
	if addr == nil {
		return netip.AddrPort{}, false
	}
	if ua, ok := addr.(*net.UDPAddr); ok {
		ap := ua.AddrPort()
		if ap.Addr().Is4In6() {
			ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
		}
		return ap, ap.IsValid()
	}
	ap, err := netip.ParseAddrPort(addr.String())
	if err != nil || !ap.IsValid() {
		return netip.AddrPort{}, false
	}
	if ap.Addr().Is4In6() {
		ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	}
	return ap, true
}

func parseSOCKS5Addr(pkt []byte) (dst netip.AddrPort, domain string, hdrLen int, ok bool) {
	if len(pkt) < 1 {
		return netip.AddrPort{}, "", 0, false
	}
	switch pkt[0] {
	case socks5.AtypIPv4:
		const size = 1 + net.IPv4len + 2
		if len(pkt) < size {
			return netip.AddrPort{}, "", 0, false
		}
		port := binary.BigEndian.Uint16(pkt[1+net.IPv4len : size])
		if port == 0 {
			return netip.AddrPort{}, "", 0, false
		}
		ip := netip.AddrFrom4([4]byte(pkt[1 : 1+net.IPv4len]))
		return netip.AddrPortFrom(ip, port), "", size, true

	case socks5.AtypIPv6:
		const size = 1 + net.IPv6len + 2
		if len(pkt) < size {
			return netip.AddrPort{}, "", 0, false
		}
		port := binary.BigEndian.Uint16(pkt[1+net.IPv6len : size])
		if port == 0 {
			return netip.AddrPort{}, "", 0, false
		}
		ip := netip.AddrFrom16([16]byte(pkt[1 : 1+net.IPv6len]))
		if ip.Is4In6() {
			ip = ip.Unmap()
		}
		return netip.AddrPortFrom(ip, port), "", size, true

	case socks5.AtypDomainName:
		if len(pkt) < 2 {
			return netip.AddrPort{}, "", 0, false
		}
		dlen := int(pkt[1])
		size := 1 + 1 + dlen + 2
		if dlen == 0 || len(pkt) < size {
			return netip.AddrPort{}, "", 0, false
		}
		port := binary.BigEndian.Uint16(pkt[2+dlen : size])
		if port == 0 {
			return netip.AddrPort{}, "", 0, false
		}
		host := string(pkt[2 : 2+dlen])
		if ip, err := netip.ParseAddr(host); err == nil {
			if ip.Is4In6() {
				ip = ip.Unmap()
			}
			return netip.AddrPortFrom(ip, port), "", size, true
		}
		return netip.AddrPortFrom(netip.Addr{}, port), host, size, true
	}
	return netip.AddrPort{}, "", 0, false
}

func appendSOCKS5Addr(dst []byte, ap netip.AddrPort) []byte {
	addr := ap.Addr()
	if addr.Is4In6() {
		addr = addr.Unmap()
	}
	port := ap.Port()
	if addr.Is4() {
		ip4 := addr.As4()
		return append(dst, socks5.AtypIPv4, ip4[0], ip4[1], ip4[2], ip4[3], byte(port>>8), byte(port))
	}
	if addr.Is6() {
		ip6 := addr.As16()
		var hdr [1 + net.IPv6len + 2]byte
		hdr[0] = socks5.AtypIPv6
		copy(hdr[1:1+net.IPv6len], ip6[:])
		binary.BigEndian.PutUint16(hdr[1+net.IPv6len:], port)
		return append(dst, hdr[:]...)
	}
	return dst
}

func encodeSOCKS5Addr(ap netip.AddrPort) []byte {
	addr := ap.Addr()
	if addr.Is4In6() {
		addr = addr.Unmap()
	}
	if !addr.IsValid() || ap.Port() == 0 {
		return nil
	}
	capHint := 1 + net.IPv6len + 2
	if addr.Is4() {
		capHint = 1 + net.IPv4len + 2
	}
	return appendSOCKS5Addr(make([]byte, 0, capHint), ap)
}

func resolveSOCKS5AddrPort(ctx context.Context, pkt []byte, lookup func(context.Context, string) ([]netip.Addr, error), allow func(netip.Addr) bool) (netip.AddrPort, int, bool) {
	dst, domain, hdrLen, ok := parseSOCKS5Addr(pkt)
	if !ok {
		return netip.AddrPort{}, 0, false
	}
	if domain == "" {
		return dst, hdrLen, true
	}
	if lookup == nil {
		return netip.AddrPort{}, 0, false
	}
	ips, err := lookup(ctx, domain)
	if err != nil || len(ips) == 0 {
		return netip.AddrPort{}, 0, false
	}
	for _, ip := range ips {
		if ip.Is4In6() {
			ip = ip.Unmap()
		}
		if allow == nil || allow(ip) {
			return netip.AddrPortFrom(ip, dst.Port()), hdrLen, true
		}
	}
	return netip.AddrPort{}, 0, false
}

func (b *Embedded) resolveSOCKS5Domain(n *nodeSession, domain string, port uint16) (netip.AddrPort, bool) {
	ctx, cancel := context.WithTimeout(n.ctx, 2*time.Second)
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", domain)
	cancel()
	if err != nil || len(ips) == 0 {
		return netip.AddrPort{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.node != n {
		return netip.AddrPort{}, false
	}
	for _, ip := range ips {
		if ip.Is4In6() {
			ip = ip.Unmap()
		}
		if n.peers[ip] {
			return netip.AddrPortFrom(ip, port), true
		}
	}
	return netip.AddrPort{}, false
}

func (b *Embedded) serveBridgeUDP(n *nodeSession, flows map[udpFlowKey]*bridgeUDPFlow) {
	for {
		pktBuf := udpPacketPool.Get().(*[maxUDPPacketSize]byte)
		size, source, err := n.packet.ReadFrom(pktBuf[:])
		if err != nil {
			udpPacketPool.Put(pktBuf)
			if n.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue // unauthenticated or malformed datagrams are discarded
		}
		srcAP, srcOK := addrPortFromNetAddr(source)
		dst, domain, hdrLen, ok := parseSOCKS5Addr(pktBuf[:size])
		if !srcOK || !ok {
			udpPacketPool.Put(pktBuf)
			continue
		}
		if domain != "" {
			var resolvedOK bool
			dst, resolvedOK = b.resolveSOCKS5Domain(n, domain, dst.Port())
			if !resolvedOK {
				udpPacketPool.Put(pktBuf)
				continue
			}
		}
		key := udpFlowKey{src: srcAP, dst: dst}
		b.mu.Lock()
		if b.node != n || !n.peers[dst.Addr()] {
			b.mu.Unlock()
			udpPacketPool.Put(pktBuf)
			continue
		}
		f := flows[key]
		if f == nil {
			if len(flows) >= 128 {
				b.mu.Unlock()
				udpPacketPool.Put(pktBuf)
				continue
			}
			respHeader := encodeSOCKS5Addr(dst)
			if len(respHeader) == 0 {
				b.mu.Unlock()
				udpPacketPool.Put(pktBuf)
				continue
			}
			f = &bridgeUDPFlow{
				queue:       make(chan queuedUDPPacket, 16),
				source:      source,
				destination: dst,
				respHeader:  respHeader,
			}
			flows[key] = f
			go b.runBridgeUDPFlow(n, flows, key, f)
		}
		b.mu.Unlock()
		select {
		case f.queue <- queuedUDPPacket{buf: pktBuf, start: hdrLen, end: size}:
		default:
			udpPacketPool.Put(pktBuf)
		}
	}
}

func (b *Embedded) runBridgeUDPFlow(n *nodeSession, flows map[udpFlowKey]*bridgeUDPFlow, key udpFlowKey, f *bridgeUDPFlow) {
	defer func() {
		b.mu.Lock()
		delete(flows, key)
		b.mu.Unlock()
		for {
			select {
			case pkt := <-f.queue:
				udpPacketPool.Put(pkt.buf)
			default:
				return
			}
		}
	}()
	dialCtx, cancelDial := context.WithTimeout(n.ctx, 5*time.Second)
	peer, err := b.dialPeerAddrPort(n, dialCtx, "udp", f.destination)
	cancelDial()
	if err != nil {
		return
	}
	defer peer.Close()
	ctx, cancel := context.WithCancel(n.ctx)
	defer cancel()
	go func() {
		defer cancel()
		pktBuf := udpPacketPool.Get().(*[maxUDPPacketSize]byte)
		defer udpPacketPool.Put(pktBuf)

		hdrLen := len(f.respHeader)
		var lastReadDeadline time.Time
		for {
			now := time.Now()
			if lastReadDeadline.IsZero() || now.Sub(lastReadDeadline) > udpReadTimeout/4 {
				_ = peer.SetReadDeadline(now.Add(udpReadTimeout))
				lastReadDeadline = now
			}
			size, err := peer.Read(pktBuf[hdrLen:])
			if err != nil {
				return
			}
			copy(pktBuf[:hdrLen], f.respHeader)
			if _, err := n.packet.WriteTo(pktBuf[:hdrLen+size], f.source); err != nil {
				return
			}
		}
	}()
	var lastWriteDeadline time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case pkt := <-f.queue:
			now := time.Now()
			if lastWriteDeadline.IsZero() || now.Sub(lastWriteDeadline) > udpWriteTimeout/4 {
				_ = peer.SetWriteDeadline(now.Add(udpWriteTimeout))
				lastWriteDeadline = now
			}
			_, err := peer.Write(pkt.buf[pkt.start:pkt.end])
			udpPacketPool.Put(pkt.buf)
			if err != nil {
				return
			}
		}
	}
}
