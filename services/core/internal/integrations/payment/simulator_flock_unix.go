//go:build unix

package payment

import (
	"os"
	"syscall"
)

// fileID is the device and inode number of the file fi describes (BUG-0998: they tell a state file version apart from
// every other while the version is held open).
func fileID(fi os.FileInfo) (dev, ino uint64, ok bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return uint64(st.Dev), uint64(st.Ino), true // (the field types differ between Unix systems)
}
