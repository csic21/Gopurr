//go:build !android

package shell

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func OpenExternal(raw string) error { return exec.Command("xdg-open", raw).Run() }
func ShowItem(path string) error    { return OpenExternal(filepath.Dir(path)) }
func WriteClipboard(text string) error {
	cmd := exec.Command("wl-copy")
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		cmd = exec.Command("xclip", "-selection", "clipboard")
	}
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}
func ChooseFile(save bool, name string, extensions []string) (string, error) {
	var patterns []string
	if len(extensions) == 0 {
		patterns = append(patterns, "*")
	}
	for _, ext := range extensions {
		patterns = append(patterns, "*."+ext)
	}
	var cmd *exec.Cmd
	if strings.Contains(os.Getenv("XDG_CURRENT_DESKTOP"), "KDE") {
		action := "--getopenfilename"
		if save {
			action = "--getsavefilename"
		}
		if name == "." {
			name = ""
		}
		cmd = exec.Command("kdialog", action, "./"+filepath.Base(name), strings.Join(patterns, " "))
	} else {
		args := []string{"--file-selection", "--file-filter=" + strings.Join(patterns, " ")}
		if save {
			args = append(args, "--save", "--confirm-overwrite", "--filename="+filepath.Base(name))
		}
		cmd = exec.Command("zenity", args...)
	}
	b, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", nil
	}
	return strings.TrimSuffix(string(b), "\n"), err
}
