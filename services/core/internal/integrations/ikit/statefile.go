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

// sameFile reports whether f is still the file at path (false when the path is gone or names another file).
func sameFile(f *os.File, path string) bool {
	a, err := f.Stat()
	if err != nil {
		return false
	}
	b, err := os.Stat(path)
	return err == nil && os.SameFile(a, b)
}

// StateLock is the cross-process lock of a simulator's state (a lock file, flock), held for one critical section at a
// time. Emptying the state directory under a running process (a purge: alpha graduation, a developer's reset;
// BUG-0997) removes the file, so Acquire locks the file now at the path instead of one nobody else opens any more.
type StateLock struct {
	path string
	f    *os.File
	held bool
	warn func(what string, err error) // the simulator's warning ("lock unavailable", ...)
}

// OpenStateLock opens (creating it) the lock file at path; warn reports what fails later.
func OpenStateLock(path string, warn func(what string, err error)) (*StateLock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	return &StateLock{path: path, f: f, warn: warn}, nil
}

// Acquire takes the lock for the current critical section (once; nil does nothing). replaced reports that the lock
// file had been replaced (a purge) and the one now at the path is held instead. When the lock cannot be taken the
// section goes on without it (warned).
func (l *StateLock) Acquire() (replaced bool) {
	if l == nil || l.f == nil || l.held {
		return false
	}
	for try := 0; ; try++ {
		if err := lockFile(l.f); err != nil {
			l.warn("lock unavailable", err)
			return false
		}
		if try == 3 || sameFile(l.f, l.path) {
			break // (three replacements in a row: a directory being emptied again and again; go on with this one)
		}
		lf, err := l.reopen()
		if err != nil {
			l.warn("lock path unusable; keeping the old lock", err)
			break
		}
		_ = unlockFile(l.f)
		_ = l.f.Close()
		l.f, replaced = lf, true
	}
	l.held = true
	return replaced
}

// reopen opens the lock file at the path, creating it and its directory again after a purge.
func (l *StateLock) reopen() (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(l.path, os.O_CREATE|os.O_RDWR, 0o600)
}

// Release ends the critical section's hold (nil, or not held: nothing).
func (l *StateLock) Release() {
	if l == nil || !l.held {
		return
	}
	l.held = false
	if err := unlockFile(l.f); err != nil {
		l.warn("unlock failed", err)
	}
}

// Close closes the lock file (nil: nothing).
func (l *StateLock) Close() {
	if l != nil && l.f != nil {
		_ = l.f.Close()
	}
}

// Is reports whether the lock is the file at path (tests of a purge).
func (l *StateLock) Is(path string) bool { return sameFile(l.f, path) }
