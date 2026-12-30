//go:build windows

package wslbridge

import (
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modUser32               = windows.NewLazySystemDLL("user32.dll")
	procGetShellWindow      = modUser32.NewProc("GetShellWindow")
	procGetWindowThreadPID  = modUser32.NewProc("GetWindowThreadProcessId")
)

// IsElevated reports whether the current Windows process holds an elevated
// administrator token.
func IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// ConfigureNativeCommand sets CREATE_NO_WINDOW and, when the host process is
// running elevated (e.g. via RunLevel=Highest Task Scheduler for UIPI input),
// duplicates explorer.exe's medium-integrity primary token onto cmd so native
// Windows child processes (git, native engines) do not inherit admin rights.
// The returned cleanup function MUST be called after cmd.Start() or on error.
func ConfigureNativeCommand(cmd *exec.Cmd) func() {
	if cmd == nil {
		return func() {}
	}
	attr := &syscall.SysProcAttr{CreationFlags: createNoWindowFlag}
	var token windows.Token
	if IsElevated() {
		if t, err := duplicateShellUserToken(); err == nil {
			token = t
			attr.Token = syscall.Token(t)
		}
	}
	cmd.SysProcAttr = attr
	return func() {
		if token != 0 {
			_ = token.Close()
		}
	}
}

func duplicateShellUserToken() (windows.Token, error) {
	hwnd, _, _ := procGetShellWindow.Call()
	if hwnd == 0 {
		return 0, syscall.ENOENT
	}
	var pid uint32
	_, _, _ = procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return 0, syscall.ENOENT
	}
	procH, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(procH)

	var rawTok windows.Token
	if err := windows.OpenProcessToken(procH, windows.TOKEN_DUPLICATE, &rawTok); err != nil {
		return 0, err
	}
	defer rawTok.Close()

	var dup windows.Token
	if err := windows.DuplicateTokenEx(
		rawTok,
		windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ADJUST_DEFAULT|windows.TOKEN_ADJUST_SESSIONID,
		nil,
		windows.SecurityImpersonation,
		windows.TokenPrimary,
		&dup,
	); err != nil {
		return 0, err
	}
	return dup, nil
}
