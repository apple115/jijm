// Package platform isolates OS-specific side effects (external command
// helpers, file openers, and native macOS notification authorization bridges)
// so delivery/UI packages stay free of os/exec, unsafe, and purego/objc.
package platform

import (
	"bytes"
	"context"
	"os/exec"
	"runtime"
)

// OpenPath opens one local path with the operating system's default
// application without waiting for the launched app to exit.
func OpenPath(path string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", path).Start()
	}
	return exec.Command("xdg-open", path).Start()
}

// LookPath resolves one executable name through PATH for delivery packages
// that must not import os/exec directly.
func LookPath(name string) (string, error) {
	return exec.LookPath(name)
}

// RunCommandOutput runs one bounded external helper command and returns its
// standard output.
func RunCommandOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
