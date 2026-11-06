package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestProjectChatSwitchDoesNotCarryPreviousWorkerFiles(t *testing.T) {
	a, first, _, _ := projectSwitchFixture(t)
	a.runCtx = nil
	a.runs = []Run{{ID: "worker-a", ChatID: first.meta.ID, Project: first.meta.ProjectID, Host: "machine-a", Cwd: a.projects[0].Path, Terminal: "machine-a/t1", State: "live"}}
	a.selectedRun, a.pendingSelect, a.restoringSelection = "worker-a", "worker-a", true
	a.git.open, a.inspector.tab = true, inspectorFiles
	terminal, shell := newFakeTermConn("machine-a/t1", 80, 24), newFakeTermConn("personal", 80, 24)
	a.terminal.conn, a.terminal.phase, a.terminal.runID = terminal, terminalLive, "worker-a"
	// The personal shell belongs to A's scope. Switching projects detaches
	// its local stream but parks the terminal in hc instead of ending it.
	scopeA := "project:" + a.projects[0].ID + ":" + a.projects[0].Machine + ":" + a.projects[0].Path
	a.shell.conn, a.shell.phase, a.shell.address = shell, shellLive, "machine-a/personal"
	a.shell.scope = shellScopeOf(scopeA, a.projects[0].Machine, a.projects[0].Path)
	t.Cleanup(func() { _ = terminal.Close(); _ = shell.Close() })

	a.selectProject("project-b")
	target, ok := a.filesTarget()
	if !ok || target.root != a.projects[1].Path || target.on != a.projects[1].Machine {
		t.Fatalf("B inherited A's selected worker files: target=%+v active=%+v", target, a.active().meta)
	}
	if a.files.req.target != target {
		t.Fatalf("Files did not follow B: request=%+v target=%+v", a.files.req, target)
	}
	if a.selectedRun != "" || a.pendingSelect != "" || !terminal.isClosed() || len(a.runs) != 1 {
		t.Fatal("switch must clear only the old worker UI and attach, preserving the worker")
	}
	if !shell.isClosed() {
		t.Fatal("the personal shell's A stream stayed attached under B")
	}
	if p, ok := a.shell.parked[shellScopeOf(scopeA, a.projects[0].Machine, a.projects[0].Path)]; !ok ||
		p.address != "machine-a/personal" || p.phase != shellLive {
		t.Fatalf("switch did not park the personal shell: %+v ok=%v", p, ok)
	}
	a.syncSelection()
	if a.selectedRun != "" {
		t.Fatal("refresh selected the old project's worker again")
	}
	a.selectProject("project-a")
	if first.orch.(*projectSwitchSession).closed.Load() != 0 {
		t.Fatal("switch closed the source orchestrator")
	}
}

func TestProjectChatSwitchDirtyFilesReturnCancelsOldDestination(t *testing.T) {
	a, _, _, _ := projectSwitchFixture(t)
	a.runCtx = nil
	a.git.open, a.inspector.tab = true, inspectorFiles
	target := filesTarget{key: "project:project-a", root: a.projects[0].Path}
	doc := filesDocument{target: target, path: target.root + "/draft.go", original: "original A", text: "unsaved A", revision: "a-revision"}
	a.files.req = filesRequest{target: target, file: doc.path}
	a.files.workspace.document = doc

	a.selectProject("project-b")
	if a.files.workspace.document != doc || a.files.workspace.next == nil || a.files.workspace.next.target.root != a.projects[1].Path {
		t.Fatal("B switch lost A's draft or did not defer the target")
	}
	a.selectProject("project-a")
	if a.files.workspace.document != doc {
		t.Fatal("return to A changed its draft")
	}
	if next := a.files.workspace.next; next != nil {
		t.Fatalf("return to A kept abandoned B destination: %+v", next)
	}
	a.applyFilesSave(doc, filesReply{Revision: "a-saved"}, nil)
	if a.files.req.target != target || a.files.workspace.document.path != doc.path {
		t.Fatalf("saving A navigated to abandoned B: request=%+v document=%+v", a.files.req, a.files.workspace.document)
	}
}

func TestProjectChatSwitchDirtyFilesCancelKeepsOriginalTarget(t *testing.T) {
	a, _, _, _ := projectSwitchFixture(t)
	a.runCtx = nil
	a.git.open, a.inspector.tab = true, inspectorFiles
	target := filesTarget{key: "project:project-a", on: "machine-a", root: a.projects[0].Path}
	doc := filesDocument{target: target, path: target.root + "/draft.go", original: "original A", text: "unsaved A", revision: "a-revision"}
	a.files.req = filesRequest{target: target, file: doc.path}
	a.files.data = filesData{file: doc.path, text: doc.original, revision: doc.revision}
	a.files.workspace.document = doc
	a.selectProject("project-b")
	tt := ui.NewTester(a.View, 1400, 800)
	if !tt.HasText("B") || !tt.HasText("machine-a") || !tt.HasText("draft.go") {
		t.Fatal("current project or retained document source is not identifiable")
	}
	if err := tt.Click("cancel file navigation"); err != nil {
		t.Fatal(err)
	}
	if a.files.workspace.next != nil || a.files.workspace.document != doc || a.files.req.target != target {
		t.Fatal("cancel changed the retained draft's machine/path")
	}
	a.applyFilesSave(doc, filesReply{Revision: "saved-a"}, nil)
	if a.files.req.target != target || a.files.workspace.document.path != doc.path {
		t.Fatal("saving after cancel replaced A's document with B")
	}
}

func TestProjectChatSwitchSelectionScope(t *testing.T) {
	for _, sample := range []struct {
		name    string
		project bool
		run     Run
	}{
		{"same project worker", true, Run{ID: "kept", Project: "project-b", ChatID: "another-chat", Cwd: "/worker/subdir"}},
		{"matching unlabelled directory", true, Run{ID: "kept"}},
		{"projectless legacy worker", false, Run{ID: "kept", Cwd: "/legacy"}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			a, _, _, _ := projectSwitchFixture(t)
			a.runCtx = nil
			r := sample.run
			if r.Cwd == "" {
				r.Cwd = a.projects[1].Path + "/subdir"
			}
			a.runs, a.selectedRun = []Run{r}, r.ID
			if sample.project {
				a.selectProject("project-b")
			} else {
				other := newChatState("Unassigned", "")
				a.chats = append(a.chats, other)
				a.selectChat(other.meta.ID)
			}
			if a.selectedRun != r.ID {
				t.Fatal("switch dropped a matching worker")
			}
			a.selectedRun = ""
			a.syncSelection()
			if a.selectedRun != r.ID {
				t.Fatal("automatic fallback cannot select a matching worker")
			}
		})
	}
}
