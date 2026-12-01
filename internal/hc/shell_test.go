package hc

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDefaultShellPrefersEnvThenOSLookup(t *testing.T) {
	origLookup := lookupUserShell
	t.Cleanup(func() { lookupUserShell = origLookup })

	lookupUserShell = func() string { return "/opt/homebrew/bin/fish" }
	t.Setenv("SHELL", "/bin/zsh")
	if got := DefaultShell(); got != "/bin/zsh" {
		t.Fatalf("DefaultShell() with SHELL set = %q, want /bin/zsh", got)
	}

	t.Setenv("SHELL", "")
	if got := DefaultShell(); got != "/opt/homebrew/bin/fish" {
		t.Fatalf("DefaultShell() with empty SHELL = %q, want /opt/homebrew/bin/fish", got)
	}
	if got := LocalShellArgv(""); !slices.Equal(got, []string{"/opt/homebrew/bin/fish", "-l"}) {
		t.Fatalf("LocalShellArgv() = %q, want login fish", got)
	}
}

func TestParseIDPasswdShell(t *testing.T) {
	origExists := fileExists
	t.Cleanup(func() { fileExists = origExists })
	fileExists = func(p string) bool { return p == "/opt/homebrew/bin/fish" }

	got := parseIDPasswdShell("apple115:********:501:20::0:0:User:/Users/apple115:/opt/homebrew/bin/fish\n")
	if got != "/opt/homebrew/bin/fish" {
		t.Fatalf("parseIDPasswdShell() = %q, want /opt/homebrew/bin/fish", got)
	}
	if bad := parseIDPasswdShell("apple115:********:501:20::0:0:User:/Users/apple115:/missing/shell\n"); bad != "" {
		t.Fatalf("parseIDPasswdShell() missing file = %q, want empty", bad)
	}
}

func TestPasswdUserShell(t *testing.T) {
	origExists := fileExists
	t.Cleanup(func() { fileExists = origExists })
	fileExists = func(p string) bool { return p == "/usr/bin/fish" }

	path := filepath.Join(t.TempDir(), "passwd")
	content := "# comment\nroot:x:0:0:root:/root:/bin/bash\nalice:x:1000:1000:Alice:/home/alice:/usr/bin/fish\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := passwdUserShell(path, 1000); got != "/usr/bin/fish" {
		t.Fatalf("passwdUserShell(1000) = %q, want /usr/bin/fish", got)
	}
}

func TestShellEnvSetsColorAndLocaleDefaults(t *testing.T) {
	t.Setenv("LANG", "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_CTYPE", "")

	env := ShellEnv("/opt/homebrew/bin/fish")
	if env["TERM"] != "xterm-256color" || env["COLORTERM"] != "truecolor" || env["CLICOLOR"] != "1" {
		t.Fatalf("ShellEnv color defaults = %+v", env)
	}
	if env["SHELL"] != "/opt/homebrew/bin/fish" {
		t.Fatalf("ShellEnv SHELL = %q, want /opt/homebrew/bin/fish", env["SHELL"])
	}
	if env["LANG"] != "en_US.UTF-8" {
		t.Fatalf("ShellEnv LANG = %q, want en_US.UTF-8", env["LANG"])
	}

	remoteEnv := ShellEnv("")
	if _, ok := remoteEnv["SHELL"]; ok {
		t.Fatalf("remote ShellEnv leaked local SHELL: %+v", remoteEnv)
	}
}
