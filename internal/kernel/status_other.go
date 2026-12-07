//go:build !unix && !windows

package kernel

import "os"

type statusFileMeta struct {
	size    int64
	modNano int64
	inode   uint64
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

func sameStatusFile(info os.FileInfo, cached statusFileMeta) bool {
	m := readStatusFileMeta(info)
	return m.size == cached.size && m.mode == cached.mode && m.modNano == cached.modNano
}

func statusMatchesOpenHandle(_ *os.File, info os.FileInfo, cached statusFileMeta, usesHandleID bool) bool {
	if usesHandleID {
		return false
	}
	return sameStatusFile(info, cached)
}
