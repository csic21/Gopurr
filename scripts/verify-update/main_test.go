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
	"testing"
)

func fixture(t *testing.T, tamper bool) (body, sig []byte, dir, public string) {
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
	body, sig, dir, public := fixture(t, false)
	if err := verifySignature(body, sig, public); err != nil {
		t.Fatal(err)
	}
	if err := verifyManifest(body, dir, "csic21/Gopurr", "1.2.3", &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyUpdateRejectsTamperedManifestOrArchive(t *testing.T) {
	body, sig, dir, public := fixture(t, true)
	if err := verifySignature(body, sig, public); err == nil {
		t.Fatal("tampered manifest signature accepted")
	}
	body, sig, dir, public = fixture(t, false)
	if err := verifySignature(body, sig, public); err != nil {
		t.Fatal(err)
	}
	name := "Gopurr-1.2.3-linux-x86_64.tar.gz"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyManifest(body, dir, "csic21/Gopurr", "1.2.3", &bytes.Buffer{}); err == nil {
		t.Fatal("tampered archive accepted")
	}
}
