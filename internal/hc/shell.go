package hc

import (
	"context"
	"jijm/internal/core"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var lookupUserShell = systemUserShell

func DefaultShell() string {
	if s := strings.TrimSpace(os.Getenv("SHELL")); s != "" {
		return s
	}
	if s := strings.TrimSpace(lookupUserShell()); s != "" {
		return s
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/sh"
}

func LocalShellArgv(configured string) []string {
	shell := strings.TrimSpace(configured)
	if shell == "" {
		shell = DefaultShell()
	}
	return []string{shell, "-l"}
}

var RemoteShellArgv = core.RemoteShellArgv

var ShellEnv = core.ShellEnv

func systemUserShell() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	if runtime.GOOS == "darwin" {
		if shell := darwinIDUserShell(); shell != "" {
			return shell
		}
	}
	return passwdUserShell("/etc/passwd", os.Getuid())
}

func darwinIDUserShell() string {
	idBin := "/usr/bin/id"
	if !fileExists(idBin) {
		idBin = "id"
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, idBin, "-P").Output()
	if err != nil {
		return ""
	}
	return parseIDPasswdShell(string(out))
}

func parseIDPasswdShell(out string) string {
	line := strings.TrimSpace(out)
	if line == "" {
		return ""
	}
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	fields := strings.Split(line, ":")
	if len(fields) < 10 {
		return ""
	}
	shell := strings.TrimSpace(fields[len(fields)-1])
	if strings.HasPrefix(shell, "/") && fileExists(shell) {
		return shell
	}
	return ""
}

func passwdUserShell(path string, uid int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	targetUID := strconv.Itoa(uid)
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) < 7 || fields[2] != targetUID {
			continue
		}
		shell := strings.TrimSpace(fields[6])
		if strings.HasPrefix(shell, "/") && fileExists(shell) {
			return shell
		}
		return ""
	}
	return ""
}
