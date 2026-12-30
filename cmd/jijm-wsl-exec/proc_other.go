//go:build windows

package main

import "os/exec"

func setProcessGroup(_ *exec.Cmd) {}

func signalProcessGroup(cmd *exec.Cmd, _ string) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
