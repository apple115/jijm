//go:build !windows

package wslbridge

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

func decodeEmbeddedGZ(gz []byte) ([]byte, string, error) {
	if len(gz) == 0 {
		return nil, "", errors.New("wslbridge: embedded Linux WSL executor is empty")
	}
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, "", fmt.Errorf("wslbridge: invalid embedded wsl-exec gzip: %w", err)
	}
	defer r.Close()
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, "", fmt.Errorf("wslbridge: decompress embedded wsl-exec: %w", err)
	}
	if len(raw) == 0 {
		return nil, "", errors.New("wslbridge: decompressed embedded wsl-exec is empty")
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])[:12], nil
}

func EnsureDeployed(_ context.Context, _ string) (string, error) {
	return "", errors.New("wslbridge: WSL deployment is only supported on Windows")
}
