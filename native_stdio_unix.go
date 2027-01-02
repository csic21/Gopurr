//go:build darwin || linux

package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	stdioLockRetryWindow time.Duration = 0
	stdioLockRetryStep   time.Duration = 0
)

// isolateStdioStdout reserves the original fd 1 exclusively for NDJSON replies
// and redirects OS fd 1 (plus Go's os.Stdout) to fd 2 so CGo libraries writing
// to C stdout cannot corrupt framed RPC output.
func isolateStdioStdout() (*os.File, error) {
	syscall.ForkLock.RLock()
	fd, err := unix.Dup(1)
	if err == nil {
		unix.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, fmt.Errorf("dup stdout: %w", err)
	}
	if err := unix.Dup2(2, 1); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("redirect stdout to stderr: %w", err)
	}
	out := os.NewFile(uintptr(fd), "ndjson-stdout")
	if out == nil {
		_ = unix.Close(fd)
		return nil, errors.New("open duplicated stdout")
	}
	os.Stdout = os.Stderr
	return out, nil
}
