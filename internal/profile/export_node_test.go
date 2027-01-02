package profile

import (
	"encoding/base64"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"gopurr/internal/patch"
)

func TestExportProxyNodeRoundTripsAll12Protocols(t *testing.T) {
	cases := []struct {
		name      string
		node      patch.ProxyNode
		wantProto string
		wantNote  bool
		check     func(t *testing.T, uriNode, yamlNode patch.ProxyNode)
	}{
		{
			name: "vless-tls-ws",
			node: patch.ProxyNode{
				Name: "VLESS WS", Type: "vless", Server: "vless.example.com", Port: 443,
				Options: map[string]any{
					"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
					"servername": "sni.example.com", "client-fingerprint": "chrome",
					"alpn": []any{"h2", "http/1.1"}, "skip-cert-verify": true,
					"network": "ws", "ws-opts": map[string]any{"path": "/ws", "headers": map[string]any{"Host": "cdn.example.com"}, "max-early-data": 2048},
				},
			},
			wantProto: "vless",
			check: func(t *testing.T, u, y patch.ProxyNode) {
				if u.Options["uuid"] != "11111111-2222-3333-4444-555555555555" || u.Options["servername"] != "sni.example.com" || u.Options["skip-cert-verify"] != true {
					t.Fatalf("vless ws uri mismatch: %+v", u.Options)
				}
				ws := u.Options["ws-opts"].(map[string]any)
				if ws["path"] != "/ws" || ws["max-early-data"] != 2048 {
					t.Fatalf("vless ws opts mismatch: %+v", ws)
				}
				if y.Options["servername"] != "sni.example.com" {
					t.Fatalf("vless ws yaml mismatch: %+v", y.Options)
				}
			},
		},
		{
			name: "vless-reality-mlkem-grpc",
			node: patch.ProxyNode{
				Name: "VLESS Reality", Type: "vless", Server: "reality.example.com", Port: 443,
				Options: map[string]any{
					"uuid": "11111111-2222-3333-4444-555555555555", "tls": true, "flow": "xtls-rprx-vision",
					"servername": "www.microsoft.com", "client-fingerprint": "firefox",
					"reality-opts": map[string]any{"public-key": "pubKeyABC", "short-id": "01ab", "support-x25519mlkem768": true},
					"network":      "grpc", "grpc-opts": map[string]any{"grpc-service-name": "mygrpc"},
				},
			},
			wantProto: "vless",
			check: func(t *testing.T, u, y patch.ProxyNode) {
				ro := u.Options["reality-opts"].(map[string]any)
				if ro["public-key"] != "pubKeyABC" || ro["short-id"] != "01ab" || ro["support-x25519mlkem768"] != true {
					t.Fatalf("vless reality opts mismatch: %+v", ro)
				}
				if u.Options["flow"] != "xtls-rprx-vision" {
					t.Fatalf("vless flow mismatch: %+v", u.Options)
				}
				goOpts := u.Options["grpc-opts"].(map[string]any)
				if goOpts["grpc-service-name"] != "mygrpc" {
					t.Fatalf("vless grpc mismatch: %+v", goOpts)
				}
			},
		},
		{
			name: "vless-h2",
			node: patch.ProxyNode{
				Name: "VLESS H2", Type: "vless", Server: "h2.example.com", Port: 443,
				Options: map[string]any{
					"uuid": "11111111-2222-3333-4444-555555555555", "tls": true,
					"network": "h2", "h2-opts": map[string]any{"path": "/h2", "host": []any{"cdn.h2.example"}},
				},
			},
			wantProto: "vless",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				h2 := u.Options["h2-opts"].(map[string]any)
				if u.Options["network"] != "h2" || h2["path"] != "/h2" {
					t.Fatalf("vless h2 mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "vmess-ws-tls",
			node: patch.ProxyNode{
				Name: "VMess WS", Type: "vmess", Server: "vmess.example.com", Port: 443,
				Options: map[string]any{
					"uuid": "11111111-2222-3333-4444-555555555555", "alterId": 0, "cipher": "aes-128-gcm",
					"tls": true, "servername": "sni.vmess.example", "alpn": []any{"h2"},
					"network": "ws", "ws-opts": map[string]any{"path": "/vws", "headers": map[string]any{"Host": "ws.vmess.example"}},
				},
			},
			wantProto: "vmess",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				if u.Options["cipher"] != "aes-128-gcm" || u.Options["tls"] != true || u.Options["servername"] != "sni.vmess.example" {
					t.Fatalf("vmess uri mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "vmess-grpc",
			node: patch.ProxyNode{
				Name: "VMess gRPC", Type: "vmess", Server: "vgrpc.example.com", Port: 443,
				Options: map[string]any{
					"uuid": "11111111-2222-3333-4444-555555555555", "alterId": 0, "cipher": "auto",
					"tls": true, "network": "grpc", "grpc-opts": map[string]any{"grpc-service-name": "vmessSvc"},
				},
			},
			wantProto: "vmess",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				goOpts := u.Options["grpc-opts"].(map[string]any)
				if u.Options["network"] != "grpc" || goOpts["grpc-service-name"] != "vmessSvc" {
					t.Fatalf("vmess grpc mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "trojan-ws",
			node: patch.ProxyNode{
				Name: "Trojan WS", Type: "trojan", Server: "trojan.example.com", Port: 443,
				Options: map[string]any{
					"password": "tr-secret!@#", "sni": "trojan.example.com", "skip-cert-verify": true,
					"client-fingerprint": "safari", "network": "ws", "ws-opts": map[string]any{"path": "/tr"},
				},
			},
			wantProto: "trojan",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				if u.Options["password"] != "tr-secret!@#" || u.Options["skip-cert-verify"] != true || u.Options["sni"] != "trojan.example.com" {
					t.Fatalf("trojan ws mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "ss-plain-and-uot",
			node: patch.ProxyNode{
				Name: "SS UOT", Type: "ss", Server: "ss.example.com", Port: 8388,
				Options: map[string]any{"cipher": "aes-256-gcm", "password": "pw:with:colon", "udp-over-tcp": true},
			},
			wantProto: "ss",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				if u.Options["cipher"] != "aes-256-gcm" || u.Options["password"] != "pw:with:colon" || u.Options["udp-over-tcp"] != true {
					t.Fatalf("ss uot mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "ss-obfs",
			node: patch.ProxyNode{
				Name: "SS Obfs", Type: "ss", Server: "obfs.example.com", Port: 8388,
				Options: map[string]any{
					"cipher": "chacha20-ietf-poly1305", "password": "secret",
					"plugin": "obfs", "plugin-opts": map[string]any{"mode": "http", "host": "bing.com"},
				},
			},
			wantProto: "ss",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				po := u.Options["plugin-opts"].(map[string]any)
				if u.Options["plugin"] != "obfs" || po["mode"] != "http" || po["host"] != "bing.com" {
					t.Fatalf("ss obfs mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "ss-v2ray-plugin",
			node: patch.ProxyNode{
				Name: "SS V2Ray", Type: "ss", Server: "v2ss.example.com", Port: 443,
				Options: map[string]any{
					"cipher": "aes-128-gcm", "password": "secret",
					"plugin": "v2ray-plugin", "plugin-opts": map[string]any{"mode": "websocket", "host": "cdn.example.com", "path": "/v2", "tls": true},
				},
			},
			wantProto: "ss",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				po := u.Options["plugin-opts"].(map[string]any)
				if u.Options["plugin"] != "v2ray-plugin" || po["tls"] != true || po["path"] != "/v2" {
					t.Fatalf("ss v2ray-plugin mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "ssr",
			node: patch.ProxyNode{
				Name: "SSR HK", Type: "ssr", Server: "ssr.example.com", Port: 8388,
				Options: map[string]any{
					"cipher": "aes-256-cfb", "password": "ssr-pw", "protocol": "auth_aes128_md5",
					"obfs": "tls1.2_ticket_auth", "obfs-param": "cloudfront.net", "protocol-param": "1:abc",
				},
			},
			wantProto: "ssr",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				if u.Options["cipher"] != "aes-256-cfb" || u.Options["password"] != "ssr-pw" || u.Options["obfs-param"] != "cloudfront.net" {
					t.Fatalf("ssr mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "hysteria2-obfs-ports",
			node: patch.ProxyNode{
				Name: "Hy2 Hop", Type: "hysteria2", Server: "hy2.example.com", Port: 443,
				Options: map[string]any{
					"password": "hy2-pass", "sni": "hy2.example.com", "obfs": "salamander", "obfs-password": "obfs-pw",
					"skip-cert-verify": true, "alpn": []any{"h3"}, "up": "50 Mbps", "down": "200 Mbps", "ports": "443,20000-20010",
				},
			},
			wantProto: "hysteria2",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				if u.Options["password"] != "hy2-pass" || u.Options["obfs"] != "salamander" || u.Options["ports"] != "443,20000-20010" || u.Options["skip-cert-verify"] != true {
					t.Fatalf("hy2 mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "hysteria",
			node: patch.ProxyNode{
				Name: "Hy1", Type: "hysteria", Server: "hy1.example.com", Port: 443,
				Options: map[string]any{
					"auth_str": "hy1-auth", "sni": "hy1.example.com", "protocol": "udp",
					"obfs": "xplus", "up": "30 Mbps", "down": "100 Mbps", "skip-cert-verify": true,
				},
			},
			wantProto: "hysteria",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				if u.Options["auth_str"] != "hy1-auth" || u.Options["sni"] != "hy1.example.com" || u.Options["skip-cert-verify"] != true {
					t.Fatalf("hy1 mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "tuic-v5",
			node: patch.ProxyNode{
				Name: "TUIC v5", Type: "tuic", Server: "tuic.example.com", Port: 443,
				Options: map[string]any{
					"uuid": "11111111-2222-3333-4444-555555555555", "password": "tpw",
					"congestion-controller": "bbr", "sni": "tuic.example.com", "alpn": []any{"h3"},
					"disable-sni": true, "udp-relay-mode": "quic",
				},
			},
			wantProto: "tuic",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				if u.Options["uuid"] != "11111111-2222-3333-4444-555555555555" || u.Options["password"] != "tpw" || u.Options["congestion-controller"] != "bbr" || u.Options["disable-sni"] != true {
					t.Fatalf("tuic v5 mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "tuic-v4",
			node: patch.ProxyNode{
				Name: "TUIC v4", Type: "tuic", Server: "tuic4.example.com", Port: 443,
				Options: map[string]any{"token": "legacy-token", "sni": "tuic4.example.com"},
			},
			wantProto: "tuic",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				if u.Options["token"] != "legacy-token" {
					t.Fatalf("tuic v4 mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "wireguard-full",
			node: patch.ProxyNode{
				Name: "WG IPv6", Type: "wireguard", Server: "2001:db8::1", Port: 51820,
				Options: map[string]any{
					"private-key": "privKey=", "public-key": "pubKey=", "pre-shared-key": "psk=",
					"ip": "10.0.0.2", "ipv6": "fd00::2", "mtu": 1280, "reserved": []any{1, 2, 3},
				},
			},
			wantProto: "wireguard",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				if u.Server != "2001:db8::1" || u.Options["private-key"] != "privKey=" || u.Options["public-key"] != "pubKey=" || u.Options["pre-shared-key"] != "psk=" || u.Options["mtu"] != 1280 || u.Options["ipv6"] != "fd00::2" {
					t.Fatalf("wireguard mismatch: %+v", u)
				}
			},
		},
		{
			name: "socks5",
			node: patch.ProxyNode{
				Name: "SOCKS5", Type: "socks5", Server: "socks.example.com", Port: 1080,
				Options: map[string]any{"username": "alice", "password": "bob"},
			},
			wantProto: "socks5",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				if u.Options["username"] != "alice" || u.Options["password"] != "bob" {
					t.Fatalf("socks5 mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "http-and-https",
			node: patch.ProxyNode{
				Name: "HTTPS Proxy", Type: "http", Server: "http.example.com", Port: 8443,
				Options: map[string]any{"username": "u1", "password": "p1", "tls": true, "sni": "http.example.com", "skip-cert-verify": true},
			},
			wantProto: "http",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				if u.Options["username"] != "u1" || u.Options["password"] != "p1" || u.Options["tls"] != true || u.Options["skip-cert-verify"] != true {
					t.Fatalf("https mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "anytls",
			node: patch.ProxyNode{
				Name: "AnyTLS", Type: "anytls", Server: "any.example.com", Port: 443,
				Options: map[string]any{"password": "anypw", "sni": "any.example.com", "skip-cert-verify": true, "fingerprint": "sha256pin"},
			},
			wantProto: "anytls",
			check: func(t *testing.T, u, _ patch.ProxyNode) {
				if u.Options["password"] != "anypw" || u.Options["sni"] != "any.example.com" || u.Options["skip-cert-verify"] != true || u.Options["fingerprint"] != "sha256pin" {
					t.Fatalf("anytls mismatch: %+v", u.Options)
				}
			},
		},
		{
			name: "mihomo-extra-option-note",
			node: patch.ProxyNode{
				Name: "Relay Node", Type: "trojan", Server: "relay.example.com", Port: 443,
				Options: map[string]any{"password": "pw", "dialer-proxy": "Jump"},
			},
			wantProto: "trojan",
			wantNote:  true,
			check: func(t *testing.T, _, y patch.ProxyNode) {
				if y.Options["dialer-proxy"] != "Jump" {
					t.Fatalf("yaml lost dialer-proxy: %+v", y.Options)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exported, err := ExportProxyNode(tc.node)
			if err != nil {
				t.Fatalf("ExportProxyNode failed: %v", err)
			}
			if !exported.URISupported || exported.URI == "" {
				t.Fatalf("expected URI for %s, got %+v", tc.name, exported)
			}
			if tc.wantNote && exported.URINote == "" {
				t.Fatalf("expected URINote for %s, got empty", tc.name)
			}
			if !tc.wantNote && exported.URINote != "" {
				t.Fatalf("unexpected URINote for %s: %q", tc.name, exported.URINote)
			}
			if !strings.HasPrefix(exported.YAML, "proxies:\n") || !strings.HasSuffix(exported.FileName, ".yaml") {
				t.Fatalf("unexpected YAML/fileName: %+v", exported)
			}

			uriParsed := ParseProxyInputsWithMode(exported.URI, "nodes")
			if uriParsed.Kind != "nodes" || len(uriParsed.Nodes) != 1 {
				t.Fatalf("URI round-trip parse failed for %s: uri=%q res=%+v", tc.name, exported.URI, uriParsed)
			}
			yamlParsed := ParseProxyInputs(exported.YAML)
			if yamlParsed.Kind != "nodes" || len(yamlParsed.Nodes) != 1 {
				t.Fatalf("YAML round-trip parse failed for %s: yaml=%q res=%+v", tc.name, exported.YAML, yamlParsed)
			}
			u, y := uriParsed.Nodes[0], yamlParsed.Nodes[0]
			if u.Type != tc.wantProto || y.Type != tc.wantProto {
				t.Fatalf("type mismatch: uri=%s yaml=%s want=%s", u.Type, y.Type, tc.wantProto)
			}
			if u.Server != tc.node.Server || u.Port != tc.node.Port {
				t.Fatalf("endpoint mismatch: got %s:%d want %s:%d (uri=%q)", u.Server, u.Port, tc.node.Server, tc.node.Port, exported.URI)
			}
			if tc.check != nil {
				tc.check(t, u, y)
			}
		})
	}
}

func TestExportProxyNodeUnsupportedProtocolAndValidation(t *testing.T) {
	exported, err := ExportProxyNode(patch.ProxyNode{
		Name: "Snell SG", Type: "snell", Server: "snell.example.com", Port: 443,
		Options: map[string]any{"psk": "snell-psk", "version": 4},
	})
	if err != nil {
		t.Fatal(err)
	}
	if exported.URISupported || exported.URI != "" || exported.URINote == "" {
		t.Fatalf("expected unsupported URI for snell: %+v", exported)
	}
	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal([]byte(exported.YAML), &doc); err != nil || len(doc.Proxies) != 1 || doc.Proxies[0]["psk"] != "snell-psk" {
		t.Fatalf("snell YAML not lossless: %s (%v)", exported.YAML, err)
	}

	if _, err := ExportProxyNode(patch.ProxyNode{Name: "DIRECT", Type: "direct", Server: "127.0.0.1", Port: 80}); err == nil {
		t.Fatal("builtin policy should not export")
	}
}

func TestResolveProviderProxyNodeYAMLAndBase64(t *testing.T) {
	rawYAML := []byte("proxies:\n  - {name: HK 01, type: trojan, server: hk.example.com, port: 443, password: pw}\n")
	node, ok := ResolveProviderProxyNode(rawYAML, "[P] ", " #1", "[P] HK 01 #1")
	if !ok || node.Name != "[P] HK 01 #1" || node.Options["password"] != "pw" {
		t.Fatalf("yaml provider lookup failed: %+v %v", node, ok)
	}

	rawB64 := []byte(base64.StdEncoding.EncodeToString([]byte("trojan://b64pw@jp.example.com:443#JP%2001\n")))
	node2, ok := ResolveProviderProxyNode(rawB64, "Sub-", "", "Sub-JP 01")
	if !ok || node2.Name != "Sub-JP 01" || node2.Options["password"] != "b64pw" {
		t.Fatalf("base64 provider lookup failed: %+v %v", node2, ok)
	}
}
