package fileutil

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTryLockExclusiveContentionAndRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	f1, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open f1: %v", err)
	}
	defer f1.Close()

	if err := TryLockExclusive(f1); err != nil {
		t.Fatalf("lock f1: %v", err)
	}

	f2, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open f2: %v", err)
	}
	defer f2.Close()

	if err := TryLockExclusive(f2); !errors.Is(err, ErrFileLocked) {
		t.Fatalf("expected ErrFileLocked on second fd, got %v", err)
	}

	if err := UnlockFile(f1); err != nil {
		t.Fatalf("unlock f1: %v", err)
	}

	if err := TryLockExclusive(f2); err != nil {
		t.Fatalf("expected lock to succeed after unlock, got %v", err)
	}
	if err := UnlockFile(f2); err != nil {
		t.Fatalf("unlock f2: %v", err)
	}
}
