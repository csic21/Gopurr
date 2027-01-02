// Package applications discovers local programs without launching them.
package applications

import "gopurr/internal/localize"

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// Application keeps the bundle and main executable separate: helpers belong to
// the bundle, never to every process sharing the main executable's name.
type Application struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Executable string `json:"executable"`
}

func (a Application) IsBundle() bool {
	return strings.HasPrefix(a.Path, "/") && strings.HasSuffix(strings.ToLower(a.Path), ".app")
}

// Discover reads the usual application folders. A user can select programs in
// other locations with Inspect. Missing optional folders are not errors.
func Discover(ctx context.Context) ([]Application, error) {
	if runtime.GOOS == "windows" {
		return discoverWindows(ctx)
	}
	if runtime.GOOS == "linux" {
		return DiscoverLinux(ctx)
	}
	if runtime.GOOS != "darwin" {
		return nil, nil
	}
	roots := []string{"/Applications", "/System/Applications", "/System/Library/CoreServices/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, "Applications"))
	}
	return scanBundles(ctx, roots)
}

func scanBundles(ctx context.Context, roots []string) ([]Application, error) {
	workers := min(runtime.NumCPU(), 8)
	if workers < 1 {
		workers = 1
	}
	jobs := make(chan string, workers*4)
	results := make([][]Application, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(slot int) {
			defer wg.Done()
			var local []Application
			for path := range jobs {
				if app, err := Inspect(ctx, path); err == nil {
					local = append(local, app)
				}
			}
			results[slot] = local
		}(w)
	}

	var failures []error
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				if !errors.Is(walkErr, fs.ErrNotExist) {
					failures = append(failures, fmt.Errorf(localize.Text("读取 %s：%w"), path, walkErr))
				}
				return nil
			}
			if strings.HasSuffix(strings.ToLower(entry.Name()), ".app") {
				select {
				case jobs <- path:
				case <-ctx.Done():
					return ctx.Err()
				}
				// Never present nested Helper.app bundles as independent apps.
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if path != root && entry.IsDir() {
				rel, _ := filepath.Rel(root, path)
				if strings.HasPrefix(entry.Name(), ".") || strings.Count(rel, string(filepath.Separator)) >= 5 {
					return filepath.SkipDir
				}
			}
			return nil
		})
		if err != nil {
			failures = append(failures, err)
			break
		}
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil && len(failures) == 0 {
		failures = append(failures, err)
	}

	var apps []Application
	seen := map[string]bool{}
	for _, batch := range results {
		for _, app := range batch {
			if !seen[app.Path] {
				seen[app.Path] = true
				apps = append(apps, app)
			}
		}
	}
	sortApplications(apps)
	return apps, errors.Join(failures...)
}

func sortApplications(apps []Application) {
	sort.Slice(apps, func(i, j int) bool {
		left, right := strings.ToLower(apps[i].Name), strings.ToLower(apps[j].Name)
		if left == right {
			return apps[i].Path < apps[j].Path
		}
		return left < right
	})
}

// Inspect accepts an application bundle or a single executable. It resolves
// aliases implemented as symlinks so rules use the paths reported by the OS.
func Inspect(ctx context.Context, path string) (Application, error) {
	if err := ctx.Err(); err != nil {
		return Application{}, err
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return Application{}, err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return Application{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return Application{}, err
	}
	if info.IsDir() && strings.HasSuffix(strings.ToLower(path), ".app") {
		return inspectBundle(ctx, path)
	}
	if !info.Mode().IsRegular() || (runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(path), ".exe")) ||
		(runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
		return Application{}, errors.New(localize.Text("请选择 .app 应用或可执行程序"))
	}
	return Application{Name: filepath.Base(path), Path: path, Executable: path}, nil
}

func inspectBundle(_ context.Context, path string) (Application, error) {
	plistPath := filepath.Join(path, "Contents", "Info.plist")
	data, err := os.ReadFile(plistPath)
	if err != nil {
		return Application{}, fmt.Errorf(localize.Text("无法读取应用信息：%w"), err)
	}
	var executable, displayName, bundleName string
	if bytes.HasPrefix(data, []byte("bplist")) {
		info, err := parseBinaryPlistBundleInfo(data)
		if err != nil {
			return Application{}, fmt.Errorf(localize.Text("无法解析应用信息：%w"), err)
		}
		executable, displayName, bundleName = info.executable, info.displayName, info.name
	} else {
		var doc struct {
			Dict struct {
				Items []struct {
					XMLName xml.Name
					Value   string `xml:",chardata"`
				} `xml:",any"`
			} `xml:"dict"`
		}
		if err := xml.Unmarshal(data, &doc); err != nil {
			return Application{}, err
		}
		for i := 0; i+1 < len(doc.Dict.Items); i++ {
			if doc.Dict.Items[i].XMLName.Local == "key" && doc.Dict.Items[i+1].XMLName.Local == "string" {
				switch doc.Dict.Items[i].Value {
				case "CFBundleExecutable":
					executable = doc.Dict.Items[i+1].Value
				case "CFBundleDisplayName":
					displayName = doc.Dict.Items[i+1].Value
				case "CFBundleName":
					bundleName = doc.Dict.Items[i+1].Value
				}
			}
		}
	}
	if executable == "" || executable == "." || executable == ".." || strings.ContainsAny(executable, "/\\\r\n") {
		return Application{}, errors.New(localize.Text("应用缺少有效的主程序"))
	}
	exePath := filepath.Join(path, "Contents", "MacOS", executable)
	info, err := os.Stat(exePath)
	// Windows reports no Unix executable bit, so a regular file is enough there.
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
		return Application{}, errors.New(localize.Text("找不到应用的可执行主程序"))
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	name := displayName
	if name == "" {
		name = bundleName
	}
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	return Application{Name: name, Path: path, Executable: exePath}, nil
}

func discoverWindows(ctx context.Context) ([]Application, error) {
	// Start-menu shortcuts provide installed program names and exact targets,
	// without guessing that every .exe under Program Files is an application.
	var roots []string
	for _, env := range []string{"ProgramData", "APPDATA"} {
		if base := os.Getenv(env); base != "" {
			roots = append(roots, filepath.Join(base, `Microsoft\Windows\Start Menu\Programs`))
		}
	}
	return scanWindowsStartMenu(ctx, roots)
}

func scanWindowsStartMenu(ctx context.Context, roots []string) ([]Application, error) {
	var apps []Application
	var failures []error
	seen := map[string]bool{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				if !errors.Is(walkErr, fs.ErrNotExist) {
					failures = append(failures, fmt.Errorf(localize.Text("读取 %s：%w"), path, walkErr))
				}
				return nil
			}
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".lnk") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			target, err := parseWindowsLNK(data)
			if err != nil || target == "" {
				return nil
			}
			if !filepath.IsAbs(target) {
				target = filepath.Clean(filepath.Join(filepath.Dir(path), target))
			}
			if !strings.HasSuffix(strings.ToLower(target), ".exe") {
				return nil
			}
			info, err := os.Stat(target)
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
			key := strings.ToLower(target)
			if seen[key] {
				return nil
			}
			seen[key] = true
			name := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
			apps = append(apps, Application{Name: name, Path: target, Executable: target})
			return nil
		})
		if err != nil {
			failures = append(failures, err)
			break
		}
	}
	sortApplications(apps)
	return apps, errors.Join(failures...)
}
