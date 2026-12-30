//go:build !windows

package workflow

import (
	"os"
	"os/exec"
	"syscall"
)

func runCheckCommand(cmd *exec.Cmd, lease *os.File) error {
	cmd.ExtraFiles = []*os.File{lease}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd.Run()
}
