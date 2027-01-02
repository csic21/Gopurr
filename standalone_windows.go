//go:build standalone

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gopurr/internal/instance"
)

// Keep SCM and elevated helper commands in the original process. Only
// interactive launches reach this fallback after main's command dispatch.
func init() {
	launchStandalone = func(args []string) error {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if !strings.EqualFold(filepath.Base(exe), "Gopurr.exe") {
			return errors.New("launch Gopurr.exe")
		}
		if len(args) == 1 && args[0] == "--native-quit" {
			dir, err := os.UserConfigDir()
			if err != nil {
				return err
			}
			return instance.Signal(filepath.Join(dir, "Gopurr"), args)
		}
		cmd := exec.Command(filepath.Join(filepath.Dir(exe), "GopurrUI.exe"), args...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return cmd.Start()
	}
}
