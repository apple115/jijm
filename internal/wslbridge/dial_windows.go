//go:build windows

package wslbridge

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type wslPipeConn struct {
	cmd    *exec.Cmd
	job    windows.Handle
	stdin  io.WriteCloser
	stdout io.ReadCloser
}

func (c *wslPipeConn) Read(p []byte) (int, error)  { return c.stdout.Read(p) }
func (c *wslPipeConn) Write(p []byte) (int, error) { return c.stdin.Write(p) }

func (c *wslPipeConn) Close() error {
	_ = c.stdin.Close()
	if c.job != 0 {
		_ = windows.TerminateJobObject(c.job, 0)
		_ = windows.CloseHandle(c.job)
		c.job = 0
	} else if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	_ = c.cmd.Wait()
	return nil
}

// DialDistro deploys (if needed) and launches the embedded Linux WSL executor
// inside distro, returning a live multiplexed Client tied to a Windows Job
// Object so it is reaped automatically if jijm-host.exe exits.
func DialDistro(ctx context.Context, distro string) (*Client, error) {
	remoteBin, err := EnsureDeployed(ctx, distro)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("wsl.exe", "-d", distro, "--", remoteBin)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindowFlag}
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("wslbridge: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("wslbridge: stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("wslbridge: start wsl-exec in %s: %w", distro, err)
	}
	job := bindKillOnCloseJob(cmd.Process.Pid)
	return NewClient(&wslPipeConn{cmd: cmd, job: job, stdin: stdin, stdout: stdout}), nil
}

func bindKillOnCloseJob(pid int) windows.Handle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	if h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid)); err == nil {
		_ = windows.AssignProcessToJobObject(job, h)
		_ = windows.CloseHandle(h)
	}
	return job
}

func listWindowsDrives() []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return []string{`C:\`}
	}
	var out []string
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) != 0 {
			out = append(out, fmt.Sprintf(`%c:\`, 'A'+i))
		}
	}
	if len(out) == 0 {
		return []string{`C:\`}
	}
	return out
}
