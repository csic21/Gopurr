//go:build !windows

package main

import (
	"errors"
	"log"
	"os"
	"syscall"

	"gopurr/internal/update"
)

// nativePIDAlive reports whether a live process with pid exists, without the
// parent relationship check. The backend uses it to supervise whichever
// frontend process currently owns it, including after reparenting in
// lightweight mode. A zombie counts as dead: a frontend spawned by this
// backend is released without a waiter, so kill(pid, 0) alone would keep
// reporting it alive and block the next frontend from attaching.
func nativePIDAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = process.Signal(syscall.Signal(0))
	if err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	return !pidZombie(pid)
}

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
