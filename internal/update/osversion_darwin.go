//go:build darwin

package update

import (
	"strings"
	"syscall"
)

func platformVersion() (string, error) {
	version, err := syscall.Sysctl("kern.osproductversion")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(version), nil
}
