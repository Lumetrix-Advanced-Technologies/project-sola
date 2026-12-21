//go:build !unix

package commerce

import "os"

// Without flock (non-Unix dev machines) the state files are shared without a cross-process lock: one process at a
// time should use a state directory there.
func lockStateFile(*os.File) error   { return nil }
func unlockStateFile(*os.File) error { return nil }
