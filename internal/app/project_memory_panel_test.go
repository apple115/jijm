package app

import (
	"context"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// fakeProjectMemoryRPC answers the panel's machine.exec calls by line, so
// a test can script the lookup, the listing and each document read without
// a connection. A mutex keeps a background reply and the test's own reads
// race-free.
type fakeProjectMemoryRPC struct {
	mu      sync.Mutex
	calls   []hc.ExecSpec
	resolve hc.ExecResult
	list    hc.ExecResult
	read    func(name string) hc.ExecResult
	err     error
}

func (f *fakeProjectMemoryRPC) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, spec)
	resolve, list, read, err := f.resolve, f.list, f.read, f.err
	f.mu.Unlock()
	if err != nil {
		return hc.ExecResult{}, err
	}
	switch spec.Line {
	case projectMemoryResolveLine:
		return resolve, nil
	case projectMemoryListScript:
		return list, nil
	case projectMemoryReadScript:
		if read != nil {
			return read(spec.Env["JIJM_PROJECT_MEMORY_FILE"]), nil
		}
		return okExec("JIJM_SIZE=0\n"), nil
	}
	return hc.ExecResult{}, errors.New("unexpected machine.exec line")
}

func (f *fakeProjectMemoryRPC) setList(result hc.ExecResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list = result
}

func (f *fakeProjectMemoryRPC) setRead(read func(name string) hc.ExecResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.read = read
}

func (f *fakeProjectMemoryRPC) specs() []hc.ExecSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]hc.ExecSpec(nil), f.calls...)
}

// projectMemoryFixture opens the Memory tab on p1. The inspector starts at
// its narrow default width, so the panel lands on the default document.
func projectMemoryFixture(t *testing.T, fake *fakeProjectMemoryRPC) (*App, *ui.Tester, chan func()) {
	t.Helper()
	a := New("")
	a.projects = []Project{
		{ID: "p1", Name: "one", Machine: "box", Path: "/srv/app"},
		{ID: "p2", Name: "two", Path: "/local/app"},
	}
	a.projectsLoaded = true
	a.selectedProjectID = "p1"
	a.projectMemory.rpc = fake
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	return a, tt, posted
}

// waitProjectMemory applies the panel's callback and fails when the read
// never finishes.
func waitProjectMemory(t *testing.T, a *App, posted chan func()) {
	t.Helper()
	for i := 0; i < 4; i++ {
		select {
		case fn := <-posted:
			fn()
			if !a.projectMemory.busy && !a.projectMemory.loading {
				return
			}
		case <-time.After(3 * time.Second):
			t.Fatal("project memory read never reported back")
		}
	}
	t.Fatal("project memory is still loading after four callbacks")
}

func TestFetchProjectMemoryResolvesListsAndReadsIndex(t *testing.T) {
	fake := &fakeProjectMemoryRPC{
		resolve: memoryResolveResult("/home/dev/.claude", "/srv/app"),
		list:    okExec("a.md\t5\nMEMORY.md\t13\nb.md\t7\n"),
		read: func(name string) hc.ExecResult {
			if name != "MEMORY.md" {
				t.Fatalf("default read = %q, want MEMORY.md", name)
			}
			return okExec("JIJM_SIZE=13\nremember this")
		},
	}
	target := projectMemoryTarget{key: "project:p1", on: "box", path: "/srv/app"}

	data := fetchProjectMemory(context.Background(), fake,
		projectMemoryRequest{target: target, full: true})

	if data.err != "" {
		t.Fatalf("err = %q", data.err)
	}
	if data.dir != srvAppMemoryDir {
		t.Fatalf("dir = %q, want %q", data.dir, srvAppMemoryDir)
	}
	if data.empty {
		t.Fatal("a populated directory is not empty")
	}
	want := []projectMemoryEntry{
		{name: "MEMORY.md", size: 13},
		{name: "a.md", size: 5},
		{name: "b.md", size: 7},
	}
	if len(data.entries) != len(want) {
		t.Fatalf("entries = %+v", data.entries)
	}
	for i := range want {
		if data.entries[i] != want[i] {
			t.Fatalf("entry %d = %+v, want %+v", i, data.entries[i], want[i])
		}
	}
	if data.file != "MEMORY.md" || data.text != "remember this" || data.truncated {
		t.Fatalf("document = %+v", data)
	}

	specs := fake.specs()
	if len(specs) != 3 {
		t.Fatalf("exec calls = %d, want lookup, list and read", len(specs))
	}
	if specs[0].Line != projectMemoryResolveLine || specs[0].Env != nil {
		t.Fatalf("lookup spec = %+v", specs[0])
	}
	for _, spec := range specs {
		if spec.On != "box" || spec.Cwd != "/srv/app" || spec.Timeout != projectMemoryTimeout {
			t.Fatalf("spec = %+v", spec)
		}
		if strings.Contains(spec.Line, "/srv/app") || strings.Contains(spec.Line, srvAppMemoryDir) {
			t.Fatalf("the project or memory path leaked into the shell line:\n%s", spec.Line)
		}
	}
	if specs[1].Env["JIJM_PROJECT_MEMORY_DIR"] != srvAppMemoryDir {
		t.Fatalf("list env = %v", specs[1].Env)
	}
	if specs[2].Env["JIJM_PROJECT_MEMORY_FILE"] != "MEMORY.md" {
		t.Fatalf("read env = %v", specs[2].Env)
	}
}

func TestFetchProjectMemoryRejectsANameWithASeparator(t *testing.T) {
	fake := &fakeProjectMemoryRPC{}
	data := fetchProjectMemory(context.Background(), fake, projectMemoryRequest{
		target: projectMemoryTarget{key: "project:p1", on: "box", path: "/srv/app"},
		dir:    srvAppMemoryDir,
		file:   "../secret.md",
	})

	if !strings.Contains(data.err, "文件名无效") {
		t.Fatalf("err = %q", data.err)
	}
	if len(fake.specs()) != 0 {
		t.Fatalf("a refused name still reached the machine: %+v", fake.specs())
	}
}

// runProjectMemoryPanelScript runs one POSIX script locally with env
// appended to this process's environment.
func runProjectMemoryPanelScript(t *testing.T, script string, env map[string]string) (string, int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the project memory scripts are POSIX shell")
	}
	sh, err := osexec.LookPath("sh")
	if err != nil {
		t.Skip("sh is not available")
	}
	cmd := osexec.Command(sh, "-c", script)
	cmd.Dir = t.TempDir()
	cmd.Env = os.Environ()
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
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

func TestProjectMemoryListScriptPutsTheIndexFirst(t *testing.T) {
	dir := projectMemoryScriptMemoryDir(t)
	writeProjectMemoryFile(t, dir, "MEMORY.md", "index")
	writeProjectMemoryFile(t, dir, "b.md", "bb")
	writeProjectMemoryFile(t, dir, "a.md", "a")
	writeProjectMemoryFile(t, dir, "notes.txt", "not memory")

	out, code := runProjectMemoryPanelScript(t, projectMemoryListScript,
		map[string]string{"JIJM_PROJECT_MEMORY_DIR": dir})

	if code != 0 {
		t.Fatalf("exit code = %d:\n%s", code, out)
	}
	entries := parseProjectMemoryEntries(out)
	if len(entries) != 3 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].name != "MEMORY.md" || entries[1].name != "a.md" || entries[2].name != "b.md" {
		t.Fatalf("order = %+v", entries)
	}
	if entries[0].size != int64(len("index")) || entries[1].size != 1 {
		t.Fatalf("sizes = %+v", entries)
	}
	if strings.Contains(out, "notes.txt") {
		t.Fatalf("a non-.md file was listed:\n%s", out)
	}
}

func TestProjectMemoryScriptsReportStateAndRefuseTraversal(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent")
	if _, code := runProjectMemoryPanelScript(t, projectMemoryListScript,
		map[string]string{"JIJM_PROJECT_MEMORY_DIR": missing}); code != 3 {
		t.Fatalf("missing directory exit = %d, want 3", code)
	}

	dir := projectMemoryScriptMemoryDir(t)
	writeProjectMemoryFile(t, dir, "MEMORY.md", "index")
	env := map[string]string{"JIJM_PROJECT_MEMORY_DIR": dir, "JIJM_PROJECT_MEMORY_FILE": "../outside.md"}
	out, code := runProjectMemoryPanelScript(t, projectMemoryReadScript, env)
	if code != 5 {
		t.Fatalf("traversal exit = %d, want 5:\n%s", code, out)
	}
	if strings.TrimSpace(out) != "" {
		t.Fatalf("a refused name wrote content:\n%s", out)
	}

	out, code = runProjectMemoryPanelScript(t, projectMemoryReadScript,
		map[string]string{"JIJM_PROJECT_MEMORY_DIR": dir, "JIJM_PROJECT_MEMORY_FILE": "MEMORY.md"})
	if code != 0 {
		t.Fatalf("read exit = %d:\n%s", code, out)
	}
	size, text := parseProjectMemoryDocument(out)
	if size != int64(len("index")) || text != "index" {
		t.Fatalf("document = %d %q", size, text)
	}
}

func TestFetchProjectMemoryTruncatesALargeDocument(t *testing.T) {
	fake := &fakeProjectMemoryRPC{
		resolve: memoryResolveResult("/home/dev/.claude", "/srv/app"),
		list:    okExec("MEMORY.md\t70000\n"),
		read: func(string) hc.ExecResult {
			return okExec("JIJM_SIZE=70000\n" + strings.Repeat("x", 70000))
		},
	}
	data := fetchProjectMemory(context.Background(), fake, projectMemoryRequest{
		target: projectMemoryTarget{key: "project:p1", on: "box", path: "/srv/app"},
		full:   true,
	})

	if !data.truncated || data.size != 70000 {
		t.Fatalf("data = %+v", data)
	}
	if len(data.text) > projectMemoryPanelMaxFileBytes+128 {
		t.Fatalf("text = %d bytes, the cap is %d", len(data.text), projectMemoryPanelMaxFileBytes)
	}
	if !strings.HasSuffix(data.text, "仅显示前 64 KiB]") {
		t.Fatalf("a cut must be annotated at the end: %q", data.text[len(data.text)-80:])
	}
}

func TestProjectMemoryPanelEmptyDirectoryHasAnEmptyState(t *testing.T) {
	fake := &fakeProjectMemoryRPC{
		resolve: memoryResolveResult("/home/dev/.claude", "/srv/app"),
		list:    hc.ExecResult{Code: exitCodePtr(3)},
	}
	a, tt, posted := projectMemoryFixture(t, fake)
	tt.Key(ui.Cmd, ui.Key7)
	if a.inspector.tab != inspectorMemory {
		t.Fatalf("Cmd+7 tab = %v", a.inspector.tab)
	}
	waitProjectMemory(t, a, posted)
	tt.Frame()

	if !a.projectMemory.data.empty {
		t.Fatalf("data = %+v", a.projectMemory.data)
	}
	if !tt.HasText("项目记忆") || !tt.HasText("这个项目还没有记忆") {
		t.Fatalf("empty state is missing: %q", tt.Texts())
	}
	if info, ok := tt.Access("project memory header"); !ok || !strings.Contains(info.Description, "box:"+srvAppMemoryDir) {
		t.Fatalf("the header lost the machine and directory: %+v %q", info, tt.Texts())
	}
}

func TestProjectMemoryPanelShowsTheIndexByDefault(t *testing.T) {
	fake := &fakeProjectMemoryRPC{
		resolve: memoryResolveResult("/home/dev/.claude", "/srv/app"),
		list:    okExec("a.md\t5\nMEMORY.md\t13\n"),
		read: func(name string) hc.ExecResult {
			if name == "a.md" {
				return okExec("JIJM_SIZE=5\nalpha")
			}
			return okExec("JIJM_SIZE=13\nremember this")
		},
	}
	a, tt, posted := projectMemoryFixture(t, fake)
	tt.Key(ui.Cmd, ui.Key7)
	waitProjectMemory(t, a, posted)
	tt.Frame()

	if a.projectMemory.selected != "MEMORY.md" || a.projectMemory.data.file != "MEMORY.md" {
		t.Fatalf("default choice = %q / %q", a.projectMemory.selected, a.projectMemory.data.file)
	}
	info, ok := tt.Access("project memory text")
	if !ok || !strings.Contains(info.Value, "remember this") {
		t.Fatalf("the index body is not shown: %+v %q", info, tt.Texts())
	}

	// The narrow page lists the files after Back and opens another one.
	if err := tt.Click("memory back"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("MEMORY.md") || !tt.HasText("a.md") {
		t.Fatalf("the file list is missing: %q", tt.Texts())
	}
	if err := tt.Click("memory file a.md"); err != nil {
		t.Fatal(err)
	}
	waitProjectMemory(t, a, posted)
	tt.Frame()
	info, ok = tt.Access("project memory text")
	if !ok || !strings.Contains(info.Value, "alpha") {
		t.Fatalf("the chosen file is not shown: %+v %q", info, tt.Texts())
	}
	specs := fake.specs()
	last := specs[len(specs)-1]
	if last.Line != projectMemoryReadScript || last.Env["JIJM_PROJECT_MEMORY_FILE"] != "a.md" {
		t.Fatalf("read spec = %+v", last)
	}
}

func TestProjectMemoryPanelWideShowsListAndDocument(t *testing.T) {
	fake := &fakeProjectMemoryRPC{
		resolve: memoryResolveResult("/home/dev/.claude", "/srv/app"),
		list:    okExec("a.md\t5\nMEMORY.md\t13\n"),
		read: func(string) hc.ExecResult {
			return okExec("JIJM_SIZE=13\nremember this")
		},
	}
	a, tt, posted := projectMemoryFixture(t, fake)
	tt.Key(ui.Cmd, ui.Key7)
	waitProjectMemory(t, a, posted)
	tt.Frame()

	// The card shows one page at a time: the selected file's document, with
	// Back leading to the list of pages.
	if !tt.HasText("2 文件") {
		t.Fatalf("the file count is missing: %q", tt.Texts())
	}
	info, ok := tt.Access("project memory text")
	if !ok || !strings.Contains(info.Value, "remember this") {
		t.Fatalf("the document is missing: %+v", info)
	}
	if err := tt.Click("memory back"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("MEMORY.md") || !tt.HasText("a.md") {
		t.Fatalf("the page list is missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("memory file a.md"); !ok {
		t.Fatalf("a row is not clickable: %q", tt.Texts())
	}
}

func TestProjectMemoryPanelFailureOffersRetry(t *testing.T) {
	fake := &fakeProjectMemoryRPC{
		resolve: memoryResolveResult("/home/dev/.claude", "/srv/app"),
		list:    hc.ExecResult{Code: exitCodePtr(2), Stderr: "permission denied"},
	}
	a, tt, posted := projectMemoryFixture(t, fake)
	tt.Key(ui.Cmd, ui.Key7)
	waitProjectMemory(t, a, posted)
	tt.Frame()

	if !tt.HasText("permission denied") {
		t.Fatalf("the failure is not shown: %q", tt.Texts())
	}
	if _, ok := tt.Find("retry project memory"); !ok {
		t.Fatalf("the failure has no retry: %q", tt.Texts())
	}

	fake.setList(okExec("MEMORY.md\t13\n"))
	fake.setRead(func(string) hc.ExecResult {
		return okExec("JIJM_SIZE=13\nremember this")
	})
	if err := tt.Click("retry project memory"); err != nil {
		t.Fatal(err)
	}
	waitProjectMemory(t, a, posted)
	tt.Frame()
	info, ok := tt.Access("project memory text")
	if !ok || !strings.Contains(info.Value, "remember this") {
		t.Fatalf("retry did not load the document: %+v %q", info, tt.Texts())
	}
}

func TestProjectMemoryPanelFollowsTheSelectedProject(t *testing.T) {
	fake := &fakeProjectMemoryRPC{
		resolve: memoryResolveResult("/home/dev/.claude", "/srv/app"),
		list:    okExec("MEMORY.md\t13\n"),
		read: func(string) hc.ExecResult {
			return okExec("JIJM_SIZE=13\nremember this")
		},
	}
	a, tt, posted := projectMemoryFixture(t, fake)
	tt.Key(ui.Cmd, ui.Key7)
	waitProjectMemory(t, a, posted)
	tt.Frame()
	before := len(fake.specs())

	// The same target must not be read again.
	a.syncProjectMemoryPanel()
	if got := len(fake.specs()); got != before {
		t.Fatalf("an unchanged target reread: %d calls, want %d", got, before)
	}

	fake.mu.Lock()
	fake.resolve = memoryResolveResult("/Users/app/.claude", "/local/app")
	fake.list = okExec("MEMORY.md\t10\n")
	fake.read = func(string) hc.ExecResult { return okExec("JIJM_SIZE=10\nlocal note") }
	fake.mu.Unlock()

	a.selectedProjectID = "p2"
	a.syncProjectMemoryPanel()
	waitProjectMemory(t, a, posted)
	tt.Frame()

	if a.projectMemory.target.key != "project:p2" || a.projectMemory.data.file != "MEMORY.md" {
		t.Fatalf("p2 state = %+v", a.projectMemory)
	}
	specs := fake.specs()
	lookup := specs[len(specs)-3]
	read := specs[len(specs)-1]
	if lookup.On != "" || lookup.Cwd != "/local/app" || read.On != "" || read.Cwd != "/local/app" {
		t.Fatalf("p2 specs = %+v", specs[before:])
	}
	if info, ok := tt.Access("project memory header"); !ok ||
		!strings.Contains(info.Description, "local:/Users/app/.claude/projects/-local-app/memory") {
		t.Fatalf("the local machine is not named local: %+v %q", info, tt.Texts())
	}
	info, ok := tt.Access("project memory text")
	if !ok || !strings.Contains(info.Value, "local note") {
		t.Fatalf("p2 document = %+v %q", info, tt.Texts())
	}
}

func TestProjectMemoryPanelRefusesASeparatorBeforeTheMachine(t *testing.T) {
	fake := &fakeProjectMemoryRPC{
		resolve: memoryResolveResult("/home/dev/.claude", "/srv/app"),
		list:    okExec("MEMORY.md\t13\n"),
		read:    func(string) hc.ExecResult { return okExec("JIJM_SIZE=13\nremember this") },
	}
	a, tt, posted := projectMemoryFixture(t, fake)
	tt.Key(ui.Cmd, ui.Key7)
	waitProjectMemory(t, a, posted)
	before := len(fake.specs())

	a.openProjectMemoryFile("../../secret.md")
	if !strings.Contains(a.projectMemory.data.err, "文件名无效") {
		t.Fatalf("data = %+v", a.projectMemory.data)
	}
	if got := len(fake.specs()); got != before {
		t.Fatalf("a refused name reached the machine: %d calls", got)
	}
	tt.Frame()
	if !tt.HasText("文件名无效") {
		t.Fatalf("the refusal is not shown: %q", tt.Texts())
	}
}

// The Memory tab belongs to the project, so an explicit project change
// keeps the column open on it, as Git and Files do.
func TestFollowProjectPanelKeepsMemoryOpen(t *testing.T) {
	a := New("")
	a.followProjectPanel(true, inspectorMemory)
	if !a.git.open || a.inspector.tab != inspectorMemory {
		t.Fatalf("open=%v tab=%v", a.git.open, a.inspector.tab)
	}
	a.git.open = false
	a.followProjectPanel(false, inspectorMemory)
	if a.git.open {
		t.Fatal("a closed column must stay closed")
	}
}

// A new chat in the same project inherits an open Memory column, as it
// inherits Git and Files; another project's chat starts closed.
func TestApplyChatPanelInheritsMemoryWithinOneProject(t *testing.T) {
	a := New("")
	prev := newChatState("one", "p1")
	next := newChatState("two", "p1")
	a.git.open, a.inspector.tab = true, inspectorMemory
	a.applyChatPanel(next, prev)
	if !a.git.open || a.inspector.tab != inspectorMemory {
		t.Fatalf("same project: open=%v tab=%v", a.git.open, a.inspector.tab)
	}

	a.git.open, a.inspector.tab = true, inspectorMemory
	other := newChatState("other", "p2")
	a.applyChatPanel(other, prev)
	if a.git.open {
		t.Fatal("another project's chat inherited the column")
	}
}

func TestProjectMemoryPanelShowsTheErrorMessageOnAReadFailure(t *testing.T) {
	fake := &fakeProjectMemoryRPC{
		resolve: memoryResolveResult("/home/dev/.claude", "/srv/app"),
		list:    okExec("MEMORY.md\t13\n"),
		read: func(string) hc.ExecResult {
			return hc.ExecResult{Code: exitCodePtr(6)}
		},
	}
	a, tt, posted := projectMemoryFixture(t, fake)
	tt.Key(ui.Cmd, ui.Key7)
	waitProjectMemory(t, a, posted)
	tt.Frame()

	if !tt.HasText("记忆文件不存在") {
		t.Fatalf("the read failure is not shown: %q", tt.Texts())
	}
	// The listing still stands behind Back, so another file remains
	// reachable.
	if err := tt.Click("memory back"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("memory file MEMORY.md"); !ok {
		t.Fatalf("the list was lost with the failed read: %q", tt.Texts())
	}
}

func TestProjectMemoryCardsReadTheIndexAndNothingElse(t *testing.T) {
	cards, ok := projectMemoryCards("# Memory\n\n- [jijm icon UI](jijm-icon-ui.md) — neutral presentation, functional icons\n- [Review priority](review.md) - clarity first\n")
	if !ok || len(cards) != 2 {
		t.Fatalf("cards = %+v ok=%v", cards, ok)
	}
	if cards[0].title != "jijm icon UI" || cards[0].body != "neutral presentation, functional icons" ||
		cards[1].title != "Review priority" || cards[1].body != "clarity first" {
		t.Fatalf("cards = %+v", cards)
	}
	for _, plain := range []string{"remember this", "- one loose bullet", "- [name](file.md) no dash here"} {
		if _, ok := projectMemoryCards(plain); ok {
			t.Fatalf("%q was read as an index", plain)
		}
	}
}

func TestProjectMemoryPanelDrawsIndexCardsInWide(t *testing.T) {
	index := "# Memory\n\n- [jijm icon UI](jijm-icon-ui.md) — neutral presentation, functional icons\n- [Review priority](review.md) — clarity first\n"
	fake := &fakeProjectMemoryRPC{
		resolve: memoryResolveResult("/home/dev/.claude", "/srv/app"),
		list:    okExec("MEMORY.md\t120\n"),
		read:    func(string) hc.ExecResult { return okExec("JIJM_SIZE=120\n" + index) },
	}
	a, tt, posted := projectMemoryFixture(t, fake)
	tt.Key(ui.Cmd, ui.Key7)
	waitProjectMemory(t, a, posted)
	tt.Frame()

	if _, ok := tt.Find("memory card 0"); !ok {
		t.Fatalf("the index did not become cards: %q", tt.Texts())
	}
	if !tt.HasText("jijm icon UI") || !tt.HasText("neutral presentation, functional icons") {
		t.Fatalf("card text missing: %q", tt.Texts())
	}
	if _, ok := tt.Access("project memory text"); ok {
		t.Fatal("an index file still drew the raw text area")
	}
}
