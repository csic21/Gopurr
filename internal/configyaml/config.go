// Package configyaml updates configuration maps without reordering existing
// YAML keys or rewriting untouched scalar values.
package configyaml

import (
	"bytes"
	"fmt"
	"io"
	"reflect"
	"sort"

	"go.yaml.in/yaml/v3"
)

// Marshal applies values to the original document. Overlays provide the key
// order and scalar spelling for recursively merged user YAML.
func Marshal(raw []byte, values map[string]any, overlays ...[]byte) ([]byte, error) {
	root, err := parse(raw)
	if err != nil {
		return nil, err
	}
	for _, overlay := range overlays {
		addition, err := parse(overlay)
		if err != nil {
			return nil, err
		}
		merge(root, addition)
	}
	root, err = reconcile(root, values)
	if err != nil {
		return nil, err
	}
	return yaml.Marshal(root)
}

func parse(raw []byte) (*yaml.Node, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}, nil
	}
	d := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := d.Decode(&doc); err == io.EOF {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}, nil
	} else if err != nil {
		return nil, err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("配置必须是 YAML 键值映射")
	}
	var extra yaml.Node
	if err := d.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("配置只能包含一个 YAML 文档")
	}
	return expand(doc.Content[0], map[*yaml.Node]bool{})
}

// Resolve aliases and merge keys before editing. Keeping a merge key could
// otherwise reintroduce a management endpoint deliberately removed by the app.
func expand(node *yaml.Node, visiting map[*yaml.Node]bool) (*yaml.Node, error) {
	if node == nil {
		return nil, nil
	}
	if node.Kind == yaml.AliasNode {
		if node.Alias == nil {
			return nil, fmt.Errorf("未定义的 YAML 别名 %q", node.Value)
		}
		if visiting[node] {
			return nil, fmt.Errorf("YAML 锚点 %q 存在循环引用", node.Value)
		}
		visiting[node] = true
		expanded, err := expand(node.Alias, visiting)
		delete(visiting, node)
		return expanded, err
	}
	out := *node
	out.Anchor, out.Alias, out.Content = "", nil, nil
	if node.Kind == yaml.MappingNode {
		if len(node.Content) == 0 {
			return &out, nil
		}
		out.Content = make([]*yaml.Node, 0, len(node.Content))
		// Positive entries (>= 0) record explicit keys in this mapping;
		// bitwise-complemented entries (< 0) record keys inherited via !!merge.
		keyIdx := make(map[string]int, len(node.Content)/2)
		seenMerge := false
		for i := 0; i < len(node.Content); i += 2 {
			rawKey := node.Content[i]
			if rawKey.Tag != "!!merge" {
				continue
			}
			if seenMerge {
				return nil, fmt.Errorf("line %d: mapping key %q already defined", rawKey.Line, rawKey.Value)
			}
			seenMerge = true
			merged, err := expand(node.Content[i+1], visiting)
			if err != nil {
				return nil, err
			}
			var bases []*yaml.Node
			switch merged.Kind {
			case yaml.MappingNode:
				bases = []*yaml.Node{merged}
			case yaml.SequenceNode:
				bases = merged.Content
			default:
				return nil, fmt.Errorf("line %d: map merge requires mapping or sequence of mappings", node.Content[i+1].Line)
			}
			for _, base := range bases {
				if base.Kind != yaml.MappingNode {
					return nil, fmt.Errorf("line %d: map merge requires mapping", base.Line)
				}
				for j := 0; j < len(base.Content); j += 2 {
					baseKey := base.Content[j]
					if _, exists := keyIdx[baseKey.Value]; !exists {
						keyIdx[baseKey.Value] = ^len(out.Content)
						out.Content = append(out.Content, baseKey, base.Content[j+1])
					}
				}
			}
		}
		for i := 0; i < len(node.Content); i += 2 {
			rawKey, rawVal := node.Content[i], node.Content[i+1]
			if rawKey.Tag == "!!merge" {
				continue
			}
			expKey, err := expand(rawKey, visiting)
			if err != nil {
				return nil, err
			}
			if expKey.Kind != yaml.ScalarNode {
				return nil, fmt.Errorf("line %d: invalid map key", rawKey.Line)
			}
			if seenMerge && expKey.Value == "<<" {
				return nil, fmt.Errorf("line %d: mapping key %q already defined", rawKey.Line, expKey.Value)
			}
			if at, exists := keyIdx[expKey.Value]; exists && at >= 0 {
				return nil, fmt.Errorf("line %d: mapping key %q already defined", rawKey.Line, expKey.Value)
			}
			expVal, err := expand(rawVal, visiting)
			if err != nil {
				return nil, err
			}
			if at, exists := keyIdx[expKey.Value]; exists {
				pos := ^at
				keyIdx[expKey.Value] = pos
				out.Content[pos+1] = expVal
			} else {
				keyIdx[expKey.Value] = len(out.Content)
				out.Content = append(out.Content, expKey, expVal)
			}
		}
	} else {
		out.Content = make([]*yaml.Node, 0, len(node.Content))
		for _, child := range node.Content {
			expChild, err := expand(child, visiting)
			if err != nil {
				return nil, err
			}
			out.Content = append(out.Content, expChild)
		}
	}
	return &out, nil
}

func merge(dst, src *yaml.Node) {
	if len(src.Content) == 0 {
		return
	}
	dstIdx := make(map[string]int, len(dst.Content)/2)
	for i := 0; i < len(dst.Content); i += 2 {
		dstIdx[dst.Content[i].Value] = i
	}
	for i := 0; i < len(src.Content); i += 2 {
		key, value := src.Content[i], src.Content[i+1]
		if at, ok := dstIdx[key.Value]; ok {
			current := dst.Content[at+1]
			if current.Kind == yaml.MappingNode && value.Kind == yaml.MappingNode {
				merge(current, value)
			} else {
				dst.Content[at+1] = value
			}
		} else {
			dstIdx[key.Value] = len(dst.Content)
			dst.Content = append(dst.Content, key, value)
		}
	}
}

func matchStringSequence(seq *yaml.Node, value any) (matched bool, comparable bool) {
	switch items := value.(type) {
	case []string:
		if len(seq.Content) != len(items) {
			return false, true
		}
		for i, node := range seq.Content {
			if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!str" {
				return false, false
			}
			if node.Value != items[i] {
				return false, true
			}
		}
		return true, true
	case []any:
		if len(seq.Content) != len(items) {
			return false, true
		}
		for i, node := range seq.Content {
			s, ok := items[i].(string)
			if !ok || node.Kind != yaml.ScalarNode || node.ShortTag() != "!!str" {
				return false, false
			}
			if node.Value != s {
				return false, true
			}
		}
		return true, true
	default:
		return false, false
	}
}

func reconcile(original *yaml.Node, value any) (*yaml.Node, error) {
	if original.Kind == yaml.ScalarNode && original.ShortTag() == "!!str" {
		if s, ok := value.(string); ok && original.Value == s {
			return original, nil
		}
		var out yaml.Node
		if err := out.Encode(value); err != nil {
			return nil, err
		}
		return &out, nil
	}
	if values, ok := value.(map[string]any); ok && original.Kind == yaml.MappingNode {
		var out yaml.Node
		var outContent []*yaml.Node
		changed := false
		seenCount := 0
		for i := 0; i < len(original.Content); i += 2 {
			key := original.Content[i]
			next, ok := values[key.Value]
			if !ok {
				if !changed {
					changed = true
					out = *original
					outContent = make([]*yaml.Node, i, len(original.Content))
					copy(outContent, original.Content[:i])
				}
				continue
			}
			seenCount++
			child, err := reconcile(original.Content[i+1], next)
			if err != nil {
				return nil, err
			}
			if child != original.Content[i+1] && !changed {
				changed = true
				out = *original
				outContent = make([]*yaml.Node, i, len(original.Content))
				copy(outContent, original.Content[:i])
			}
			if changed {
				outContent = append(outContent, key, child)
			}
		}
		if seenCount < len(values) {
			if !changed {
				changed = true
				out = *original
				outContent = make([]*yaml.Node, len(original.Content), len(original.Content)+2*(len(values)-seenCount))
				copy(outContent, original.Content)
			}
			seen := make(map[string]bool, seenCount)
			for i := 0; i < len(original.Content); i += 2 {
				key := original.Content[i]
				if _, ok := values[key.Value]; ok {
					seen[key.Value] = true
				}
			}
			added := make([]string, 0, len(values)-len(seen))
			for key := range values {
				if !seen[key] {
					added = append(added, key)
				}
			}
			sort.Strings(added)
			for _, key := range added {
				var k, v yaml.Node
				if err := k.Encode(key); err != nil {
					return nil, err
				}
				if err := v.Encode(values[key]); err != nil {
					return nil, err
				}
				outContent = append(outContent, &k, &v)
			}
		}
		if !changed {
			return original, nil
		}
		out.Content = outContent
		return &out, nil
	}
	if original.Kind == yaml.SequenceNode {
		if matched, comparable := matchStringSequence(original, value); comparable {
			if matched {
				return original, nil
			}
			var out yaml.Node
			if err := out.Encode(value); err != nil {
				return nil, err
			}
			return &out, nil
		}
	}
	var old any
	if err := original.Decode(&old); err == nil && reflect.DeepEqual(old, value) {
		return original, nil
	}
	var out yaml.Node
	if err := out.Encode(value); err != nil {
		return nil, err
	}
	return &out, nil
}
