//go:build linux

package main

import (
	"fmt"
	"os"
)

func resolveStdioFrontend(parent int) (string, error) {
	return os.Readlink(fmt.Sprintf("/proc/%d/exe", parent))
}
