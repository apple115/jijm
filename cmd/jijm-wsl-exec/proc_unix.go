//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func signalProcessGroup(cmd *exec.Cmd, sig string) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	switch sig {
	case "INT":
		_ = syscall.Kill(-pid, syscall.SIGINT)
	case "KILL":
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	default:
		_ = syscall.Kill(-pid, syscall.SIGTERM)
	}
}
