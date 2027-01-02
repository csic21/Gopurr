//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const processQueryLimitedInformation = 0x1000

var (
	kernel32DLL                    = syscall.NewLazyDLL("kernel32.dll")
	procQueryFullProcessImageNameW = kernel32DLL.NewProc("QueryFullProcessImageNameW")
)

func resolveStdioFrontend(parent int) (string, error) {
	if exe, err := os.Executable(); err == nil {
		if frontend, err := packagedFrontend("windows", exe); err == nil {
			if info, statErr := os.Stat(frontend); statErr == nil && info.Mode().IsRegular() {
				return frontend, nil
			}
		}
	}
	path, err := queryProcessImagePath(uint32(parent))
	if err != nil {
		return "", fmt.Errorf("resolve frontend executable for parent %d: %w", parent, err)
	}
	return path, nil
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
