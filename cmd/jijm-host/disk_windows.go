//go:build windows

package main

import (
	"fmt"

	"golang.org/x/sys/windows"
)

func diskFree(dir string) string {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return ""
	}
	var freeBytesAvailable, totalBytes, totalFreeBytes uint64
	if err := windows.GetDiskFreeSpaceEx(p, &freeBytesAvailable, &totalBytes, &totalFreeBytes); err != nil {
		return ""
	}
	return fmt.Sprintf("%.1f GB", float64(freeBytesAvailable)/(1<<30))
}
