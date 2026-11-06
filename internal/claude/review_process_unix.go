//go:build !windows

package claude

import (
	"os/exec"
	"syscall"
)

// The SDK launches its own CLI. A separate process group lets timeout cleanup
// terminate that child too, including a sidecar stuck before it can close().
func configureReviewProcess(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

func signalReviewProcess(cmd *exec.Cmd, force bool) error {
	signal := syscall.SIGTERM
	if force {
		signal = syscall.SIGKILL
	}
	return syscall.Kill(-cmd.Process.Pid, signal)
}
