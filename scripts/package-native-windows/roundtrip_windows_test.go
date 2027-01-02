package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	portRand "math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/gzip"
	"golang.org/x/sys/windows"

	"gopurr/internal/nativehost"
	"gopurr/internal/securefs"
)

// Actual Win32 host + TSX UI + backend. Every installation/data directory
// and key is disposable; updates travel over loopback only. No OS proxy/TUN
// change or user profile is permitted by the fixture.
func TestWindowsNativeMigrationRoundtrip(t *testing.T) {
	source := os.Getenv("GOPURR_NATIVE_WINDOWS_TEST_APP")
	if source == "" {
		t.Skip("set GOPURR_NATIVE_WINDOWS_TEST_APP on Windows x64")
	}
	source, _ = filepath.Abs(source)
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	work, err := os.MkdirTemp(filepath.Join(repo, ".cache"), "windows-nsh-roundtrip-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(work)
	fixtureAppData := filepath.Join(work, "appdata")
	home := filepath.Join(fixtureAppData, "Gopurr")
	if err := securefs.PrivateDir(home); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "profiles"), 0700); err != nil {
		t.Fatal(err)
	}
	seed := map[string]string{
		"prefs.json":           `{"appearance":"dark","language":"en","systemProxyStartup":"off","restoreSystemProxy":false,"checkAppUpdates":false,"autoUpdateHours":0}`,
		"local.yaml":           "mode: rule\nrules: [\"MATCH,DIRECT\"]\n",
		"profiles.json":        `{"active":"legacy","profiles":[{"id":"legacy","name":"Retained subscription","kind":"url","url":"https://example.invalid/sub?token=fixture-secret","file":"legacy.yaml"}]}`,
		"profiles/legacy.yaml": "mode: rule\nproxies: [{name: retained-node, type: http, server: 127.0.0.1, port: 9, password: fixture-secret}]\nproxy-groups: [{name: Route, type: select, proxies: [DIRECT, REJECT]}]\nrules: [\"MATCH,Route\"]\n",
		"overrides.json":       fmt.Sprintf(`{"mixedPort":%d,"mode":"rule","tunEnable":false}`, fixtureMixedPort(t)),
	}
	for name, body := range seed {
		if err := securefs.WriteFile(filepath.Join(home, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publicKey := base64.StdEncoding.EncodeToString(pub)
	type fixtureConfig struct {
		version string
		app     string
		cfg     config
	}
	var fixtures [2]fixtureConfig
	for i, version := range []string{"0.0.1", "0.0.2"} {
		app := filepath.Join(work, "build-"+version)
		copyFixtureTree(t, source, app)
		var c config
		c.Name, c.Version = "Gopurr", version
		c.Updater.GitHub = "csic21/Gopurr"
		c.Updater.PublicKey = publicKey
		fixtures[i] = fixtureConfig{version: version, app: app, cfg: c}
	}

	artifacts := filepath.Join(work, "artifacts")
	for _, fx := range fixtures {
		t.Logf("Building isolated Windows update fixture %s", fx.version)
		flags := "-H=windowsgui -X main.standaloneProfile=production -X gopurr/internal/buildinfo.Version=" + fx.version
		helper := filepath.Join(fx.app, "nsh/assets/gopurr-desktop.exe")
		fixtureCommand(t, repo, os.Environ(), "go", "build", "-tags", "standalone,with_gvisor,desktopfixture", "-ldflags", flags, "-o", helper, ".")
		launcherFlags := "-s -w -H=windowsgui -X gopurr/internal/buildinfo.Version=" + fx.version
		launcher := filepath.Join(fx.app, "Gopurr.exe")
		fixtureCommand(t, repo, os.Environ(), "go", "build", "-ldflags", launcherFlags, "-o", launcher, "./cmd/gopurr-launcher")
		body, err := os.ReadFile(launcher)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(fx.app, "gopurr-desktop.exe"), body, 0755); err != nil {
			t.Fatal(err)
		}
		m := marker{Schema: 1, UI: "nsh-desktop", Backend: "desktop-v2", Platform: target, Version: fx.version, DataDirectory: "Gopurr"}
		body, _ = json.Marshal(m)
		if err = os.WriteFile(filepath.Join(fx.app, "native-build.json"), body, 0644); err != nil {
			t.Fatal(err)
		}
		var appID struct {
			ID string `json:"id"`
		}
		if err = readJSON(filepath.Join(fx.app, "nsh/app.json"), &appID); err != nil {
			t.Fatal(err)
		}
		update, _ := json.Marshal(updaterConfig{ID: appID.ID, Version: fx.version, Name: "Gopurr", GitHub: fx.cfg.Updater.GitHub, PublicKey: publicKey})
		if err = os.MkdirAll(filepath.Join(fx.app, "nsh/assets"), 0755); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(fx.app, "nsh/assets/nsh-updater.json"), update, 0644); err != nil {
			t.Fatal(err)
		}
		if err = validate(fx.app, fx.cfg, true); err != nil {
			t.Fatal(err)
		}
		if fx.version == "0.0.2" {
			if err = packageDirectoryWithLevel(fx.app, filepath.Join(artifacts, fx.version), fx.cfg, gzip.BestSpeed); err != nil {
				t.Fatal(err)
			}
		}
	}

	installed := filepath.Join(work, "installed")
	copyFixtureTree(t, fixtures[0].app, installed)
	binary := filepath.Join(installed, "Gopurr.exe")
	sessionPath := filepath.Join(home, "session.json")
	env := append(os.Environ(), "PATH="+filepath.Join(os.Getenv("SystemRoot"), "System32"), "APPDATA="+fixtureAppData, "GOPURR_AUTOSTART=1", "GOPURR_TUN=0")
	logPath := filepath.Join(work, "host.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	startHost := func() *exec.Cmd {
		cmd := exec.Command(binary, "--gopurr-home", home)
		cmd.Env = env
		cmd.Stdout, cmd.Stderr = logFile, logFile
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	waitPIDExit := func(pid uint32) {
		if pid == 0 {
			return
		}
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
		if err != nil {
			return
		}
		defer windows.CloseHandle(h)
		event, err := windows.WaitForSingleObject(h, 30000)
		if err != nil || event != windows.WAIT_OBJECT_0 {
			t.Fatalf("process %d did not exit after graceful shutdown (event=%v err=%v)", pid, event, err)
		}
	}
	stopHost := func(cmd *exec.Cmd, session windowsSession) {
		t.Helper()
		if session.Socket != "" {
			_, _ = session.request("host.shutdown", nil)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("NSH launcher exit: %v", err)
			}
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatal("NSH launcher did not exit promptly")
		}
		waitPIDExit(session.FrontendPID)
		if session.BackendPID > 0 {
			waitPIDExit(uint32(session.BackendPID))
		}
	}

	old := startHost()
	defer old.Process.Kill()
	var session windowsSession
	defer func() {
		if latest, err := readWindowsSession(sessionPath); err == nil {
			session = latest
			_, _ = session.request("host.shutdown", nil)
			if session.FrontendPID > 0 {
				if p, err := os.FindProcess(int(session.FrontendPID)); err == nil {
					_ = p.Kill()
				}
			}
			if session.BackendPID > 0 {
				if p, err := os.FindProcess(session.BackendPID); err == nil {
					_ = p.Kill()
				}
			}
		}
	}()
	waitWindows(t, 90*time.Second, func() bool {
		s, err := readWindowsSession(sessionPath)
		if err != nil {
			return false
		}
		body, err := s.request("host.ping", nil)
		if err == nil && bytes.Contains(body, []byte(`"0.0.1"`)) {
			session = s
			return true
		}
		return false
	})
	assertWindowsData(t, session, home, seed)
	verifyWindowsAutoLaunch(t, session, binary)
	verifyWindowsHostUI(t, session, repo)
	assertFrontendModules(t, session.FrontendPID)
	t.Log("Installed NSH 0.0.1 host retained legacy data and passed native UI checks")
	stopHost(old, session)
	session = windowsSession{}

	archive := filepath.Join(artifacts, "0.0.2", "Gopurr-0.0.2-windows-x86_64.tar.gz")
	fixtureCommand(t, repo, os.Environ(), "tar.exe", "-xzf", archive, "--strip-components=1", "-C", installed)
	output, err := exec.Command(binary, "--version").CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) != "Gopurr 0.0.2" {
		t.Fatalf("archive did not install 0.0.2: %s %v", output, err)
	}
	if _, err := os.Stat(filepath.Join(installed, "Uninstall.exe")); err != nil {
		t.Fatal("updated installation lost its uninstaller")
	}

	next := startHost()
	defer next.Process.Kill()
	waitWindows(t, 90*time.Second, func() bool {
		s, err := readWindowsSession(sessionPath)
		if err != nil {
			return false
		}
		body, err := s.request("host.ping", nil)
		if err == nil && bytes.Contains(body, []byte(`"0.0.2"`)) {
			session = s
			return true
		}
		return false
	})
	assertWindowsData(t, session, home, seed)
	waitWindows(t, 20*time.Second, func() bool { return windowsHostVisible(session.FrontendPID) })
	assertFrontendModules(t, session.FrontendPID)
	stopHost(next, session)
	session = windowsSession{}
	t.Log("NSH 0.0.1 -> 0.0.2 passed: archive extracted, new host launched, old data retained")
}

type windowsSession struct {
	Socket, TokenFile string
	BackendPID        int
	token             string
	FrontendPID       uint32
}

func readWindowsSession(path string) (windowsSession, error) {
	var s windowsSession
	body, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(body, &s); err != nil {
		return s, err
	}
	s.token, err = nativehost.ReadToken(s.TokenFile)
	return s, err
}
func (s windowsSession) request(method string, params any) (json.RawMessage, error) {
	if params == nil {
		params = map[string]any{}
	}
	body, _ := json.Marshal(params)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	reply, err := nativehost.Call(ctx, s.Socket, s.token, method, body)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Result json.RawMessage
		Error  *nativehost.Error
	}
	if err = json.Unmarshal(reply, &envelope); err != nil {
		return nil, err
	}
	if envelope.Error != nil {
		return nil, fmt.Errorf("%s: %s", method, envelope.Error.Message)
	}
	return envelope.Result, nil
}
func windowsMust(t *testing.T, s windowsSession, method string, params any) json.RawMessage {
	t.Helper()
	body, err := s.request(method, params)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
func waitWindows(t *testing.T, timeout time.Duration, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("Windows NSH acceptance timed out")
}
func assertWindowsData(t *testing.T, s windowsSession, home string, seed map[string]string) {
	verifyWindowsCoreTraffic(t, s)
	t.Helper()
	body := windowsMust(t, s, "desktop.snapshot", map[string]any{"page": "subs"})
	var v struct {
		ActiveProfile string
		Profiles      []struct{ ID, Name string }
		Prefs         struct{ Appearance, Language string }
		Status        struct{ SystemProxy, Tun bool }
	}
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatal(err)
	}
	if v.ActiveProfile != "legacy" || len(v.Profiles) != 1 || v.Profiles[0].Name != "Retained subscription" || v.Prefs.Appearance != "dark" || v.Prefs.Language != "en" || v.Status.SystemProxy || v.Status.Tun {
		t.Fatalf("legacy model changed: %s", body)
	}
	for name, value := range seed {
		snapshot, err := os.ReadFile(filepath.Join(home, nativehost.DesktopMigration, name))
		if err != nil || string(snapshot) != value {
			t.Fatalf("initial data snapshot changed: %s (%v)", name, err)
		}
	}
	for _, name := range []string{"profiles.json", "profiles/legacy.yaml", "overrides.json"} {
		body, err := os.ReadFile(filepath.Join(home, name))
		if err != nil || string(body) != seed[name] {
			t.Fatalf("durable data changed: %s (%v)", name, err)
		}
	}
}
func fixtureCommandErr(dir string, env []string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	if body, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %v\n%s", name, err, body)
	}
	return nil
}
func fixtureCommand(t *testing.T, dir string, env []string, name string, args ...string) {
	t.Helper()
	if err := fixtureCommandErr(dir, env, name, args...); err != nil {
		t.Fatal(err)
	}
}
func copyFixtureTree(t *testing.T, source, dest string) {
	t.Helper()
	err := filepath.WalkDir(source, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("nonregular fixture %s", path)
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, body, 0755)
	})
	if err != nil {
		t.Fatal(err)
	}
}
func fixtureMixedPort(t *testing.T) int {
	t.Helper()
	for i := 0; i < 128; i++ {
		candidate := 10000 + portRand.IntN(30000)
		listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", candidate))
		if err != nil {
			continue
		}
		packet, err := net.ListenPacket("udp4", listener.Addr().String())
		listener.Close()
		if err == nil {
			packet.Close()
			return candidate
		}
	}
	t.Fatal("no fixture TCP/UDP port available")
	return 0
}
func verifyWindowsCoreTraffic(t *testing.T, s windowsSession) {
	t.Helper()
	var port int
	waitWindows(t, 30*time.Second, func() bool {
		body, err := s.request("desktop.snapshot", map[string]any{"page": "overview"})
		var snapshot struct {
			Status  struct{ Kernel bool }
			Network struct{ MixedPort int }
		}
		_ = json.Unmarshal(body, &snapshot)
		port = snapshot.Network.MixedPort
		return err == nil && snapshot.Status.Kernel && port > 0
	})
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "retained-profile-core-traffic")
	}))
	defer target.Close()
	proxy, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	response, err := client.Get(target.URL)
	if err != nil {
		t.Fatal("migrated profile could not proxy loopback traffic", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != 200 || string(body) != "retained-profile-core-traffic" {
		t.Fatalf("migrated core response: %s %v", body, err)
	}
	t.Log("retained legacy profile passed real HTTP through its actual mixed proxy")
}
