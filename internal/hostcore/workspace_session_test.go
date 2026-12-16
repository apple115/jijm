package hostcore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/core"
)

func TestChatRuntimeWorkspaceCwdAndSessionReset(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo-a")
	wt := filepath.Join(root, "repo-a-wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	svc := openRuntimeService(t)
	if err := svc.UpsertProject(core.Project{ID: "p-work", Name: "Work", Path: root, Machine: "local"}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	meta := createProjectChat(t, svc, "c-work", "p-work", "")
	meta.RepoPath, meta.WorktreePath = repo, wt
	if err := svc.UpdateChatFields(meta); err != nil {
		t.Fatalf("UpdateChatFields: %v", err)
	}
	r := NewChatRuntime(SessionConfig{
		Docs: svc, Cwd: t.TempDir(), Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice: func(string, bool) {}, Changed: func() {},
	})
	prompt, cwd := r.prompt(meta)
	if cwd != wt {
		t.Fatalf("prompt cwd = %q, want %q", cwd, wt)
	}
	if !strings.Contains(prompt, wt) {
		t.Fatalf("prompt does not name the workspace %q", wt)
	}

	// A workspace change in the document invalidates the old engine session;
	// the stale session id is cleared from both the live row and the store.
	c := &runtimeSession{
		meta: core.Chat{
			ID: meta.ID, ProjectID: meta.ProjectID, RepoPath: repo, WorktreePath: wt, SessionID: "stale-session",
		},
		working: true,
	}
	next := meta
	next.WorktreePath = ""
	next.SessionID = "stale-session"
	r.syncChatMeta(c, next)
	if !c.sessionReset {
		t.Fatal("workspace change did not mark the session for reset")
	}
	if c.meta.SessionID != "" {
		t.Fatalf("live session id = %q, want cleared", c.meta.SessionID)
	}
	stored, ok := svc.ChatMeta(meta.ID)
	if !ok || stored.SessionID != "" {
		t.Fatalf("stored session id = %q ok=%v, want cleared", stored.SessionID, ok)
	}
	if stored.RepoPath != repo || stored.WorktreePath != "" {
		t.Fatalf("stored workspace = %q / %q", stored.RepoPath, stored.WorktreePath)
	}
}
