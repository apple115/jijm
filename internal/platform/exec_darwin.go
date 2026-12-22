//go:build darwin && !ios

package platform

import (
	"os"
	"os/exec"
	"syscall"
)

// StartDetached starts one helper in a new session and releases it so it
// survives the caller. The permission guide keeps its own small event loop
// while the host restarts after a grant, so it owns that session.
func StartDetached(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Env = os.Environ()
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
