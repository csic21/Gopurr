package preview

import (
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dlclark/regexp2"
	C "github.com/metacubex/mihomo/constant"
	"go.yaml.in/yaml/v3"
)

// Node describes a proxy entry needed for offline group previews.
type Node struct {
	Name string `yaml:"name"`
	Type string `yaml:"type"`
}

// Group describes a proxy-group entry needed for offline group previews and editors.
type Group struct {
	Name                string   `yaml:"name"`
	Type                string   `yaml:"type"`
	Proxies             []string `yaml:"proxies"`
	Use                 []string `yaml:"use"`
	IncludeAll          bool     `yaml:"include-all"`
	IncludeAllProxies   bool     `yaml:"include-all-proxies"`
	IncludeAllProviders bool     `yaml:"include-all-providers"`
	Hidden              bool     `yaml:"hidden"`
	Filter              string   `yaml:"filter"`
	ExcludeFilter       string   `yaml:"exclude-filter"`
	ExcludeType         string   `yaml:"exclude-type"`
}

// Provider describes a proxy-provider entry needed for offline previews and editors.
type Provider struct {
	Type          string `yaml:"type"`
	Path          string `yaml:"path"`
	URL           string `yaml:"url"`
	Payload       []Node `yaml:"payload"`
	Filter        string `yaml:"filter"`
	ExcludeFilter string `yaml:"exclude-filter"`
	ExcludeType   string `yaml:"exclude-type"`
	Override      struct {
		Prefix       string `yaml:"additional-prefix"`
		Suffix       string `yaml:"additional-suffix"`
		Replacements []any  `yaml:"proxy-name"`
		Expressions  []any  `yaml:"override-expr"`
	} `yaml:"override"`
}

// ProviderStat records file metadata used to invalidate cached offline previews.
type ProviderStat struct {
	Path    string
	Size    int64
	ModNano int64
	Missing bool
}

// Member is a resolved node or nested group member in an offline preview.
type Member struct {
	Name string
	Type string
}

// ResultGroup is a resolved group returned by ParseGroups.
type ResultGroup struct {
	Name    string
	Type    string
	Now     string
	Hidden  bool
	Global  bool
	Members []Member
}

// Result holds resolved groups plus cache metadata and completeness status.
type Result struct {
	Groups        []ResultGroup
	ProviderFiles []ProviderStat
	Incomplete    bool
}

// Options configures ParseGroups behavior for callers.
type Options struct {
	KernelHome      string
	MaxDocBytes     int64
	SavedSelections map[string]string
}

// ParseGroups statically resolves proxy groups from YAML without constructing
// mihomo adapters or starting provider health checks.
func ParseGroups(raw []byte, opts Options) (Result, error) {
	var doc struct {
		Proxies   []Node              `yaml:"proxies"`
		Groups    []Group             `yaml:"proxy-groups"`
		Providers map[string]Provider `yaml:"proxy-providers"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return Result{Groups: []ResultGroup{}}, err
	}
	byName := map[string]string{
		"DIRECT":      "Direct",
		"REJECT":      "Reject",
		"REJECT-DROP": "RejectDrop",
		"PASS":        "Pass",
		"COMPATIBLE":  "Compatible",
	}
	all := make([]string, 0, len(doc.Proxies))
	for _, n := range doc.Proxies {
		byName[n.Name] = TypeName(n.Type)
		all = append(all, n.Name)
	}
	global := make([]string, 0, 2+len(all)+len(doc.Groups))
	global = append(global, "DIRECT", "REJECT")
	global = append(global, all...)
	hasGlobal := false
	for _, g := range doc.Groups {
		byName[g.Name] = TypeName(g.Type)
		global = append(global, g.Name)
		hasGlobal = hasGlobal || g.Name == "GLOBAL"
	}
	providerOrder := make([]string, 0, len(doc.Providers))
	for name := range doc.Providers {
		providerOrder = append(providerOrder, name)
	}
	sort.Strings(providerOrder)

	providerNodes := make(map[string][]Node, len(providerOrder))
	providerMissing := make(map[string]bool)
	var providerFiles []ProviderStat
	var seenProviderPaths map[string]bool
	recordProviderStat := func(stat *ProviderStat) {
		if stat == nil {
			return
		}
		if seenProviderPaths == nil {
			seenProviderPaths = make(map[string]bool, len(providerOrder))
		}
		if seenProviderPaths[stat.Path] {
			return
		}
		seenProviderPaths[stat.Path] = true
		providerFiles = append(providerFiles, *stat)
	}

	for _, name := range providerOrder {
		provider := doc.Providers[name]
		nodes := provider.Payload
		if provider.Type != "inline" {
			path := provider.Path
			if path == "" && provider.Type == "http" {
				path = C.Path.GetPathByHash("proxies", provider.URL)
			}
			cached, stat, ok := ReadProvider(opts.KernelHome, path, opts.MaxDocBytes)
			recordProviderStat(stat)
			if ok {
				nodes = cached
			} else {
				providerMissing[name] = true
			}
		}
		// Expressions can rename or synthesize nodes; do not pretend that an
		// incomplete static representation is the live provider result.
		if len(provider.Override.Replacements) > 0 || len(provider.Override.Expressions) > 0 {
			providerMissing[name] = true
			continue
		}
		matches := Filter(provider.Filter, provider.ExcludeFilter, provider.ExcludeType)
		for _, n := range nodes {
			if matches(n) {
				n.Name = provider.Override.Prefix + n.Name + provider.Override.Suffix
				providerNodes[name] = append(providerNodes[name], n)
			}
		}
	}
	if !hasGlobal && len(doc.Groups) > 0 {
		doc.Groups = append(doc.Groups, Group{Name: "GLOBAL", Type: "select", Proxies: global})
	}
	result := Result{
		Groups:        make([]ResultGroup, 0, len(doc.Groups)),
		ProviderFiles: providerFiles,
	}
	for _, source := range doc.Groups {
		g := ResultGroup{
			Name:    source.Name,
			Type:    TypeName(source.Type),
			Hidden:  source.Hidden,
			Global:  source.Name == "GLOBAL",
			Members: []Member{},
		}
		matches := Filter(source.Filter, source.ExcludeFilter, source.ExcludeType)
		explicitMatches := Filter("", source.ExcludeFilter, source.ExcludeType)
		seen := make(map[string]bool, len(source.Proxies))
		add := func(n Node) {
			if n.Name != "" && !seen[n.Name] {
				seen[n.Name] = true
				g.Members = append(g.Members, Member{Name: n.Name, Type: TypeName(n.Type)})
			}
		}
		for _, name := range source.Proxies {
			if typ, ok := byName[name]; ok && explicitMatches(Node{Name: name, Type: typ}) {
				add(Node{Name: name, Type: typ})
			}
		}
		if source.IncludeAll || source.IncludeAllProxies {
			for _, name := range all {
				n := Node{Name: name, Type: byName[name]}
				if matches(n) {
					add(n)
				}
			}
		}
		use := source.Use
		if source.IncludeAll || source.IncludeAllProviders {
			use = providerOrder
		}
		for _, name := range use {
			if _, exists := doc.Providers[name]; !exists || providerMissing[name] {
				result.Incomplete = true
			}
			for _, n := range providerNodes[name] {
				if matches(n) {
					add(n)
				}
			}
		}
		if g.Type == "Selector" && len(g.Members) > 0 {
			g.Now = g.Members[0].Name
			if saved := opts.SavedSelections[g.Name]; seen[saved] {
				g.Now = saved
			}
		}
		result.Groups = append(result.Groups, g)
	}
	return result, nil
}

// ReadProvider loads cached provider nodes strictly inside kernelHome.
// ReadProvider reads proxy entries from a provider file inside kernelHome.
func ReadProvider(kernelHome, path string, maxDocBytes int64) ([]Node, *ProviderStat, bool) {
	raw, stat, ok := ReadProviderBytes(kernelHome, path, maxDocBytes)
	if !ok {
		return nil, stat, false
	}
	var doc struct {
		Proxies []Node `yaml:"proxies"`
	}
	if yaml.Unmarshal(raw, &doc) != nil || doc.Proxies == nil {
		return nil, stat, false
	}
	return doc.Proxies, stat, true
}

// ReadProviderBytes safely reads raw provider bytes constrained within kernelHome.
func ReadProviderBytes(kernelHome, path string, maxDocBytes int64) ([]byte, *ProviderStat, bool) {
	if kernelHome == "" || path == "" {
		return nil, nil, false
	}
	root, err := filepath.EvalSymlinks(kernelHome)
	if err != nil {
		clean := filepath.Clean(path)
		if !filepath.IsAbs(path) && filepath.IsLocal(clean) {
			return nil, &ProviderStat{Path: filepath.Join(kernelHome, clean), Missing: true}, false
		}
		return nil, nil, false
	}
	wasRel := !filepath.IsAbs(path)
	cleanRel := filepath.Clean(path)
	if wasRel {
		path = filepath.Join(root, path)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		if dirResolved, dirErr := filepath.EvalSymlinks(filepath.Dir(path)); dirErr == nil {
			candidate := filepath.Join(dirResolved, filepath.Base(path))
			if rel, relErr := filepath.Rel(root, candidate); relErr == nil && filepath.IsLocal(rel) {
				return nil, &ProviderStat{Path: candidate, Missing: true}, false
			}
			return nil, nil, false
		}
		if wasRel && filepath.IsLocal(cleanRel) {
			return nil, &ProviderStat{Path: filepath.Join(root, cleanRel), Missing: true}, false
		}
		return nil, nil, false
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, nil, false
	}
	f, err := os.Open(resolved)
	if err != nil {
		return nil, &ProviderStat{Path: resolved, Missing: true}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, &ProviderStat{Path: resolved, Missing: true}, false
	}
	stat := &ProviderStat{
		Path:    resolved,
		Size:    info.Size(),
		ModNano: info.ModTime().UnixNano(),
	}
	if !info.Mode().IsRegular() || info.Size() > maxDocBytes {
		return nil, stat, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxDocBytes+1))
	if err != nil || int64(len(raw)) > maxDocBytes {
		return nil, stat, false
	}
	return raw, stat, true
}

// Filter compiles include/exclude regexes and exclude-type checks matching mihomo's syntax.
func Filter(include, exclude, excludeType string) func(Node) bool {
	if include == "" && exclude == "" && excludeType == "" {
		return func(Node) bool { return true }
	}
	compile := func(pattern string) []*regexp2.Regexp {
		if pattern == "" {
			return nil
		}
		parts := strings.Split(pattern, "`")
		patterns := make([]*regexp2.Regexp, 0, len(parts))
		for _, part := range parts {
			r, err := regexp2.Compile(part, regexp2.None)
			if err != nil {
				continue
			}
			r.MatchTimeout = 10 * time.Millisecond
			patterns = append(patterns, r)
		}
		return patterns
	}
	includePatterns, excludePatterns := compile(include), compile(exclude)
	var excludedTypes []string
	if excludeType != "" {
		for _, typ := range strings.Split(excludeType, "|") {
			if typ != "" {
				excludedTypes = append(excludedTypes, TypeName(typ))
			}
		}
	}
	match := func(patterns []*regexp2.Regexp, name string) bool {
		for _, r := range patterns {
			if ok, _ := r.MatchString(name); ok {
				return true
			}
		}
		return false
	}
	return func(n Node) bool {
		if len(excludedTypes) > 0 {
			nt := TypeName(n.Type)
			for _, typ := range excludedTypes {
				if typ == nt {
					return false
				}
			}
		}
		return (include == "" || match(includePatterns, n.Name)) && (exclude == "" || !match(excludePatterns, n.Name))
	}
}

// TypeName normalizes mihomo proxy and group type identifiers for display.
func TypeName(typ string) string {
	switch strings.ToLower(typ) {
	case "select", "selector":
		return "Selector"
	case "url-test", "urltest":
		return "URLTest"
	case "load-balance", "loadbalance":
		return "LoadBalance"
	case "ss", "shadowsocks":
		return "Shadowsocks"
	case "ssr", "shadowsocksr":
		return "ShadowsocksR"
	case "direct":
		return "Direct"
	case "reject":
		return "Reject"
	case "http":
		return "Http"
	case "fallback":
		return "Fallback"
	case "relay":
		return "Relay"
	default:
		return typ
	}
}
