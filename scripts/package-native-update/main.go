// Command package-native-update validates an NSH macOS application bundle and
// writes the complete archive consumed by the official NSH updater. It never
// builds, installs, uploads, or reads a signing key.
package main

import (
	"archive/tar"
	"crypto/ed25519"
	"debug/buildinfo"
	"debug/macho"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/klauspost/compress/gzip"
)

const updatePlatform = "macos-aarch64"
const maxArchive = 1 << 30

type config struct {
	ID, Name, Version string
	Updater           struct {
		GitHub    string `json:"github"`
		PublicKey string `json:"publicKey"`
	} `json:"updater"`
}
type nativeBuild struct {
	Schema        int    `json:"schema"`
	UI            string `json:"ui"`
	Backend       string `json:"backend"`
	Version       string `json:"version"`
	DataDirectory string `json:"dataDirectory,omitempty"`
}
type updaterConfig struct {
	ID         string `json:"id"`
	ManifestID string `json:"manifestId,omitempty"`
	Version    string `json:"version"`
	Name       string `json:"name"`
	GitHub     string `json:"github"`
	PublicKey  string `json:"publicKey"`
}

func isStandaloneBundle(app string) bool {
	_, err := os.Lstat(filepath.Join(app, "Contents/Resources/nsh/assets/gopurr-desktop"))
	return err == nil
}

func hasRegularFile(paths ...string) bool {
	for _, p := range paths {
		fi, err := os.Lstat(p)
		if err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
			return true
		}
	}
	return false
}
type options struct {
	app, out, configPath, bundleID, nshID string
	production                            bool
	compressionLevel                      int
}
type inspectors struct {
	buildInfo func(string) (*debug.BuildInfo, error)
	codeSign  func(string) error
}

var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$`)
var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func main() {
	if err := run(os.Args[1:], os.Stdout, inspectors{buildinfo.ReadFile, verifyCodeSign}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(args []string, out io.Writer, inspect inspectors) error {
	f := flag.NewFlagSet("package-native-update", flag.ContinueOnError)
	var o options
	f.StringVar(&o.app, "app", "", "existing NSH .app to validate; never modified")
	f.StringVar(&o.out, "out", "dist/native-darwin-arm64", "directory for the new archive")
	f.StringVar(&o.configPath, "config", "native/ui/nsh.json", "release version and updater trust")
	f.StringVar(&o.bundleID, "bundle-id", "io.github.gopurr.native", "required NSH host bundle identifier")
	f.StringVar(&o.nshID, "nsh-id", "io.github.gopurr.nsh.preview", "required embedded NSH app identifier")
	f.BoolVar(&o.production, "production", false, "require the established desktop identity, data location and updater configuration")
	f.IntVar(&o.compressionLevel, "compression-level", gzip.DefaultCompression, "gzip compression level")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	c, err := readConfig(o.configPath)
	if err != nil {
		return err
	}
	if o.production {
		o.bundleID = "io.github.gopurr.app"
	}
	if o.app == "" {
		return errors.New("-app is required")
	}
	app, err := filepath.Abs(o.app)
	if err != nil {
		return err
	}
	o.app = app
	if err := validateBundle(o, c, inspect); err != nil {
		return err
	}
	archive, size, err := packageBundle(o, c)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Wrote NSH macOS update archive (%d bytes):\n%s\n", size, archive)
	return nil
}
func readConfig(path string) (config, error) {
	var c config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err = json.Unmarshal(b, &c); err != nil {
		return c, err
	}
	if c.Name != "Gopurr" || !versionPattern.MatchString(c.Version) {
		return c, errors.New("invalid release name or version in config")
	}
	pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(c.Updater.PublicKey))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return c, errors.New("invalid updater.publicKey")
	}
	c.Updater.PublicKey = strings.TrimSpace(c.Updater.PublicKey)
	if !repoPattern.MatchString(c.Updater.GitHub) {
		return c, errors.New("invalid updater.github")
	}
	return c, nil
}
func validateBundle(o options, c config, inspect inspectors) error {
	info, err := os.Lstat(o.app)
	if err != nil {
		return err
	}
	if !info.IsDir() || !strings.HasSuffix(info.Name(), ".app") {
		return errors.New("input must be an actual .app directory, not a symlink")
	}
	plist, err := readPlist(filepath.Join(o.app, "Contents/Info.plist"))
	if err != nil {
		return err
	}
	if plist["CFBundleIdentifier"] != o.bundleID || plist["CFBundleShortVersionString"] != c.Version || plist["CFBundlePackageType"] != "APPL" {
		return errors.New("bundle identifier, version or package type does not match the native release")
	}
	if plist["LSMinimumSystemVersion"] == "" {
		return errors.New("bundle Info.plist lacks LSMinimumSystemVersion")
	}
	if o.production && plist["LSMinimumSystemVersion"] != "14.0" {
		return errors.New("production migration must retain the macOS 14 deployment floor")
	}
	standalone := isStandaloneBundle(o.app)
	if !standalone {
		var marker nativeBuild
		if err := readJSON(filepath.Join(o.app, "Contents/Resources/native-build.json"), &marker); err != nil {
			return fmt.Errorf("read native build marker: %w", err)
		}
		if marker.Schema != 1 || marker.UI != "nsh-desktop" || marker.Backend != "desktop-v2" || marker.Version != c.Version {
			return errors.New("native build marker does not match the native release")
		}
		if o.production {
			if marker.DataDirectory != "Gopurr" || plist["GopurrDataDirectory"] != "Gopurr" || plist["CFBundleExecutable"] != "Gopurr" {
				return errors.New("production NSH must preserve the desktop executable and data directory")
			}
		}
	} else if o.production && plist["CFBundleExecutable"] != "Gopurr" {
		return errors.New("production NSH must preserve the desktop executable")
	}
	exe := plist["CFBundleExecutable"]
	if exe == "" || filepath.Base(exe) != exe {
		return errors.New("invalid host executable name")
	}
	main := filepath.Join(o.app, "Contents/MacOS", exe)
	helper := filepath.Join(o.app, "Contents/Resources/gopurr-desktop")
	if standalone {
		helper = filepath.Join(o.app, "Contents/Resources/nsh/assets/gopurr-desktop")
	}
	if err := validateMachO(main, true); err != nil {
		return fmt.Errorf("NSH host: %w", err)
	}
	if _, err := inspect.buildInfo(main); err == nil {
		return errors.New("NSH host: expected the native Rust AppKit host; refusing a Go executable")
	}
	if err := validateMachO(helper, false); err != nil {
		return fmt.Errorf("desktop helper: %w", err)
	}
	bi, err := inspect.buildInfo(helper)
	if err != nil {
		return fmt.Errorf("read desktop helper build metadata: %w", err)
	}
	if err := validateHelper(bi, c); err != nil {
		return err
	}
	resources := filepath.Join(o.app, "Contents/Resources/nsh")
	var app struct {
		ID string `json:"id"`
	}
	if err := readJSON(filepath.Join(resources, "app.json"), &app); err != nil {
		return err
	}
	if standalone {
		if o.production {
			if app.ID != "io.github.gopurr.app" {
				return errors.New("standalone production NSH app identity must be io.github.gopurr.app")
			}
		} else if app.ID != o.bundleID && app.ID != o.nshID {
			return errors.New("embedded NSH app identity mismatch")
		}
	} else if app.ID != o.nshID {
		return errors.New("embedded NSH app identity mismatch")
	}
	var caps struct {
		Host []string `json:"host"`
	}
	if err := readJSON(filepath.Join(resources, "capabilities.json"), &caps); err != nil {
		return err
	}
	if !standalone {
		found := false
		for _, v := range caps.Host {
			found = found || v == "desktop.dispatch"
		}
		if !found {
			return errors.New("NSH bundle lacks the desktop.dispatch capability; refusing a mobile or legacy UI")
		}
		js, err := os.ReadFile(filepath.Join(resources, "bundle.js"))
		if err != nil {
			return err
		}
		if !strings.Contains(string(js), "desktop-nav-") || !strings.Contains(string(js), "desktop.dispatch") {
			return errors.New("NSH bundle is not the desktop UI")
		}
		for _, name := range []string{"Contents/Resources/TrayTemplate.png", "Contents/Resources/nsh/bundle.nshc", "Contents/Resources/LICENSE", "Contents/Resources/THIRD_PARTY_NOTICES.md"} {
			fi, e := os.Lstat(filepath.Join(o.app, name))
			if e != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
				return fmt.Errorf("missing native release resource: %s", name)
			}
		}
	} else {
		if fi, e := os.Lstat(filepath.Join(resources, "bundle.nshc")); e != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
			return errors.New("missing native release resource: Contents/Resources/nsh/bundle.nshc")
		}
		if !hasRegularFile(
			filepath.Join(resources, "assets/assets/tray.svg"),
			filepath.Join(resources, "assets/tray.svg"),
			filepath.Join(o.app, "Contents/Resources/TrayTemplate.png"),
		) {
			return errors.New("missing standalone tray icon (tray.svg or TrayTemplate.png)")
		}
		if !hasRegularFile(
			filepath.Join(resources, "assets/LICENSE"),
			filepath.Join(o.app, "Contents/Resources/LICENSE"),
		) {
			return errors.New("missing standalone LICENSE resource")
		}
		if !hasRegularFile(
			filepath.Join(resources, "assets/THIRD_PARTY_NOTICES.md"),
			filepath.Join(o.app, "Contents/Resources/THIRD_PARTY_NOTICES.md"),
		) {
			return errors.New("missing standalone THIRD_PARTY_NOTICES.md resource")
		}
	}
	updatePath := filepath.Join(resources, "assets/nsh-updater.json")
	if o.production {
		var update updaterConfig
		if err := readJSON(updatePath, &update); err != nil {
			return fmt.Errorf("read signed NSH updater configuration: %w", err)
		}
		if update.ID != app.ID || update.Version != c.Version || update.Name != "Gopurr" ||
			update.GitHub != c.Updater.GitHub || update.PublicKey != c.Updater.PublicKey || update.PublicKey == "" {
			return errors.New("NSH updater configuration does not match the release identity and trust")
		}
		if standalone && (update.ID != "io.github.gopurr.app" || update.ManifestID == "" || update.ManifestID != c.ID) {
			return errors.New("standalone NSH updater identity or manifestId does not match native/ui/nsh.json")
		}
	}
	if err := walkBundle(o.app, func(string, fs.FileInfo, string) error { return nil }); err != nil {
		return err
	}
	return inspect.codeSign(o.app)
}
func validateHelper(bi *debug.BuildInfo, c config) error {
	if bi.Path != "gopurr" {
		return errors.New("desktop helper is not the Gopurr backend")
	}
	settings := map[string]string{}
	for _, s := range bi.Settings {
		settings[s.Key] = s.Value
	}
	if settings["GOOS"] != "darwin" || settings["GOARCH"] != "arm64" {
		return errors.New("desktop helper is not darwin/arm64")
	}
	tokens, err := splitFlags(settings["-ldflags"])
	if err != nil {
		return err
	}
	symbols := map[string]string{}
	for i, t := range tokens {
		if t == "-X" && i+1 < len(tokens) {
			key, value, ok := strings.Cut(tokens[i+1], "=")
			if ok {
				symbols[key] = value
			}
		}
	}
	if symbols["gopurr/internal/buildinfo.Version"] != c.Version {
		return errors.New("desktop helper is missing the trusted release version")
	}
	for _, legacy := range []string{"gopurr/internal/update.feed", "gopurr/internal/update.publicKey"} {
		if _, ok := symbols[legacy]; ok {
			return fmt.Errorf("desktop helper still carries legacy updater setting %s", legacy)
		}
	}
	return nil
}
func splitFlags(s string) ([]string, error) {
	var out []string
	for len(strings.TrimSpace(s)) > 0 {
		s = strings.TrimSpace(s)
		if s[0] == '"' {
			i := 1
			for ; i < len(s); i++ {
				if s[i] == '\\' {
					i++
					continue
				}
				if s[i] == '"' {
					break
				}
			}
			if i >= len(s) {
				return nil, errors.New("invalid quoted helper linker flags")
			}
			v, e := strconv.Unquote(s[:i+1])
			if e != nil {
				return nil, e
			}
			out = append(out, v)
			s = s[i+1:]
		} else {
			v, rest, ok := strings.Cut(s, " ")
			out = append(out, v)
			if !ok {
				break
			}
			s = rest
		}
	}
	return out, nil
}
func validateMachO(path string, host bool) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return errors.New("expected a regular executable")
	}
	f, err := macho.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if f.Cpu != macho.CpuArm64 || f.Type != macho.TypeExec {
		return errors.New("expected an arm64 Mach-O executable")
	}
	if host {
		found := false
		for _, load := range f.Loads {
			raw := load.Raw()
			if len(raw) >= 16 && f.ByteOrder.Uint32(raw[:4]) == 0x32 {
				platform := f.ByteOrder.Uint32(raw[8:12])
				if platform == 6 {
					return errors.New("refusing retired Mac Catalyst host; expected the native macOS AppKit host")
				}
				if platform == 1 {
					found = true
					if f.ByteOrder.Uint32(raw[12:16]) > 0x0e0000 {
						return errors.New("native macOS host exceeds the macOS 14 deployment floor")
					}
				}
			}
		}
		if !found {
			return errors.New("expected a native macOS AppKit Mach-O host")
		}
	}
	return nil
}

type plistStrings map[string]string

func (p *plistStrings) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	*p = map[string]string{}
	key := ""
	for {
		t, e := d.Token()
		if e != nil {
			return e
		}
		switch v := t.(type) {
		case xml.StartElement:
			if v.Name.Local == "key" {
				if e = d.DecodeElement(&key, &v); e != nil {
					return e
				}
			} else if v.Name.Local == "string" {
				var value string
				if e = d.DecodeElement(&value, &v); e != nil {
					return e
				}
				(*p)[key] = value
				key = ""
			} else {
				if e = d.Skip(); e != nil {
					return e
				}
				key = ""
			}
		case xml.EndElement:
			if v.Name == start.Name {
				return nil
			}
		}
	}
}
func readPlist(path string) (plistStrings, error) {
	var doc struct {
		Dict plistStrings `xml:"dict"`
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	if e = xml.Unmarshal(b, &doc); e != nil {
		return nil, fmt.Errorf("read XML Info.plist: %w", e)
	}
	return doc.Dict, nil
}
func readJSON(path string, v any) error {
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, v)
}
func verifyCodeSign(app string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("native release packaging requires macOS codesign verification")
	}
	b, e := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", app).CombinedOutput()
	if e != nil {
		return fmt.Errorf("native bundle code signature is invalid: %s", strings.TrimSpace(string(b)))
	}
	return nil
}
func walkBundle(app string, visit func(string, fs.FileInfo, string) error) error {
	realApp, err := filepath.EvalSymlinks(app)
	if err != nil {
		return err
	}
	return filepath.WalkDir(app, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		if !info.Mode().IsRegular() && !info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("unsupported bundle entry %s", path)
		}
		link := ""
		if info.Mode()&os.ModeSymlink != 0 {
			link, e = os.Readlink(path)
			if e != nil {
				return e
			}
			target := filepath.Clean(filepath.Join(filepath.Dir(path), link))
			rel, e := filepath.Rel(app, target)
			if e != nil || filepath.IsAbs(link) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return errors.New("bundle symlink points outside the app")
			}
			real, e := filepath.EvalSymlinks(path)
			if e != nil {
				return e
			}
			rel, e = filepath.Rel(realApp, real)
			if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return errors.New("bundle symlink resolves outside the app")
			}
		}
		return visit(path, info, link)
	})
}
func packageBundle(o options, c config) (string, int64, error) {
	out, err := destinationPath(o.out)
	if err != nil {
		return "", 0, err
	}
	realApp, err := filepath.EvalSymlinks(o.app)
	if err != nil {
		return "", 0, err
	}
	rel, err := filepath.Rel(realApp, out)
	if err != nil {
		return "", 0, err
	}
	if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", 0, errors.New("output directory must be outside the input bundle")
	}
	if err = os.MkdirAll(out, 0o755); err != nil {
		return "", 0, err
	}
	name := "Gopurr-" + c.Version + "-" + updatePlatform + ".tar.gz"
	destination := filepath.Join(out, name)
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return "", 0, fmt.Errorf("refusing to overwrite %s", destination)
	}
	work, err := os.MkdirTemp(out, ".native-update-")
	if err != nil {
		return "", 0, err
	}
	defer os.RemoveAll(work)
	archive := filepath.Join(work, name)
	f, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", 0, err
	}
	counter := &countWriter{w: f}
	err = writeArchive(counter, o.app, o.compressionLevel)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return "", 0, err
	}
	if counter.n > maxArchive {
		return "", 0, errors.New("archive exceeds the 1 GiB update limit")
	}
	if err = os.Link(archive, destination); err != nil {
		return "", 0, err
	}
	return destination, counter.n, nil
}

// Resolve existing ancestors before creating output, so a Finder alias-style
// symlink cannot accidentally put release artifacts inside the input app.
func destinationPath(path string) (string, error) {
	current, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var missing []string
	for {
		_, err = os.Lstat(current)
		if err == nil {
			real, e := filepath.EvalSymlinks(current)
			if e != nil {
				return "", e
			}
			parts := append([]string{real}, missing...)
			return filepath.Join(parts...), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		missing = append([]string{filepath.Base(current)}, missing...)
		current = parent
	}
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(b []byte) (int, error) {
	n, e := c.w.Write(b)
	c.n += int64(n)
	return n, e
}
func writeArchive(w io.Writer, app string, level int) error {
	if level == 0 {
		level = gzip.DefaultCompression
	}
	gz, e := gzip.NewWriterLevel(w, level)
	if e != nil {
		return e
	}
	tw := tar.NewWriter(gz)
	e = walkBundle(app, func(path string, info fs.FileInfo, link string) error {
		hdr, e := tar.FileInfoHeader(info, link)
		if e != nil {
			return e
		}
		rel, e := filepath.Rel(filepath.Dir(app), path)
		if e != nil {
			return e
		}
		hdr.Name = filepath.ToSlash(rel)
		if info.IsDir() {
			hdr.Name += "/"
		}
		hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname = 0, 0, "", ""
		if e = tw.WriteHeader(hdr); e != nil {
			return e
		}
		if info.Mode().IsRegular() {
			f, e := os.Open(path)
			if e != nil {
				return e
			}
			_, e = io.Copy(tw, f)
			f.Close()
			return e
		}
		return nil
	})
	if e != nil {
		return e
	}
	if e = tw.Close(); e != nil {
		return e
	}
	return gz.Close()
}
