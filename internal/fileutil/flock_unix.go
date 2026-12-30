//go:build !windows

package fileutil

import (
	"errors"
	"os"
	"syscall"
)

// ErrFileLocked indicates a non-blocking exclusive lock is held by another process.
var ErrFileLocked = errors.New("file is locked by another process")

// TryLockExclusive acquires a non-blocking exclusive advisory lock on f.
func TryLockExclusive(f *os.File) error {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return ErrFileLocked
		}
		return err
	}
	return nil
}

// UnlockFile releases a lock previously acquired with TryLockExclusive.
func UnlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
