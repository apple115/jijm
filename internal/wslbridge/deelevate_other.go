//go:build !windows

package wslbridge

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
)

func IsElevated() bool { return false }

func ConfigureNativeCommand(_ *exec.Cmd) func() { return func() {} }

func OpenPathDeelevated(_ string) error { return errors.New("not supported on this platform") }

func RunDeelevatedOutput(ctx context.Context, exe string, args []string, dir string, env []string, stdinData []byte) (stdout, stderr string, exitCode int, err error) {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = env
	}
	if len(stdinData) > 0 {
		cmd.Stdin = bytes.NewReader(stdinData)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	runErr := cmd.Run()
	code := 0
	if runErr != nil {
		code = 1
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			code = ee.ExitCode()
		} else {
			return outBuf.String(), errBuf.String(), -1, runErr
		}
	}
	return outBuf.String(), errBuf.String(), code, nil
}
