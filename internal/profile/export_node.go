package profile

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"gopurr/internal/localize"
	"gopurr/internal/patch"
)

// NodeExport holds both the standard share URI (when the protocol supports one)
// and lossless Clash/mihomo YAML for exporting a single proxy node.
type NodeExport struct {
	Name         string `json:"name"`
	Type         string `json:"type"`
	URI          string `json:"uri,omitempty"`
	URISupported bool   `json:"uriSupported"`
	URINote      string `json:"uriNote,omitempty"`
	YAML         string `json:"yaml"`
	FileName     string `json:"fileName"`
}

var builtinExportNames = map[string]bool{
	"DIRECT": true, "REJECT": true, "REJECT-DROP": true,
	"PASS": true, "COMPATIBLE": true, "PASS-RULE": true, "GLOBAL": true,
}

var orderedExportKeys = []string{
	"name", "type", "server", "port",
	"uuid", "password", "username", "token", "auth_str", "auth-str", "auth",
	"cipher", "alterId", "encryption", "flow",
	"protocol", "protocol-param", "obfs", "obfs-password", "obfs-param",
	"private-key", "public-key", "pre-shared-key", "ip", "ipv6", "mtu", "reserved",
	"ports", "up", "down", "congestion-controller", "udp-relay-mode",
	"plugin", "plugin-opts",
	"udp", "udp-over-tcp", "xudp", "packet-addr",
	"tls", "servername", "sni", "disable-sni", "client-fingerprint", "fingerprint",
	"alpn", "skip-cert-verify", "reality-opts",
	"network", "ws-opts", "grpc-opts", "h2-opts", "http-opts",
}

// ExportProxyNode renders a single proxy node as lossless Clash YAML and, for
// supported protocols, a share URI matching ParseProxyInputsWithMode.
func ExportProxyNode(node patch.ProxyNode) (NodeExport, error) {
	opts := patch.MergeProxyOptions(nil, node.Options)
	typ := strings.TrimSpace(node.Type)
	if typ == "" {
		typ = optString(opts, "type")
	}
	typ = normalizeExportProtocol(typ)
	if typ == "" {
		return NodeExport{}, fmt.Errorf("%s", localize.Text("节点缺少协议类型"))
	}
	server := strings.TrimSpace(node.Server)
	if server == "" || strings.IndexFunc(server, unicode.IsSpace) >= 0 || strings.IndexFunc(server, unicode.IsControl) >= 0 {
		return NodeExport{}, fmt.Errorf("%s", localize.Text("节点服务器地址无效"))
	}
	if node.Port < 1 || node.Port > 65535 {
		return NodeExport{}, fmt.Errorf("%s", localize.Text("节点端口须为 1–65535"))
	}
	name := strings.TrimSpace(node.Name)
	if builtinExportNames[name] {
		return NodeExport{}, fmt.Errorf("%s", localize.Text("内置策略不支持导出为节点"))
	}
	if name == "" {
		name = fmt.Sprintf("%s-%s:%d", typ, server, node.Port)
	}

	opts["type"] = typ
	entry := patch.MergeProxyOptions(nil, opts)
	entry["name"] = name
	entry["type"] = typ
	entry["server"] = server
	entry["port"] = node.Port

	yamlBytes, err := marshalOrderedSingleProxyYAML(entry)
	if err != nil {
		return NodeExport{}, fmt.Errorf(localize.Text("生成节点 YAML 失败: %w"), err)
	}

	res := NodeExport{
		Name:     name,
		Type:     typ,
		YAML:     string(yamlBytes),
		FileName: ExportFileName(name),
	}

	uri, supported, note := buildProxyShareURI(name, typ, server, node.Port, opts)
	res.URI = uri
	res.URISupported = supported
	res.URINote = note
	return res, nil
}

// ResolveProviderProxyNode locates a named node (with optional prefix/suffix)
// inside cached provider bytes (Clash YAML or Base64/URI list).
func ResolveProviderProxyNode(raw []byte, prefix, suffix, targetName string) (patch.ProxyNode, bool) {
	if len(raw) == 0 || targetName == "" {
		return patch.ProxyNode{}, false
	}
	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if yaml.Unmarshal(raw, &doc) == nil && len(doc.Proxies) > 0 {
		for _, m := range doc.Proxies {
			rawName, _ := m["name"].(string)
			fullName := prefix + rawName + suffix
			if fullName != targetName {
				continue
			}
			node, err := mapToProxyNode(m)
			if err != nil {
				continue
			}
			node.Name = targetName
			return node, true
		}
	}
	parsed := ParseProxyInputsWithMode(string(raw), "nodes")
	for _, n := range parsed.Nodes {
		if prefix+n.Name+suffix == targetName {
			n.Name = targetName
			return n, true
		}
	}
	return patch.ProxyNode{}, false
}

func normalizeExportProtocol(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "shadowsocks":
		return "ss"
	case "hy2":
		return "hysteria2"
	case "wg":
		return "wireguard"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func marshalOrderedSingleProxyYAML(entry map[string]any) ([]byte, error) {
	mapping := &yaml.Node{Kind: yaml.MappingNode}
	used := make(map[string]bool, len(entry))
	appendKey := func(k string) error {
		v, ok := entry[k]
		if !ok {
			return nil
		}
		used[k] = true
		var valNode yaml.Node
		if err := valNode.Encode(v); err != nil {
			return err
		}
		mapping.Content = append(mapping.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k}, &valNode)
		return nil
	}
	for _, k := range orderedExportKeys {
		if err := appendKey(k); err != nil {
			return nil, err
		}
	}
	var rest []string
	for k := range entry {
		if !used[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		if err := appendKey(k); err != nil {
			return nil, err
		}
	}
	root := &yaml.Node{
		Kind: yaml.MappingNode,
		Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Value: "proxies"},
			{Kind: yaml.SequenceNode, Content: []*yaml.Node{mapping}},
		},
	}
	return yaml.Marshal(root)
}

func buildProxyShareURI(name, typ, server string, port int, opts map[string]any) (string, bool, string) {
	consumed := map[string]bool{
		"name": true, "type": true, "server": true, "port": true,
	}
	consume := func(keys ...string) {
		for _, k := range keys {
			consumed[k] = true
		}
	}
	hostPort := net.JoinHostPort(server, strconv.Itoa(port))
	frag := "#" + url.PathEscape(name)
	unsupportedNote := localize.Text("该协议暂无通用分享链接格式，请使用 Clash YAML 导出")
	omittedNote := localize.Text("分享链接不含部分 Mihomo 高级字段；完整配置请使用 Clash YAML")

	var (
		uri         string
		extraOmit   bool
		wsExtraOmit bool
	)

	switch typ {
	case "vless":
		uuid := optString(opts, "uuid")
		if uuid == "" {
			return "", false, unsupportedNote
		}
		consume("uuid", "encryption", "flow", "tls", "servername", "sni", "client-fingerprint", "fingerprint", "alpn", "skip-cert-verify", "reality-opts", "packet-addr", "xudp", "network", "ws-opts", "grpc-opts", "h2-opts", "http-opts")
		q := url.Values{}
		if enc := optString(opts, "encryption"); enc != "" {
			q.Set("encryption", enc)
		}
		if flow := optString(opts, "flow"); flow != "" {
			q.Set("flow", flow)
		}
		tlsOn := optBool(opts, "tls")
		reality := optMap(opts, "reality-opts")
		pbk := optString(reality, "public-key")
		if pbk != "" {
			q.Set("security", "reality")
			q.Set("pbk", pbk)
			if sid := optString(reality, "short-id"); sid != "" {
				q.Set("sid", sid)
			}
			if v, ok := reality["support-x25519mlkem768"].(bool); ok {
				q.Set("support-x25519mlkem768", strconv.FormatBool(v))
			}
			if hasUnconsumedKeys(reality, "public-key", "short-id", "support-x25519mlkem768") {
				extraOmit = true
			}
		} else if tlsOn {
			q.Set("security", "tls")
			if len(reality) > 0 {
				extraOmit = true
			}
		} else {
			q.Set("security", "none")
			if len(reality) > 0 {
				extraOmit = true
			}
		}
		if sni := firstNonEmpty(optString(opts, "servername"), optString(opts, "sni")); sni != "" {
			q.Set("sni", sni)
		}
		if fp := optString(opts, "client-fingerprint"); fp != "" {
			q.Set("fp", fp)
		}
		if alpn := optStringSlice(opts, "alpn"); len(alpn) > 0 {
			q.Set("alpn", strings.Join(alpn, ","))
		}
		if pcs := optString(opts, "fingerprint"); pcs != "" {
			q.Set("pcs", pcs)
		}
		if optBool(opts, "skip-cert-verify") {
			q.Set("insecure", "1")
		}
		if optBool(opts, "packet-addr") {
			q.Set("packetEncoding", "packet")
		} else if _, hasXUDP := opts["xudp"]; hasXUDP && !optBool(opts, "xudp") {
			q.Set("packetEncoding", "none")
		}
		wsExtraOmit = applyVTransportQuery(q, opts)
		uri = "vless://" + url.User(uuid).String() + "@" + hostPort + encodeQuery(q) + frag

	case "vmess":
		uuid := optString(opts, "uuid")
		if uuid == "" {
			return "", false, unsupportedNote
		}
		consume("uuid", "alterId", "cipher", "tls", "servername", "sni", "alpn", "network", "ws-opts", "grpc-opts", "h2-opts", "http-opts")
		netType := strings.ToLower(optString(opts, "network"))
		if netType == "" {
			netType = "tcp"
		}
		vNet, vType, vHost, vPath := netType, "none", "", ""
		switch netType {
		case "tcp":
		case "ws":
			ws := optMap(opts, "ws-opts")
			vPath = optString(ws, "path")
			vHost, wsExtraOmit = extractHostHeader(optMap(ws, "headers"), false)
			if hasUnconsumedKeys(ws, "path", "headers") {
				extraOmit = true
			}
		case "grpc":
			grpc := optMap(opts, "grpc-opts")
			vPath = optString(grpc, "grpc-service-name")
			if hasUnconsumedKeys(grpc, "grpc-service-name") {
				extraOmit = true
			}
		case "http":
			vNet, vType = "tcp", "http"
			httpOpts := optMap(opts, "http-opts")
			if paths := optStringSlice(httpOpts, "path"); len(paths) > 0 {
				vPath = paths[0]
			}
			vHost, wsExtraOmit = extractHostHeader(optMap(httpOpts, "headers"), true)
			if hasUnconsumedKeys(httpOpts, "path", "headers") {
				extraOmit = true
			}
		case "h2":
			vNet = "http"
			h2Opts := optMap(opts, "h2-opts")
			vPath = optString(h2Opts, "path")
			if hosts := optStringSlice(h2Opts, "host"); len(hosts) > 0 {
				vHost = hosts[0]
			}
			if hasUnconsumedKeys(h2Opts, "path", "host") {
				extraOmit = true
			}
		default:
			extraOmit = true
		}
		if optBool(opts, "skip-cert-verify") {
			extraOmit = true
		}
		if len(optMap(opts, "reality-opts")) > 0 {
			extraOmit = true
		}
		if optString(opts, "client-fingerprint") != "" {
			extraOmit = true
		}
		payload := map[string]any{
			"v":    "2",
			"ps":   name,
			"add":  server,
			"port": strconv.Itoa(port),
			"id":   uuid,
			"aid":  strconv.Itoa(optInt(opts, "alterId")),
			"scy":  firstNonEmpty(optString(opts, "cipher"), "auto"),
			"net":  vNet,
			"type": vType,
			"host": vHost,
			"path": vPath,
		}
		if optBool(opts, "tls") {
			payload["tls"] = "tls"
		}
		if sni := firstNonEmpty(optString(opts, "servername"), optString(opts, "sni")); sni != "" {
			payload["sni"] = sni
		}
		if alpn := optStringSlice(opts, "alpn"); len(alpn) > 0 {
			payload["alpn"] = strings.Join(alpn, ",")
		}
		body, _ := json.Marshal(payload)
		uri = "vmess://" + base64.StdEncoding.EncodeToString(body)

	case "trojan":
		password := optString(opts, "password")
		if password == "" {
			return "", false, unsupportedNote
		}
		consume("password", "sni", "servername", "alpn", "skip-cert-verify", "client-fingerprint", "fingerprint", "network", "ws-opts", "grpc-opts")
		q := url.Values{}
		if sni := firstNonEmpty(optString(opts, "sni"), optString(opts, "servername")); sni != "" {
			q.Set("sni", sni)
		}
		if alpn := optStringSlice(opts, "alpn"); len(alpn) > 0 {
			q.Set("alpn", strings.Join(alpn, ","))
		}
		if optBool(opts, "skip-cert-verify") {
			q.Set("allowInsecure", "1")
		}
		if fp := optString(opts, "client-fingerprint"); fp != "" {
			q.Set("fp", fp)
		}
		if pcs := optString(opts, "fingerprint"); pcs != "" {
			q.Set("pcs", pcs)
		}
		netType := strings.ToLower(optString(opts, "network"))
		if netType != "" {
			q.Set("type", netType)
		}
		switch netType {
		case "", "tcp":
		case "ws":
			ws := optMap(opts, "ws-opts")
			if path := optString(ws, "path"); path != "" {
				q.Set("path", path)
			}
			host, extra := extractHostHeader(optMap(ws, "headers"), false)
			if host != "" {
				q.Set("host", host)
			}
			wsExtraOmit = extra
			if hasUnconsumedKeys(ws, "path", "headers") {
				extraOmit = true
			}
		case "grpc":
			grpc := optMap(opts, "grpc-opts")
			if svc := optString(grpc, "grpc-service-name"); svc != "" {
				q.Set("serviceName", svc)
			}
			if hasUnconsumedKeys(grpc, "grpc-service-name") {
				extraOmit = true
			}
		default:
			extraOmit = true
		}
		uri = "trojan://" + url.User(password).String() + "@" + hostPort + encodeQuery(q) + frag

	case "ss":
		cipher := optString(opts, "cipher")
		password := optString(opts, "password")
		if cipher == "" {
			return "", false, unsupportedNote
		}
		consume("cipher", "password", "udp-over-tcp", "plugin", "plugin-opts")
		userInfo := base64.RawURLEncoding.EncodeToString([]byte(cipher + ":" + password))
		q := url.Values{}
		if optBool(opts, "udp-over-tcp") {
			q.Set("uot", "1")
		}
		if plugin := strings.ToLower(optString(opts, "plugin")); plugin != "" {
			popts := optMap(opts, "plugin-opts")
			switch plugin {
			case "obfs":
				parts := []string{"obfs-local"}
				if mode := optString(popts, "mode"); mode != "" {
					parts = append(parts, "obfs="+mode)
				}
				if host := optString(popts, "host"); host != "" {
					parts = append(parts, "obfs-host="+host)
				}
				q.Set("plugin", strings.Join(parts, ";"))
				if hasUnconsumedKeys(popts, "mode", "host") {
					extraOmit = true
				}
			case "v2ray-plugin":
				parts := []string{"v2ray-plugin"}
				if mode := optString(popts, "mode"); mode != "" {
					parts = append(parts, "mode="+mode)
				}
				if host := optString(popts, "host"); host != "" {
					parts = append(parts, "host="+host)
				}
				if path := optString(popts, "path"); path != "" {
					parts = append(parts, "path="+path)
				}
				if optBool(popts, "tls") {
					parts = append(parts, "tls")
				}
				q.Set("plugin", strings.Join(parts, ";"))
				if hasUnconsumedKeys(popts, "mode", "host", "path", "tls") {
					extraOmit = true
				}
			default:
				extraOmit = true
			}
		}
		queryPart := encodeQuery(q)
		if queryPart != "" {
			queryPart = "/" + queryPart
		}
		uri = "ss://" + userInfo + "@" + hostPort + queryPart + frag

	case "ssr":
		cipher := optString(opts, "cipher")
		password := optString(opts, "password")
		proto := firstNonEmpty(optString(opts, "protocol"), "origin")
		obfs := firstNonEmpty(optString(opts, "obfs"), "plain")
		if cipher == "" {
			return "", false, unsupportedNote
		}
		consume("cipher", "password", "protocol", "obfs", "obfs-param", "protocol-param")
		q := url.Values{}
		if obfsParam := optString(opts, "obfs-param"); obfsParam != "" {
			q.Set("obfsparam", base64.RawURLEncoding.EncodeToString([]byte(obfsParam)))
		}
		if protoParam := optString(opts, "protocol-param"); protoParam != "" {
			q.Set("protoparam", base64.RawURLEncoding.EncodeToString([]byte(protoParam)))
		}
		q.Set("remarks", base64.RawURLEncoding.EncodeToString([]byte(name)))
		raw := fmt.Sprintf("%s:%d:%s:%s:%s:%s/?%s",
			server, port, proto, cipher, obfs,
			base64.RawURLEncoding.EncodeToString([]byte(password)),
			q.Encode(),
		)
		uri = "ssr://" + base64.RawURLEncoding.EncodeToString([]byte(raw))

	case "hysteria2":
		password := optString(opts, "password")
		if password == "" {
			return "", false, unsupportedNote
		}
		consume("password", "sni", "servername", "obfs", "obfs-password", "skip-cert-verify", "alpn", "fingerprint", "up", "down", "ports")
		targetHostPort := hostPort
		if ports := optString(opts, "ports"); ports != "" {
			if !strings.Contains(server, ":") {
				targetHostPort = server + ":" + ports
			} else {
				extraOmit = true
			}
		}
		q := url.Values{}
		if sni := firstNonEmpty(optString(opts, "sni"), optString(opts, "servername")); sni != "" {
			q.Set("sni", sni)
		}
		if obfs := optString(opts, "obfs"); obfs != "" {
			q.Set("obfs", obfs)
		}
		if obfsPass := optString(opts, "obfs-password"); obfsPass != "" {
			q.Set("obfs-password", obfsPass)
		}
		if optBool(opts, "skip-cert-verify") {
			q.Set("insecure", "1")
		}
		if alpn := optStringSlice(opts, "alpn"); len(alpn) > 0 {
			q.Set("alpn", strings.Join(alpn, ","))
		}
		if fp := optString(opts, "fingerprint"); fp != "" {
			q.Set("pinSHA256", fp)
		}
		if up := optString(opts, "up"); up != "" {
			q.Set("up", up)
		}
		if down := optString(opts, "down"); down != "" {
			q.Set("down", down)
		}
		userPart := url.User(password).String()
		if usr, pwd, ok := strings.Cut(password, ":"); ok {
			userPart = url.UserPassword(usr, pwd).String()
		}
		uri = "hysteria2://" + userPart + "@" + targetHostPort + encodeQuery(q) + frag

	case "hysteria":
		consume("auth_str", "auth-str", "auth", "sni", "servername", "protocol", "obfs", "up", "down", "alpn", "skip-cert-verify")
		q := url.Values{}
		if auth := firstNonEmpty(optString(opts, "auth_str"), optString(opts, "auth-str"), optString(opts, "auth")); auth != "" {
			q.Set("auth", auth)
		}
		if sni := firstNonEmpty(optString(opts, "sni"), optString(opts, "servername")); sni != "" {
			q.Set("peer", sni)
		}
		if proto := optString(opts, "protocol"); proto != "" {
			q.Set("protocol", proto)
		}
		if obfs := optString(opts, "obfs"); obfs != "" {
			q.Set("obfs", obfs)
		}
		if up := optString(opts, "up"); up != "" {
			q.Set("up", up)
		}
		if down := optString(opts, "down"); down != "" {
			q.Set("down", down)
		}
		if alpn := optStringSlice(opts, "alpn"); len(alpn) > 0 {
			q.Set("alpn", strings.Join(alpn, ","))
		}
		if optBool(opts, "skip-cert-verify") {
			q.Set("insecure", "1")
		}
		uri = "hysteria://" + hostPort + encodeQuery(q) + frag

	case "tuic":
		uuid := optString(opts, "uuid")
		password := optString(opts, "password")
		token := optString(opts, "token")
		var userPart string
		if uuid != "" && password != "" {
			userPart = url.UserPassword(uuid, password).String()
		} else if token != "" {
			userPart = url.User(token).String()
		} else {
			return "", false, unsupportedNote
		}
		consume("uuid", "password", "token", "congestion-controller", "alpn", "sni", "servername", "disable-sni", "udp-relay-mode")
		q := url.Values{}
		if cc := optString(opts, "congestion-controller"); cc != "" {
			q.Set("congestion_control", cc)
		}
		if alpn := optStringSlice(opts, "alpn"); len(alpn) > 0 {
			q.Set("alpn", strings.Join(alpn, ","))
		}
		if sni := firstNonEmpty(optString(opts, "sni"), optString(opts, "servername")); sni != "" {
			q.Set("sni", sni)
		}
		if optBool(opts, "disable-sni") {
			q.Set("disable_sni", "1")
		}
		if mode := optString(opts, "udp-relay-mode"); mode != "" {
			q.Set("udp_relay_mode", mode)
		}
		uri = "tuic://" + userPart + "@" + hostPort + encodeQuery(q) + frag

	case "wireguard":
		privKey := optString(opts, "private-key")
		pubKey := optString(opts, "public-key")
		if privKey == "" || pubKey == "" {
			return "", false, unsupportedNote
		}
		consume("private-key", "public-key", "pre-shared-key", "ip", "ipv6", "mtu", "reserved")
		q := url.Values{}
		q.Set("publickey", pubKey)
		if psk := optString(opts, "pre-shared-key"); psk != "" {
			q.Set("presharedkey", psk)
		}
		var addrs []string
		if ip := optString(opts, "ip"); ip != "" {
			addrs = append(addrs, ip)
		}
		if ipv6 := optString(opts, "ipv6"); ipv6 != "" {
			addrs = append(addrs, ipv6)
		}
		if len(addrs) > 0 {
			q.Set("address", strings.Join(addrs, ","))
		}
		if mtu := optInt(opts, "mtu"); mtu > 0 {
			q.Set("mtu", strconv.Itoa(mtu))
		}
		if res := formatWGReserved(opts["reserved"]); res != "" {
			q.Set("reserved", res)
		}
		uri = "wireguard://" + url.User(privKey).String() + "@" + hostPort + encodeQuery(q) + frag

	case "socks5":
		consume("username", "password", "sni", "servername", "skip-cert-verify")
		auth := formatBasicUserInfo(optString(opts, "username"), optString(opts, "password"))
		q := url.Values{}
		if sni := firstNonEmpty(optString(opts, "sni"), optString(opts, "servername")); sni != "" {
			q.Set("sni", sni)
		}
		if optBool(opts, "skip-cert-verify") {
			q.Set("insecure", "1")
		}
		uri = "socks5://" + auth + hostPort + encodeQuery(q) + frag

	case "http":
		consume("username", "password", "tls", "sni", "servername", "skip-cert-verify")
		scheme := "http"
		if optBool(opts, "tls") {
			scheme = "https"
		}
		auth := formatBasicUserInfo(optString(opts, "username"), optString(opts, "password"))
		q := url.Values{}
		if sni := firstNonEmpty(optString(opts, "sni"), optString(opts, "servername")); sni != "" {
			q.Set("sni", sni)
		}
		if optBool(opts, "skip-cert-verify") {
			q.Set("insecure", "1")
		}
		uri = scheme + "://" + auth + hostPort + encodeQuery(q) + frag

	case "anytls":
		password := optString(opts, "password")
		if password == "" {
			return "", false, unsupportedNote
		}
		consume("password", "sni", "servername", "skip-cert-verify", "fingerprint")
		q := url.Values{}
		if sni := firstNonEmpty(optString(opts, "sni"), optString(opts, "servername")); sni != "" {
			q.Set("sni", sni)
		}
		if optBool(opts, "skip-cert-verify") {
			q.Set("insecure", "1")
		}
		if hpkp := optString(opts, "fingerprint"); hpkp != "" {
			q.Set("hpkp", hpkp)
		}
		uri = "anytls://" + url.User(password).String() + "@" + hostPort + encodeQuery(q) + frag

	default:
		return "", false, unsupportedNote
	}

	if extraOmit || wsExtraOmit || hasUnconsumedOptionKeys(opts, consumed) {
		return uri, true, omittedNote
	}
	return uri, true, ""
}

func applyVTransportQuery(q url.Values, opts map[string]any) bool {
	netType := strings.ToLower(optString(opts, "network"))
	if netType == "" {
		netType = "tcp"
	}
	switch netType {
	case "tcp":
		q.Set("type", "tcp")
		return false
	case "ws", "httpupgrade":
		q.Set("type", netType)
		ws := optMap(opts, "ws-opts")
		if path := optString(ws, "path"); path != "" {
			q.Set("path", path)
		}
		host, extra := extractHostHeader(optMap(ws, "headers"), false)
		if host != "" {
			q.Set("host", host)
		}
		if ed := optInt(ws, "max-early-data"); ed > 0 {
			q.Set("ed", strconv.Itoa(ed))
		}
		if eh := optString(ws, "early-data-header-name"); eh != "" && !(netType == "ws" && optInt(ws, "max-early-data") > 0 && eh == "Sec-WebSocket-Protocol") {
			q.Set("eh", eh)
		}
		return extra || hasUnconsumedKeys(ws, "path", "headers", "max-early-data", "early-data-header-name", "v2ray-http-upgrade-fast-open")
	case "grpc":
		q.Set("type", "grpc")
		grpc := optMap(opts, "grpc-opts")
		if svc := optString(grpc, "grpc-service-name"); svc != "" {
			q.Set("serviceName", svc)
		}
		return hasUnconsumedKeys(grpc, "grpc-service-name")
	case "http":
		q.Set("type", "tcp")
		q.Set("headerType", "http")
		httpOpts := optMap(opts, "http-opts")
		if paths := optStringSlice(httpOpts, "path"); len(paths) > 0 && paths[0] != "" {
			q.Set("path", paths[0])
		}
		host, extra := extractHostHeader(optMap(httpOpts, "headers"), true)
		if host != "" {
			q.Set("host", host)
		}
		if method := optString(httpOpts, "method"); method != "" {
			q.Set("method", method)
		}
		return extra || hasUnconsumedKeys(httpOpts, "path", "headers", "method")
	case "h2":
		q.Set("type", "http")
		h2Opts := optMap(opts, "h2-opts")
		if path := optString(h2Opts, "path"); path != "" {
			q.Set("path", path)
		}
		if hosts := optStringSlice(h2Opts, "host"); len(hosts) > 0 && hosts[0] != "" {
			q.Set("host", hosts[0])
		}
		return hasUnconsumedKeys(h2Opts, "path", "host")
	default:
		q.Set("type", netType)
		return true
	}
}

func extractHostHeader(headers map[string]any, allowSlice bool) (string, bool) {
	if len(headers) == 0 {
		return "", false
	}
	var host string
	extra := false
	for k, v := range headers {
		lk := strings.ToLower(k)
		if lk == "host" {
			if s, ok := v.(string); ok {
				host = s
			} else if allowSlice {
				if list := anyToStrings(v); len(list) > 0 {
					host = list[0]
					if len(list) > 1 {
						extra = true
					}
				}
			}
			continue
		}
		if lk == "user-agent" {
			continue
		}
		extra = true
	}
	return host, extra
}

func hasUnconsumedKeys(m map[string]any, allowed ...string) bool {
	if len(m) == 0 {
		return false
	}
	set := make(map[string]bool, len(allowed))
	for _, k := range allowed {
		set[k] = true
	}
	for k, v := range m {
		if set[k] || v == nil {
			continue
		}
		if s, ok := v.(string); ok && s == "" {
			continue
		}
		return true
	}
	return false
}

func hasUnconsumedOptionKeys(opts map[string]any, consumed map[string]bool) bool {
	for k, v := range opts {
		if consumed[k] || v == nil {
			continue
		}
		if s, ok := v.(string); ok && s == "" {
			continue
		}
		switch k {
		case "udp", "xudp":
			if b, ok := v.(bool); ok && b {
				continue
			}
		case "tls", "skip-cert-verify":
			if b, ok := v.(bool); ok && !b {
				continue
			}
		}
		return true
	}
	return false
}

func formatBasicUserInfo(username, password string) string {
	if username == "" && password == "" {
		return ""
	}
	if password == "" {
		return url.User(username).String() + "@"
	}
	return url.UserPassword(username, password).String() + "@"
}

func formatWGReserved(v any) string {
	if v == nil {
		return ""
	}
	switch r := v.(type) {
	case string:
		return strings.TrimSpace(r)
	case []int:
		parts := make([]string, len(r))
		for i, n := range r {
			parts[i] = strconv.Itoa(n)
		}
		return strings.Join(parts, ",")
	case []any:
		parts := make([]string, 0, len(r))
		for _, item := range r {
			parts = append(parts, fmt.Sprint(item))
		}
		return strings.Join(parts, ",")
	default:
		return ""
	}
}

func encodeQuery(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

func optString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func optBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	switch v := m[key].(type) {
	case bool:
		return v
	case string:
		b, _ := strconv.ParseBool(strings.TrimSpace(v))
		return b
	default:
		return false
	}
}

func optInt(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	n, _ := parsePortValue(m[key])
	return n
}

func optMap(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	v, _ := m[key].(map[string]any)
	return v
}

func optStringSlice(m map[string]any, key string) []string {
	if m == nil {
		return nil
	}
	return anyToStrings(m[key])
}

func anyToStrings(v any) []string {
	switch list := v.(type) {
	case []string:
		return list
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			s := strings.TrimSpace(fmt.Sprint(item))
			if s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		s := strings.TrimSpace(list)
		if s == "" {
			return nil
		}
		return []string{s}
	default:
		return nil
	}
}
