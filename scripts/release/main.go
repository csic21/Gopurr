// Command release builds the supported installers and NSH update archives.
// native/ui/nsh.json is the single version source for the UI, core and package.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
)

var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$`)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	platform := flag.String("platform", runtime.GOOS+"/"+runtime.GOARCH, "darwin/arm64 or windows/amd64")
	version := flag.String("version", "", "release version, with or without v")
	release := flag.Bool("release", false, "stage update-enabled release artifacts in dist")
	output := flag.String("out", "bin", "build output directory")
	skipDMG := flag.Bool("skip-dmg", false, "build the local macOS app bundle only")
	flag.Parse()
	if *platform != "darwin/arm64" && *platform != "windows/amd64" {
		return fmt.Errorf("unsupported release platform %q", *platform)
	}
	original, err := os.ReadFile("native/ui/nsh.json")
	if err != nil {
		return err
	}
	var config map[string]any
	if err := json.Unmarshal(original, &config); err != nil {
		return err
	}
	if *release {
		updater, _ := config["updater"].(map[string]any)
		if github, _ := updater["github"].(string); github == "" {
			return errors.New("native/ui/nsh.json must declare updater.github")
		}
		if publicKey, _ := updater["publicKey"].(string); publicKey == "" {
			return errors.New("native/ui/nsh.json must declare updater.publicKey")
		}
	}
	current, _ := config["version"].(string)
	if *version != "" {
		current = strings.TrimPrefix(*version, "v")
	}
	if !versionPattern.MatchString(current) {
		return fmt.Errorf("invalid release version %q", current)
	}
	config["version"] = current
	encoded, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile("native/ui/nsh.json", append(encoded, '\n'), 0o644); err != nil {
		return err
	}
	defer func() {
		if err := os.WriteFile("native/ui/nsh.json", original, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "restore native/ui/nsh.json:", err)
		}
	}()
	env := os.Environ()
	flags := strings.Fields(os.Getenv("GOFLAGS"))
	hasTags := false
	for i, flag := range flags {
		if tags, ok := strings.CutPrefix(flag, "-tags="); ok {
			hasTags = true
			if !strings.Contains(","+tags+",", ",with_gvisor,") {
				flags[i] = "-tags=" + tags + ",with_gvisor"
			}
		}
	}
	if !hasTags {
		flags = append(flags, "-tags=with_gvisor")
	}
	env = append(env, "GOFLAGS="+strings.Join(flags, " "))
	if *platform == "darwin/arm64" {
		return buildNativeMac(config, current, *output, *release, *skipDMG, env)
	}
	return buildNativeWindows(config, current, *output, *release, env)
}
