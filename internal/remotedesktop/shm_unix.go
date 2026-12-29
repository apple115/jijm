//go:build !windows

package remotedesktop

import (
	"fmt"
	"os"
	"syscall"
)

func mmapFile(f *os.File, size int) ([]byte, error) {
	b, err := syscall.Mmap(int(f.Fd()), 0, size, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		return nil, fmt.Errorf("mmap shm: %w", err)
	}
	return b, nil
}

func munmapFile(b []byte) error {
	return syscall.Munmap(b)
}
