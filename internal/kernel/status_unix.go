//go:build unix

package kernel

import (
	"os"
	"syscall"
)

type statusFileMeta struct {
	size    int64
	modNano int64
	inode   uint64
	fileID  uint64
	mode    os.FileMode
}

func readStatusFileMeta(info os.FileInfo) statusFileMeta {
	m := statusFileMeta{
		size:    info.Size(),
		modNano: info.ModTime().UnixNano(),
		mode:    info.Mode(),
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		m.inode = uint64(st.Ino)
	}
	return m
}

func sameStatusFile(info os.FileInfo, cached statusFileMeta) bool {
	m := readStatusFileMeta(info)
	return m.size == cached.size && m.mode == cached.mode &&
		cached.modNano != 0 && m.modNano == cached.modNano &&
		cached.inode != 0 && m.inode == cached.inode
}

func statusMatchesOpenHandle(_ *os.File, info os.FileInfo, cached statusFileMeta, usesHandleID bool) bool {
	if usesHandleID {
		return false
	}
	return sameStatusFile(info, cached)
}
