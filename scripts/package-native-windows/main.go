// package-native-windows validates an existing NSH Windows installation and
// builds the official NSH whole-app update archive. No key files, installation,
// release uploads or production feed changes are performed.
package main

import (
	"archive/tar"
	"bytes"
	"debug/buildinfo"
	"debug/pe"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/klauspost/compress/gzip"
)

const target = "windows-amd64"
const updatePlatform = "windows-x86_64"

type config struct {
	ID, Name, Version string
	Updater           struct{ GitHub, PublicKey string }
}
type marker struct {
	Schema                                        int
	UI, Backend, Platform, Version, DataDirectory string
}
type updaterConfig struct {
	ID         string `json:"id"`
	ManifestID string `json:"manifestId,omitempty"`
	Version    string `json:"version"`
	Name       string `json:"name"`
	GitHub     string `json:"github"`
	PublicKey  string `json:"publicKey"`
}
type payloadInspectors struct {
	checkPE       func(path string, machine uint16) error
	readBuildInfo func(path string) (*buildinfo.BuildInfo, error)
	readResource  func(data []byte, key string) string
}

func defaultPayloadInspectors() payloadInspectors {
	return payloadInspectors{
		checkPE: func(path string, machine uint16) error {
			binary, err := pe.Open(path)
			if err != nil {
				return err
			}
			gotMachine := binary.FileHeader.Machine
			isDLL := binary.FileHeader.Characteristics&pe.IMAGE_FILE_DLL != 0
			binary.Close()
			if gotMachine != machine || isDLL {
				return fmt.Errorf("invalid Windows executable: %s", filepath.Base(path))
			}
			return nil
		},
		readBuildInfo: buildinfo.ReadFile,
		readResource:  resourceString,
	}
}

func isStandalonePayload(root string) bool {
	_, err := os.Lstat(filepath.Join(root, "nsh", "assets", "gopurr-desktop.exe"))
	return err == nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(args []string) error {
	flags := flag.NewFlagSet("package-native-windows", flag.ContinueOnError)
	app := flags.String("app", "", "existing NSH Windows installation directory")
	out := flags.String("out", "dist/windows-amd64", "new artifact directory")
	configPath := flags.String("config", "native/ui/nsh.json", "release version and updater trust")
	release := flags.Bool("release", false, "write the complete NSH update archive")
	if err := flags.Parse(args); err != nil {
		return err
	}
	var c config
	if err := readJSON(*configPath, &c); err != nil {
		return err
	}
	if c.Name != "Gopurr" {
		return errors.New("preserve the established desktop identity")
	}
	if !regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$`).MatchString(c.Version) {
		return errors.New("invalid release version")
	}
	if *app == "" {
		return errors.New("an existing NSH installation is required")
	}
	root, err := filepath.Abs(*app)
	if err != nil {
		return err
	}
	if err = validate(root, c, *release); err != nil {
		return err
	}
	if !*release {
		fmt.Println("Validated NSH Windows host, backend, data identity and update trust.")
		return nil
	}
	destination, err := filepath.Abs(*out)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, destination)
	if err != nil || rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return errors.New("output cannot be inside the installation")
	}
	return packageDirectory(root, destination, c)
}
func readJSON(path string, value any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, value)
}
func archiveName(version string) string {
	return "Gopurr-" + version + "-" + updatePlatform + ".tar.gz"
}
func validate(root string, c config, release bool) error {
	return validateWith(root, c, release, defaultPayloadInspectors())
}
func validateWith(root string, c config, release bool, inspect payloadInspectors) error {
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("installation must be a real directory")
	}
	standalone := isStandalonePayload(root)
	required := []string{"Gopurr.exe", "gopurr-desktop.exe", "Uninstall.exe", "Gopurr.ico", "tray-windows-light.ico", "tray-windows-dark.ico", "native-build.json", "nsh/bundle.nshc", "nsh/app.json", "nsh/capabilities.json", "LICENSE", "THIRD_PARTY_NOTICES.md"}
	helperRel := "gopurr-desktop.exe"
	expectedDescription := "Gopurr NSH Desktop"
	if standalone {
		required = []string{"Gopurr.exe", "nsh/assets/gopurr-desktop.exe", "Uninstall.exe", "nsh/bundle.nshc", "nsh/app.json", "nsh/capabilities.json", "nsh/icon.ico", "nsh/assets/LICENSE", "nsh/assets/THIRD_PARTY_NOTICES.md"}
		helperRel = "nsh/assets/gopurr-desktop.exe"
		expectedDescription = "Gopurr"
	}
	for _, name := range required {
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("missing regular native resource: %s", name)
		}
	}
	if err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return fmt.Errorf("nonregular native resource: %s", path)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, name := range []string{"Gopurr.exe", helperRel} {
		if err := inspect.checkPE(filepath.Join(root, filepath.FromSlash(name)), pe.IMAGE_FILE_MACHINE_AMD64); err != nil {
			return fmt.Errorf("invalid Windows amd64 executable: %s: %w", name, err)
		}
	}
	if err := inspect.checkPE(filepath.Join(root, "Uninstall.exe"), pe.IMAGE_FILE_MACHINE_I386); err != nil {
		return errors.New("missing executable NSIS uninstaller in the complete update")
	}
	host, err := os.ReadFile(filepath.Join(root, "Gopurr.exe"))
	if err != nil {
		return err
	}
	if inspect.readResource(host, "FileDescription") != expectedDescription || inspect.readResource(host, "ProductVersion") != c.Version {
		return errors.New("frontend NSH identity/version does not match the backend release")
	}

	if !standalone {
		var m marker
		if err := readJSON(filepath.Join(root, "native-build.json"), &m); err != nil {
			return err
		}
		if m.Schema != 1 || m.UI != "nsh-desktop" || m.Backend != "desktop-v2" || m.Platform != target || m.Version != c.Version || m.DataDirectory != "Gopurr" {
			return errors.New("NSH build marker does not preserve release identity")
		}
	}
	var app struct {
		ID string `json:"id"`
	}
	if err = readJSON(filepath.Join(root, "nsh/app.json"), &app); err != nil {
		return err
	}
	expectedAppID := "io.github.gopurr.nsh.preview"
	if standalone {
		expectedAppID = "io.github.gopurr.app"
	}
	if app.ID != expectedAppID {
		return errors.New("unexpected desktop NSH bundle identity")
	}
	if release {
		var update updaterConfig
		if err := readJSON(filepath.Join(root, "nsh/assets/nsh-updater.json"), &update); err != nil {
			return fmt.Errorf("read signed NSH updater configuration: %w", err)
		}
		if update.ID != app.ID || update.Version != c.Version || update.Name != "Gopurr" ||
			update.GitHub != c.Updater.GitHub || update.PublicKey != c.Updater.PublicKey || update.PublicKey == "" {
			return errors.New("NSH updater configuration does not match the release identity and trust")
		}
		if standalone && (update.ManifestID == "" || update.ManifestID != c.ID) {
			return errors.New("standalone NSH updater manifestId does not match native/ui/nsh.json id")
		}
	}
	bi, err := inspect.readBuildInfo(filepath.Join(root, filepath.FromSlash(helperRel)))
	if err != nil {
		return err
	}
	settings := map[string]string{}
	for _, s := range bi.Settings {
		settings[s.Key] = s.Value
	}
	if bi.Path != "gopurr" || settings["GOOS"] != "windows" || settings["GOARCH"] != "amd64" {
		return errors.New("backend is not the Gopurr Windows amd64 application")
	}
	symbols, err := linkSymbols(settings["-ldflags"])
	if err != nil {
		return err
	}
	if symbols["gopurr/internal/buildinfo.Version"] != c.Version {
		return errors.New("missing trusted helper version linker setting")
	}
	return nil
}
func linkSymbols(input string) (map[string]string, error) {
	var tokens []string
	for len(strings.TrimSpace(input)) > 0 {
		input = strings.TrimSpace(input)
		if input[0] == '"' {
			i := 1
			for ; i < len(input); i++ {
				if input[i] == '\\' {
					i++
					continue
				}
				if input[i] == '"' {
					break
				}
			}
			if i >= len(input) {
				return nil, errors.New("unterminated linker flag")
			}
			value, err := strconv.Unquote(input[:i+1])
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, value)
			input = input[i+1:]
		} else {
			word, rest, _ := strings.Cut(input, " ")
			tokens = append(tokens, word)
			input = rest
		}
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
	return symbols, nil
}
func packageDirectory(root, out string, c config) error {
	return packageDirectoryWithLevel(root, out, c, gzip.DefaultCompression)
}
func packageDirectoryWithLevel(root, out string, c config, level int) error {
	if level == 0 {
		level = gzip.DefaultCompression
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		return err
	}
	name := archiveName(c.Version)
	if _, err := os.Lstat(filepath.Join(out, name)); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("refusing to overwrite %s", name)
	}
	file, err := os.CreateTemp(out, ".native-windows-*.tar.gz")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	gzipWriter, err := gzip.NewWriterLevel(file, level)
	if err != nil {
		_ = file.Close()
		return err
	}
	tw := tar.NewWriter(gzipWriter)
	rootInfo, err := os.Stat(root)
	if err != nil {
		return err
	}
	rootHeader, err := tar.FileInfoHeader(rootInfo, "")
	if err != nil {
		return err
	}
	rootHeader.Name = "Gopurr/"
	rootHeader.Uid, rootHeader.Gid = 0, 0
	rootHeader.Uname, rootHeader.Gname = "", ""
	if err = tw.WriteHeader(rootHeader); err != nil {
		return err
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return errors.New("native payload changed during packaging")
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		header.Name = "Gopurr/" + filepath.ToSlash(relative)
		if info.IsDir() {
			header.Name += "/"
		}
		header.Uid, header.Gid = 0, 0
		header.Uname, header.Gname = "", ""
		if err = tw.WriteHeader(header); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		_, err = io.Copy(tw, input)
		closeErr := input.Close()
		if err != nil {
			return err
		}
		return closeErr
	})
	for _, close := range []func() error{tw.Close, gzipWriter.Close, file.Close} {
		if e := close(); err == nil {
			err = e
		}
	}
	if err != nil {
		return err
	}
	info, err := os.Stat(file.Name())
	if err != nil {
		return err
	}
	if info.Size() <= 0 || info.Size() > 1<<30 {
		return errors.New("invalid update archive size")
	}
	if err = os.Rename(file.Name(), filepath.Join(out, name)); err != nil {
		return err
	}
	fmt.Printf("Wrote NSH Windows update archive (%d bytes): %s\n", info.Size(), name)
	return nil
}

// Read the UTF-16 string-table values emitted by winresource in the PE resource
// section. Release versions are ASCII semver; embedded NULs are never accepted.
func resourceString(data []byte, key string) string {
	words := utf16.Encode([]rune(key + "\x00"))
	pattern := make([]byte, len(words)*2)
	for i, w := range words {
		binary.LittleEndian.PutUint16(pattern[i*2:], w)
	}
	offset := bytes.Index(data, pattern)
	if offset < 0 {
		return ""
	}
	offset += len(pattern)
	// VERSIONINFO aligns values to a DWORD after the key's terminating NUL.
	offset = (offset + 3) &^ 3
	var value []uint16
	for offset+1 < len(data) && len(value) < 256 {
		w := binary.LittleEndian.Uint16(data[offset:])
		if w == 0 {
			return string(utf16.Decode(value))
		}
		value = append(value, w)
		offset += 2
	}
	return ""
}
