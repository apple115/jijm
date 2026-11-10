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

	"jijm/internal/claude"
	"jijm/internal/hc"
)

// srvAppMemoryDir is where Claude Code keeps the memory of /srv/app when
// the remote config directory is /home/dev/.claude.
const srvAppMemoryDir = "/home/dev/.claude/projects/-srv-app/memory"

// scriptedProjectStep is one machine.exec answer of a scriptedProjectExec.
type scriptedProjectStep struct {
	res hc.ExecResult
	err error
}

// scriptedProjectExec answers machine.exec calls in order, so a test can
// script the instruction read, the memory lookup and the memory read.
type scriptedProjectExec struct {
	calls []hc.ExecSpec
	steps []scriptedProjectStep
}

func (s *scriptedProjectExec) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	s.calls = append(s.calls, spec)
	i := len(s.calls) - 1
	if i >= len(s.steps) {
		return hc.ExecResult{Code: exitCodePtr(0)}, nil
	}
	return s.steps[i].res, s.steps[i].err
}

func memoryResolveResult(config, physical string) hc.ExecResult {
	return hc.ExecResult{
		Code:   exitCodePtr(0),
		Stdout: "JIJM_CONFIG=" + config + "\nJIJM_PHYSICAL=" + physical + "\n",
	}
}

func memoryReadResult(stdout string) hc.ExecResult {
	return hc.ExecResult{Code: exitCodePtr(0), Stdout: stdout}
}

func TestReadRemoteProjectMemoryResolvesAndReads(t *testing.T) {
	exec := &scriptedProjectExec{steps: []scriptedProjectStep{
		{res: memoryResolveResult("/home/dev/.claude", "/srv/app")},
		{res: memoryReadResult("===== MEMORY.md =====\nremember this\n")},
	}}
	p := Project{ID: "p1", Machine: "box", Path: "/srv/app"}

	got := readRemoteProjectMemory(context.Background(), exec, p)

	if len(exec.calls) != 2 {
		t.Fatalf("calls = %d, want a lookup and a read", len(exec.calls))
	}
	lookup, read := exec.calls[0], exec.calls[1]
	if lookup.On != "box" || lookup.Cwd != "/srv/app" || lookup.Timeout != projectMemoryTimeout {
		t.Fatalf("lookup spec = %+v, want On=box Cwd=/srv/app Timeout=%v",
			lookup, projectMemoryTimeout)
	}
	if lookup.Env != nil {
		t.Fatalf("lookup env = %v, want none", lookup.Env)
	}
	// The project path travels as cwd, never inside the shell line.
	if strings.Contains(lookup.Line, p.Path) {
		t.Fatalf("the project path leaked into the lookup line:\n%s", lookup.Line)
	}
	for _, want := range []string{"JIJM_CONFIG=", "CLAUDE_CONFIG_DIR", "JIJM_PHYSICAL=", "pwd -P"} {
		if !strings.Contains(lookup.Line, want) {
			t.Errorf("lookup line lacks %q:\n%s", want, lookup.Line)
		}
	}

	if read.On != "box" || read.Cwd != "/srv/app" || read.Timeout != projectMemoryTimeout {
		t.Fatalf("read spec = %+v, want On=box Cwd=/srv/app Timeout=%v",
			read, projectMemoryTimeout)
	}
	if got := read.Env["JIJM_PROJECT_MEMORY_DIR"]; got != srvAppMemoryDir {
		t.Fatalf("memory dir = %q, want %q", got, srvAppMemoryDir)
	}
	if strings.Contains(read.Line, srvAppMemoryDir) || strings.Contains(read.Line, p.Path) {
		t.Fatalf("the memory dir or project path leaked into the shell line:\n%s", read.Line)
	}
	for _, want := range []string{"MEMORY.md", "*.md", "16384", "65408"} {
		if !strings.Contains(read.Line, want) {
			t.Errorf("read script lacks %q:\n%s", want, read.Line)
		}
	}

	for _, want := range []string{
		"Project memory (read from box:" + srvAppMemoryDir +
			" on sidecar start; read-only snapshot):",
		"===== MEMORY.md =====",
		"remember this",
		"Memory updates in this chat go to the local project memory, not box; " +
			"use a worker on box to change its project memory.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("section lacks %q:\n%s", want, got)
		}
	}
}

func TestReadRemoteProjectMemoryUsesThePhysicalPath(t *testing.T) {
	exec := &scriptedProjectExec{steps: []scriptedProjectStep{
		{res: memoryResolveResult("/home/dev/.claude", "/srv/real")},
		{res: memoryReadResult("===== MEMORY.md =====\nreal note\n")},
	}}
	p := Project{ID: "p1", Machine: "box", Path: "/srv/link"}

	got := readRemoteProjectMemory(context.Background(), exec, p)

	if n := len(exec.calls); n != 2 {
		t.Fatalf("calls = %d, want 2", n)
	}
	want := "/home/dev/.claude/projects/-srv-real/memory"
	if dir := exec.calls[1].Env["JIJM_PROJECT_MEMORY_DIR"]; dir != want {
		t.Fatalf("memory dir = %q, want the pwd -P encoded %q", dir, want)
	}
	if strings.Contains(got, "-srv-link") {
		t.Fatalf("the symlink path was encoded instead of the physical path:\n%s", got)
	}
}

func TestReadRemoteProjectMemoryKeepsTheIndexFirst(t *testing.T) {
	exec := &scriptedProjectExec{steps: []scriptedProjectStep{
		{res: memoryResolveResult("/home/dev/.claude", "/srv/app")},
		{res: memoryReadResult("===== MEMORY.md =====\nindex note\n" +
			"===== alpha.md =====\nalpha note\n" +
			"===== zeta.md =====\nzeta note\n")},
	}}

	got := readRemoteProjectMemory(context.Background(), exec,
		Project{ID: "p1", Machine: "box", Path: "/srv/app"})

	last := -1
	for _, header := range []string{
		"===== MEMORY.md =====",
		"===== alpha.md =====",
		"===== zeta.md =====",
	} {
		at := strings.Index(got, header)
		if at < 0 {
			t.Fatalf("section lacks %q:\n%s", header, got)
		}
		if at < last {
			t.Fatalf("%q is out of order:\n%s", header, got)
		}
		last = at
	}
}

func TestReadRemoteProjectMemoryFailuresStayReadable(t *testing.T) {
	manual := "hc exec --on box --cwd " + srvAppMemoryDir + " cat MEMORY.md"
	resolved := scriptedProjectStep{res: memoryResolveResult("/home/dev/.claude", "/srv/app")}
	tests := []struct {
		name string
		exec execCaller
		want []string
	}{
		{
			name: "nil exec",
			exec: nil,
			want: []string{"Could not locate project memory on box: hc is not connected."},
		},
		{
			name: "lookup transport error",
			exec: &scriptedProjectExec{steps: []scriptedProjectStep{
				{err: errors.New("connection lost")},
			}},
			want: []string{"Could not locate project memory on box: connection lost."},
		},
		{
			name: "lookup timeout",
			exec: &scriptedProjectExec{steps: []scriptedProjectStep{
				{res: hc.ExecResult{TimedOut: true}},
			}},
			want: []string{"Could not locate project memory on box:", "timed out after 5s"},
		},
		{
			name: "lookup nonzero exit",
			exec: &scriptedProjectExec{steps: []scriptedProjectStep{
				{res: hc.ExecResult{Code: exitCodePtr(2), Stderr: "chdir: no such directory"}},
			}},
			want: []string{"chdir: no such directory"},
		},
		{
			name: "lookup empty answer",
			exec: &scriptedProjectExec{steps: []scriptedProjectStep{
				{res: hc.ExecResult{Code: exitCodePtr(0)}},
			}},
			want: []string{"did not report its Claude config directory or physical project path"},
		},
		{
			name: "directory missing",
			exec: &scriptedProjectExec{steps: []scriptedProjectStep{
				resolved,
				{res: hc.ExecResult{Code: exitCodePtr(3)}},
			}},
			want: []string{"No project memory found on box at " + srvAppMemoryDir + "."},
		},
		{
			name: "directory cannot be entered",
			exec: &scriptedProjectExec{steps: []scriptedProjectStep{
				resolved,
				{res: hc.ExecResult{Code: exitCodePtr(4)}},
			}},
			want: []string{"the memory directory could not be entered", manual},
		},
		{
			name: "read transport error",
			exec: &scriptedProjectExec{steps: []scriptedProjectStep{
				resolved,
				{err: errors.New("connection lost")},
			}},
			want: []string{"connection lost", manual},
		},
		{
			name: "read timeout",
			exec: &scriptedProjectExec{steps: []scriptedProjectStep{
				resolved,
				{res: hc.ExecResult{TimedOut: true}},
			}},
			want: []string{"timed out after 5s", manual},
		},
		{
			name: "read nonzero exit",
			exec: &scriptedProjectExec{steps: []scriptedProjectStep{
				resolved,
				{res: hc.ExecResult{Code: exitCodePtr(2), Stderr: "cat: permission denied"}},
			}},
			want: []string{"cat: permission denied", manual},
		},
		{
			name: "read without an exit code",
			exec: &scriptedProjectExec{steps: []scriptedProjectStep{
				resolved,
				{res: hc.ExecResult{}},
			}},
			want: []string{"the read ended without an exit code", manual},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readRemoteProjectMemory(context.Background(), tt.exec,
				Project{ID: "p1", Machine: "box", Path: "/srv/app"})
			if !strings.Contains(got, "Project memory (read from box") {
				t.Fatalf("section lacks its heading:\n%s", got)
			}
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Fatalf("section lacks %q:\n%s", want, got)
				}
			}
		})
	}
}

func TestReadRemoteProjectMemoryMarksTruncation(t *testing.T) {
	exec := &scriptedProjectExec{steps: []scriptedProjectStep{
		{res: memoryResolveResult("/home/dev/.claude", "/srv/app")},
		{res: hc.ExecResult{Code: exitCodePtr(0), Stdout: "ABC", Truncated: true}},
	}}
	got := readRemoteProjectMemory(context.Background(), exec,
		Project{ID: "p1", Machine: "box", Path: "/srv/app"})
	if !strings.Contains(got, "ABC") {
		t.Fatalf("section lost the read content:\n%s", got)
	}
	if !strings.Contains(got, "Only the first 3 bytes are included") {
		t.Fatalf("section lacks the truncation note:\n%s", got)
	}
}

func TestReadRemoteProjectMemoryCapsTheTotal(t *testing.T) {
	exec := &scriptedProjectExec{steps: []scriptedProjectStep{
		{res: memoryResolveResult("/home/dev/.claude", "/srv/app")},
		{res: hc.ExecResult{Code: exitCodePtr(0), Stdout: strings.Repeat("Z", 70*1024)}},
	}}
	got := readRemoteProjectMemory(context.Background(), exec,
		Project{ID: "p1", Machine: "box", Path: "/srv/app"})
	if n := strings.Count(got, "Z"); n != projectMemoryMaxBytes {
		t.Fatalf("content Z's = %d, want %d", n, projectMemoryMaxBytes)
	}
	if !strings.Contains(got, fmt.Sprintf("Only the first %d bytes are included", projectMemoryMaxBytes)) {
		t.Fatalf("section lacks the truncation note:\n%s", got)
	}
}

func TestReadRemoteProjectMemorySkipsLocalProjects(t *testing.T) {
	exec := &scriptedProjectExec{}
	got := readRemoteProjectMemory(context.Background(), exec,
		Project{ID: "p1", Path: "/local/app"})
	if got != "" {
		t.Fatalf("local project section = %q, want empty", got)
	}
	if len(exec.calls) != 0 {
		t.Fatalf("calls = %d, a local project must not run machine.exec", len(exec.calls))
	}
}

// projectMemoryScriptMemoryDir builds the memory directory Claude Code
// would use for /srv/app below a temporary config directory.
func projectMemoryScriptMemoryDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "projects", encodeProjectDir("/srv/app"), "memory")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeProjectMemoryFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// runProjectMemoryScript runs the read script in a local sh with
// JIJM_PROJECT_MEMORY_DIR set to dir. It returns stdout and the exit code.
func runProjectMemoryScript(t *testing.T, dir string) (string, int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the memory script is POSIX shell")
	}
	sh, err := osexec.LookPath("sh")
	if err != nil {
		t.Skip("sh is not available")
	}
	cmd := osexec.Command(sh, "-c", projectMemoryScript)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "JIJM_PROJECT_MEMORY_DIR="+dir)
	out, err := cmd.Output()
	if err == nil {
		return string(out), 0
	}
	var exitErr *osexec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("script failed: %v", err)
	}
	return string(out), exitErr.ExitCode()
}

func TestProjectMemoryScriptReadsTheIndexThenSortedFiles(t *testing.T) {
	dir := projectMemoryScriptMemoryDir(t)
	writeProjectMemoryFile(t, dir, "MEMORY.md", "index note")
	writeProjectMemoryFile(t, dir, "b.md", "b note")
	writeProjectMemoryFile(t, dir, "a.md", "a note")
	writeProjectMemoryFile(t, dir, "notes.txt", "not a memory file")

	out, code := runProjectMemoryScript(t, dir)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0:\n%s", code, out)
	}
	last := -1
	for _, header := range []string{
		"===== MEMORY.md =====",
		"===== a.md =====",
		"===== b.md =====",
	} {
		at := strings.Index(out, header)
		if at < 0 {
			t.Fatalf("output lacks %q:\n%s", header, out)
		}
		if at < last {
			t.Fatalf("%q is out of order:\n%s", header, out)
		}
		last = at
	}
	for _, want := range []string{"index note", "a note", "b note"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "notes.txt") || strings.Contains(out, "not a memory file") {
		t.Errorf("a non-.md file must not be read:\n%s", out)
	}
}

func TestProjectMemoryScriptCapsEachFile(t *testing.T) {
	dir := projectMemoryScriptMemoryDir(t)
	writeProjectMemoryFile(t, dir, "MEMORY.md", strings.Repeat("a", 20000))

	out, code := runProjectMemoryScript(t, dir)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0:\n%s", code, out)
	}
	if !strings.Contains(out, "[truncated: MEMORY.md is 20000 bytes; first 16384 shown]") {
		t.Fatalf("output lacks the per-file truncation note:\n%s", out)
	}
}

func TestProjectMemoryScriptCapsTheTotal(t *testing.T) {
	dir := projectMemoryScriptMemoryDir(t)
	for i := 0; i < 5; i++ {
		writeProjectMemoryFile(t, dir,
			fmt.Sprintf("m%d.md", i), strings.Repeat("m", 20000))
	}

	out, code := runProjectMemoryScript(t, dir)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0:\n%s", code, out)
	}
	if len(out) > projectMemoryMaxBytes {
		t.Fatalf("script wrote %d bytes, limit is %d", len(out), projectMemoryMaxBytes)
	}
	if !strings.Contains(out, "output limit reached; remaining memory files omitted") {
		t.Fatalf("output lacks the total-limit note:\n%s", out)
	}
	if strings.Contains(out, "===== m4.md =====") {
		t.Fatalf("a file past the budget must be omitted:\n%s", out)
	}
}

func TestProjectMemoryScriptReportsAMissingDirectory(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent")
	out, code := runProjectMemoryScript(t, missing)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3; output:\n%s", code, out)
	}
	if strings.TrimSpace(out) != "" {
		t.Fatalf("a missing directory must write nothing, got:\n%s", out)
	}
}

func TestProjectMemoryScriptReportsAnUnreadableDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the memory script is POSIX shell")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can enter a mode-000 directory")
	}
	dir := projectMemoryScriptMemoryDir(t)
	writeProjectMemoryFile(t, dir, "MEMORY.md", "index note")
	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	out, code := runProjectMemoryScript(t, dir)

	if code != 4 {
		t.Fatalf("exit code = %d, want 4; output:\n%s", code, out)
	}
	if strings.Contains(out, "index note") {
		t.Fatalf("an unreadable directory leaked content:\n%s", out)
	}
}

func TestStartChatOrchestratorAddsRemoteProjectMemory(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	exec := &scriptedProjectExec{steps: []scriptedProjectStep{
		{res: hc.ExecResult{Code: exitCodePtr(0),
			Stdout: "===== AGENTS.md =====\nremote rule\n"}},
		{res: memoryResolveResult("/home/dev/.claude", "/srv/app")},
		{res: memoryReadResult("===== MEMORY.md =====\nremember me\n")},
	}}
	a := New("")
	a.runCtx = context.Background()
	a.cwd = "/local/work"
	a.execOverride = exec
	a.projects = []Project{{ID: "p1", Name: "app", Machine: "box", Path: "/srv/app"}}
	c := newChatState("chat 1", "p1")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.startChatOrchestrator(c)
	opts := waitOptions(t, started)

	if len(exec.calls) != 3 {
		t.Fatalf("exec calls = %d, want instructions, memory lookup and memory read",
			len(exec.calls))
	}
	if exec.calls[0].Line != projectInstructionsScript {
		t.Fatal("the first read is not the instruction read")
	}
	if exec.calls[1].Line != projectMemoryResolveLine {
		t.Fatal("the second read is not the memory lookup")
	}
	if exec.calls[2].Line != projectMemoryScript {
		t.Fatal("the third read is not the memory read")
	}
	if exec.calls[2].Env["JIJM_PROJECT_MEMORY_DIR"] != srvAppMemoryDir {
		t.Fatalf("memory env = %v", exec.calls[2].Env)
	}
	if opts.Cwd != "/local/work" {
		t.Fatalf("remote project cwd %q, want the local /local/work", opts.Cwd)
	}
	for _, want := range []string{"remote rule", "remember me"} {
		if !strings.Contains(opts.SystemPrompt, want) {
			t.Fatalf("prompt lost %q:\n%s", want, opts.SystemPrompt)
		}
	}

	projectAt := strings.Index(opts.SystemPrompt, "Project cwd: /srv/app")
	instructionsAt := strings.Index(opts.SystemPrompt,
		"Project instructions (read from box:/srv/app")
	memoryAt := strings.Index(opts.SystemPrompt,
		"Project memory (read from box:"+srvAppMemoryDir)
	chatAt := strings.Index(opts.SystemPrompt, "Active chat: chat 1")
	if projectAt < 0 || instructionsAt < 0 || memoryAt < 0 || chatAt < 0 {
		t.Fatalf("prompt sections are missing (project=%d instructions=%d memory=%d chat=%d):\n%s",
			projectAt, instructionsAt, memoryAt, chatAt, opts.SystemPrompt)
	}
	if !(projectAt < instructionsAt && instructionsAt < memoryAt && memoryAt < chatAt) {
		t.Fatalf("sections are out of order (project=%d instructions=%d memory=%d chat=%d):\n%s",
			projectAt, instructionsAt, memoryAt, chatAt, opts.SystemPrompt)
	}
}

func TestStartChatOrchestratorStartsDespiteAMemoryReadFailure(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	exec := &scriptedProjectExec{steps: []scriptedProjectStep{
		{res: hc.ExecResult{Code: exitCodePtr(0),
			Stdout: "===== AGENTS.md =====\nremote rule\n"}},
		{res: memoryResolveResult("/home/dev/.claude", "/srv/app")},
		{res: hc.ExecResult{Code: exitCodePtr(2), Stderr: "cat: permission denied"}},
	}}
	a := New("")
	a.runCtx = context.Background()
	a.cwd = "/local/work"
	a.execOverride = exec
	a.projects = []Project{{ID: "p1", Name: "app", Machine: "box", Path: "/srv/app"}}
	c := newChatState("chat 1", "p1")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.startChatOrchestrator(c)
	opts := waitOptions(t, started)

	if !strings.Contains(opts.SystemPrompt, "Could not read project memory from box:"+srvAppMemoryDir) ||
		!strings.Contains(opts.SystemPrompt, "cat: permission denied") {
		t.Fatalf("prompt lacks the readable read-failure note:\n%s", opts.SystemPrompt)
	}
	if !strings.Contains(opts.SystemPrompt, "Active chat: chat 1") {
		t.Fatalf("prompt lost the chat scope after the failed read:\n%s", opts.SystemPrompt)
	}
}

func TestStartChatOrchestratorDoesNotReadLocalProjectMemory(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	exec := &scriptedProjectExec{}
	a := New("")
	a.runCtx = context.Background()
	a.cwd = "/local/work"
	a.execOverride = exec
	a.projects = []Project{{ID: "p1", Name: "app", Path: "/local/app"}}
	c := newChatState("chat 1", "p1")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.startChatOrchestrator(c)
	opts := waitOptions(t, started)

	if len(exec.calls) != 0 {
		t.Fatalf("calls = %d, a local project must not run machine.exec", len(exec.calls))
	}
	if strings.Contains(opts.SystemPrompt, "Project memory (read from") {
		t.Fatalf("a local project got a remote memory section:\n%s", opts.SystemPrompt)
	}
	if opts.Cwd != "/local/app" {
		t.Fatalf("local project cwd %q, want /local/app", opts.Cwd)
	}
}
