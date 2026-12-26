//go:build unix

package ikit

import (
	"os"
	"syscall"
)

// LockFile takes a simulator state file's cross-process lock (blocking).
func LockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

// UnlockFile releases it.
func UnlockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
