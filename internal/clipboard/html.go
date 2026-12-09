package clipboard

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"
)

// sanitizeHTMLFlavor returns the HTML fragment when it is safe to carry as a
// clipboard flavor, or nil to drop the flavor (plain text still syncs). A
// fragment is dropped when it is empty, oversized, not valid UTF-8, or
// contains a script element.
func sanitizeHTMLFlavor(html []byte) []byte {
	if len(html) == 0 || len(html) > MaxHTMLBytes || !utf8.Valid(html) {
		return nil
	}
	if bytes.Contains(bytes.ToLower(html), []byte("<script")) {
		return nil
	}
	return html
}

// buildCFHTML wraps an HTML fragment in the Windows CF_HTML envelope with
// correct byte offsets in the fixed-width header.
func buildCFHTML(fragment []byte) []byte {
	const tail = "\r\n<!--EndFragment-->\r\n</body></html>"
	const startTag = "<html><body>\r\n<!--StartFragment-->\r\n"
	// Every offset is zero-padded to 10 digits, so the header length does
	// not depend on the offset values themselves.
	headerLen := len("Version:0.9\r\n" +
		"StartHTML:" + pad10(0) + "\r\n" +
		"EndHTML:" + pad10(0) + "\r\n" +
		"StartFragment:" + pad10(0) + "\r\n" +
		"EndFragment:" + pad10(0) + "\r\n" +
		startTag)
	startHTML := headerLen - len(startTag)
	startFragment := headerLen
	endFragment := startFragment + len(fragment)
	endHTML := endFragment + len(tail)
	header := "Version:0.9\r\n" +
		"StartHTML:" + pad10(startHTML) + "\r\n" +
		"EndHTML:" + pad10(endHTML) + "\r\n" +
		"StartFragment:" + pad10(startFragment) + "\r\n" +
		"EndFragment:" + pad10(endFragment) + "\r\n" +
		startTag
	out := make([]byte, 0, len(header)+len(fragment)+len(tail))
	out = append(out, header...)
	out = append(out, fragment...)
	out = append(out, tail...)
	return out
}

func pad10(n int) string {
	s := strconv.Itoa(n)
	if len(s) >= 10 {
		return s
	}
	return strings.Repeat("0", 10-len(s)) + s
}

// extractCFHTMLFragment pulls the fragment bytes out of a CF_HTML payload
// using its header offsets, falling back to the StartFragment/EndFragment
// comment markers. Returns nil when neither works.
func extractCFHTMLFragment(raw []byte) []byte {
	if len(raw) == 0 {
		return nil
	}
	headerEnd := bytes.Index(raw, []byte("\r\n\r\n"))
	searchLimit := len(raw)
	if headerEnd >= 0 && headerEnd < 4096 {
		searchLimit = headerEnd
	}
	fields := map[string]int{}
	for _, line := range strings.Split(string(raw[:searchLimit]), "\r\n") {
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil {
			fields[key] = n
		}
	}
	if start, ok1 := fields["StartFragment"]; ok1 {
		if end, ok2 := fields["EndFragment"]; ok2 && start >= 0 && end >= start && end <= len(raw) {
			return trimFragmentMarkers(raw[start:end])
		}
	}
	startMarker := []byte("<!--StartFragment-->")
	endMarker := []byte("<!--EndFragment-->")
	si := bytes.Index(raw, startMarker)
	ei := bytes.Index(raw, endMarker)
	if si >= 0 && ei > si {
		return trimFragmentMarkers(raw[si+len(startMarker) : ei])
	}
	return nil
}

func trimFragmentMarkers(fragment []byte) []byte {
	fragment = bytes.TrimPrefix(fragment, []byte("<!--StartFragment-->"))
	fragment = bytes.TrimSuffix(fragment, []byte("<!--EndFragment-->"))
	return bytes.Trim(fragment, "\r\n")
}
