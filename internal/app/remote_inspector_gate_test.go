package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// inspectorTester renders one inspector column frame on the fixture's UI
// loop, the way the window draws it, so a panel's posted results never race
// the frame.
func (f *remotePanelTestFixture) inspectorTester() *ui.Tester {
	f.t.Helper()
	var tt *ui.Tester
	f.ui.do(f.t, func() {
		tt = ui.NewTester(func(c *ui.Context) { f.app.inspectorView(c) }, 1000, 720)
	})
	return tt
}

// TestInspectorShowsRemoteGitPanelWhileOnline is the gate's Git contract: an
// online link admits the tab whose remote panel exists, so the inspector
// renders the host's Git read instead of the host-unavailable state.
func TestInspectorShowsRemoteGitPanelWhileOnline(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setGitStatus(remote.GitStatusResult{
		Branch:  "feat/remote",
		Entries: []remote.GitEntry{{X: "M", Y: " ", Path: "src/app.go"}},
	})
	f.online()
	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorGit
	})

	f.inspectorTester() // this frame starts the host read
	f.waitGit("the host's Git status through the inspector", func(a *App) bool {
		return a.git.data.Status.Branch == "feat/remote"
	})
	tt := f.inspectorTester()
	if !tt.HasText("远端只读") {
		t.Fatalf("the inspector did not admit the remote Git panel: %q", tt.Texts())
	}
	if !tt.HasText("src/app.go") {
		t.Fatalf("the remote Git panel drew no host entry: %q", tt.Texts())
	}
	if tt.HasText("此会话在 studio 上运行") || tt.HasText("host 已连接") {
		t.Fatalf("the inspector drew the host-unavailable state over the live panel: %q", tt.Texts())
	}
	calls := f.backend.statusRequests()
	if len(calls) != 1 || calls[0].ProjectID != remotePanelProjectID {
		t.Fatalf("git.status calls = %+v, want one for the chat's project", calls)
	}
}

// TestInspectorShowsRemoteFilesPanelWhileOnline is the Files half: the tab's
// host listing renders through the inspector, with the read-only mark.
func TestInspectorShowsRemoteFilesPanelWhileOnline(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setFilesList("", remote.FilesListResult{Entries: []remote.FileEntry{
		{Name: "src", Path: "src", Dir: true},
		{Name: "README.md", Path: "README.md"},
	}})
	f.online()
	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorFiles
	})

	f.inspectorTester() // this frame starts the host read
	f.waitFiles("the host's listing through the inspector", func(a *App) bool {
		return len(a.files.data.entries) == 2
	})
	tt := f.inspectorTester()
	if !tt.HasText("远端只读") {
		t.Fatalf("the inspector did not admit the remote Files panel: %q", tt.Texts())
	}
	if !tt.HasText("README.md") {
		t.Fatalf("the remote Files panel drew no host entry: %q", tt.Texts())
	}
	if tt.HasText("此会话在 studio 上运行") || tt.HasText("host 已连接") {
		t.Fatalf("the inspector drew the host-unavailable state over the live panel: %q", tt.Texts())
	}
	lists := f.backend.listRequests()
	if len(lists) != 1 || lists[0].ProjectID != remotePanelProjectID || lists[0].Dir != "" {
		t.Fatalf("files.list calls = %+v, want one root read for the chat's project", lists)
	}
}

// TestInspectorShowsRemoteTerminalWhileOnline is the Terminal half: the tab
// renders the remote head for the newest run and watches it over the link.
func TestInspectorShowsRemoteTerminalWhileOnline(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7", Text: "boot"})
	f.online(runChatSnapshot(runID, "run it"))
	f.waitRemoteRun(runID)
	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorTerminal
	})

	f.inspectorTester() // this frame starts the watch
	waitFor(t, "terminal.watch through the inspector", 10*time.Second, func() bool {
		return len(f.backend.watchedRuns()) == 1
	})
	if got := f.backend.watchedRuns()[0]; got != runID {
		t.Fatalf("terminal.watch run = %q, want the newest run %q", got, runID)
	}
	tt := f.inspectorTester()
	if !tt.HasText(runID) {
		t.Fatalf("the inspector did not admit the remote Terminal head: %q", tt.Texts())
	}
	if tt.HasText("此会话在 studio 上运行") || tt.HasText("host 已连接") {
		t.Fatalf("the inspector drew the host-unavailable state over the live panel: %q", tt.Texts())
	}
}

// inspectorTester renders the whole inspector column on the fixture's UI
// loop, the way the window draws it, so the Computer tab's posted results
// never race the frame.
func (f *remoteComputerTestFixture) inspectorTester() *ui.Tester {
	f.t.Helper()
	var tt *ui.Tester
	f.do(func() {
		tt = ui.NewTester(func(c *ui.Context) { f.app.inspectorView(c) }, 1000, 720)
	})
	return tt
}

// TestInspectorShowsRemoteComputerWhileOnline is the Computer half: the live
// link admits the tab, so the inspector renders the host's Computer panel —
// its window picker, list and mirror from the loopback host — instead of the
// host-unavailable state. The fixture already opens the column on the
// Computer tab, as a person looking at it would.
func TestInspectorShowsRemoteComputerWhileOnline(t *testing.T) {
	f := newRemoteComputerTestFixture(t)
	f.online()

	tt := f.inspectorTester()
	if f.hasText(tt, "此会话在 studio 上运行") || f.hasText(tt, "host 已连接") {
		t.Fatalf("the inspector drew the host-unavailable state over the remote Computer tab: %v", f.texts(tt))
	}
	waitFor(t, "the host's window list through the inspector", 10*time.Second, func() bool {
		var listed bool
		f.do(func() { listed = f.app.computer.remote.listed })
		return listed
	})
	tt = f.inspectorTester()
	if !f.hasText(tt, "选择一个窗口开始镜像") || !f.hasText(tt, "窗口列表来自 studio") {
		t.Fatalf("the inspector did not draw the host's Computer empty state: %v", f.texts(tt))
	}

	// The picker is the host's window list, and choosing one must reach the
	// remote mirror inside the inspector column.
	f.click(tt, "remote computer window picker")
	if !f.hasText(tt, "Studio Host · 设计稿") {
		t.Fatalf("the picker did not draw the host's window name: %v", f.texts(tt))
	}
	f.click(tt, "remote computer window 21")
	waitFor(t, "computer.watch through the inspector", 10*time.Second, func() bool {
		return len(f.backend.watchCalls()) >= 1
	})
	waitFor(t, "the computer watch reply", 10*time.Second, func() bool {
		var watching bool
		f.do(func() { watching = f.app.computer.remote.watching })
		return watching
	})
	tt = f.inspectorTester()
	if _, ok := f.find(tt, "remote computer mirror"); !ok {
		t.Fatalf("the inspector drew no remote mirror after the host watch: %v", f.texts(tt))
	}
	if calls := f.backend.watchCalls(); len(calls) != 1 || calls[0].windowID != 21 || calls[0].profile != "auto" {
		t.Fatalf("computer.watch calls = %+v, want one for window 21 with profile auto", calls)
	}
}

// TestInspectorRemoteTabsStayUnavailableOffline pins the authority: the live
// link, not the manager's Connected flag, decides. With the link offline all
// four host tabs draw the offline state and issue no host request.
func TestInspectorRemoteTabsStayUnavailableOffline(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.online()
	f.server.Stop()
	waitFor(t, "the chat link to read offline", 10*time.Second, func() bool {
		var offline bool
		f.ui.do(t, func() {
			l := f.app.remoteChatLink()
			offline = l != nil && l.State() == remoteChatOffline
		})
		return offline
	})
	f.ui.do(t, func() { f.app.git.open = true })

	for _, tab := range []inspectorTab{inspectorGit, inspectorTerminal, inspectorFiles, inspectorComputer} {
		f.ui.do(t, func() { f.app.inspector.tab = tab })
		tt := f.inspectorTester()
		if !tt.HasText("此会话在 studio 上运行") {
			t.Fatalf("tab %d left the host-unavailable state while offline: %q", tab, tt.Texts())
		}
		if !tt.HasText("host 离线") {
			t.Fatalf("tab %d does not name the offline host: %q", tab, tt.Texts())
		}
	}
	if got := len(f.backend.statusRequests()); got != 0 {
		t.Fatalf("offline issued %d git.status requests", got)
	}
	if got := len(f.backend.listRequests()); got != 0 {
		t.Fatalf("offline issued %d files.list requests", got)
	}
	if got := len(f.backend.readRequests()); got != 0 {
		t.Fatalf("offline issued %d files.read requests", got)
	}
	if got := len(f.backend.watchedRuns()); got != 0 {
		t.Fatalf("offline issued %d terminal.watch requests", got)
	}
}

// TestInspectorLocalChatKeepsLocalPanels pins the other side of the gate: a
// local chat's host tabs are not host-unavailable and still draw the local
// panels.
func TestInspectorLocalChatKeepsLocalPanels(t *testing.T) {
	a := New("")
	a.git.open = true
	cases := []struct {
		tab  inspectorTab
		want string
	}{
		{inspectorGit, "选择一个运行或项目"},
		{inspectorTerminal, "选择一个运行"},
		{inspectorFiles, "选择一个运行或项目"},
	}
	for _, tc := range cases {
		a.inspector.tab = tc.tab
		tt := ui.NewTester(func(c *ui.Context) { a.inspectorView(c) }, 1000, 720)
		if !tt.HasText(tc.want) {
			t.Fatalf("local tab %d did not draw its local empty state: %q", tc.tab, tt.Texts())
		}
		if tt.HasText("此会话在") || tt.HasText("host 离线") {
			t.Fatalf("local tab %d drew the host-unavailable state: %q", tc.tab, tt.Texts())
		}
	}
}

// TestInspectorRemoteTabStopsLocalStream pins the lifecycle around an
// admitted tab: a local worker stream and mirror attached before the chat
// became remote never survive under the remote panel.
func TestInspectorRemoteTabStopsLocalStream(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.online()
	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorGit
		f.app.terminal.phase = terminalConnecting
		f.app.terminal.runID = "localrun"
		f.app.terminal.cancel = func() {}
		f.app.computer.mirroring = true
	})

	tt := f.inspectorTester()
	if !tt.HasText("远端只读") {
		t.Fatalf("the remote tab was not admitted: %q", tt.Texts())
	}
	var phase terminalPhase
	var runID string
	var cancel func()
	var mirroring bool
	f.ui.do(t, func() {
		phase = f.app.terminal.phase
		runID = f.app.terminal.runID
		cancel = f.app.terminal.cancel
		mirroring = f.app.computer.mirroring
	})
	if phase != terminalIdle || runID != "" || cancel != nil {
		t.Fatalf("a local terminal stream survived under the remote tab: phase=%v run=%q cancel=%v", phase, runID, cancel != nil)
	}
	if mirroring {
		t.Fatal("a local computer mirror survived under the remote tab")
	}
}
