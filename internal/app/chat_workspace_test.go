package app

import (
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
	if _, ok := tt.Find("close chat tools"); ok {
		t.Fatal("tools card still shows a separate close button")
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
	// The chip's panel toggle closes and reopens the same card.
	if err := tt.Click("chat git toggle"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("chat tools"); ok {
		t.Fatal("panel toggle did not close tools")
	}
}
