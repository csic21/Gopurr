package clipboard

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"gopurr/internal/localize"
	"gopurr/internal/securefs"
)

const (
	trustFile  = "clipboard-trust.json"
	configFile = "clipboard-config.json"
)

type trustDisk struct {
	Version int           `json:"version"`
	Peers   []TrustedPeer `json:"peers"`
}

type configDisk struct {
	Version  int  `json:"version"`
	Enabled  bool `json:"enabled"`
	AutoSend bool `json:"autoSend"`
}

func loadConfig(dir string) (configDisk, error) {
	cfg := configDisk{Version: 1, Enabled: false, AutoSend: true}
	if dir == "" {
		return cfg, nil
	}
	path := filepath.Join(dir, configFile)
	err := securefs.PrivateFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return configDisk{Version: 1, Enabled: false, AutoSend: true}, errors.New(localize.Text("剪贴板配置安全检查失败，功能保持关闭"))
	}
	st, statErr := os.Stat(path)
	if statErr != nil || st.Size() > 16384 {
		return configDisk{Version: 1, Enabled: false, AutoSend: true}, errors.New(localize.Text("剪贴板配置无法读取，功能保持关闭"))
	}
	raw, readErr := os.ReadFile(path)
	if readErr != nil {
		return configDisk{Version: 1, Enabled: false, AutoSend: true}, errors.New(localize.Text("剪贴板配置无法读取，功能保持关闭"))
	}
	var loaded configDisk
	if json.Unmarshal(raw, &loaded) != nil || loaded.Version != 1 {
		return configDisk{Version: 1, Enabled: false, AutoSend: true}, errors.New(localize.Text("剪贴板配置损坏，功能保持关闭"))
	}
	return loaded, nil
}

func saveConfig(dir string, cfg configDisk) error {
	if dir == "" {
		return nil
	}
	if err := securefs.PrivateDir(dir); err != nil {
		return err
	}
	cfg.Version = 1
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return securefs.WriteFile(filepath.Join(dir, configFile), raw, 0600)
}

func loadTrust(dir string) ([]TrustedPeer, error) {
	if dir == "" {
		return nil, nil
	}
	path := filepath.Join(dir, trustFile)
	err := securefs.PrivateFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New(localize.Text("剪贴板配对白名单安全检查失败"))
	}
	st, statErr := os.Stat(path)
	if statErr != nil || st.Size() > 1<<20 {
		return nil, errors.New(localize.Text("剪贴板配对白名单无法读取"))
	}
	raw, readErr := os.ReadFile(path)
	if readErr != nil {
		return nil, errors.New(localize.Text("剪贴板配对白名单无法读取"))
	}
	var disk trustDisk
	if json.Unmarshal(raw, &disk) != nil || disk.Version != 1 || len(disk.Peers) > 512 {
		return nil, errors.New(localize.Text("剪贴板配对白名单损坏"))
	}
	out := make([]TrustedPeer, 0, len(disk.Peers))
	seen := map[string]bool{}
	for _, p := range disk.Peers {
		if p.DeviceID == "" || len(p.DeviceID) > 256 || (len(p.PublicKey) != 0 && len(p.PublicKey) != ed25519.PublicKeySize) || seen[p.DeviceID] {
			continue
		}
		seen[p.DeviceID] = true
		p.PublicKey = slices.Clone(p.PublicKey)
		out = append(out, p)
	}
	return out, nil
}

func saveTrust(dir string, peers []TrustedPeer) error {
	if dir == "" {
		return nil
	}
	if err := securefs.PrivateDir(dir); err != nil {
		return err
	}
	raw, err := json.Marshal(trustDisk{Version: 1, Peers: peers})
	if err != nil {
		return err
	}
	return securefs.WriteFile(filepath.Join(dir, trustFile), raw, 0600)
}
