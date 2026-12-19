//go:build !android

package autostart

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"gopurr/internal/securefs"
)

func set(enabled bool, executable string) error {
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "autostart", "io.github.csic21.Gopurr.desktop")
	if !enabled {
		err = os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !filepath.IsAbs(executable) || strings.ContainsAny(executable, "\r\n") {
		return errors.New("invalid desktop executable")
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	escaped := strings.NewReplacer("\\", "\\\\\\\\", "%", "%%", "$", "\\\\$", "\"", "\\\\\"", "`", "\\\\`").Replace(executable)
	entry := "[Desktop Entry]\nType=Application\nName=Gopurr\nExec=\"" + escaped + "\" --autostart\nTerminal=false\n"
	return securefs.WriteFile(path, []byte(entry), 0600)
}
