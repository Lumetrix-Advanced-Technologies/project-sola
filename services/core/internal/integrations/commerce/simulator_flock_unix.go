//go:build unix

package commerce

import (
	"os"
	"syscall"
)

// lockStateFile takes the simulator state directory's cross-process lock (blocking).
func lockStateFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

// unlockStateFile releases it.
func unlockStateFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
