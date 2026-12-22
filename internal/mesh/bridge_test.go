package mesh

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/mihomo/adapter/outbound"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/transport/socks5"
)

// Exercise the real mihomo outbound against the packaged bridge. Only the
// encrypted tailnet transport is replaced with a local echo service.
func TestMihomoBridgeAuthenticatesTCPAndUDPAndRestrictsDestinations(t *testing.T) {
	for _, protocol := range []string{"tcp", "udp"} {
		for _, scenario := range []string{"valid", "wrong-key", "unknown-peer"} {
			t.Run(protocol+"/"+scenario, func(t *testing.T) {
				b := NewEmbedded(t.TempDir(), nil)
				ctx, cancel := context.WithCancel(context.Background())
				n := &nodeSession{ctx: ctx, cancel: cancel, peers: map[netip.Addr]bool{netip.MustParseAddr("100.70.0.2"): true}}
				var dialed atomic.Int32
				var serviceAddress string
				if protocol == "tcp" {
					ln, err := net.Listen("tcp", "127.0.0.1:0")
					if err != nil {
						t.Fatal(err)
					}
					defer ln.Close()
					serviceAddress = ln.Addr().String()
					go func() {
						for {
							c, err := ln.Accept()
							if err != nil {
								return
							}
							go func() { defer c.Close(); io.Copy(c, c) }()
						}
					}()
				} else {
					pc, err := net.ListenPacket("udp", "127.0.0.1:0")
					if err != nil {
						t.Fatal(err)
					}
					defer pc.Close()
					serviceAddress = pc.LocalAddr().String()
					go func() {
						buf := make([]byte, 65535)
						for {
							size, addr, err := pc.ReadFrom(buf)
							if err != nil {
								return
							}
							pc.WriteTo(buf[:size], addr)
						}
					}()
				}
				n.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
					if network != protocol || addr != "100.70.0.2:22" {
						t.Errorf("unexpected tailnet dial %s %s", network, addr)
					}
					dialed.Add(1)
					return (&net.Dialer{}).DialContext(ctx, network, serviceAddress)
				}
				if err := b.startBridge(n); err != nil {
					t.Fatal(err)
				}
				defer b.Disconnect(context.Background())
				password := n.password
				if scenario == "wrong-key" {
					password = strings.Repeat("f", 64)
				}
				adapter, err := outbound.NewShadowSocks(outbound.ShadowSocksOption{Name: "mesh-test", Server: "127.0.0.1", Port: n.listener.Addr().(*net.TCPAddr).Port, Cipher: "chacha20-ietf-poly1305", Password: password, UDP: true})
				if err != nil {
					t.Fatal(err)
				}
				defer adapter.Close()
				ip := netip.MustParseAddr("100.70.0.2")
				if scenario == "unknown-peer" {
					ip = netip.MustParseAddr("100.70.0.99")
				}
				metadata := &C.Metadata{NetWork: C.TCP, Type: C.INNER, DstIP: ip, DstPort: 22}
				var data []byte
				if protocol == "tcp" {
					conn, err := adapter.DialContext(ctx, metadata)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close()
					conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
					_, err = conn.Write([]byte("hello"))
					if err == nil {
						data = make([]byte, 5)
						_, err = io.ReadFull(conn, data)
					}
					if scenario == "valid" && err != nil {
						t.Fatal(err)
					}
					if scenario != "valid" && err == nil {
						t.Fatal("unauthorized stream forwarded")
					}
				} else {
					metadata.NetWork = C.UDP
					conn, err := adapter.ListenPacketContext(ctx, metadata)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close()
					conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
					if _, err := conn.WriteTo([]byte("hello"), net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, 22))); err != nil {
						t.Fatal(err)
					}
					buf := make([]byte, 1500)
					size, _, err := conn.ReadFrom(buf)
					data = buf[:size]
					if scenario == "valid" && err != nil {
						t.Fatal(err)
					}
					if scenario != "valid" && err == nil {
						t.Fatal("unauthenticated datagram forwarded")
					}
				}
				if scenario == "valid" {
					if string(data) != "hello" || dialed.Load() != 1 {
						t.Fatalf("bridge failed: %q (%d dials)", data, dialed.Load())
					}
				} else if dialed.Load() != 0 {
					t.Fatal("rejected request reached tailnet dialer")
				}
			})
		}
	}
}

func TestSOCKS5UDPCodecIPv4IPv6AndDomain(t *testing.T) {
	t.Run("ipv4-roundtrip-zero-alloc", func(t *testing.T) {
		ap := netip.MustParseAddrPort("100.70.0.2:443")
		raw := encodeSOCKS5Addr(ap)
		if len(raw) != 7 || raw[0] != socks5.AtypIPv4 {
			t.Fatalf("unexpected ipv4 header: %x", raw)
		}
		pkt := append(append([]byte(nil), raw...), []byte("payload")...)
		gotAP, dom, hdrLen, ok := parseSOCKS5Addr(pkt)
		if !ok || dom != "" || hdrLen != 7 || gotAP != ap {
			t.Fatalf("parseSOCKS5Addr ipv4 = (%v, %q, %d, %v)", gotAP, dom, hdrLen, ok)
		}
		if allocs := testing.AllocsPerRun(100, func() {
			p, d, n, valid := parseSOCKS5Addr(pkt)
			if !valid || d != "" || n != 7 || p != ap {
				t.Fatal("unexpected parse result")
			}
		}); allocs != 0 {
			t.Fatalf("ipv4 parse allocated %.2f allocs/op, want 0", allocs)
		}
		buf := make([]byte, 0, 32)
		if allocs := testing.AllocsPerRun(100, func() {
			out := appendSOCKS5Addr(buf[:0], ap)
			if len(out) != 7 {
				t.Fatal("unexpected encoded len")
			}
		}); allocs != 0 {
			t.Fatalf("ipv4 append allocated %.2f allocs/op, want 0", allocs)
		}
	})

	t.Run("ipv6-roundtrip-and-4in6-unmap", func(t *testing.T) {
		ap := netip.MustParseAddrPort("[fd7a:115c:a1e0::2]:8080")
		raw := encodeSOCKS5Addr(ap)
		if len(raw) != 19 || raw[0] != socks5.AtypIPv6 {
			t.Fatalf("unexpected ipv6 header: %x", raw)
		}
		pkt := append(append([]byte(nil), raw...), []byte("v6")...)
		gotAP, dom, hdrLen, ok := parseSOCKS5Addr(pkt)
		if !ok || dom != "" || hdrLen != 19 || gotAP != ap {
			t.Fatalf("parseSOCKS5Addr ipv6 = (%v, %q, %d, %v)", gotAP, dom, hdrLen, ok)
		}
		if allocs := testing.AllocsPerRun(100, func() {
			p, d, n, valid := parseSOCKS5Addr(pkt)
			if !valid || d != "" || n != 19 || p != ap {
				t.Fatal("unexpected parse result")
			}
		}); allocs != 0 {
			t.Fatalf("ipv6 parse allocated %.2f allocs/op, want 0", allocs)
		}

		// ::ffff:100.70.0.2 encoded as AtypIPv6 should unmap cleanly to IPv4.
		mapped := make([]byte, 19)
		mapped[0] = socks5.AtypIPv6
		mapped[11] = 0xff
		mapped[12] = 0xff
		copy(mapped[13:17], []byte{100, 70, 0, 2})
		binary.BigEndian.PutUint16(mapped[17:19], 5353)
		gotMapped, _, _, ok := parseSOCKS5Addr(mapped)
		if !ok || gotMapped != netip.MustParseAddrPort("100.70.0.2:5353") {
			t.Fatalf("unmapped 4in6 = %v ok=%v", gotMapped, ok)
		}
	})

	t.Run("domain-atyp-0x03-and-malformed", func(t *testing.T) {
		mkDomain := func(host string, port uint16) []byte {
			pkt := make([]byte, 2+len(host)+2+3)
			pkt[0] = socks5.AtypDomainName
			pkt[1] = byte(len(host))
			copy(pkt[2:], host)
			binary.BigEndian.PutUint16(pkt[2+len(host):], port)
			copy(pkt[2+len(host)+2:], "abc")
			return pkt
		}

		// Domain carrying IP literal resolves without DNS.
		ap, hdrLen, ok := resolveSOCKS5AddrPort(context.Background(), mkDomain("100.70.0.2", 53), nil, nil)
		if !ok || ap != netip.MustParseAddrPort("100.70.0.2:53") || hdrLen != 2+10+2 {
			t.Fatalf("ip-literal domain = (%v, %d, %v)", ap, hdrLen, ok)
		}

		// Domain hostname uses lookup and selects allowed peer IP.
		allow := map[netip.Addr]bool{netip.MustParseAddr("100.70.0.9"): true}
		ap, hdrLen, ok = resolveSOCKS5AddrPort(
			context.Background(),
			mkDomain("peer-nine.ts.net", 9000),
			func(context.Context, string) ([]netip.Addr, error) {
				return []netip.Addr{
					netip.MustParseAddr("100.70.0.8"),
					netip.MustParseAddr("100.70.0.9"),
				}, nil
			},
			func(a netip.Addr) bool { return allow[a] },
		)
		if !ok || ap != netip.MustParseAddrPort("100.70.0.9:9000") || hdrLen != 2+16+2 {
			t.Fatalf("resolved domain = (%v, %d, %v)", ap, hdrLen, ok)
		}

		// Malformed headers must be rejected cleanly.
		for _, bad := range [][]byte{
			nil,
			{socks5.AtypIPv4, 1, 2, 3},
			{socks5.AtypIPv4, 1, 2, 3, 4, 0, 0},
			{socks5.AtypIPv6, 1, 2, 3},
			{socks5.AtypDomainName},
			{socks5.AtypDomainName, 0, 0, 80},
			{socks5.AtypDomainName, 5, 'a', 'b'},
			{socks5.AtypDomainName, 3, 'a', '.', 'b', 0, 0},
			{0x09, 1, 2, 3, 4, 0, 80},
		} {
			if _, _, _, ok := parseSOCKS5Addr(bad); ok {
				t.Fatalf("accepted malformed SOCKS5 addr %x", bad)
			}
		}
	})
}

type deadlineCountingConn struct {
	net.Conn
	readDeadlines  atomic.Int32
	writeDeadlines atomic.Int32
}

func (c *deadlineCountingConn) SetReadDeadline(t time.Time) error {
	c.readDeadlines.Add(1)
	return c.Conn.SetReadDeadline(t)
}

func (c *deadlineCountingConn) SetWriteDeadline(t time.Time) error {
	c.writeDeadlines.Add(1)
	return c.Conn.SetWriteDeadline(t)
}

func TestBridgeUDPForwardIPv4IPv6DomainAndConcurrentEcho(t *testing.T) {
	echoPC, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoPC.Close()
	echoAddr := echoPC.LocalAddr().String()
	go func() {
		buf := make([]byte, 65535)
		for {
			n, addr, err := echoPC.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = echoPC.WriteTo(buf[:n], addr)
		}
	}()

	b := NewEmbedded(t.TempDir(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	v4Peer := netip.MustParseAddr("100.70.0.2")
	v6Peer := netip.MustParseAddr("fd7a:115c:a1e0::2")
	loopbackPeer := netip.MustParseAddr("127.0.0.1")
	n := &nodeSession{
		ctx:    ctx,
		cancel: cancel,
		peers: map[netip.Addr]bool{
			v4Peer:       true,
			v6Peer:       true,
			loopbackPeer: true,
		},
	}

	var deadlineConnsMu sync.Mutex
	var deadlineConns []*deadlineCountingConn
	n.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "udp" {
			return nil, fmt.Errorf("unexpected network %s", network)
		}
		c, err := (&net.Dialer{}).DialContext(ctx, "udp", echoAddr)
		if err != nil {
			return nil, err
		}
		dc := &deadlineCountingConn{Conn: c}
		deadlineConnsMu.Lock()
		deadlineConns = append(deadlineConns, dc)
		deadlineConnsMu.Unlock()
		return dc, nil
	}
	if err := b.startBridge(n); err != nil {
		t.Fatal(err)
	}
	defer b.Disconnect(context.Background())

	bridgeAddr, err := net.ResolveUDPAddr("udp", n.listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	sendAndExpect := func(t *testing.T, client net.PacketConn, hdr []byte, payload []byte, wantRespHdr []byte) {
		t.Helper()
		pkt := append(append([]byte(nil), hdr...), payload...)
		if _, err := client.WriteTo(pkt, bridgeAddr); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 4096)
		_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
		size, _, err := client.ReadFrom(buf)
		if err != nil {
			t.Fatal(err)
		}
		gotAP, _, gotHdrLen, ok := parseSOCKS5Addr(buf[:size])
		if !ok {
			t.Fatalf("malformed response header: %x", buf[:size])
		}
		wantAP, _, _, _ := parseSOCKS5Addr(wantRespHdr)
		if gotAP != wantAP {
			t.Fatalf("response addr = %v, want %v", gotAP, wantAP)
		}
		if !bytes.Equal(buf[gotHdrLen:size], payload) {
			t.Fatalf("response payload = %q, want %q", buf[gotHdrLen:size], payload)
		}
	}

	newClient := func(t *testing.T) net.PacketConn {
		t.Helper()
		raw, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = raw.Close() })
		return n.cipher.PacketConn(NWrapPacketConn(raw))
	}

	t.Run("ipv4", func(t *testing.T) {
		c := newClient(t)
		hdr := encodeSOCKS5Addr(netip.AddrPortFrom(v4Peer, 5000))
		sendAndExpect(t, c, hdr, []byte("hello-v4"), hdr)
	})

	t.Run("ipv6", func(t *testing.T) {
		c := newClient(t)
		hdr := encodeSOCKS5Addr(netip.AddrPortFrom(v6Peer, 5001))
		sendAndExpect(t, c, hdr, []byte("hello-v6"), hdr)
	})

	t.Run("domain-atyp-0x03", func(t *testing.T) {
		c := newClient(t)
		host := "localhost"
		hdr := make([]byte, 2+len(host)+2)
		hdr[0] = socks5.AtypDomainName
		hdr[1] = byte(len(host))
		copy(hdr[2:], host)
		binary.BigEndian.PutUint16(hdr[2+len(host):], 5002)
		wantHdr := encodeSOCKS5Addr(netip.AddrPortFrom(loopbackPeer, 5002))
		sendAndExpect(t, c, hdr, []byte("hello-domain"), wantHdr)
	})

	t.Run("concurrent-echo-and-deadline-throttling", func(t *testing.T) {
		const workers = 12
		const packetsPerWorker = 25
		var wg sync.WaitGroup
		errCh := make(chan error, workers)
		for w := range workers {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				raw, err := net.ListenPacket("udp", "127.0.0.1:0")
				if err != nil {
					errCh <- err
					return
				}
				defer raw.Close()
				c := n.cipher.PacketConn(NWrapPacketConn(raw))
				target := netip.AddrPortFrom(v4Peer, uint16(6000+(id%3)))
				hdr := encodeSOCKS5Addr(target)
				buf := make([]byte, 2048)
				for i := range packetsPerWorker {
					msg := fmt.Sprintf("worker-%02d-pkt-%02d", id, i)
					pkt := append(append([]byte(nil), hdr...), msg...)
					if _, err := c.WriteTo(pkt, bridgeAddr); err != nil {
						errCh <- err
						return
					}
					_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
					sz, _, err := c.ReadFrom(buf)
					if err != nil {
						errCh <- err
						return
					}
					_, _, hLen, ok := parseSOCKS5Addr(buf[:sz])
					if !ok || string(buf[hLen:sz]) != msg {
						errCh <- fmt.Errorf("worker %d mismatch: got %q want %q", id, buf[hLen:sz], msg)
						return
					}
				}
			}(w)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			if err != nil {
				t.Fatal(err)
			}
		}

		deadlineConnsMu.Lock()
		conns := append([]*deadlineCountingConn(nil), deadlineConns...)
		deadlineConnsMu.Unlock()
		var totalWrites, totalWriteDeadlines, totalReadDeadlines int32
		totalWrites = workers * packetsPerWorker
		for _, dc := range conns {
			totalWriteDeadlines += dc.writeDeadlines.Load()
			totalReadDeadlines += dc.readDeadlines.Load()
		}
		if totalWriteDeadlines >= totalWrites || totalReadDeadlines >= totalWrites {
			t.Fatalf("SetDeadline was not throttled: writes=%d writeDeadlines=%d readDeadlines=%d",
				totalWrites, totalWriteDeadlines, totalReadDeadlines)
		}
	})
}

// NWrapPacketConn avoids importing mihomo's common/net alias directly in tests when unnecessary.
func NWrapPacketConn(pc net.PacketConn) interface {
	net.PacketConn
	WaitReadFrom() ([]byte, func(), net.Addr, error)
} {
	return &testEnhancePacketConn{PacketConn: pc}
}

type testEnhancePacketConn struct {
	net.PacketConn
}

func (c *testEnhancePacketConn) WaitReadFrom() ([]byte, func(), net.Addr, error) {
	return nil, nil, nil, errors.New("unsupported")
}

func BenchmarkSOCKS5UDPCodec(b *testing.B) {
	v4AP := netip.MustParseAddrPort("100.70.0.2:443")
	v4Pkt := append(encodeSOCKS5Addr(v4AP), bytes.Repeat([]byte("a"), 64)...)
	v6AP := netip.MustParseAddrPort("[fd7a:115c:a1e0::2]:443")
	v6Pkt := append(encodeSOCKS5Addr(v6AP), bytes.Repeat([]byte("b"), 64)...)

	b.Run("Legacy/IPv4_SplitAddr_ParseAddr", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			addr := socks5.SplitAddr(v4Pkt)
			if addr == nil {
				b.Fatal("nil addr")
			}
			dst, err := netip.ParseAddrPort(addr.String())
			if err != nil || dst != v4AP {
				b.Fatal(err)
			}
			hdr := socks5.ParseAddr(dst.String())
			if len(hdr) != 7 {
				b.Fatal("bad hdr")
			}
		}
	})

	b.Run("New/IPv4_DirectAddrPort", func(b *testing.B) {
		var out [32]byte
		b.ReportAllocs()
		for b.Loop() {
			dst, _, hdrLen, ok := parseSOCKS5Addr(v4Pkt)
			if !ok || hdrLen != 7 || dst != v4AP {
				b.Fatal("decode failed")
			}
			hdr := appendSOCKS5Addr(out[:0], dst)
			if len(hdr) != 7 {
				b.Fatal("bad hdr")
			}
		}
	})

	b.Run("Legacy/IPv6_SplitAddr_ParseAddr", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			addr := socks5.SplitAddr(v6Pkt)
			if addr == nil {
				b.Fatal("nil addr")
			}
			dst, err := netip.ParseAddrPort(addr.String())
			if err != nil || dst != v6AP {
				b.Fatal(err)
			}
			hdr := socks5.ParseAddr(dst.String())
			if len(hdr) != 19 {
				b.Fatal("bad hdr")
			}
		}
	})

	b.Run("New/IPv6_DirectAddrPort", func(b *testing.B) {
		var out [32]byte
		b.ReportAllocs()
		for b.Loop() {
			dst, _, hdrLen, ok := parseSOCKS5Addr(v6Pkt)
			if !ok || hdrLen != 19 || dst != v6AP {
				b.Fatal("decode failed")
			}
			hdr := appendSOCKS5Addr(out[:0], dst)
			if len(hdr) != 19 {
				b.Fatal("bad hdr")
			}
		}
	})
}

func BenchmarkUDPBridgeForward(b *testing.B) {
	echoPC, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer echoPC.Close()
	echoAddr := echoPC.LocalAddr().String()
	go func() {
		buf := make([]byte, 65535)
		for {
			n, addr, err := echoPC.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = echoPC.WriteTo(buf[:n], addr)
		}
	}()

	emb := NewEmbedded(b.TempDir(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	peerIP := netip.MustParseAddr("100.70.0.2")
	n := &nodeSession{
		ctx:    ctx,
		cancel: cancel,
		peers:  map[netip.Addr]bool{peerIP: true},
		dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, echoAddr)
		},
	}
	if err := emb.startBridge(n); err != nil {
		b.Fatal(err)
	}
	defer emb.Disconnect(context.Background())

	adapter, err := outbound.NewShadowSocks(outbound.ShadowSocksOption{
		Name:     "bench",
		Server:   "127.0.0.1",
		Port:     n.listener.Addr().(*net.TCPAddr).Port,
		Cipher:   "chacha20-ietf-poly1305",
		Password: n.password,
		UDP:      true,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer adapter.Close()

	metadata := &C.Metadata{NetWork: C.UDP, Type: C.INNER, DstIP: peerIP, DstPort: 22}
	conn, err := adapter.ListenPacketContext(ctx, metadata)
	if err != nil {
		b.Fatal(err)
	}
	defer conn.Close()

	dstAddr := net.UDPAddrFromAddrPort(netip.AddrPortFrom(peerIP, 22))
	payload := bytes.Repeat([]byte("x"), 512)
	readBuf := make([]byte, 2048)

	// Warm up the flow before timing.
	if _, err := conn.WriteTo(payload, dstAddr); err != nil {
		b.Fatal(err)
	}
	if _, _, err := conn.ReadFrom(readBuf); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	for b.Loop() {
		if _, err := conn.WriteTo(payload, dstAddr); err != nil {
			b.Fatal(err)
		}
		sz, _, err := conn.ReadFrom(readBuf)
		if err != nil || sz != len(payload) {
			b.Fatalf("read sz=%d err=%v", sz, err)
		}
	}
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
