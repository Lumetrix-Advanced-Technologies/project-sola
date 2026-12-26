//go:build !unix

package payment

import "os"

// fileID: no inode numbers here, so a state file version is told apart by size and mtime alone (syncLocked then
// re-reads a file written in the last 2 seconds).
func fileID(os.FileInfo) (dev, ino uint64, ok bool) { return 0, 0, false }
