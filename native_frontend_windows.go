//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

const processQueryLimitedInformation = 0x1000

var (
	kernel32DLL                    = syscall.NewLazyDLL("kernel32.dll")
	procQueryFullProcessImageNameW = kernel32DLL.NewProc("QueryFullProcessImageNameW")
)

func resolveStdioFrontend(parent int) (string, error) {
	if path, err := queryProcessImagePath(uint32(parent)); err == nil {
		return path, nil
	} else {
		exe, exeErr := os.Executable()
		if exeErr == nil {
			if fallback, ok := resolveWindowsFallbackFrontend(exe); ok {
				return fallback, nil
			}
		}
		return "", fmt.Errorf("resolve frontend executable for parent %d: %w", parent, err)
	}
}

func queryProcessImagePath(pid uint32) (string, error) {
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, pid)
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(h)
	buf := make([]uint16, 4096)
	size := uint32(len(buf))
	r1, _, callErr := procQueryFullProcessImageNameW.Call(
		uintptr(h),
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if r1 == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return "", callErr
		}
		return "", errors.New("QueryFullProcessImageNameW failed")
	}
	if size == 0 {
		return "", errors.New("QueryFullProcessImageNameW returned empty path")
	}
	return syscall.UTF16ToString(buf[:size]), nil
}

func resolveWindowsFallbackFrontend(exe string) (string, bool) {
	candidate := filepath.Clean(filepath.Join(filepath.Dir(exe), "..", "..", "Gopurr.exe"))
	info, err := os.Stat(candidate)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return candidate, true
}
