package core

import (
	"os"
	"regexp"
	"runtime"
	"strings"
)

func RemoteShellArgv() []string {
	return []string{"sh", "-lc", `exec "${SHELL:-/bin/sh}" -l`}
}

func ShellEnv(localShell string) map[string]string {
	env := map[string]string{
		"TERM":      "xterm-256color",
		"COLORTERM": "truecolor",
		"CLICOLOR":  "1",
	}
	if s := strings.TrimSpace(localShell); s != "" {
		env["SHELL"] = s
	}
	if runtime.GOOS != "windows" &&
		strings.TrimSpace(os.Getenv("LANG")) == "" &&
		strings.TrimSpace(os.Getenv("LC_ALL")) == "" &&
		strings.TrimSpace(os.Getenv("LC_CTYPE")) == "" {
		env["LANG"] = "en_US.UTF-8"
	}
	return env
}

const MaxNameLen = 32

var idShape = regexp.MustCompile(`^t[1-9][0-9]*[0-9bcdfghjkmnpqrstvwxyz]*$`)

func ValidName(name string) bool {
	if len(name) == 0 || len(name) > MaxNameLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		switch c := name[i]; {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case (c == '-' || c == '_') && i > 0:
		default:
			return false
		}
	}
	return !idShape.MatchString(name)
}
