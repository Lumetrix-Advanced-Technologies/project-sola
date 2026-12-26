//go:build !unix

package ikit

import "os"

// Without flock (non-Unix dev machines) the state files are shared without a cross-process lock: one process at a
// time should use a state directory there.
func lockFile(*os.File) error   { return nil }
func unlockFile(*os.File) error { return nil }
