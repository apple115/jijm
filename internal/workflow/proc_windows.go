//go:build windows

package workflow

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const createNoWindow = 0x08000000

func runCheckCommand(cmd *exec.Cmd, _ *os.File) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNoWindow | windows.CREATE_NEW_PROCESS_GROUP,
	}
	job, err := createKillOnCloseJob()
	if err == nil {
		defer windows.CloseHandle(job)
		cmd.Cancel = func() error {
			_ = windows.TerminateJobObject(job, 1)
			if cmd.Process != nil {
				return cmd.Process.Kill()
			}
			return nil
		}
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if job != 0 {
		attachProcessToJob(cmd, job)
	}
	return cmd.Wait()
}

func attachProcessToJob(cmd *exec.Cmd, job windows.Handle) {
	if cmd == nil || cmd.Process == nil || job == 0 {
		return
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_ = windows.AssignProcessToJobObject(job, h)
}

func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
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
		return 0, err
	}
	return job, nil
}
