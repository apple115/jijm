//go:build !windows

package main

import (
	"fmt"
	"io"
)

func serviceCommand(_ []string, _, stderr io.Writer) int {
	fmt.Fprintln(stderr, "jijm-host service: only supported on Windows (Linux uses systemd; macOS uses jijm.app)")
	return 2
}
