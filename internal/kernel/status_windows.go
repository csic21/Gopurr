//go:build windows

package kernel

import (
	"os"

	"golang.org/x/sys/windows"
)

type statusFileMeta struct {
	size    int64
	modNano int64
	fileID  uint64
	mode    os.FileMode
}

func readStatusFileMeta(info os.FileInfo) statusFileMeta {
	return statusFileMeta{
		size:    info.Size(),
		modNano: info.ModTime().UnixNano(),
		mode:    info.Mode(),
	}
}

func sameStatusFile(_ os.FileInfo, _ statusFileMeta) bool {
	return false
}

func statusMatchesOpenHandle(f *os.File, info os.FileInfo, cached statusFileMeta, _ bool) bool {
	m := readStatusFileMeta(info)
	if m.size != cached.size || m.mode != cached.mode {
		return false
	}
	id, ok := fileIDFromHandle(f)
	return ok && id == cached.fileID
}

func fileIDFromHandle(f *os.File) (uint64, bool) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return 0, false
	}
	return uint64(info.VolumeSerialNumber)<<32 | uint64(info.FileIndexHigh)<<16 | uint64(info.FileIndexLow), true
}
