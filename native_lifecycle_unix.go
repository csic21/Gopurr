//go:build !windows

package main

import (
	"errors"
	"log"
	"os"
	"syscall"

	"gopurr/internal/update"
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

func nativeRelaunch(frontend, home string) {
	if err := update.ActivateRelaunch(frontend, "--gopurr-home", home); err != nil {
		log.Printf("native relaunch: %v", err)
	}
}
