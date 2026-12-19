//go:build !unix

package payment

import "os"

// Without flock (non-Unix dev machines) the state files are shared without a cross-process lock: one process at a
// time should use a state directory there.
func lockStateFile(*os.File) error   { return nil }
func unlockStateFile(*os.File) error { return nil }

// fileID: no inode numbers here, so a state file version is told apart by size and mtime alone (syncLocked then
// re-reads a file written in the last 2 seconds).
func fileID(os.FileInfo) (dev, ino uint64, ok bool) { return 0, 0, false }
