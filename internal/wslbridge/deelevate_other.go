//go:build !windows

package wslbridge

import "os/exec"

func IsElevated() bool { return false }

func ConfigureNativeCommand(_ *exec.Cmd) func() {
	return func() {}
}
