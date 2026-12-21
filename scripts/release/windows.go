package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// The default Windows release path, accepted with the real Win32 host, old-data
// migration, production-key verification and two successive update installs.
func buildNativeWindows(config map[string]any, version, output string, release bool, env []string) error {
	if runtime.GOOS != "windows" {
		return errors.New("NSH Windows packaging requires a Windows x64 builder")
	}
	if release {
		refresh := exec.Command("go", "run", "./scripts/update-geodata")
		refresh.Env, refresh.Stdout, refresh.Stderr = env, os.Stdout, os.Stderr
		if err := refresh.Run(); err != nil {
			return fmt.Errorf("refresh bundled geodata: %w", err)
		}
	}
	stage, err := filepath.Abs(filepath.Join(output, "windows-amd64"))
	if err != nil {
		return err
	}
	build := exec.Command("pwsh", "-NoProfile", "-File", "scripts/build-native-windows.ps1", "-Output", stage, "-Version", version)
	if release {
		build.Args = append(build.Args, "-Updates")
	}
	build.Env, build.Stdout, build.Stderr = env, os.Stdout, os.Stderr
	if err = build.Run(); err != nil {
		return err
	}
	destination := filepath.Join("dist", "windows-amd64")
	args := []string{"-NoProfile", "-File", "scripts/package-native-windows.ps1", "-App", stage, "-Output", destination}
	if release {
		args = append(args, "-Release")
	}
	pack := exec.Command("pwsh", args...)
	pack.Env, pack.Stdout, pack.Stderr = env, os.Stdout, os.Stderr
	if err = pack.Run(); err != nil {
		return err
	}
	if !release {
		return nil
	}
	archive := filepath.Join(destination, "Gopurr-"+version+"-windows-x86_64.tar.gz")
	if info, statErr := os.Stat(archive); statErr != nil || info.Size() == 0 {
		return errors.New("Windows NSH update archive was not created")
	}
	return nil
}
