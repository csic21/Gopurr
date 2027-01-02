package applications

import (
	"context"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const maxDesktopEntrySize = 1 << 20

// DiscoverLinux scans XDG, Flatpak, and Snap .desktop entries without CGo/GIO.
// It mirrors GIO's visibility rules (Hidden, NoDisplay, TryExec, OnlyShowIn,
// NotShowIn) and excludes shared launchers so process rules never hijack
// unrelated apps.
func DiscoverLinux(ctx context.Context) ([]Application, error) {
	home, _ := os.UserHomeDir()
	dirs := linuxDesktopDirs(os.Getenv, home)
	desktops := splitNonEmpty(os.Getenv("XDG_CURRENT_DESKTOP"), ":")
	locales := linuxLocales(os.Getenv)
	return scanLinuxDesktopDirs(ctx, dirs, exec.LookPath, desktops, locales)
}

func linuxDesktopDirs(getenv func(string) string, home string) []string {
	var raw []string
	if dataHome := getenv("XDG_DATA_HOME"); dataHome != "" {
		raw = append(raw, filepath.Join(dataHome, "applications"))
	} else if home != "" {
		raw = append(raw, filepath.Join(home, ".local", "share", "applications"))
	}
	dataDirs := getenv("XDG_DATA_DIRS")
	if dataDirs == "" {
		dataDirs = "/usr/local/share:/usr/share"
	}
	for _, dir := range strings.Split(dataDirs, ":") {
		if dir != "" {
			raw = append(raw, filepath.Join(dir, "applications"))
		}
	}
	if home != "" {
		raw = append(raw, filepath.Join(home, ".local", "share", "flatpak", "exports", "share", "applications"))
	}
	raw = append(raw,
		"/var/lib/flatpak/exports/share/applications",
		"/var/lib/snapd/desktop/applications",
	)
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, dir := range raw {
		clean := filepath.Clean(dir)
		if !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	return out
}

func linuxLocales(getenv func(string) string) []string {
	raw := getenv("LC_ALL")
	if raw == "" {
		raw = getenv("LC_MESSAGES")
	}
	if raw == "" {
		raw = getenv("LANG")
	}
	if raw == "" || raw == "C" || raw == "POSIX" {
		return nil
	}
	// Strip codeset (".UTF-8") while preserving optional "@modifier".
	var mod string
	if idx := strings.IndexByte(raw, '@'); idx >= 0 {
		mod = raw[idx:]
		raw = raw[:idx]
	}
	if idx := strings.IndexByte(raw, '.'); idx >= 0 {
		raw = raw[:idx]
	}
	if raw == "" {
		return nil
	}
	var out []string
	add := func(s string) {
		if s == "" {
			return
		}
		for _, prev := range out {
			if prev == s {
				return
			}
		}
		out = append(out, s)
	}
	lang, country, hasCountry := strings.Cut(raw, "_")
	if hasCountry && mod != "" {
		add(lang + "_" + country + mod)
	}
	if hasCountry {
		add(lang + "_" + country)
	}
	if mod != "" {
		add(lang + mod)
	}
	add(lang)
	return out
}

func splitNonEmpty(s, sep string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, sep)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

type desktopEntry struct {
	entryType  string
	name       string
	names      map[string]string
	exec       string
	tryExec    string
	hidden     bool
	noDisplay  bool
	onlyShowIn []string
	notShowIn  []string
}

func scanLinuxDesktopDirs(ctx context.Context, dirs []string, lookPath func(string) (string, error), desktops []string, locales []string) ([]Application, error) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	seenIDs := map[string]bool{}
	namesByPath := map[string]string{}

	for _, root := range dirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return nil
			}
			if entry.IsDir() {
				if path != root && (strings.HasPrefix(entry.Name(), ".") || strings.Count(rel, string(filepath.Separator)) >= 5) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(entry.Name(), ".desktop") {
				return nil
			}
			// XDG desktop file ID shadows lower-priority entries even when Hidden=true or NoDisplay=true.
			id := strings.ReplaceAll(filepath.ToSlash(rel), "/", "-")
			if seenIDs[id] {
				return nil
			}
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() || info.Size() > maxDesktopEntrySize {
				return nil
			}
			seenIDs[id] = true

			data, err := readLimitedFile(path, maxDesktopEntrySize)
			if err != nil {
				return nil
			}
			e := parseDesktopEntry(string(data))
			if !e.shouldShow(desktops, lookPath) {
				return nil
			}
			displayName := e.displayName(locales)
			if displayName == "" {
				return nil
			}
			program, ok := parseDesktopExecProgram(e.exec)
			if !ok {
				return nil
			}
			resolved, ok := resolveLinuxExecutable(program, lookPath)
			if !ok {
				return nil
			}
			if old, exists := namesByPath[resolved]; !exists || displayName < old {
				namesByPath[resolved] = displayName
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	apps := make([]Application, 0, len(namesByPath))
	for path, name := range namesByPath {
		apps = append(apps, Application{Name: name, Path: path, Executable: path})
	}
	sortApplications(apps)
	return apps, nil
}

func readLimitedFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

func parseDesktopEntry(content string) desktopEntry {
	content = strings.TrimPrefix(content, "\ufeff")
	var e desktopEntry
	inMain := false
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			if inMain {
				break
			}
			inMain = line == "[Desktop Entry]"
			continue
		}
		if !inMain {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		switch {
		case key == "Type":
			e.entryType = val
		case key == "Name":
			e.name = unescapeDesktopString(val)
		case strings.HasPrefix(key, "Name[") && strings.HasSuffix(key, "]"):
			loc := key[len("Name[") : len(key)-1]
			if e.names == nil {
				e.names = map[string]string{}
			}
			e.names[loc] = unescapeDesktopString(val)
		case key == "Exec":
			e.exec = val
		case key == "TryExec":
			e.tryExec = unescapeDesktopString(val)
		case key == "Hidden":
			e.hidden = strings.EqualFold(val, "true")
		case key == "NoDisplay":
			e.noDisplay = strings.EqualFold(val, "true")
		case key == "OnlyShowIn":
			e.onlyShowIn = splitNonEmpty(val, ";")
		case key == "NotShowIn":
			e.notShowIn = splitNonEmpty(val, ";")
		}
	}
	return e
}

func (e desktopEntry) displayName(locales []string) string {
	for _, loc := range locales {
		if name := strings.TrimSpace(e.names[loc]); name != "" {
			return name
		}
	}
	return strings.TrimSpace(e.name)
}

func (e desktopEntry) shouldShow(desktops []string, lookPath func(string) (string, error)) bool {
	if e.entryType != "Application" || e.hidden || e.noDisplay || e.exec == "" {
		return false
	}
	if len(e.onlyShowIn) > 0 && !desktopListMatches(e.onlyShowIn, desktops) {
		return false
	}
	if len(e.notShowIn) > 0 && desktopListMatches(e.notShowIn, desktops) {
		return false
	}
	if e.tryExec != "" {
		if !desktopTryExecOK(e.tryExec, lookPath) {
			return false
		}
	}
	return true
}

func desktopListMatches(list, current []string) bool {
	for _, want := range list {
		for _, cur := range current {
			if strings.EqualFold(want, cur) {
				return true
			}
		}
	}
	return false
}

func desktopTryExecOK(program string, lookPath func(string) (string, error)) bool {
	if !filepath.IsAbs(program) {
		if strings.Contains(program, "/") {
			return false
		}
		found, err := lookPath(program)
		if err != nil {
			return false
		}
		program = found
	}
	info, err := os.Stat(program)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func unescapeDesktopString(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 's':
				b.WriteByte(' ')
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '\\':
				b.WriteByte('\\')
			default:
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// parseDesktopExecProgram unescapes the freedesktop Exec string value and
// returns its first executable token (argv[0]), ignoring leading whitespace.
func parseDesktopExecProgram(raw string) (string, bool) {
	s := strings.TrimSpace(unescapeDesktopString(raw))
	if s == "" {
		return "", false
	}
	var b strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
				continue
			}
			if quote == '"' && ch == '\\' && i+1 < len(s) {
				next := s[i+1]
				if next == '"' || next == '`' || next == '$' || next == '\\' {
					b.WriteByte(next)
					i++
					continue
				}
			}
			b.WriteByte(ch)
			continue
		}
		switch ch {
		case ' ', '\t', '\r', '\n':
			if b.Len() > 0 {
				return b.String(), true
			}
		case '"', '\'':
			quote = ch
		case '\\':
			if i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			}
		default:
			b.WriteByte(ch)
		}
	}
	if quote != 0 || b.Len() == 0 {
		return "", false
	}
	return b.String(), true
}

func resolveLinuxExecutable(program string, lookPath func(string) (string, error)) (string, bool) {
	if program == "" || strings.HasPrefix(program, "%") {
		return "", false
	}
	if !filepath.IsAbs(program) && strings.Contains(program, "/") {
		return "", false
	}
	path := program
	if !filepath.IsAbs(path) {
		found, err := lookPath(path)
		if err != nil {
			return "", false
		}
		path = found
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "", false
	}
	if isExcludedLinuxLauncher(filepath.Base(resolved)) {
		return "", false
	}
	return resolved, true
}

func isExcludedLinuxLauncher(base string) bool {
	switch base {
	case "env", "sh", "dash", "bash", "zsh", "flatpak", "snap", "java", "node", "wine", "wine64", "gtk-launch", "xdg-open", "systemd-run", "portable", "perl", "ruby":
		return true
	}
	return strings.HasPrefix(base, "python") || strings.HasPrefix(base, "electron")
}
