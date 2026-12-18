package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/git"
)

func TestChatWorkspacePickerChoosesRepoWorktreeAndBranchWorktree(t *testing.T) {
	a, tt, chat := composerChatFixture(t)
	chat.meta.RepoPath = "/code/jijm/repo-a"
	chat.meta.SessionID = "old-session"
	a.git.repositories = gitRepositories{
		base:     gitRequest{runID: "project:p1", cwd: "/code/jijm"},
		paths:    []string{"/code/jijm/repo-a", "/code/jijm/repo-b"},
		selected: "/code/jijm/repo-a",
	}
	a.git.req = gitRequest{runID: "project:p1", cwd: "/code/jijm/repo-a", repo: "/code/jijm/repo-a"}
	a.git.data = gitData{
		Status:   git.Status{Branch: "main"},
		Branches: []git.Branch{{Name: "main", Current: true}, {Name: "feat"}},
		Worktrees: []git.Worktree{
			{Path: "/code/jijm/repo-a", Branch: "main", Main: true},
			{Path: "/code/jijm/repo-a-wt", Branch: "feat"},
		},
	}
	seed := func(repo string) {
		t.Helper()
		a.git.req = gitRequest{runID: "project:p1", cwd: repo, repo: repo}
		a.git.loading = false
		a.git.repositories.selected = repo
		a.git.data = gitData{
			Status:   git.Status{Branch: "main"},
			Branches: []git.Branch{{Name: "main", Current: true}, {Name: "feat"}},
			Worktrees: []git.Worktree{
				{Path: "/code/jijm/repo-a", Branch: "main", Main: true},
				{Path: "/code/jijm/repo-a-wt", Branch: "feat"},
			},
		}
		a.publishUI()
		tt.Frame()
	}
	a.publishUI()
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %s: %v; texts %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	mustFind := func(label string) {
		t.Helper()
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("missing %s; texts %q", label, tt.Texts())
		}
	}
	mustNotFind := func(label string) {
		t.Helper()
		if _, ok := tt.Find(label); ok {
			t.Fatalf("%s should be hidden", label)
		}
	}

	// The chip names the chat's workspace and opens the picker.
	mustFind("chat workspace chip")
	if !tt.HasText("repo-a / main") {
		t.Fatalf("chip lacks workspace/branch summary: %q", tt.Texts())
	}
	click("chat workspace trigger")
	mustFind("chat workspace picker")
	mustFind("workspace repo pill")
	mustFind("workspace worktree pill")
	mustFind("workspace branch main")
	mustFind("workspace branch feat")
	click("workspace new branch")
	mustFind("workspace new branch input")
	click("workspace repo pill")
	mustFind("workspace repo root")
	mustFind("workspace repo /code/jijm/repo-b")

	// Picking another repo updates the chat and starts a fresh session.
	click("workspace repo /code/jijm/repo-b")
	if chat.meta.RepoPath != "/code/jijm/repo-b" || chat.meta.WorktreePath != "" || chat.meta.SessionID != "" {
		t.Fatalf("repo pick = %q / %q session %q", chat.meta.RepoPath, chat.meta.WorktreePath, chat.meta.SessionID)
	}
	mustNotFind("chat workspace picker")

	// Back on repo-a, picking a linked worktree stores both the main
	// repository and the worktree.
	seed("/code/jijm/repo-b")
	click("chat workspace trigger")
	click("workspace repo pill")
	click("workspace repo /code/jijm/repo-a")
	chat.meta.SessionID = "another-session"
	seed("/code/jijm/repo-a")
	click("chat workspace trigger")
	click("workspace worktree pill")
	mustFind("workspace worktree /code/jijm/repo-a")
	mustFind("workspace worktree /code/jijm/repo-a-wt")
	click("workspace worktree /code/jijm/repo-a-wt")
	if chat.meta.RepoPath != "/code/jijm/repo-a" || chat.meta.WorktreePath != "/code/jijm/repo-a-wt" || chat.meta.SessionID != "" {
		t.Fatalf("worktree pick = %q / %q session %q", chat.meta.RepoPath, chat.meta.WorktreePath, chat.meta.SessionID)
	}
	if !tt.HasText("看板在左边，修登录还在跑。") || tt.HasText("repo-a · repo-a-wt") {
		t.Fatalf("sidebar row should keep its message preview: %q", tt.Texts())
	}

	// Back to the main worktree, then a branch checked out in another
	// worktree moves the chat there without asking git to switch it.
	seed("/code/jijm/repo-a-wt")
	click("chat workspace trigger")
	click("workspace repo pill")
	click("workspace repo /code/jijm/repo-a")
	if chat.meta.WorktreePath != "" {
		t.Fatalf("main worktree left %q", chat.meta.WorktreePath)
	}
	seed("/code/jijm/repo-a")
	click("chat workspace trigger")
	click("workspace branch feat")
	if chat.meta.WorktreePath != "/code/jijm/repo-a-wt" || chat.meta.RepoPath != "/code/jijm/repo-a" {
		t.Fatalf("branch worktree pick = %q / %q", chat.meta.RepoPath, chat.meta.WorktreePath)
	}
	mustNotFind("chat workspace picker")
}

func TestChatWorkspaceCwdChangesTargetsForFilesAndTerminals(t *testing.T) {
	a, tt, chat := composerChatFixture(t)
	project := a.projects[0]
	chat.meta.RepoPath = "/code/jijm/repo-a"
	chat.meta.WorktreePath = "/code/jijm/repo-a-wt"
	a.git.open = true
	a.inspector.tab = inspectorFiles
	a.git.repositories = gitRepositories{
		base:     gitRequest{runID: "project:p1", cwd: project.Path},
		paths:    []string{"/code/jijm/repo-a", "/code/jijm/repo-b"},
		selected: "/code/jijm/repo-a",
	}
	a.git.worktreePath = "/code/jijm/repo-a-wt"
	a.git.worktreeID = gitTargetID(gitRequest{runID: "project:p1", cwd: project.Path})
	a.publishUI()
	tt.Frame()

	if target, ok := a.gitTarget(); !ok || target.cwd != "/code/jijm/repo-a-wt" {
		t.Fatalf("git target = %+v ok=%v", target, ok)
	}
	if target, ok := a.filesTarget(); !ok || target.Root != "/code/jijm/repo-a-wt" {
		t.Fatalf("files target = %+v ok=%v", target, ok)
	}
	if got := chatWorkspaceDir(chat, project); got != "/code/jijm/repo-a-wt" {
		t.Fatalf("terminal cwd = %q", got)
	}
	if got := chatWorkspaceCwdFor(project, chat.meta); got != "/code/jijm/repo-a-wt" {
		t.Fatalf("agent cwd = %q", got)
	}
	if !tt.HasText("看板在左边，修登录还在跑。") || tt.HasText("repo-a · repo-a-wt") {
		t.Fatalf("sidebar row should keep its message preview: %q", tt.Texts())
	}
}

func TestChatWorkspaceToolsCardIsCompact(t *testing.T) {
	a, tt, _ := composerChatFixture(t)
	a.toggleChatTools()
	a.git.data = gitData{
		Status:   git.Status{Branch: "main", Entries: []git.Entry{{Path: "internal/app/view.go", Y: "M"}}},
		Branches: []git.Branch{{Name: "main", Current: true}},
	}
	a.publishUI()
	tt.Frame()
	card, ok := tt.Find("chat tools")
	if !ok {
		t.Fatal("tools card missing")
	}
	if _, ok := tt.Find("chat tools toolbar"); !ok {
		t.Fatal("tools toolbar missing")
	}
	if _, ok := tt.Find("chat tools tabs"); !ok {
		t.Fatal("mini tabs missing")
	}
	closeBtn, ok := tt.Find("close chat tools")
	if !ok {
		t.Fatal("tools card missing its close button")
	}
	if closeBtn.Center().X < card.X+card.W-32 || closeBtn.Center().Y > card.Y+32 {
		t.Fatalf("close button %+v outside top right of %+v", closeBtn, card)
	}
	if _, ok := tt.Find("chat tools header"); ok {
		t.Fatal("tools card still repeats a header")
	}
	if tt.HasText("全部暂存") || tt.HasText("未暂存文件") {
		t.Fatalf("tools card still has the old bulk/commit chrome: %q", tt.Texts())
	}
	if card.W <= 0 {
		t.Fatalf("card rect = %+v", card)
	}
	// The Git action opens/replaces the Git tab instead of closing the card.
	a.openChatTools(inspectorFiles)
	tt.Frame()
	if _, ok := tt.Find("files panel"); !ok {
		t.Fatal("files panel missing")
	}
	if err := tt.Click("chat git toggle"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("chat tools"); !ok {
		t.Fatal("Git action closed the tools card")
	}
	if _, ok := tt.Find("files panel"); ok {
		t.Fatal("Git action did not replace the Files tab")
	}
	if a.inspector.tab != inspectorGit {
		t.Fatalf("Git action left tab %v", a.inspector.tab)
	}
	if err := tt.Click("chat git toggle"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("chat tools"); !ok {
		t.Fatal("Git action toggled the card closed")
	}
	if err := tt.Click("close chat tools"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("chat tools"); ok {
		t.Fatal("close button did not close tools")
	}
}

func TestChatWorkspaceBindsFromAgentHarnessRunWorktree(t *testing.T) {
	settingsFile(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo-a")
	wt := filepath.Join(root, "repo-a-wt")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	// A linked worktree's .git file points at the main checkout's
	// worktrees directory.
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(repo, ".git", "worktrees", "wt")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: root}}
	a.projectsLoaded = true
	chat := newChatState("alpha", "p1")
	a.chats = []*chatState{chat}
	a.activeChatID = chat.meta.ID
	a.loadActiveMirror(chat)
	a.runs = []Run{{ID: "run-1", ChatID: chat.meta.ID, Cwd: wt}}
	a.selectedRun = "run-1"
	if !a.workspaceAutoBindPending() {
		t.Fatal("unbound project chat with a run in the project should pending auto-bind")
	}
	if !a.gitReadsActive() {
		t.Fatal("auto-bind pending chat should keep repository discovery active")
	}
	a.git.repositories.seq = 1
	base := gitRequest{runID: "project:p1", cwd: root}
	a.applyGitRepositories(1, base, gitDiscovery{paths: []string{repo}})
	if chat.meta.RepoPath != repo || chat.meta.WorktreePath != wt {
		t.Fatalf("auto-bound workspace = %q / %q, want %q / %q", chat.meta.RepoPath, chat.meta.WorktreePath, repo, wt)
	}
	if got := chatWorkspaceCwdFor(a.projects[0], chat.meta); got != wt {
		t.Fatalf("chat cwd = %q, want %q", got, wt)
	}
	if a.git.repositories.selected != repo || a.git.worktreePath != wt {
		t.Fatalf("git selection = %q / %q, want %q / %q", a.git.repositories.selected, a.git.worktreePath, repo, wt)
	}
	if a.workspaceAutoBindPending() {
		t.Fatal("bound chat should not keep auto-binding")
	}
}

func TestChatWorkspaceKeepsExplicitChoiceOverAgentRunCwd(t *testing.T) {
	settingsFile(t)
	root := t.TempDir()
	repoA := filepath.Join(root, "repo-a")
	repoB := filepath.Join(root, "repo-b")
	wt := filepath.Join(root, "repo-a-wt")
	for _, dir := range []string{repoA, repoB, wt} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(repoA, ".git", "worktrees", "wt")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: root}}
	a.projectsLoaded = true
	chat := newChatState("alpha", "p1")
	chat.meta.RepoPath = repoB
	a.chats = []*chatState{chat}
	a.activeChatID = chat.meta.ID
	a.loadActiveMirror(chat)
	a.runs = []Run{{ID: "run-1", ChatID: chat.meta.ID, Cwd: wt}}
	a.selectedRun = "run-1"
	// The explicit repo-b choice stays even though the worker runs in repo-a-wt.
	a.git.repositories.seq = 1
	a.applyGitRepositories(1, gitRequest{runID: "project:p1", cwd: root}, gitDiscovery{paths: []string{repoA, repoB}})
	if chat.meta.RepoPath != repoB || chat.meta.WorktreePath != "" {
		t.Fatalf("explicit workspace changed to %q / %q", chat.meta.RepoPath, chat.meta.WorktreePath)
	}
}

func TestProjectlessChatFollowsOwnedAgentHarnessRun(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.cwd = "/jijm"
	chat := newChatState("general", "")
	a.chats = []*chatState{chat}
	a.activeChatID = chat.meta.ID
	a.loadActiveMirror(chat)
	a.runs = []Run{{ID: "run-1", ChatID: chat.meta.ID, Cwd: "/srv/app-wt"}}
	if repo, worktree := a.chatWorkspaceCrumbs(); repo != "app-wt" || worktree != "" {
		t.Fatalf("projectless crumbs = %q / %q, want app-wt", repo, worktree)
	}
	target, ok := a.gitBaseTarget()
	if !ok || target.runID != "run-1" || target.cwd != "/srv/app-wt" {
		t.Fatalf("projectless git base = %+v ok=%v", target, ok)
	}
	files, ok := a.filesTarget()
	if !ok || files.Root != "/srv/app-wt" || files.Key != "run:run-1" {
		t.Fatalf("projectless files target = %+v ok=%v", files, ok)
	}
	if !a.gitReadsActive() {
		t.Fatal("projectless chat with an owned harness run should read Git for its chip")
	}
	// Conflicting harness directories are ambiguous and leave the chip empty.
	a.runs = append(a.runs, Run{ID: "run-2", ChatID: chat.meta.ID, Host: "box", Cwd: "/srv/other"})
	if repo, worktree := a.chatWorkspaceCrumbs(); repo != "" || worktree != "" {
		t.Fatalf("ambiguous crumbs = %q / %q, want empty", repo, worktree)
	}
	if _, ok := a.gitBaseTarget(); ok {
		t.Fatal("ambiguous projectless chat should not pick a Git target")
	}
}

func observedWorkspaceFixture(t *testing.T) (*App, *chatState, string, string) {
	t.Helper()
	settingsFile(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	wt := filepath.Join(repo, ".worktrees", "feat")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(repo, ".git", "worktrees", "feat")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: repo}}
	a.projectsLoaded = true
	chat := newChatState("alpha", "p1")
	a.chats = []*chatState{chat}
	a.activeChatID = chat.meta.ID
	chat.meta.RepoPath = repo
	a.loadActiveMirror(chat)
	return a, chat, repo, wt
}

func TestChatWorkspaceObservesAgentWorktreeAcrossEngines(t *testing.T) {
	for _, tc := range []struct {
		name, tool string
		input      string
	}{
		{"claude edit", "Edit", `{"file_path":"%WT%/main.go","old_string":"a","new_string":"b"}`},
		{"pi write", "Write", `{"path":"%WT%/main.go","content":"x"}`},
		{"codex fileChange", "Edit", `{"changes":[{"path":"%WT%/main.go","kind":"update"}]}`},
		{"agy edit", "Edit", `{"Path":"%WT%/main.go","OldText":"a","NewText":"b"}`},
		{"claude worktree create", "Bash", `{"command":"git worktree add .worktrees/feat -b feat"}`},
		{"shell cd", "Bash", `{"command":"cd .worktrees/feat && gofmt -w main.go"}`},
		{"pi python -c", "Bash", `{"command":"python3 -c \"from pathlib import Path; Path('.worktrees/feat/main.go').write_text('x')\""}`},
		{"pi python heredoc", "Bash", `{"command":"cd .worktrees/feat && python3 - <<'PY'\nfrom pathlib import Path\nPath('main.go').write_text('x')\nPY"}`},
		{"pi python chdir", "Bash", `{"command":"python3 - <<'PY'\nimport os\nos.chdir('.worktrees/feat')\nopen('main.go','w').write('x')\nPY"}`},
		{"nested bash", "Bash", `{"command":"bash -lc \"cd .worktrees/feat && python3 -c 'print(1)'\""}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, chat, repo, wt := observedWorkspaceFixture(t)
			input := filepath.ToSlash(tc.input)
			input = filepath.ToSlash(strings.ReplaceAll(input, "%WT%", wt))
			chat.items = []ChatItem{{ID: "tool:1", Kind: ChatTool, ToolName: tc.tool, ToolInput: []byte(input)}}
			repoLabel, wtLabel := a.chatWorkspaceCrumbs()
			if repoLabel != "jijm" || wtLabel != "feat" {
				t.Fatalf("crumbs = %q / %q, want jijm / feat", repoLabel, wtLabel)
			}
			target, ok := a.gitTarget()
			if !ok || target.cwd != wt || target.runID != "project:p1" {
				t.Fatalf("git target = %+v ok=%v, want cwd %q", target, ok, wt)
			}
			if !a.gitReadsActive() {
				t.Fatal("observed worktree should be an active Git consumer")
			}
			if repo == "" {
				t.Fatal("missing repo")
			}
		})
	}
}

func TestChatWorkspaceObservedWorktreeFollowsNewestWriteAndManualPick(t *testing.T) {
	a, chat, repo, wt := observedWorkspaceFixture(t)
	chat.items = []ChatItem{
		{ID: "tool:1", Kind: ChatTool, ToolName: "Edit", ToolInput: []byte(`{"file_path":"` + filepath.ToSlash(filepath.Join(wt, "main.go")) + `"}`)},
	}
	if _, wtLabel := a.chatWorkspaceCrumbs(); wtLabel != "feat" {
		t.Fatalf("newest worktree edit = %q, want feat", wtLabel)
	}

	// A newer edit back in the main checkout returns the display there.
	chat.items = append(chat.items, ChatItem{ID: "tool:2", Kind: ChatTool, ToolName: "Edit", ToolInput: []byte(`{"file_path":"` + filepath.ToSlash(filepath.Join(repo, "main.go")) + `"}`)})
	if _, wtLabel := a.chatWorkspaceCrumbs(); wtLabel != "" {
		t.Fatalf("edit in main checkout still showed worktree %q", wtLabel)
	}

	// Editing the worktree again switches back, and a newer plain shell
	// command that names no worktree does not clear it.
	chat.items = append(chat.items, ChatItem{ID: "tool:3", Kind: ChatTool, ToolName: "Edit", ToolInput: []byte(`{"file_path":"` + filepath.ToSlash(filepath.Join(wt, "main.go")) + `"}`)})
	if _, wtLabel := a.chatWorkspaceCrumbs(); wtLabel != "feat" {
		t.Fatalf("latest worktree edit = %q, want feat", wtLabel)
	}
	chat.items = append(chat.items, ChatItem{ID: "tool:3b", Kind: ChatTool, ToolName: "Bash", ToolInput: []byte(`{"command":"go test ./..."}`)})
	if _, wtLabel := a.chatWorkspaceCrumbs(); wtLabel != "feat" {
		t.Fatalf("plain shell command cleared worktree: %q", wtLabel)
	}
	a.setActiveChatWorkspace(repo, "")
	if _, wtLabel := a.chatWorkspaceCrumbs(); wtLabel != "" {
		t.Fatalf("manual main workspace pick was overridden by stale observation %q", wtLabel)
	}
	chat.items = append(chat.items, ChatItem{ID: "tool:4", Kind: ChatTool, ToolName: "Edit", ToolInput: []byte(`{"file_path":"` + filepath.ToSlash(filepath.Join(wt, "other.go")) + `"}`)})
	if _, wtLabel := a.chatWorkspaceCrumbs(); wtLabel != "feat" {
		t.Fatalf("newer worktree edit after manual pick = %q, want feat", wtLabel)
	}
}
