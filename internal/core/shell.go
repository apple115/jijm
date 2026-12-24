package core

import (
	"os"
	"regexp"
	"runtime"
	"strings"
)

// RemoteShellArgv lets a remote machine resolve its own login shell.
func RemoteShellArgv() []string {
	return []string{"sh", "-lc", `exec "${SHELL:-/bin/sh}" -l`}
}

// ShellEnv returns terminal environment defaults for PTY shells: 256-color and
// truecolor support, BSD/macOS CLICOLOR, UTF-8 LANG when the GUI/daemon lacks
// a locale, and SHELL when running locally.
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

// MaxNameLen is the longest terminal.run name hc accepts.
const MaxNameLen = 32

var idShape = regexp.MustCompile(`^t[1-9][0-9]*[0-9bcdfghjkmnpqrstvwxyz]*$`)

// ValidName reports whether name is one hc accepts for terminal.run: 1-32
// characters of a-z, 0-9, - and _, starting with a letter or a digit, and not
// shaped like a terminal address.
//
// A name shown to a person need not be legal here (「终端 1」 is not): a
// caller that keeps both must send the display name in its labels only and
// pass this check for the Run's own name.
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
