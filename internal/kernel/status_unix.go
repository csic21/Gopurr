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
