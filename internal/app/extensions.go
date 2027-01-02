package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Extra rules are plain text, not a YAML list. Ignore empty lines and full-line
// comments, but leave rule syntax intact for configBytes/patch.Apply to validate.
func extraRuleLines(draft string) []string {
	var rules []string
	for _, line := range strings.Split(draft, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			rules = append(rules, line)
		}
	}
	return rules
}

// saveOverridesAtomic reports failures, and the same-directory rename keeps an
// interrupted or failed write from truncating the last saved settings.
func (a *App) saveOverridesAtomic() error {
	if a.ovPath == "" {
		return errors.New(tr("覆写文件路径不可用"))
	}
	body, err := json.MarshalIndent(a.ov, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(a.ovPath), ".overrides-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	// Overrides can contain credentials. Keep the completed file private too.
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(append(body, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), a.ovPath)
}
