//go:build windows

package wslbridge

import (
	"context"
	"slices"
	"testing"
)

func TestWSLExecCommandBypassesDefaultShell(t *testing.T) {
	cmd := wslExecCommand(context.Background(), "archlinux", "/bin/sh", "-c", "echo $0", "_", "bin")
	want := []string{"wsl.exe", "-d", "archlinux", "--exec", "/bin/sh", "-c", "echo $0", "_", "bin"}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("args = %q, want %q", cmd.Args, want)
	}
}
