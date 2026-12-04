package clipboard

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopurr/internal/localize"
	"gopurr/internal/securefs"
)

const identityFile = "clipboard-identity.json"

type identityDisk struct {
	Version int    `json:"version"`
	Seed    string `json:"seed"`
}

type identity struct {
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

func loadOrCreateIdentity(dir string) (*identity, error) {
	if dir == "" {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		return &identity{priv: priv, pub: priv.Public().(ed25519.PublicKey)}, nil
	}
	if err := securefs.PrivateDir(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, identityFile)
	err := securefs.PrivateFile(path)
	if err == nil {
		st, statErr := os.Stat(path)
		if statErr != nil || st.Size() > 4096 {
			return nil, errors.New(localize.Text("剪贴板身份密钥无法读取"))
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, errors.New(localize.Text("剪贴板身份密钥无法读取"))
		}
		var disk identityDisk
		if json.Unmarshal(raw, &disk) != nil || disk.Version != 1 {
			return nil, errors.New(localize.Text("剪贴板身份密钥损坏"))
		}
		seed, decErr := base64.StdEncoding.DecodeString(disk.Seed)
		if decErr != nil || len(seed) != ed25519.SeedSize {
			return nil, errors.New(localize.Text("剪贴板身份密钥无效"))
		}
		priv := ed25519.NewKeyFromSeed(seed)
		clear(seed)
		return &identity{priv: priv, pub: priv.Public().(ed25519.PublicKey)}, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New(localize.Text("剪贴板身份密钥安全检查失败"))
	}

	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	defer clear(seed)
	priv := ed25519.NewKeyFromSeed(seed)
	encoded, err := json.Marshal(identityDisk{
		Version: 1,
		Seed:    base64.StdEncoding.EncodeToString(seed),
	})
	if err != nil {
		return nil, err
	}
	if err := securefs.WriteFile(path, encoded, 0600); err != nil {
		return nil, errors.New(localize.Text("剪贴板身份密钥保存失败"))
	}
	return &identity{priv: priv, pub: priv.Public().(ed25519.PublicKey)}, nil
}

// KeyFingerprint returns a short human-verifiable SHA-256 fingerprint of an
// Ed25519 public key.
func KeyFingerprint(pub []byte) string {
	if len(pub) != ed25519.PublicKeySize {
		return ""
	}
	sum := sha256.Sum256(pub)
	var parts []string
	for i := 0; i < 8; i += 2 {
		parts = append(parts, fmt.Sprintf("%02X%02X", sum[i], sum[i+1]))
	}
	return strings.Join(parts, "-")
}
