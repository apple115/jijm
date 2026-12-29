//go:build windows

package remotedesktop

import (
	"errors"
	"os"
)

func mmapFile(_ *os.File, _ int) ([]byte, error) {
	return nil, errors.New("rdp shm mmap is not yet implemented on windows")
}

func munmapFile(_ []byte) error { return nil }
