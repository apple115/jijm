package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jijm/internal/hc"
)

func exitCodePtr(code int32) *int32 { return &code }

func TestReadRemoteProjectInstructionsReadsOneExec(t *testing.T) {
	exec := &fakeProjectExec{res: hc.ExecResult{
		Code:   exitCodePtr(0),
		Stdout: "===== AGENTS.md =====\nremote agents rule\n",
	}}
	p := Project{ID: "p1", Machine: "box", Path: "/srv/app"}

	got := readRemoteProjectInstructions(context.Background(), exec, p)

	if exec.calls != 1 {
		t.Fatalf("calls = %d, want one machine.exec", exec.calls)
	}
	if exec.spec.On != "box" || exec.spec.Cwd != "/srv/app" {
		t.Fatalf("spec = %+v, want On=box Cwd=/srv/app", exec.spec)
	}
	if exec.spec.Timeout != projectInstructionsTimeout {
		t.Fatalf("timeout = %v, want %v", exec.spec.Timeout, projectInstructionsTimeout)
	}
	// The project path travels as cwd, never inside the shell line.
	if strings.Contains(exec.spec.Line, p.Path) {
		t.Fatalf("the project path leaked into the shell line:\n%s", exec.spec.Line)
	}
	for _, want := range []string{
		"AGENTS.md",
		"CLAUDE.md",
		"CLAUDE.local.md",
		".claude/CLAUDE.md",
		".claude/AGENTS.md",
		".claude/rules/*.md",
	} {
		if !strings.Contains(exec.spec.Line, want) {
			t.Errorf("script lacks candidate %q:\n%s", want, exec.spec.Line)
		}
	}
	for _, want := range []string{
		"Project instructions (read from box:/srv/app on sidecar start; remote project files are not auto-loaded):",
		"===== AGENTS.md =====",
		"remote agents rule",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("section lacks %q:\n%s", want, got)
		}
	}
}

func TestReadRemoteProjectInstructionsNoFiles(t *testing.T) {
	exec := &fakeProjectExec{res: hc.ExecResult{Code: exitCodePtr(0)}}
	p := Project{ID: "p1", Machine: "box", Path: "/srv/app"}

	got := readRemoteProjectInstructions(context.Background(), exec, p)

	if !strings.Contains(got, "No AGENTS.md, CLAUDE.md or .claude instruction files found in box:/srv/app") {
		t.Fatalf("section lacks the not-found note:\n%s", got)
	}
	if !strings.Contains(got, "Project instructions (read from box:/srv/app") {
		t.Fatalf("section lacks its heading:\n%s", got)
	}
}

func TestReadRemoteProjectInstructionsFailuresStayReadable(t *testing.T) {
	manual := "hc exec --on box --cwd /srv/app cat AGENTS.md"
	tests := []struct {
		name string
		exec execCaller
		want string
	}{
		{
			name: "transport error",
			exec: &fakeProjectExec{err: errors.New("connection lost")},
			want: "connection lost",
		},
		{
			name: "timeout",
			exec: &fakeProjectExec{res: hc.ExecResult{TimedOut: true}},
			want: "timed out after 5s",
		},
		{
			name: "nonzero exit",
			exec: &fakeProjectExec{res: hc.ExecResult{
				Code:   exitCodePtr(2),
				Stderr: "chdir: no such directory",
			}},
			want: "chdir: no such directory",
		},
		{
			name: "no exit code",
			exec: &fakeProjectExec{res: hc.ExecResult{}},
			want: "ended without an exit code",
		},
		{
			name: "nil exec",
			exec: nil,
			want: "hc is not connected",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readRemoteProjectInstructions(context.Background(),
				tt.exec, Project{ID: "p1", Machine: "box", Path: "/srv/app"})
			if !strings.Contains(got, "Project instructions (read from box:/srv/app") {
				t.Fatalf("section lacks its heading:\n%s", got)
			}
			if !strings.Contains(got, tt.want) {
				t.Fatalf("section lacks %q:\n%s", tt.want, got)
			}
			if !strings.Contains(got, manual) {
				t.Fatalf("section lacks the manual reread command:\n%s", got)
			}
		})
	}
}

func TestReadRemoteProjectInstructionsMarksTruncation(t *testing.T) {
	exec := &fakeProjectExec{res: hc.ExecResult{
		Code:      exitCodePtr(0),
		Stdout:    "ABC",
		Truncated: true,
	}}
	got := readRemoteProjectInstructions(context.Background(), exec,
		Project{ID: "p1", Machine: "box", Path: "/srv/app"})
	if !strings.Contains(got, "ABC") {
		t.Fatalf("section lost the read content:\n%s", got)
	}
	if !strings.Contains(got, "Only the first 3 bytes are included") {
		t.Fatalf("section lacks the truncation note:\n%s", got)
	}
}

func TestReadRemoteProjectInstructionsCapsTheTotal(t *testing.T) {
	exec := &fakeProjectExec{res: hc.ExecResult{
		Code:   exitCodePtr(0),
		Stdout: strings.Repeat("Z", 70*1024),
	}}
	got := readRemoteProjectInstructions(context.Background(), exec,
		Project{ID: "p1", Machine: "box", Path: "/srv/app"})
	if n := strings.Count(got, "Z"); n != projectInstructionsMaxBytes {
		t.Fatalf("content Z's = %d, want %d", n, projectInstructionsMaxBytes)
	}
	if !strings.Contains(got, fmt.Sprintf("Only the first %d bytes are included", projectInstructionsMaxBytes)) {
		t.Fatalf("section lacks the truncation note:\n%s", got)
	}
}

func TestReadRemoteProjectInstructionsSkipsLocalProjects(t *testing.T) {
	exec := &fakeProjectExec{res: hc.ExecResult{Code: exitCodePtr(0), Stdout: "local"}}
	got := readRemoteProjectInstructions(context.Background(), exec,
		Project{ID: "p1", Path: "/local/app"})
	if got != "" {
		t.Fatalf("local project section = %q, want empty", got)
	}
	if exec.calls != 0 {
		t.Fatalf("calls = %d, a local project must not run machine.exec", exec.calls)
	}
}

// runProjectInstructionsScript runs the read script in dir with the local sh.
// The script is what a remote machine would execute; running it here keeps
// the file candidates, ordering and cut markers under test without hc.
func runProjectInstructionsScript(t *testing.T, dir string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the instruction script is POSIX shell")
	}
	sh, err := osexec.LookPath("sh")
	if err != nil {
		t.Skip("sh is not available")
	}
	cmd := osexec.Command(sh, "-c", projectInstructionsScript)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("script failed: %v", err)
	}
	return string(out)
}

func writeProjectInstructionFile(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProjectInstructionsScriptReadsCandidatesInOrder(t *testing.T) {
	dir := t.TempDir()
	writeProjectInstructionFile(t, dir, "AGENTS.md", "agents rule")
	writeProjectInstructionFile(t, dir, "CLAUDE.md", "claude rule")
	writeProjectInstructionFile(t, dir, ".claude/rules/b.md", "rule b")
	writeProjectInstructionFile(t, dir, ".claude/rules/a.md", "rule a")

	out := runProjectInstructionsScript(t, dir)

	headers := []string{
		"===== AGENTS.md =====",
		"===== CLAUDE.md =====",
		"===== .claude/rules/a.md =====",
		"===== .claude/rules/b.md =====",
	}
	last := -1
	for _, header := range headers {
		at := strings.Index(out, header)
		if at < 0 {
			t.Fatalf("output lacks %q:\n%s", header, out)
		}
		if at < last {
			t.Fatalf("%q is out of order:\n%s", header, out)
		}
		last = at
	}
	for _, want := range []string{"agents rule", "claude rule", "rule a", "rule b"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "CLAUDE.local.md") {
		t.Errorf("a missing candidate must not get a header:\n%s", out)
	}
}

func TestProjectInstructionsScriptCapsEachFile(t *testing.T) {
	dir := t.TempDir()
	writeProjectInstructionFile(t, dir, "AGENTS.md", strings.Repeat("a", 20000))

	out := runProjectInstructionsScript(t, dir)

	if !strings.Contains(out, "[truncated: AGENTS.md is 20000 bytes; first 16384 shown]") {
		t.Fatalf("output lacks the per-file truncation note:\n%s", out)
	}
}

func TestProjectInstructionsScriptCapsTheTotal(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 5; i++ {
		writeProjectInstructionFile(t, dir,
			fmt.Sprintf(".claude/rules/r%d.md", i), strings.Repeat("r", 20000))
	}

	out := runProjectInstructionsScript(t, dir)

	if len(out) > projectInstructionsMaxBytes {
		t.Fatalf("script wrote %d bytes, limit is %d", len(out), projectInstructionsMaxBytes)
	}
	if !strings.Contains(out, "output limit reached; remaining instruction files omitted") {
		t.Fatalf("output lacks the total-limit note:\n%s", out)
	}
	if strings.Contains(out, "===== .claude/rules/r4.md =====") {
		t.Fatalf("a file past the budget must be omitted:\n%s", out)
	}
}
