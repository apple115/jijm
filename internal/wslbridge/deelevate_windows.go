//go:build windows

package wslbridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	logonWithProfile      = 0x00000001
	createUnicodeEnvFlag  = 0x00000400
	startfUseStdHandles   = 0x00000100
)

var (
	modUser32                  = windows.NewLazySystemDLL("user32.dll")
	modAdvapi32                = windows.NewLazySystemDLL("advapi32.dll")
	procGetShellWindow         = modUser32.NewProc("GetShellWindow")
	procGetWindowThreadPID     = modUser32.NewProc("GetWindowThreadProcessId")
	procCreateProcessWithToken = modAdvapi32.NewProc("CreateProcessWithTokenW")
)

// IsElevated reports whether the current Windows process holds an elevated
// administrator token.
func IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// ConfigureNativeCommand configures CREATE_NO_WINDOW for native Windows child
// processes. Note: Go's syscall.SysProcAttr.Token calls CreateProcessAsUserW,
// which requires SeAssignPrimaryTokenPrivilege (unavailable to elevated admin
// tokens); therefore de-elevated execution uses StartDeelevatedProcess via
// CreateProcessWithTokenW directly instead of setting SysProcAttr.Token.
func ConfigureNativeCommand(cmd *exec.Cmd) func() {
	if cmd == nil {
		return func() {}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindowFlag}
	return func() {}
}

// OpenPathDeelevated launches explorer.exe on dir using the desktop shell's
// medium-integrity primary token when elevated.
func OpenPathDeelevated(dir string) error {
	exe, err := exec.LookPath("explorer.exe")
	if err != nil {
		exe = `C:\Windows\explorer.exe`
	}
	if !IsElevated() {
		return exec.Command(exe, dir).Start()
	}
	proc, err := startProcessWithShellToken(exe, []string{dir}, "", nil, 0, 0, 0, 0)
	if err != nil {
		return err
	}
	_ = windows.CloseHandle(proc.hThread)
	_ = windows.CloseHandle(proc.hProcess)
	return nil
}

// RunDeelevatedOutput runs an executable natively on Windows, using
// CreateProcessWithTokenW with explorer.exe's medium-integrity token whenever
// the host is running elevated (Task Scheduler RunLevel=Highest). Returns an
// error rather than silently spawning elevated if token duplication fails.
func RunDeelevatedOutput(ctx context.Context, exe string, args []string, dir string, env []string, stdinData []byte) (stdout, stderr string, exitCode int, err error) {
	if !IsElevated() {
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = dir
		if len(env) > 0 {
			cmd.Env = env
		}
		if len(stdinData) > 0 {
			cmd.Stdin = bytes.NewReader(stdinData)
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindowFlag}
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

	inR, inW, err := createInheritablePipe(true)
	if err != nil {
		return "", "", -1, err
	}
	defer windows.CloseHandle(inR)
	defer windows.CloseHandle(inW)

	outR, outW, err := createInheritablePipe(false)
	if err != nil {
		return "", "", -1, err
	}
	defer windows.CloseHandle(outR)
	defer windows.CloseHandle(outW)

	errR, errW, err := createInheritablePipe(false)
	if err != nil {
		return "", "", -1, err
	}
	defer windows.CloseHandle(errR)
	defer windows.CloseHandle(errW)

	pi, err := startProcessWithShellToken(exe, args, dir, env, createNoWindowFlag, inR, outW, errW)
	if err != nil {
		return "", "", -1, err
	}
	defer windows.CloseHandle(pi.hProcess)
	defer windows.CloseHandle(pi.hThread)

	// Close child-side ends in parent so reads see EOF when child exits.
	_ = windows.CloseHandle(inR)
	inR = 0
	_ = windows.CloseHandle(outW)
	outW = 0
	_ = windows.CloseHandle(errW)
	errW = 0

	inFile := os.NewFile(uintptr(inW), "stdin")
	inW = 0
	go func() {
		if len(stdinData) > 0 {
			_, _ = inFile.Write(stdinData)
		}
		_ = inFile.Close()
	}()

	outFile := os.NewFile(uintptr(outR), "stdout")
	outR = 0
	errFile := os.NewFile(uintptr(errR), "stderr")
	errR = 0

	var outBuf, errBuf bytes.Buffer
	doneOut := make(chan struct{})
	doneErr := make(chan struct{})
	go func() { defer close(doneOut); _, _ = io.Copy(&outBuf, outFile); _ = outFile.Close() }()
	go func() { defer close(doneErr); _, _ = io.Copy(&errBuf, errFile); _ = errFile.Close() }()

	waitDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = windows.TerminateProcess(pi.hProcess, 1)
		case <-waitDone:
		}
	}()
	_, _ = windows.WaitForSingleObject(pi.hProcess, windows.INFINITE)
	close(waitDone)
	<-doneOut
	<-doneErr

	var ec uint32
	if err := windows.GetExitCodeProcess(pi.hProcess, &ec); err != nil {
		return outBuf.String(), errBuf.String(), -1, err
	}
	if ctx.Err() != nil {
		return outBuf.String(), errBuf.String(), int(ec), ctx.Err()
	}
	return outBuf.String(), errBuf.String(), int(ec), nil
}

type procInfo struct {
	hProcess windows.Handle
	hThread  windows.Handle
}

func startProcessWithShellToken(exe string, args []string, dir string, env []string, extraFlags uint32, hIn, hOut, hErr windows.Handle) (procInfo, error) {
	tok, err := duplicateShellUserToken()
	if err != nil {
		return procInfo{}, fmt.Errorf("wslbridge: de-elevate shell token: %w", err)
	}
	defer tok.Close()

	cmdLine := buildWindowsCommandLine(exe, args)
	cmdLineU16, err := windows.UTF16FromString(cmdLine)
	if err != nil {
		return procInfo{}, err
	}
	var dirPtr *uint16
	if strings.TrimSpace(dir) != "" {
		dirPtr, err = windows.UTF16PtrFromString(dir)
		if err != nil {
			return procInfo{}, err
		}
	}
	var envBlock []uint16
	var envPtr uintptr
	flags := extraFlags
	if len(env) > 0 {
		envBlock = encodeWindowsEnvBlock(env)
		envPtr = uintptr(unsafe.Pointer(&envBlock[0]))
		flags |= createUnicodeEnvFlag
	}

	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	if hIn != 0 || hOut != 0 || hErr != 0 {
		si.Flags = startfUseStdHandles
		si.StdInput = hIn
		si.StdOutput = hOut
		si.StdErr = hErr
	}
	var pi windows.ProcessInformation
	r1, _, callErr := procCreateProcessWithToken.Call(
		uintptr(tok),
		logonWithProfile,
		0,
		uintptr(unsafe.Pointer(&cmdLineU16[0])),
		uintptr(flags),
		envPtr,
		uintptr(unsafe.Pointer(dirPtr)),
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	if r1 == 0 {
		return procInfo{}, fmt.Errorf("wslbridge: CreateProcessWithTokenW(%s): %w", exe, callErr)
	}
	return procInfo{hProcess: pi.Process, hThread: pi.Thread}, nil
}

func createInheritablePipe(childReads bool) (r, w windows.Handle, err error) {
	sa := windows.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		InheritHandle: 1,
	}
	if err := windows.CreatePipe(&r, &w, &sa, 0); err != nil {
		return 0, 0, err
	}
	parentEnd := r
	if childReads {
		parentEnd = w
	}
	_ = windows.SetHandleInformation(parentEnd, windows.HANDLE_FLAG_INHERIT, 0)
	return r, w, nil
}

func buildWindowsCommandLine(exe string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, syscall.EscapeArg(exe))
	for _, a := range args {
		parts = append(parts, syscall.EscapeArg(a))
	}
	return strings.Join(parts, " ")
}

func encodeWindowsEnvBlock(env []string) []uint16 {
	var out []uint16
	for _, kv := range env {
		out = append(out, utf16.Encode([]rune(kv))...)
		out = append(out, 0)
	}
	out = append(out, 0)
	return out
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
	if err := windows.OpenProcessToken(procH, windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &rawTok); err != nil {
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
