package kernel

import (
	"bytes"

	"go.yaml.in/yaml/v3"
)

var yamlScanSpecial [256]bool

func init() {
	for _, b := range []byte{'\'', '"', '{', '}', '[', ']', '|', '>', '&', '*'} {
		yamlScanSpecial[b] = true
	}
}

// extractTopLevelYAMLKeys returns a YAML slice containing only top-level mapping
// blocks whose keys are present in want. If the input uses flow-style root syntax,
// multiple documents, cross-block anchors/aliases, directives, or ambiguous YAML
// constructs, it falls back to returning raw unchanged.
func extractTopLevelYAMLKeys(raw []byte, want map[string]bool) []byte {
	if len(raw) == 0 {
		return raw
	}

	pos := 0
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		pos = 3
	}

	var (
		out              []byte
		started          bool
		seenDocStart     bool
		ended            bool
		keepCurrent      bool
		keepSpanStart    = -1
		quoteChar        byte
		flowDepth        int
		flowNodeStart    bool
		blockIndent      = -1
		sawSkippedAnchor bool
		sawWantedAlias   bool
		sawWantedKey     bool
	)

	flushSpan := func(end int) {
		if keepCurrent && keepSpanStart >= 0 && end > keepSpanStart {
			out = append(out, raw[keepSpanStart:end]...)
		}
		keepSpanStart = -1
	}

	for pos < len(raw) {
		nl := bytes.IndexByte(raw[pos:], '\n')
		lineEnd := len(raw)
		if nl >= 0 {
			lineEnd = pos + nl + 1
		}
		content := raw[pos:lineEnd]
		if len(content) > 0 && content[len(content)-1] == '\n' {
			content = content[:len(content)-1]
		}
		if len(content) > 0 && content[len(content)-1] == '\r' {
			content = content[:len(content)-1]
		}
		if bytes.IndexByte(content, '\r') >= 0 {
			return raw
		}

		if ended {
			if !isYAMLBlankOrComment(content) {
				return raw
			}
			pos = lineEnd
			continue
		}

		if blockIndent >= 0 {
			indent := countLeadingSpaces(content)
			if indent == len(content) {
				pos = lineEnd
				continue
			}
			if indent > blockIndent {
				pos = lineEnd
				continue
			}
			if blockIndent == 0 && content[0] == '\t' {
				return raw
			}
			blockIndent = -1
		}

		if quoteChar != 0 || flowDepth > 0 {
			if len(content) > 0 && content[0] != ' ' && content[0] != '\t' {
				if kb, ks, dec, _, ok := parseTopLevelYAMLKey(content); ok {
					if (dec && want[ks]) || (!dec && want[string(kb)]) {
						return raw
					}
				}
			}
			var hasAnchor, hasAlias bool
			if !scanYAMLLineState(content, 0, false, false, &quoteChar, &flowDepth, &blockIndent, &hasAnchor, &hasAlias, &flowNodeStart) {
				return raw
			}
			if !keepCurrent && hasAnchor {
				sawSkippedAnchor = true
			}
			if keepCurrent && hasAlias {
				sawWantedAlias = true
			}
			pos = lineEnd
			continue
		}

		if isYAMLBlankOrComment(content) {
			pos = lineEnd
			continue
		}

		if !started {
			if marker, inline, isMarker := parseYAMLDocMarker(content); isMarker {
				if inline || (marker == "---" && seenDocStart) {
					return raw
				}
				if marker == "..." {
					ended = true
					pos = lineEnd
					continue
				}
				seenDocStart = true
				pos = lineEnd
				continue
			}
			if content[0] == '%' || content[0] == ' ' || content[0] == '\t' || isYAMLRootSpecialStart(content) {
				return raw
			}
			started = true
		}

		if content[0] == ' ' {
			indent := countLeadingSpaces(content)
			if indent < len(content) && content[indent] == '\t' {
				return raw
			}
			if hasYAMLScanSpecial(content[indent:]) {
				var hasAnchor, hasAlias bool
				if !scanYAMLLineState(content[indent:], indent, true, true, &quoteChar, &flowDepth, &blockIndent, &hasAnchor, &hasAlias, &flowNodeStart) {
					return raw
				}
				if !keepCurrent && hasAnchor {
					sawSkippedAnchor = true
				}
				if keepCurrent && hasAlias {
					sawWantedAlias = true
				}
			}
			pos = lineEnd
			continue
		}

		if content[0] == '\t' {
			return raw
		}

		if marker, inline, isMarker := parseYAMLDocMarker(content); isMarker {
			if inline || marker == "---" {
				return raw
			}
			flushSpan(pos)
			keepCurrent = false
			ended = true
			pos = lineEnd
			continue
		}

		if content[0] == '-' && (len(content) == 1 || content[1] == ' ' || content[1] == '\t') {
			var hasAnchor, hasAlias bool
			if !scanYAMLLineState(content[1:], 0, true, true, &quoteChar, &flowDepth, &blockIndent, &hasAnchor, &hasAlias, &flowNodeStart) {
				return raw
			}
			if !keepCurrent && hasAnchor {
				sawSkippedAnchor = true
			}
			if keepCurrent && hasAlias {
				sawWantedAlias = true
			}
			pos = lineEnd
			continue
		}

		flushSpan(pos)

		keyBytes, keyStr, decoded, rest, ok := parseTopLevelYAMLKey(content)
		if !ok {
			return raw
		}
		if decoded {
			keepCurrent = want[keyStr]
		} else {
			keepCurrent = want[string(keyBytes)]
		}
		if keepCurrent {
			keepSpanStart = pos
			sawWantedKey = true
		}

		var hasAnchor, hasAlias bool
		if !scanYAMLLineState(rest, 0, true, true, &quoteChar, &flowDepth, &blockIndent, &hasAnchor, &hasAlias, &flowNodeStart) {
			return raw
		}
		if !keepCurrent && hasAnchor {
			sawSkippedAnchor = true
		}
		if keepCurrent && hasAlias {
			sawWantedAlias = true
		}

		pos = lineEnd
	}

	flushSpan(len(raw))

	if quoteChar != 0 || flowDepth != 0 {
		return raw
	}
	if sawSkippedAnchor && sawWantedAlias {
		return raw
	}
	if !sawWantedKey {
		return nil
	}
	return out
}

func countLeadingSpaces(b []byte) int {
	i := 0
	for i < len(b) && b[i] == ' ' {
		i++
	}
	return i
}

func isYAMLBlankOrComment(line []byte) bool {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return i == len(line) || line[i] == '#'
}

func parseYAMLDocMarker(line []byte) (marker string, hasInlineContent bool, ok bool) {
	if len(line) < 3 {
		return "", false, false
	}
	if bytes.HasPrefix(line, []byte("---")) {
		marker = "---"
	} else if bytes.HasPrefix(line, []byte("...")) {
		marker = "..."
	} else {
		return "", false, false
	}
	if len(line) == 3 {
		return marker, false, true
	}
	if line[3] != ' ' && line[3] != '\t' {
		return "", false, false
	}
	i := 3
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i == len(line) || line[i] == '#' {
		return marker, false, true
	}
	return marker, true, true
}

func isYAMLRootSpecialStart(line []byte) bool {
	if len(line) == 0 {
		return false
	}
	switch line[0] {
	case '{', '[', '?', '!', '&', '*', '|', '>':
		return true
	case '-':
		return len(line) == 1 || line[1] == ' ' || line[1] == '\t'
	}
	return false
}

func hasYAMLScanSpecial(line []byte) bool {
	for _, b := range line {
		if yamlScanSpecial[b] {
			return true
		}
	}
	return false
}

func parseTopLevelYAMLKey(line []byte) (keyBytes []byte, keyStr string, decoded bool, rest []byte, ok bool) {
	if len(line) == 0 {
		return nil, "", false, nil, false
	}
	switch line[0] {
	case '\'':
		var buf []byte
		i := 1
		closed := false
		for i < len(line) {
			if line[i] == '\'' {
				if i+1 < len(line) && line[i+1] == '\'' {
					if !decoded {
						buf = append([]byte(nil), line[1:i]...)
						decoded = true
					}
					buf = append(buf, '\'')
					i += 2
					continue
				}
				closed = true
				break
			}
			if decoded {
				buf = append(buf, line[i])
			}
			i++
		}
		if !closed {
			return nil, "", false, nil, false
		}
		if decoded {
			keyStr = string(buf)
		} else {
			keyBytes = line[1:i]
		}
		j := i + 1
		for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
			j++
		}
		if j >= len(line) || line[j] != ':' {
			return nil, "", false, nil, false
		}
		if j+1 < len(line) && line[j+1] != ' ' && line[j+1] != '\t' {
			return nil, "", false, nil, false
		}
		return keyBytes, keyStr, decoded, line[j+1:], true

	case '"':
		i := 1
		closed := false
		hasEscape := false
		for i < len(line) {
			if line[i] == '\\' {
				hasEscape = true
				if i+1 >= len(line) {
					return nil, "", false, nil, false
				}
				i += 2
				continue
			}
			if line[i] == '"' {
				closed = true
				break
			}
			i++
		}
		if !closed {
			return nil, "", false, nil, false
		}
		if hasEscape {
			if err := yaml.Unmarshal(line[:i+1], &keyStr); err != nil {
				return nil, "", false, nil, false
			}
			decoded = true
		} else {
			keyBytes = line[1:i]
		}
		j := i + 1
		for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
			j++
		}
		if j >= len(line) || line[j] != ':' {
			return nil, "", false, nil, false
		}
		if j+1 < len(line) && line[j+1] != ' ' && line[j+1] != '\t' {
			return nil, "", false, nil, false
		}
		return keyBytes, keyStr, decoded, line[j+1:], true
	}

	switch line[0] {
	case '-', '?', ':', ',', '[', ']', '{', '}', '#', '&', '*', '!', '|', '>', '%', '@', '`':
		return nil, "", false, nil, false
	}

	for i := 0; i < len(line); i++ {
		b := line[i]
		if b == ':' && (i+1 == len(line) || line[i+1] == ' ' || line[i+1] == '\t') {
			kb := bytes.TrimRight(line[:i], " \t")
			if len(kb) == 0 || bytes.Equal(kb, []byte("<<")) {
				return nil, "", false, nil, false
			}
			return kb, "", false, line[i+1:], true
		}
		if b == '#' && i > 0 && (line[i-1] == ' ' || line[i-1] == '\t') {
			return nil, "", false, nil, false
		}
		switch b {
		case '{', '}', '[', ']', ',', '&', '*', '!':
			return nil, "", false, nil, false
		}
	}
	return nil, "", false, nil, false
}

func scanYAMLLineState(line []byte, lineIndent int, checkBlock bool, nodeStart bool, quoteChar *byte, flowDepth *int, blockIndent *int, sawAnchor, sawAlias *bool, flowNodeStart *bool) bool {
	i := 0
	justClosedQuote := false
	if *flowDepth > 0 {
		nodeStart = *flowNodeStart
	} else if *quoteChar == 0 && checkBlock && len(line) > 0 {
		if (line[0] == '-' || line[0] == '?') && (len(line) == 1 || line[1] == ' ' || line[1] == '\t') {
			nodeStart = true
			i = 1
		}
	}

	for i < len(line) {
		b := line[i]
		switch *quoteChar {
		case '\'':
			if b == '\'' {
				if i+1 < len(line) && line[i+1] == '\'' {
					i += 2
					continue
				}
				*quoteChar = 0
				justClosedQuote = true
			}
			i++
			continue
		case '"':
			if b == '\\' {
				if i+1 >= len(line) {
					return true
				}
				i += 2
				continue
			}
			if b == '"' {
				*quoteChar = 0
				justClosedQuote = true
			}
			i++
			continue
		}

		if b == ' ' || b == '\t' {
			i++
			continue
		}
		if b == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			break
		}

		if checkBlock && nodeStart && *flowDepth == 0 {
			if b == '|' || b == '>' {
				if !isBlockScalarHeader(line[i:]) {
					return false
				}
				*blockIndent = lineIndent
				*flowNodeStart = false
				return true
			}
		}

		if nodeStart {
			if b == '&' || b == '!' {
				if b == '&' {
					*sawAnchor = true
				}
				i++
				for i < len(line) && line[i] != ' ' && line[i] != '\t' {
					if *flowDepth > 0 && (line[i] == ',' || line[i] == ']' || line[i] == '}' || line[i] == '[' || line[i] == '{') {
						break
					}
					i++
				}
				justClosedQuote = false
				continue
			}
			if b == '*' {
				*sawAlias = true
				i++
				for i < len(line) && line[i] != ' ' && line[i] != '\t' {
					if *flowDepth > 0 && (line[i] == ',' || line[i] == ']' || line[i] == '}' || line[i] == '[' || line[i] == '{') {
						break
					}
					i++
				}
				nodeStart = false
				justClosedQuote = false
				continue
			}
		}

		if *flowDepth == 0 {
			if nodeStart {
				switch b {
				case '\'', '"':
					*quoteChar = b
					nodeStart = false
					justClosedQuote = false
				case '{', '[':
					*flowDepth++
					nodeStart = true
					justClosedQuote = false
				case '}', ']':
					return false
				default:
					nodeStart = false
					justClosedQuote = false
				}
			} else {
				if b == ':' && (justClosedQuote || i+1 == len(line) || line[i+1] == ' ' || line[i+1] == '\t') {
					nodeStart = true
				}
				justClosedQuote = false
			}
			i++
			continue
		}

		switch b {
		case '{', '[':
			*flowDepth++
			nodeStart = true
		case '}', ']':
			*flowDepth--
			nodeStart = false
		case ',':
			nodeStart = true
		case '\'', '"':
			if nodeStart {
				*quoteChar = b
				nodeStart = false
			}
		case ':':
			if justClosedQuote || i+1 == len(line) || line[i+1] == ' ' || line[i+1] == '\t' ||
				line[i+1] == ',' || line[i+1] == ']' || line[i+1] == '}' || line[i+1] == '[' || line[i+1] == '{' {
				nodeStart = true
			} else {
				nodeStart = false
			}
		default:
			nodeStart = false
		}
		justClosedQuote = false
		i++
	}
	*flowNodeStart = nodeStart
	return true
}

func isBlockScalarHeader(s []byte) bool {
	if len(s) == 0 || (s[0] != '|' && s[0] != '>') {
		return false
	}
	i := 1
	seenChomp := false
	seenIndent := false
	for i < len(s) && i < 4 {
		b := s[i]
		if (b == '-' || b == '+') && !seenChomp {
			seenChomp = true
			i++
			continue
		}
		if b >= '1' && b <= '9' && !seenIndent {
			seenIndent = true
			i++
			continue
		}
		break
	}
	if i == len(s) {
		return true
	}
	if s[i] != ' ' && s[i] != '\t' {
		return false
	}
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i == len(s) || s[i] == '#'
}
