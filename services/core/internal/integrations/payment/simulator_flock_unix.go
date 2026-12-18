//go:build unix

package payment

import (
	"os"
	"syscall"
)

// lockStateFile takes a simulator state file's cross-process lock (blocking).
func lockStateFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

// unlockStateFile releases it.
func unlockStateFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
