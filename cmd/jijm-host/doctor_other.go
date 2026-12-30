//go:build !windows

package main

import "io"

func reportPlatformDoctor(_ io.Writer, _ runtimeSettings) bool {
	return false
}
