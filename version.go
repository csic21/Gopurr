package main

import (
	_ "embed"
	"encoding/json"

	"gopurr/internal/buildinfo"
)

//go:embed native/ui/nsh.json
var packagedConfig []byte

func init() {
	var config struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(packagedConfig, &config); err != nil || config.Version == "" {
		panic("native/ui/nsh.json must contain an application version")
	}
	// Release helpers carry an explicit linker version for daemon
	// compatibility; plain builds use the embedded NSH manifest as before.
	if buildinfo.Version == "dev" {
		buildinfo.Version = config.Version
	}
}
