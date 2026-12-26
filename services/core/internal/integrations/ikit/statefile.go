package ikit

import (
	"os"
	"path/filepath"
)

// The simulators' state files (payment and commerce keep their state on disk in dev, shared by the processes of one
// machine under a cross-process lock): the file operations both stores make.

// WriteAtomic writes path through a temporary file and a rename (readers never see half a file), readable by the
// owner only.
func WriteAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".sim-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, path)
}

// SameFile reports whether f is still the file at path (false when the path is gone or names another file).
func SameFile(f *os.File, path string) bool {
	a, err := f.Stat()
	if err != nil {
		return false
	}
	b, err := os.Stat(path)
	return err == nil && os.SameFile(a, b)
}

// OpenLockFile opens (creating it) the lock file at path.
func OpenLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
}

// ReopenLockFile opens the lock file at path, creating it and its directory again after a purge.
func ReopenLockFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return OpenLockFile(path)
}
