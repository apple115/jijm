//go:build !windows

package main

import (
	"fmt"
	"syscall"
)

func diskFree(dir string) string {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return ""
	}
	bytes := float64(st.Bavail) * float64(st.Bsize)
	return fmt.Sprintf("%.1f GB", bytes/(1<<30))
}
