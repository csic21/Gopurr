package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
)

// Legacy native hosts stored placement in their private NSH directory. Read only
// the size, leaving mode and position to the window manager or compositor.
type legacySize struct {
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func legacyWindowSize(home string) *legacySize {
	dir := filepath.Join(home, "nsh", "io.github.gopurr.nsh.preview")
	read := func(name string) []byte {
		path := filepath.Join(dir, name)
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, 1<<20))
		if err != nil {
			return nil
		}
		return b
	}
	const key = "nsh.window:main"
	var entries map[string]string
	if b := read("storage.json"); len(b) > 0 && json.Unmarshal(b, &entries) != nil {
		return nil
	}
	value := entries[key]
	// NSH commits one newline-terminated change at a time.
	log := read("storage.log")
	for {
		line, rest, ok := bytes.Cut(log, []byte{'\n'})
		if !ok {
			break
		}
		log = rest
		var op []string
		if json.Unmarshal(line, &op) != nil {
			break
		}
		switch {
		case len(op) == 1 && op[0] == "clear":
			value = ""
		case len(op) == 2 && op[0] == "remove" && op[1] == key:
			value = ""
		case len(op) == 3 && op[0] == "set" && op[1] == key:
			value = op[2]
		}
	}
	var p struct{ Bounds struct{ Size legacySize } }
	if json.Unmarshal([]byte(value), &p) != nil {
		return nil
	}
	s := p.Bounds.Size
	if s.Width <= 0 || s.Height <= 0 {
		return nil
	}
	s.Width = min(7680, max(840, s.Width))
	s.Height = min(4320, max(560, s.Height))
	return &s
}
