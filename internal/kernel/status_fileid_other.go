//go:build !windows

package kernel

import "os"

func fileIDFromHandle(_ *os.File) (uint64, bool) {
	return 0, false
}
