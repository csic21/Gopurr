//go:build darwin

package main

import "golang.org/x/sys/unix"

// pidZombie reports whether pid is a zombie (PRS_ZOMBIE) process.
func pidZombie(pid int) bool {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp == nil {
		return false
	}
	return kp.Proc.P_stat == 5
}
