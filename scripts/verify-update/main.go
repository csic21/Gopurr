// Command verify-update checks the official NSH manifest signature, the
// complete desktop release archives and any delta patches before publication.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const manifestContext = "nsh-updater-manifest\x00"

type config struct {
	Version string `json:"version"`
	Updater struct {
		GitHub    string `json:"github"`
		PublicKey string `json:"publicKey"`
	} `json:"updater"`
}
type asset struct {
	URL    string  `json:"url"`
	SHA256 string  `json:"sha256"`
	Size   int64   `json:"size"`
	Deltas []delta `json:"deltas"`
}
type delta struct {
	From   string `json:"from"`
	Base   string `json:"base"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Result string `json:"result"`
}
type manifest struct {
	ID        string           `json:"id"`
	Version   string           `json:"version"`
	Platforms map[string]asset `json:"platforms"`
}

var requiredPlatforms = []string{"macos-aarch64", "windows-x86_64", "linux-x86_64"}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("verify-update", flag.ContinueOnError)
	manifestPath := flags.String("manifest", "latest.json", "NSH update manifest")
	signaturePath := flags.String("sig", "latest.json.sig", "detached NSH manifest signature")
	dir := flags.String("dir", "dist", "release artifacts directory")
	configPath := flags.String("config", "native/ui/nsh.json", "release version and updater public key")
	version := flags.String("version", "", "expected version (defaults to config version)")
	requireDeltas := flags.Bool("require-deltas", false, "require a verified patch for every desktop platform")
	if err := flags.Parse(args); err != nil {
		return err
	}
	var c config
	b, err := os.ReadFile(*configPath)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, &c); err != nil {
		return err
	}
	expectedVersion := c.Version
	if *version != "" {
		expectedVersion = strings.TrimPrefix(*version, "v")
	}
	body, err := os.ReadFile(*manifestPath)
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(*signaturePath)
	if err != nil {
		return err
	}
	if err = verifySignature(body, sig, c.Updater.PublicKey); err != nil {
		return err
	}
	return verifyManifest(body, *dir, c.Updater.GitHub, expectedVersion, *requireDeltas, out)
}
func verifySignature(manifest, signature []byte, publicKey string) error {
	pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(publicKey))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("invalid updater public key")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(signature)))
	if err != nil || len(raw) != ed25519.SignatureSize {
		return errors.New("invalid NSH manifest signature encoding")
	}
	framed := append([]byte(manifestContext), manifest...)
	if !ed25519.Verify(ed25519.PublicKey(pub), framed, raw) {
		return errors.New("NSH manifest signature does not match updater.publicKey")
	}
	return nil
}
func verifyManifest(body []byte, dir, github, version string, requireDeltas bool, out io.Writer) error {
	var m manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return err
	}
	if m.Version != version {
		return fmt.Errorf("manifest version %q does not match release %q", m.Version, version)
	}
	if m.ID != "io.github.gopurr.nsh.preview" {
		return fmt.Errorf("unexpected manifest app id %q", m.ID)
	}
	base := "https://github.com/" + github + "/releases/download/v" + version + "/"
	patches := 0
	for _, platform := range requiredPlatforms {
		entry, ok := m.Platforms[platform]
		if !ok {
			return fmt.Errorf("manifest is missing platform %s", platform)
		}
		name := "Gopurr-" + version + "-" + platform + ".tar.gz"
		if entry.URL != base+name {
			return fmt.Errorf("manifest URL for %s is %q, want %q", platform, entry.URL, base+name)
		}
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if entry.Size <= 0 || info.Size() != entry.Size {
			return fmt.Errorf("%s size %d does not match manifest %d", name, info.Size(), entry.Size)
		}
		digest, err := fileSHA256(path)
		if err != nil {
			return err
		}
		if !strings.EqualFold(digest, entry.SHA256) {
			return fmt.Errorf("%s SHA-256 does not match the manifest", name)
		}
		if requireDeltas && len(entry.Deltas) == 0 {
			return fmt.Errorf("manifest has no patch for %s", platform)
		}
		for _, patch := range entry.Deltas {
			if err := verifyDelta(dir, base, name, version, patch); err != nil {
				return err
			}
			patches++
		}
	}
	if patches == 0 {
		fmt.Fprintf(out, "Verified NSH updater manifest %s with all desktop archives.\n", version)
	} else {
		fmt.Fprintf(out, "Verified NSH updater manifest %s with all desktop archives and %d patch(es).\n", version, patches)
	}
	return nil
}

func verifyDelta(dir, base, archiveName, version string, patch delta) error {
	if !safeVersion(patch.From) || patch.From == version {
		return fmt.Errorf("invalid patch source version %q for %s", patch.From, archiveName)
	}
	if !isSHA256(patch.Base) || !isSHA256(patch.Result) || !isSHA256(patch.SHA256) {
		return fmt.Errorf("patch from %s for %s has an invalid SHA-256 field", patch.From, archiveName)
	}
	if patch.Size <= 0 {
		return fmt.Errorf("patch from %s for %s has invalid size %d", patch.From, archiveName, patch.Size)
	}
	name := strings.TrimSuffix(archiveName, ".tar.gz") + ".from-" + patch.From + ".patch"
	if patch.URL != base+name {
		return fmt.Errorf("manifest patch URL for %s is %q, want %q", archiveName, patch.URL, base+name)
	}
	path := filepath.Join(dir, name)
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Size() != patch.Size {
		return fmt.Errorf("%s size %d does not match manifest %d", name, info.Size(), patch.Size)
	}
	digest, err := fileSHA256(path)
	if err != nil {
		return err
	}
	if !strings.EqualFold(digest, patch.SHA256) {
		return fmt.Errorf("%s SHA-256 does not match the manifest", name)
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, file)
	closeErr := file.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func isSHA256(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func safeVersion(value string) bool {
	if value == "" || value == "." || value == ".." {
		return false
	}
	for _, r := range value {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '.' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}
