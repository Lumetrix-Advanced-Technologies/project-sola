//go:build unix

package ikit

import (
	"os"
	"syscall"
)

// lockFile takes a simulator state file's cross-process lock (blocking).
func lockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

// unlockFile releases it.
func unlockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
