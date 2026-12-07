package securefs

import (
	"maps"
	"strings"
)

// daclSectionMatches reports whether existingSDDL describes a protected DACL
// whose non-inherited ACE set matches desiredDACL, tolerating Windows' AI
// (SE_DACL_AUTO_INHERITED) flag, reordered ACEs, and duplicate ACEs when the
// object owner is SY or BA. Any parse ambiguity fails closed (returns false).
func daclSectionMatches(existingSDDL, desiredDACL string, protected bool) bool {
	if !protected || existingSDDL == "" || desiredDACL == "" {
		return false
	}
	existingBody, ok := extractDACLSection(existingSDDL)
	if !ok {
		return false
	}
	desiredBody, ok := extractDACLSection(desiredDACL)
	if !ok {
		return false
	}
	existingACEs, ok := parseDACLBody(existingBody)
	if !ok {
		return false
	}
	desiredACEs, ok := parseDACLBody(desiredBody)
	if !ok {
		return false
	}
	return maps.Equal(existingACEs, desiredACEs)
}

func extractDACLSection(sddl string) (string, bool) {
	depth := 0
	dStart := -1
	dEnd := len(sddl)
	for i := 0; i < len(sddl); i++ {
		switch sddl[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth < 0 {
				return "", false
			}
		case ':':
			if depth != 0 {
				continue
			}
			if i == 0 {
				return "", false
			}
			tag := sddl[i-1]
			if tag != 'O' && tag != 'G' && tag != 'D' && tag != 'S' {
				return "", false
			}
			if tag == 'D' {
				if dStart >= 0 {
					return "", false
				}
				dStart = i + 1
			} else if dStart >= 0 && dEnd == len(sddl) {
				dEnd = i - 1
			}
		}
	}
	if depth != 0 || dStart < 0 || dEnd < dStart {
		return "", false
	}
	return sddl[dStart:dEnd], true
}

func parseDACLBody(body string) (map[string]struct{}, bool) {
	aceStart := strings.IndexByte(body, '(')
	if aceStart < 0 {
		// Reject empty or flag-only DACLs fail-safe.
		return nil, false
	}
	if !validProtectedDACLFlags(body[:aceStart]) {
		return nil, false
	}
	acesRaw := body[aceStart:]
	aces := make(map[string]struct{}, 4)
	for i := 0; i < len(acesRaw); {
		if acesRaw[i] != '(' {
			return nil, false
		}
		depth := 0
		end := -1
		for j := i; j < len(acesRaw); j++ {
			switch acesRaw[j] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					end = j
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			return nil, false
		}
		ace, ok := canonicalizeACE(acesRaw[i+1 : end])
		if !ok {
			return nil, false
		}
		aces[ace] = struct{}{}
		i = end + 1
	}
	if len(aces) == 0 {
		return nil, false
	}
	return aces, true
}

// validProtectedDACLFlags requires P and strips only AI, rejecting any other
// flags (such as AR or NO_ACCESS_CONTROL) or duplicates.
func validProtectedDACLFlags(flags string) bool {
	hasP := false
	hasAI := false
	for i := 0; i < len(flags); {
		switch {
		case flags[i] == 'P':
			if hasP {
				return false
			}
			hasP = true
			i++
		case strings.HasPrefix(flags[i:], "AI"):
			if hasAI {
				return false
			}
			hasAI = true
			i += 2
		default:
			return false
		}
	}
	return hasP
}

func canonicalizeACE(raw string) (string, bool) {
	if strings.IndexAny(raw, "()") >= 0 {
		return "", false
	}
	parts := strings.Split(raw, ";")
	if len(parts) != 6 {
		return "", false
	}
	if parts[0] == "" || parts[2] == "" || parts[5] == "" {
		return "", false
	}
	switch parts[5] {
	case "S-1-5-18":
		parts[5] = "SY"
	case "S-1-5-32-544":
		parts[5] = "BA"
	}
	return strings.Join(parts, ";"), true
}
