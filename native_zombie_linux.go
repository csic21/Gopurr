//go:build linux

package main

import (
	"os"
	"strconv"
	"strings"
)

// pidZombie reports whether pid is a zombie process from /proc.
func pidZombie(pid int) bool {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	s := string(raw)
	// comm is parenthesized and may contain spaces; state follows the last ')'.
	i := strings.LastIndex(s, ")")
	if i < 0 || i+2 >= len(s) {
		return false
	}
	fields := strings.Fields(s[i+1:])
	return len(fields) > 0 && fields[0] == "Z"
}
