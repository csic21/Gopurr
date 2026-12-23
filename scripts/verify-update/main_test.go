package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T, tamper, withDeltas bool) (body, sig []byte, dir, public string) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public = base64.StdEncoding.EncodeToString(pub)
	dir = t.TempDir()
	version := "1.2.3"
	platforms := map[string]asset{}
	for _, platform := range requiredPlatforms {
		name := "Gopurr-" + version + "-" + platform + ".tar.gz"
		data := []byte("archive " + platform)
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		platforms[platform] = asset{
			URL:    "https://github.com/" + "csic21/Gopurr" + "/releases/download/v" + version + "/" + name,
			SHA256: hex.EncodeToString(sum[:]),
			Size:   int64(len(data)),
		}
		if withDeltas {
			patchName := "Gopurr-" + version + "-" + platform + ".from-1.2.2.patch"
			patch := []byte("patch " + platform)
			if err := os.WriteFile(filepath.Join(dir, patchName), patch, 0o600); err != nil {
				t.Fatal(err)
			}
			patchSum := sha256.Sum256(patch)
			platforms[platform] = asset{
				URL:    platforms[platform].URL,
				SHA256: platforms[platform].SHA256,
				Size:   platforms[platform].Size,
				Deltas: []delta{{
					From:   "1.2.2",
					Base:   strings.Repeat("a", sha256.Size*2),
					URL:    "https://github.com/" + "csic21/Gopurr" + "/releases/download/v" + version + "/" + patchName,
					SHA256: hex.EncodeToString(patchSum[:]),
					Size:   int64(len(patch)),
					Result: strings.Repeat("b", sha256.Size*2),
				}},
			}
		}
	}
	m := manifest{ID: "io.github.gopurr.nsh.preview", Version: version, Platforms: platforms}
	body, err = json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	framed := append([]byte(manifestContext), body...)
	sig = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, framed)) + "\n")
	if tamper {
		body = bytes.Replace(body, []byte(version), []byte("1.2.4"), 1)
	}
	return body, sig, dir, public
}

func TestVerifyUpdateAcceptsSignedCompleteRelease(t *testing.T) {
	body, sig, dir, public := fixture(t, false, false)
	if err := verifySignature(body, sig, public); err != nil {
		t.Fatal(err)
	}
	if err := verifyManifest(body, dir, "csic21/Gopurr", "1.2.3", false, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyUpdateRejectsTamperedManifestOrArchive(t *testing.T) {
	body, sig, dir, public := fixture(t, true, false)
	if err := verifySignature(body, sig, public); err == nil {
		t.Fatal("tampered manifest signature accepted")
	}
	body, sig, dir, public = fixture(t, false, false)
	if err := verifySignature(body, sig, public); err != nil {
		t.Fatal(err)
	}
	name := "Gopurr-1.2.3-linux-x86_64.tar.gz"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyManifest(body, dir, "csic21/Gopurr", "1.2.3", false, &bytes.Buffer{}); err == nil {
		t.Fatal("tampered archive accepted")
	}
}

func TestVerifyUpdateAcceptsSignedDeltaPatches(t *testing.T) {
	body, sig, dir, public := fixture(t, false, true)
	if err := verifySignature(body, sig, public); err != nil {
		t.Fatal(err)
	}
	if err := verifyManifest(body, dir, "csic21/Gopurr", "1.2.3", true, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyUpdateRequiresDeltasWhenAsked(t *testing.T) {
	body, sig, dir, public := fixture(t, false, false)
	if err := verifySignature(body, sig, public); err != nil {
		t.Fatal(err)
	}
	if err := verifyManifest(body, dir, "csic21/Gopurr", "1.2.3", true, &bytes.Buffer{}); err == nil {
		t.Fatal("manifest without patches accepted")
	}
}

func TestVerifyUpdateRejectsTamperedPatch(t *testing.T) {
	body, sig, dir, public := fixture(t, false, true)
	if err := verifySignature(body, sig, public); err != nil {
		t.Fatal(err)
	}
	name := "Gopurr-1.2.3-linux-x86_64.from-1.2.2.patch"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyManifest(body, dir, "csic21/Gopurr", "1.2.3", true, &bytes.Buffer{}); err == nil {
		t.Fatal("tampered patch accepted")
	}
}

func TestVerifyUpdateRejectsPatchWithWrongURL(t *testing.T) {
	body, _, dir, _ := fixture(t, false, true)
	var m manifest
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	entry := m.Platforms["macos-aarch64"]
	entry.Deltas[0].URL = "https://example.com/patch"
	m.Platforms["macos-aarch64"] = entry
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyManifest(body, dir, "csic21/Gopurr", "1.2.3", true, &bytes.Buffer{}); err == nil {
		t.Fatal("patch with wrong URL accepted")
	}
}
