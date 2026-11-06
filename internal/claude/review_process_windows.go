//go:build windows

package claude

import (
	"fmt"
	"os/exec"
)

func configureReviewProcess(cmd *exec.Cmd) error {
	return fmt.Errorf("%w: review process-tree cleanup is not supported on Windows", ErrUnavailable)
}

func signalReviewProcess(cmd *exec.Cmd, force bool) error {
	return cmd.Process.Kill()
}
