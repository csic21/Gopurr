package core

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/metacubex/mihomo/tunnel"
	"github.com/metacubex/mihomo/tunnel/statistic"
	"gopurr/internal/configyaml"
	"gopurr/internal/controllerconfig"
	"gopurr/internal/geodata"
	"gopurr/internal/sysproxy"

	"go.yaml.in/yaml/v3"
)

// Mihomo intentionally omits authentication on Unix sockets. Its socket stays
// in a private daemon-owned directory; only this authenticated gateway is
// exposed to the UI. Debug, UI and executable upgrade routes are not exposed.
type controllerServer struct {
	*http.Server
	broker   *sysproxy.ServiceBroker
	listener net.Listener
}

func (s *controllerServer) Close() error {
	s.broker.Close()
	return s.Server.Close()
}

// Intact reports whether the published controller socket still reaches this
// server. Platforms that publish a stable socket always report healthy.
func (s *controllerServer) Intact() bool {
	if guard, ok := s.listener.(interface{ Intact() bool }); ok {
		return guard.Intact()
	}
	return true
}

func serveController(socket, backend, secret string, geo *geoUpdater, restart ...func()) (*controllerServer, error) {
	listener, err := listenController(socket, filepath.Dir(backend))
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", backend)
	}}
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "localhost"})
	proxy.Transport = transport
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		// UI timeouts and closed streams are expected cancellations. Logging
		// each one can saturate the service log during a reconnect storm.
		if r.Context().Err() != nil {
			return
		}
		log.Printf("controller %s %s: %v", r.Method, r.URL.Path, err)
		http.Error(w, "Controller unavailable", http.StatusBadGateway)
	}
	proxy.FlushInterval = -1
	proxy.ModifyResponse = func(resp *http.Response) error {
		if strings.TrimSuffix(resp.Request.URL.Path, "/") == "/configs" && resp.StatusCode >= 200 && resp.StatusCode < 300 && (resp.Request.Method == http.MethodPut || resp.Request.Method == http.MethodPatch) {
			// The request handler holds geo.mu until this response is forwarded.
			geo.configDigest = resp.Request.Header.Get("X-Gopurr-Config-Digest")
			select {
			case geo.wake <- struct{}{}:
			default:
			}
		}
		return nil
	}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	broker := sysproxy.NewServiceBroker(filepath.Join(geo.home, ".system-proxy.json"))
	if err := broker.Recover(); err != nil {
		listener.Close()
		return nil, fmt.Errorf("恢复系统代理: %w", err)
	}
	server.RegisterOnShutdown(broker.Close)
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+secret)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		path := strings.TrimSuffix(r.URL.Path, "/")
		if r.Method == http.MethodConnect && path == "/gopurr/system-proxy" {
			broker.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPost && path == "/gopurr/restart" && len(restart) != 0 {
			w.WriteHeader(http.StatusNoContent)
			go func() { time.Sleep(100 * time.Millisecond); restart[0]() }()
			return
		}
		if r.Method == http.MethodGet && path == "/gopurr/runtime" {
			geo.mu.Lock()
			defer geo.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			status := runtimeStatus(r.Context())
			status.ConfigDigest = geo.configDigest
			_ = json.NewEncoder(w).Encode(status)
			return
		}
		if r.Method == http.MethodGet && path == "/gopurr/connections/count" {
			count := 0
			statistic.DefaultManager.Range(func(statistic.Tracker) bool { count++; return true })
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(struct {
				Count int `json:"count"`
			}{count})
			return
		}
		if r.Method == http.MethodGet && path == "/gopurr/counts" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(struct {
				Proxies   int `json:"proxies"`
				Rules     int `json:"rules"`
				Listeners int `json:"listeners"`
			}{
				Proxies:   len(tunnel.Proxies()),
				Rules:     len(tunnel.Rules()),
				Listeners: len(tunnel.Listeners()),
			})
			return
		}
		if r.Method == http.MethodPost && path == "/gopurr/connections/close-group" {
			var body struct {
				Group string `json:"group"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil || body.Group == "" {
				http.Error(w, "invalid group", http.StatusBadRequest)
				return
			}
			closed := closeGroupConnections(statistic.DefaultManager, body.Group)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(struct {
				Closed int `json:"closed"`
			}{closed})
			return
		}
		allowed := false
		switch r.Method {
		case http.MethodGet:
			allowed = path == "/version" || path == "/configs" || path == "/traffic" || path == "/memory" || path == "/logs" || path == "/rules" || path == "/connections" || path == "/proxies" || strings.HasPrefix(path, "/proxies/") || path == "/dns/query"
		case http.MethodPatch, http.MethodPut:
			allowed = path == "/configs" || (r.Method == http.MethodPut && strings.HasPrefix(path, "/proxies/"))
		case http.MethodDelete:
			allowed = path == "/connections" || strings.HasPrefix(path, "/connections/")
		}
		if !allowed {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if (r.Method == http.MethodPut || r.Method == http.MethodPatch) && path == "/configs" {
			geo.mu.Lock()
			defer geo.mu.Unlock()
			r.Header.Del("X-Gopurr-Config-Digest")
			if r.Method == http.MethodPut {
				if err := sanitizeReload(r); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
			}
		}
		proxy.ServeHTTP(w, r)
	})
	server.RegisterOnShutdown(transport.CloseIdleConnections)
	go func() { _ = server.Serve(listener) }()
	return &controllerServer{Server: server, broker: broker, listener: listener}, nil
}

func closeGroupConnections(mgr *statistic.Manager, group string) int {
	if mgr == nil || group == "" {
		return 0
	}
	closed := 0
	mgr.Range(func(c statistic.Tracker) bool {
		if info := c.Info(); info != nil && slices.Contains(info.Chain, group) {
			_ = c.Close()
			closed++
		}
		return true
	})
	return closed
}

var (
	defaultGeoConfig = func() map[string]any {
		m := map[string]any{}
		geodata.Defaults(m)
		return m
	}()
	geoxURLKeys = []string{"asn", "geoip", "geosite", "mmdb"}
)

type reloadPlan struct {
	needsStrip           bool
	needsDefaults        bool
	hasGeoAutoUpdate     bool
	hasGeoUpdateInterval bool
	geoxURLNode          *yaml.Node
	replaceGeoxURL       bool
	missingGeoxKeys      []string
}

func isStrippedControllerKey(key string) bool {
	return key == "secret" ||
		key == "external-controller" ||
		strings.HasPrefix(key, "external-controller-") ||
		key == "external-doh-server" ||
		key == "external-ui" ||
		strings.HasPrefix(key, "external-ui-")
}

func scalarNode(tag, value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value}
}

func encodeValueNode(v any) (*yaml.Node, error) {
	switch x := v.(type) {
	case bool:
		if x {
			return scalarNode("!!bool", "true"), nil
		}
		return scalarNode("!!bool", "false"), nil
	case int:
		return scalarNode("!!int", fmt.Sprint(x)), nil
	case string:
		return scalarNode("!!str", x), nil
	default:
		var n yaml.Node
		if err := n.Encode(v); err != nil {
			return nil, err
		}
		return &n, nil
	}
}

func inspectGeoxURLNode(node *yaml.Node) ([]string, bool) {
	if node.Tag != "" && node.Tag != "!!map" {
		return nil, false
	}
	seen := make(map[string]struct{}, len(node.Content)/2)
	for i := 0; i < len(node.Content); i += 2 {
		k, v := node.Content[i], node.Content[i+1]
		if k.Tag == "!!merge" || k.Kind == yaml.AliasNode || v.Kind == yaml.AliasNode {
			return nil, false
		}
		if k.Kind != yaml.ScalarNode || k.Tag != "!!str" {
			return nil, false
		}
		if _, dup := seen[k.Value]; dup {
			return nil, false
		}
		seen[k.Value] = struct{}{}
	}
	var missing []string
	for _, key := range geoxURLKeys {
		if _, ok := seen[key]; !ok {
			missing = append(missing, key)
		}
	}
	return missing, true
}

func inspectReloadRoot(root *yaml.Node) (reloadPlan, bool) {
	if root.Tag != "" && root.Tag != "!!map" {
		return reloadPlan{}, true
	}
	var plan reloadPlan
	seen := make(map[string]struct{}, len(root.Content)/2)
	for i := 0; i < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		if k.Tag == "!!merge" || k.Kind == yaml.AliasNode || v.Kind == yaml.AliasNode {
			return reloadPlan{}, true
		}
		if k.Kind != yaml.ScalarNode || k.Tag != "!!str" {
			return reloadPlan{}, true
		}
		if _, dup := seen[k.Value]; dup {
			return reloadPlan{}, true
		}
		seen[k.Value] = struct{}{}

		if isStrippedControllerKey(k.Value) {
			if k.Anchor != "" || v.Anchor != "" || v.Kind != yaml.ScalarNode {
				return reloadPlan{}, true
			}
			plan.needsStrip = true
			continue
		}
		switch k.Value {
		case "geo-auto-update":
			plan.hasGeoAutoUpdate = true
		case "geo-update-interval":
			plan.hasGeoUpdateInterval = true
		case "geox-url":
			plan.geoxURLNode = v
			if v.Kind != yaml.MappingNode {
				if v.Anchor != "" || v.Kind != yaml.ScalarNode {
					return reloadPlan{}, true
				}
				plan.replaceGeoxURL = true
				plan.needsDefaults = true
			} else {
				missing, ok := inspectGeoxURLNode(v)
				if !ok {
					return reloadPlan{}, true
				}
				if len(missing) > 0 && v.Anchor != "" {
					return reloadPlan{}, true
				}
				plan.missingGeoxKeys = missing
				if len(missing) > 0 {
					plan.needsDefaults = true
				}
			}
		}
	}
	if !plan.hasGeoAutoUpdate || !plan.hasGeoUpdateInterval || plan.geoxURLNode == nil {
		plan.needsDefaults = true
	}
	return plan, false
}

func newDefaultGeoxURLNode(urls map[string]any) *yaml.Node {
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, key := range geoxURLKeys {
		if url, ok := urls[key].(string); ok {
			m.Content = append(m.Content, scalarNode("!!str", key), scalarNode("!!str", url))
		}
	}
	return m
}

func applyReloadPlan(root *yaml.Node, plan reloadPlan) error {
	if plan.needsStrip {
		kept := root.Content[:0]
		for i := 0; i < len(root.Content); i += 2 {
			k, v := root.Content[i], root.Content[i+1]
			if isStrippedControllerKey(k.Value) {
				continue
			}
			kept = append(kept, k, v)
		}
		root.Content = kept
	}
	if !plan.needsDefaults {
		return nil
	}
	if len(root.Content) == 0 && root.Style == yaml.FlowStyle {
		root.Style = 0
	}
	if !plan.hasGeoAutoUpdate {
		vNode, err := encodeValueNode(defaultGeoConfig["geo-auto-update"])
		if err != nil {
			return err
		}
		root.Content = append(root.Content, scalarNode("!!str", "geo-auto-update"), vNode)
	}
	if !plan.hasGeoUpdateInterval {
		vNode, err := encodeValueNode(defaultGeoConfig["geo-update-interval"])
		if err != nil {
			return err
		}
		root.Content = append(root.Content, scalarNode("!!str", "geo-update-interval"), vNode)
	}
	urls, _ := defaultGeoConfig["geox-url"].(map[string]any)
	if plan.geoxURLNode == nil {
		root.Content = append(root.Content, scalarNode("!!str", "geox-url"), newDefaultGeoxURLNode(urls))
	} else if plan.replaceGeoxURL {
		m := newDefaultGeoxURLNode(urls)
		for i := 0; i < len(root.Content); i += 2 {
			if root.Content[i].Value == "geox-url" {
				root.Content[i+1] = m
				break
			}
		}
	} else if len(plan.missingGeoxKeys) > 0 {
		if len(plan.geoxURLNode.Content) == 0 && plan.geoxURLNode.Style == yaml.FlowStyle {
			plan.geoxURLNode.Style = 0
		}
		for _, key := range plan.missingGeoxKeys {
			if url, ok := urls[key].(string); ok {
				plan.geoxURLNode.Content = append(plan.geoxURLNode.Content,
					scalarNode("!!str", key),
					scalarNode("!!str", url),
				)
			}
		}
	}
	return nil
}

func sanitizeReloadLegacy(r *http.Request, payload string) error {
	return sanitizeReloadLegacyNode(r, payload, nil)
}

func sanitizeReloadLegacyNode(r *http.Request, payload string, docNode *yaml.Node) error {
	var doc map[string]any
	if docNode != nil {
		if err := docNode.Decode(&doc); err != nil {
			return err
		}
	} else {
		if err := yaml.Unmarshal([]byte(payload), &doc); err != nil {
			return err
		}
	}
	if doc == nil {
		return fmt.Errorf("配置不能为空")
	}
	controllerconfig.Strip(doc)
	geodata.Defaults(doc)
	data, err := configyaml.Marshal([]byte(payload), doc)
	if err != nil {
		return err
	}
	r.Header.Set("X-Gopurr-Config-Digest", ConfigDigest([]byte(payload)))
	encoded, err := json.Marshal(struct {
		Payload string `json:"payload"`
		Path    string `json:"path"`
	}{Payload: string(data)})
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(encoded))
	r.ContentLength = int64(len(encoded))
	return nil
}

// canFastPassCleanReload returns true only when payload is provably a single,
// clean block-mapping YAML document that needs neither controller stripping nor
// geo defaults. Any ambiguity falls back to the full yaml.Node parser.
func canFastPassCleanReload(payload string) bool {
	if payload == "" {
		return false
	}
	seenTop := make(map[string]struct{}, 16)
	var geoxSeen [4]bool
	var hasGeoAutoUpdate, hasGeoUpdateInterval, hasGeoxURL, inGeoxURL bool
	geoxIndent := -1
	for pos := 0; pos < len(payload); {
		end := pos
		for end < len(payload) && payload[end] != '\n' {
			end++
		}
		next := end
		if next < len(payload) {
			next++
		}
		line := payload[pos:end]
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		pos = next
		if len(line) == 0 {
			continue
		}
		first := line[0]
		if first == ' ' || first == '\t' {
			if !hasBalancedFlowAndNoRef(line) {
				return false
			}
			if inGeoxURL {
				trimmed := strings.TrimLeft(line, " ")
				if len(trimmed) == 0 || trimmed[0] == '#' {
					continue
				}
				if line[0] == '\t' {
					return false
				}
				indent := len(line) - len(trimmed)
				if geoxIndent < 0 {
					geoxIndent = indent
				} else if indent != geoxIndent {
					return false
				}
				colon := findYAMLKeyColon(trimmed)
				if colon <= 0 {
					return false
				}
				k := trimmed[:colon]
				switch k {
				case "asn":
					if geoxSeen[0] {
						return false
					}
					geoxSeen[0] = true
				case "geoip":
					if geoxSeen[1] {
						return false
					}
					geoxSeen[1] = true
				case "geosite":
					if geoxSeen[2] {
						return false
					}
					geoxSeen[2] = true
				case "mmdb":
					if geoxSeen[3] {
						return false
					}
					geoxSeen[3] = true
				default:
					if k == "<<" || k[0] == '"' || k[0] == '\'' {
						return false
					}
				}
				val := strings.TrimSpace(trimmed[colon+1:])
				if val == "" || val == "null" || val == "~" || val[0] == '{' || val[0] == '[' || val[0] == '|' || val[0] == '>' {
					return false
				}
			}
			continue
		}
		if first == '#' {
			continue
		}
		if first == '-' || first == '%' || first == '.' || first == '{' || first == '[' ||
			first == '&' || first == '*' || first == '!' || first == '?' || first == '"' || first == '\'' {
			return false
		}
		colon := findYAMLKeyColon(line)
		if colon <= 0 {
			return false
		}
		key := line[:colon]
		if key == "<<" || isStrippedControllerKey(key) {
			return false
		}
		if _, dup := seenTop[key]; dup {
			return false
		}
		seenTop[key] = struct{}{}
		val := line[colon+1:]
		if !hasBalancedFlowAndNoRef(val) {
			return false
		}
		inGeoxURL = false
		switch key {
		case "geo-auto-update":
			hasGeoAutoUpdate = true
		case "geo-update-interval":
			hasGeoUpdateInterval = true
		case "geox-url":
			if strings.TrimSpace(val) != "" {
				return false
			}
			hasGeoxURL = true
			inGeoxURL = true
		}
	}
	return hasGeoAutoUpdate && hasGeoUpdateInterval && hasGeoxURL &&
		geoxSeen[0] && geoxSeen[1] && geoxSeen[2] && geoxSeen[3]
}

func findYAMLKeyColon(line string) int {
	for i := 0; i < len(line); i++ {
		if line[i] == ':' && (i+1 == len(line) || line[i+1] == ' ' || line[i+1] == '\t') {
			return i
		}
	}
	return -1
}

func hasBalancedFlowAndNoRef(s string) bool {
	var brackets, braces int
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' && c == '\\' {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '#':
			if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' {
				return brackets == 0 && braces == 0
			}
		case '\'', '"':
			quote = c
		case '&', '*':
			return false
		case '[':
			brackets++
		case ']':
			brackets--
			if brackets < 0 {
				return false
			}
		case '{':
			braces++
		case '}':
			braces--
			if braces < 0 {
				return false
			}
		case '<':
			if i+1 < len(s) && s[i+1] == '<' {
				return false
			}
		}
	}
	return quote == 0 && brackets == 0 && braces == 0
}

func sanitizeReload(r *http.Request) error {
	const limit = 32 << 20
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	r.Body.Close()
	if err != nil {
		return err
	}
	if len(raw) > limit {
		return fmt.Errorf("配置过大")
	}
	var request struct {
		Payload string `json:"payload"`
		Path    string `json:"path"`
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return err
	}
	if request.Payload == "" || request.Path != "" {
		return fmt.Errorf("只能通过 payload 重载配置")
	}

	if canFastPassCleanReload(request.Payload) {
		r.Header.Set("X-Gopurr-Config-Digest", ConfigDigest([]byte(request.Payload)))
		r.Body = io.NopCloser(bytes.NewReader(raw))
		r.ContentLength = int64(len(raw))
		return nil
	}

	d := yaml.NewDecoder(strings.NewReader(request.Payload))
	var doc yaml.Node
	if err := d.Decode(&doc); err == io.EOF {
		return fmt.Errorf("配置不能为空")
	} else if err != nil {
		return err
	}
	var extra yaml.Node
	if err := d.Decode(&extra); err != io.EOF {
		return fmt.Errorf("配置只能包含一个 YAML 文档")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return fmt.Errorf("配置必须是 YAML 键值映射")
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		if root.Tag == "!!null" {
			return fmt.Errorf("配置不能为空")
		}
		return fmt.Errorf("配置必须是 YAML 键值映射")
	}

	plan, fallback := inspectReloadRoot(root)
	if fallback {
		return sanitizeReloadLegacyNode(r, request.Payload, &doc)
	}

	r.Header.Set("X-Gopurr-Config-Digest", ConfigDigest([]byte(request.Payload)))
	if !plan.needsStrip && !plan.needsDefaults {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		r.ContentLength = int64(len(raw))
		return nil
	}

	if err := applyReloadPlan(root, plan); err != nil {
		return err
	}
	data, err := yaml.Marshal(root)
	if err != nil {
		return err
	}
	request.Payload = string(data)
	encoded, err := json.Marshal(request)
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(encoded))
	r.ContentLength = int64(len(encoded))
	return nil
}
