package core

import (
	"path/filepath"
	"testing"
)

func TestChatWorkspacePathUsesWorktreeThenRepoAndIgnoresBots(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo-a")
	wt := filepath.Join(root, "repo-a-wt")
	chat := Chat{RepoPath: repo, WorktreePath: wt}
	if got := ChatWorkspacePath(chat); got != wt {
		t.Fatalf("worktree path = %q, want %q", got, wt)
	}
	chat.WorktreePath = ""
	if got := ChatWorkspacePath(chat); got != repo {
		t.Fatalf("repo path = %q, want %q", got, repo)
	}
	bot := Chat{RepoPath: repo, WorktreePath: wt, Role: ChatRoleBot, BotID: "p1"}
	if got := ChatWorkspacePath(bot); got != "" {
		t.Fatalf("bot workspace path = %q, want empty", got)
	}
	if got := ChatWorkspaceCwd(&Project{Path: root}, bot); got != root {
		t.Fatalf("bot cwd = %q, want project root", got)
	}
}

func TestChatWorkspaceCwdFallsBackOutsideProjectRoot(t *testing.T) {
	root := t.TempDir()
	project := &Project{Path: root}
	repo := filepath.Join(root, "repo-a")
	if got := ChatWorkspaceCwd(project, Chat{RepoPath: repo}); got != repo {
		t.Fatalf("repo cwd = %q, want %q", got, repo)
	}
	outside := filepath.Join(filepath.Dir(root), "outside")
	if got := ChatWorkspaceCwd(project, Chat{RepoPath: outside}); got != root {
		t.Fatalf("outside cwd = %q, want %q", got, root)
	}
	if got := ChatWorkspaceCwd(project, Chat{RepoPath: repo, WorktreePath: filepath.Join(repo, "..", "repo-a-wt")}); got != filepath.Join(root, "repo-a-wt") {
		t.Fatalf("worktree cwd = %q", got)
	}
	if got := ChatWorkspaceCwd(&Project{Path: root}, Chat{}); got != root {
		t.Fatalf("unbound cwd = %q, want %q", got, root)
	}
}
