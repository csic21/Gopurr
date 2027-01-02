//go:build darwin

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func resolveStdioFrontend(_ int) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate backend executable: %w", err)
	}
	return resolveDarwinBundleFrontend(exe)
}

// resolveDarwinBundleFrontend maps
// .../<App>.app/Contents/Resources/nsh/assets/<backend> to
// .../<App>.app/Contents/MacOS/<App>.
func resolveDarwinBundleFrontend(exe string) (string, error) {
	if !filepath.IsAbs(exe) {
		return "", errors.New("missing frontend executable; pass --frontend or run from an app bundle")
	}
	clean := filepath.Clean(exe)
	assetsDir := filepath.Dir(clean)
	nshDir := filepath.Dir(assetsDir)
	resourcesDir := filepath.Dir(nshDir)
	contentsDir := filepath.Dir(resourcesDir)
	appDir := filepath.Dir(contentsDir)
	if filepath.Base(assetsDir) != "assets" ||
		filepath.Base(nshDir) != "nsh" ||
		filepath.Base(resourcesDir) != "Resources" ||
		filepath.Base(contentsDir) != "Contents" ||
		!strings.HasSuffix(strings.ToLower(filepath.Base(appDir)), ".app") {
		return "", fmt.Errorf("cannot resolve frontend executable from %q; pass --frontend or run from <App>.app/Contents/Resources/nsh/assets/", exe)
	}
	macOSDir := filepath.Join(contentsDir, "MacOS")
	stem := strings.TrimSuffix(filepath.Base(appDir), filepath.Ext(appDir))
	seen := map[string]bool{}
	for _, name := range []string{stem, "Gopurr", "GopurrLab"} {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		candidate := filepath.Join(macOSDir, name)
		if isExecutableFile(candidate) {
			return candidate, nil
		}
	}
	entries, err := os.ReadDir(macOSDir)
	if err != nil {
		return "", fmt.Errorf("scan %s for frontend executable: %w", macOSDir, err)
	}
	var found []string
	for _, entry := range entries {
		candidate := filepath.Join(macOSDir, entry.Name())
		if isExecutableFile(candidate) {
			found = append(found, candidate)
		}
	}
	if len(found) == 1 {
		return found[0], nil
	}
	return "", fmt.Errorf("cannot uniquely identify frontend executable in %s; pass --frontend", macOSDir)
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}
