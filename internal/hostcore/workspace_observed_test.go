package hostcore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/engine"
)

func engineEventEdit(id, path string) engine.Event {
	data, _ := json.Marshal(map[string]string{"path": path})
	return engine.Event{ToolID: id, ToolName: "Edit", Data: data}
}

func observedCheckoutFixture(t *testing.T) (repo, wt string) {
	t.Helper()
	root := t.TempDir()
	repo = filepath.Join(root, "repo")
	wt = filepath.Join(repo, ".worktrees", "feat")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(repo, ".git", "worktrees", "feat")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return repo, wt
}

func TestDetectObservedCheckoutAcrossEngines(t *testing.T) {
	repo, wt := observedCheckoutFixture(t)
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
			input := filepath.ToSlash(strings.ReplaceAll(filepath.ToSlash(tc.input), "%WT%", wt))
			items := []core.ChatItem{{ID: "tool:1", Kind: core.ChatTool, ToolName: tc.tool, ToolInput: []byte(input)}}
			gotRepo, gotWT, found := detectObservedCheckout(items, repo, repo)
			if !found || gotRepo != repo || gotWT != wt {
				t.Fatalf("detect = (%q, %q, %v), want (%q, %q, true)", gotRepo, gotWT, found, repo, wt)
			}
		})
	}
}

func TestDetectObservedCheckoutFollowsNewestWrite(t *testing.T) {
	repo, wt := observedCheckoutFixture(t)
	edit := func(id, path string) core.ChatItem {
		return core.ChatItem{ID: id, Kind: core.ChatTool, ToolName: "Edit", ToolInput: []byte(`{"file_path":"` + filepath.ToSlash(path) + `"}`)}
	}
	items := []core.ChatItem{edit("tool:1", filepath.Join(wt, "main.go"))}
	if _, gotWT, found := detectObservedCheckout(items, repo, repo); !found || gotWT != wt {
		t.Fatalf("worktree edit = (%q; %v), want %q", gotWT, found, wt)
	}
	// A newer edit back in the main checkout returns there.
	items = append(items, edit("tool:2", filepath.Join(repo, "main.go")))
	if gotRepo, gotWT, found := detectObservedCheckout(items, repo, repo); !found || gotRepo != repo || gotWT != "" {
		t.Fatalf("main edit = (%q, %q, %v), want main checkout", gotRepo, gotWT, found)
	}
	// A newer plain shell command naming no checkout changes nothing.
	items = append(items, edit("tool:3", filepath.Join(wt, "main.go")))
	items = append(items, core.ChatItem{ID: "tool:3b", Kind: core.ChatTool, ToolName: "Bash", ToolInput: []byte(`{"command":"go test ./..."}`)})
	if _, gotWT, found := detectObservedCheckout(items, repo, repo); !found || gotWT != wt {
		t.Fatalf("plain shell cleared worktree: (%q, %v)", gotWT, found)
	}
}

// TestWorkspaceMonitorAttributionSetsObservedCheckout covers the second
// host-side source: a file the monitor attributes to the chat inside a
// linked worktree moves the chat's observed checkout there, with no
// tool-scan involved.
func TestWorkspaceMonitorAttributionSetsObservedCheckout(t *testing.T) {
	// The monitor skips `.worktrees/` by name, so this fixture uses the
	// task-worktrees layout: worktree edits are still attributed.
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	wt := filepath.Join(repo, "task-wts", "feat")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(repo, ".git", "worktrees", "feat")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(wt, "main.go")
	if err := os.WriteFile(path, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 16)
	rt := NewChatRuntime(SessionConfig{Cwd: repo, Post: func(fn func()) { posted <- fn }})
	defer rt.Stop()
	c := &runtimeSession{
		meta:  core.Chat{ID: "c1"},
		items: []core.ChatItem{{ID: "tool:e1", DocID: "d1", Kind: core.ChatTool, ToolName: "Edit"}},
		turn:  &runtimeTurn{},
	}
	rt.chats = map[string]*runtimeSession{"c1": c}
	if m := rt.ensureWorkspaceMonitor(repo); m == nil {
		t.Skip("file watching unavailable on this platform")
	}
	rt.noteWorkspaceToolStart(c, engineEventEdit("e1", path))
	if err := os.WriteFile(path, []byte("one\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantWT, err := filepath.EvalSymlinks(wt)
	if err != nil {
		t.Fatal(err)
	}
	if !waitPosted(t, posted, 5*time.Second, func() bool { return c.observedWorktree == wantWT }) {
		t.Fatalf("observed = (%q; rev %d), want worktree %q", c.observedWorktree, c.observedRev, wantWT)
	}
	if filepath.Base(c.observedRepo) != "repo" || c.observedRev == 0 {
		t.Fatalf("observed repo/rev = (%q, %d), want repo at rev >0", c.observedRepo, c.observedRev)
	}
}
