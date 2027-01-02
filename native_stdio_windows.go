//go:build windows

package main

import (
	"os"
	"time"
)

const (
	stdioLockRetryWindow = 5 * time.Second
	stdioLockRetryStep   = 100 * time.Millisecond
)

func isolateStdioStdout() (*os.File, error) {
	out := os.Stdout
	os.Stdout = os.Stderr
	return out, nil
}
