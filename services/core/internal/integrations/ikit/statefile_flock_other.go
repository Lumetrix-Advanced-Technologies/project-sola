//go:build !unix

package ikit

import "os"

// Without flock (non-Unix dev machines) the state files are shared without a cross-process lock: one process at a
// time should use a state directory there.
func LockFile(*os.File) error   { return nil }
func UnlockFile(*os.File) error { return nil }
