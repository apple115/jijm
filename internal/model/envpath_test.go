package model

import "testing"

func TestParseEnvIDAndPaths(t *testing.T) {
	if kind, distro := ParseEnvID("wsl:Ubuntu-24.04"); kind != "wsl" || distro != "Ubuntu-24.04" {
		t.Fatalf("ParseEnvID(wsl) = (%q, %q)", kind, distro)
	}
	if kind, distro := ParseEnvID("windows"); kind != "windows" || distro != "" {
		t.Fatalf("ParseEnvID(windows) = (%q, %q)", kind, distro)
	}
	if !ValidDirListPath("/home/dev/repo") {
		t.Fatal("ValidDirListPath rejected POSIX path")
	}
	if !ValidDirListPath(`C:\Users\dev\repo`) {
		t.Fatal("ValidDirListPath rejected Windows drive path")
	}
	if ValidDirListPath("relative/path") {
		t.Fatal("ValidDirListPath accepted relative path")
	}
	if !IsEnvAbs("wsl:Ubuntu", "/home/dev") || IsEnvAbs("wsl:Ubuntu", `C:\Users\dev`) {
		t.Fatal("IsEnvAbs wsl mismatch")
	}
	if !IsEnvAbs("windows", `C:\Users\dev`) || IsEnvAbs("windows", "/home/dev") {
		t.Fatal("IsEnvAbs windows mismatch")
	}
	if got := CleanEnvPath("windows", `c:/Users/dev/../proj/`); got != `C:\Users\proj` {
		t.Fatalf("CleanEnvPath(windows) = %q", got)
	}
	if got := BaseEnvPath("windows", `C:\Users\dev\my-app\`); got != "my-app" {
		t.Fatalf("BaseEnvPath(windows) = %q", got)
	}
	if got := BaseEnvPath("wsl:Ubuntu", "/home/dev/my-app/"); got != "my-app" {
		t.Fatalf("BaseEnvPath(wsl) = %q", got)
	}
	if !EnvPathWithin("windows", `C:\Users\Dev\Repo`, `c:\users\dev\repo\sub\wt`) {
		t.Fatal("EnvPathWithin(windows) should be case-insensitive")
	}
	if !EnvPathWithin("wsl:Ubuntu", "/home/dev/repo", "/home/dev/repo/wt") {
		t.Fatal("EnvPathWithin(wsl) failed")
	}
	if EnvPathWithin("wsl:Ubuntu", "/home/dev/repo", "/home/dev/repo2") {
		t.Fatal("EnvPathWithin(wsl) matched sibling prefix")
	}
}
