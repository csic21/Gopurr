//go:build !unix

package kernel

import "os"

type statusFileMeta struct {
	size    int64
	modNano int64
	inode   uint64
	mode    os.FileMode
}

func readStatusFileMeta(info os.FileInfo) statusFileMeta {
	return statusFileMeta{
		size:    info.Size(),
		modNano: info.ModTime().UnixNano(),
		mode:    info.Mode(),
	}
}
