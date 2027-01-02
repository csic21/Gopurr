// Command gopurr-launcher is the small Windows entry executable for Gopurr.exe
// and gopurr-desktop.exe. It keeps mihomo and gvisor out of the launcher so
// update archives contain only one full backend binary and interactive launches
// never keep an extra Go runtime resident in memory.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gopurr/internal/buildinfo"
)

func isBackendFlag(arg string) bool {
	switch arg {
	case "--version", "--core", "--mcp", "--native-backend", "--native-activate", "--windows-service":
		return true
	}
	return strings.HasPrefix(arg, "--service-") || strings.HasPrefix(arg, "--sysproxy-")
}

func resolveLaunch(exeName, exeDir string, args []string) (target string, targetArgs []string, wait bool, err error) {
	backend := filepath.Join(exeDir, "nsh", "assets", "gopurr-desktop.exe")
	ui := filepath.Join(exeDir, "GopurrUI.exe")
	switch {
	case strings.EqualFold(exeName, "gopurr-desktop.exe"):
		if len(args) == 0 {
			return "", nil, false, errors.New("launch Gopurr.exe")
		}
		return backend, args, true, nil
	case strings.EqualFold(exeName, "Gopurr.exe"):
		if len(args) == 1 && args[0] == "--native-quit" {
			return backend, []string{"--native-activate", "--native-quit"}, true, nil
		}
		if len(args) > 0 && isBackendFlag(args[0]) {
			return backend, args, true, nil
		}
		return ui, args, false, nil
	default:
		return "", nil, false, errors.New("launch Gopurr.exe")
	}
}

func main() {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if len(os.Args) == 2 && os.Args[1] == "--version" && strings.EqualFold(filepath.Base(exe), "Gopurr.exe") {
		fmt.Printf("Gopurr %s\n", buildinfo.Version)
		return
	}
	target, targetArgs, wait, err := resolveLaunch(filepath.Base(exe), filepath.Dir(exe), os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	cmd := exec.Command(target, targetArgs...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if wait {
		cmd.Stdin = os.Stdin
		if err := cmd.Run(); err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				os.Exit(exitErr.ExitCode())
			}
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
