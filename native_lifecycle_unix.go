//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

// nativeParentAlive reports whether pid is this process's live direct
// parent. The backend is spawned by the frontend and its lifetime is tied
// to that one frontend process; lightweight mode keeps the frontend alive,
// so no cross-process supervision hand-off is needed.
func nativeParentAlive(pid int) bool {
	if pid <= 1 || os.Getppid() != pid {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = process.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}
