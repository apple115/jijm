package app

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestSidebarProjectGroupsKeepSavedOwnershipAndMissingProjects(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/app"},
		{ID: "p2", Name: "Work", Machine: "workspace", Path: "/srv/work"},
		{ID: "p3", Name: "Empty", Path: "/code/empty"}}
	first := newChatState("review", "p1")
	second := newChatState("release", "p2")
	legacy := newChatState("legacy", "")
	missing := newChatState("retained", "missing")
	// Group chats are ordered recent-first, so pin the timestamps the
	// expectation below uses instead of relying on when the test ran.
	legacy.meta.Updated, missing.meta.Updated = 2_000, 1_000
	// The document order is deliberately interleaved. Neither title nor active
	// project may be used to infer ownership.
	a.chats = []*chatState{second, legacy, first, missing}
	before := a.ChatMetas()
	for _, sample := range []struct {
		query string
		want  [][]string
	}{
		{"", [][]string{{"p1", first.meta.ID}, {"p2", second.meta.ID}, {"p3"}, {"", legacy.meta.ID, missing.meta.ID}}},
		{"review", [][]string{{"p1", first.meta.ID}}},
		{"Work", [][]string{{"p2", second.meta.ID}}},
		{"workspace release", [][]string{{"p2", second.meta.ID}}},
		{"/code/empty", [][]string{{"p3"}}},
		{"retained", [][]string{{"", missing.meta.ID}}},
		{"unmatched", nil},
	} {
		a.sidebarFilter = sample.query
		var got [][]string
		for _, group := range a.sidebarProjectGroups() {
			row := []string{group.project.ID}
			for _, chat := range group.chats {
				row = append(row, chat.meta.ID)
			}
			got = append(got, row)
		}
		if !reflect.DeepEqual(got, sample.want) {
			t.Fatalf("filter %q: groups=%v want=%v", sample.query, got, sample.want)
		}
	}
	a.projects, a.sidebarFilter = nil, ""
	for _, loaded := range []bool{false, true} {
		a.projectsLoaded = loaded
		groups := a.sidebarProjectGroups()
		shown := make(map[*chatState]bool, len(groups[0].chats))
		for _, chat := range groups[0].chats {
			shown[chat] = true
		}
		if len(groups) != 1 || groups[0].project.ID != "" || len(shown) != len(a.chats) {
			t.Fatalf("loaded=%v: unavailable projects hid chats: %+v", loaded, groups)
		}
		for _, chat := range a.chats {
			if !shown[chat] {
				t.Fatalf("loaded=%v: unavailable projects hid chat %q", loaded, chat.meta.Title)
			}
		}
	}
	if !reflect.DeepEqual(a.ChatMetas(), before) {
		t.Fatal("rendering or filtering changed saved ownership")
	}
}

func TestSidebarProjectClicksCreateExactlyOnceAndRestoreSource(t *testing.T) {
	a, first, posted, started := projectSwitchFixture(t)
	source := first.orch.(*projectSwitchSession)
	first.orchWorking, first.orchQueued = true, 2
	first.pending = []pendingTurn{{id: "queued-a", text: "continue A"}}
	a.mirrorActive(first)
	a.draft = "unsent A draft"
	for i := 0; i < 24; i++ {
		first.items = append(first.items,
			ChatItem{ID: fmt.Sprintf("user-a-%d", i), Kind: ChatUser, Text: fmt.Sprintf("A question %d", i)},
			ChatItem{ID: fmt.Sprintf("reply-a-%d", i), Kind: ChatAssistant, Text: "A's earlier answer.\n\nThis history stays in the source project."})
	}
	first.touchItems()
	a.mirrorActive(first)
	a.runs = []Run{{ID: "worker-a", Project: first.meta.ProjectID, ChatID: first.meta.ID,
		Terminal: "t1", Name: "A worker", State: "live", Cwd: a.projects[0].Path}}
	a.selectedRun = "worker-a"
	a.git.open, a.inspector.tab = true, inspectorFiles
	store := &chatDocStore{}
	a.docsOverride = store
	tt := ui.NewTester(a.View, 1400, 800)
	// The expanded card owns the turn ruler's corner; fold it for the click
	// and bring the same Files tab back before the project switch.
	a.git.open = false
	tt.Frame()
	if err := tt.Click("chat turn user-a-5"); err != nil {
		t.Fatal(err)
	}
	position, _ := a.chatList.Visible()
	if position == 0 || a.chatList.AtEnd() {
		t.Fatal("source navigation did not reach the middle of the history")
	}
	a.git.open = true
	a.inspector.tab = inspectorFiles
	a.refreshInspectorBinding()
	tt.Frame()
	switchSidebarProjectAnyWidth(t, tt, "project-b")
	tt.Frame()
	openProjectActions(t, tt, "project-b")
	if err := tt.ChooseMenuItem("新建聊天"); err != nil {
		t.Fatal(err)
	}
	second := a.active()
	call := waitProjectSwitchStart(t, started)
	waitPosted(t, posted, func() bool { return !a.chatsSaving && second.orch != nil })
	if len(a.chats) != 2 || second.meta.ProjectID != "project-b" || call.opts.Resume != "" || call.opts.Cwd != a.projects[1].Path {
		t.Fatalf("new-chat button created extra chat or inherited A: %+v, %+v", a.ChatMetas(), call.opts)
	}
	if a.selectedRun != "" || a.files.req.target.Root != a.projects[1].Path || a.draft != "" || a.orchQueued != 0 {
		t.Fatal("new project chat carried source worker, Files target, draft or queue")
	}
	loaded, _, err := LoadChats(context.Background(), store)
	if err != nil || len(loaded) != 2 || loaded[0] != first.meta || loaded[1] != second.meta {
		t.Fatalf("incorrect saved chat ownership: %+v, %v", loaded, err)
	}
	if source.closed.Load() != 0 || source.interrupted.Load() != 0 || first.orchQueued != 2 || first.pending[0].text != "continue A" {
		t.Fatal("new chat interrupted the busy source")
	}
	tt.Frame()
	switchSidebarProjectAnyWidth(t, tt, "project-a")
	tt.Frame()
	if err := tt.Click("chat row A conversation"); err != nil {
		t.Fatal(err)
	}
	restored, _ := a.chatList.Visible()
	if a.active() != first || a.draft != "unsent A draft" || a.sessionID != "session-a" || restored != position || a.chatList.AtEnd() {
		t.Fatalf("child click did not restore its session, draft and navigation: position=%d restored=%d", position, restored)
	}
	switchSidebarProjectAnyWidth(t, tt, "project-b")
	if a.active() != second || len(a.chats) != 2 || len(started) != 0 {
		t.Fatal("project row recreated an existing project's chat")
	}
}

func TestSidebarEmptyProjectSelectionAndFilteredNewChat(t *testing.T) {
	a, _, _, _ := projectSwitchFixture(t)
	a.runCtx = nil
	tt := ui.NewTester(a.View, 1100, 720)
	// The switcher reaches the empty project without creating anything.
	switchSidebarProjectAnyWidth(t, tt, "project-b")
	tt.Frame()
	if len(a.chats) != 1 {
		t.Fatal("switching to an empty project created a chat")
	}
	// Its own row now offers the new-chat action.
	openProjectActions(t, tt, "project-b")
	if err := tt.ChooseMenuItem("新建聊天"); err != nil {
		t.Fatal(err)
	}
	second := a.active()
	if len(a.chats) != 2 || second.meta.ProjectID != "project-b" || !tt.HasText("chat row "+second.meta.Title) {
		t.Fatal("empty project could not create exactly one chat")
	}
	// Reselecting does not create another chat.
	switchSidebarProjectAnyWidth(t, tt, "project-b")
	tt.Frame()
	if len(a.chats) != 2 {
		t.Fatal("reselecting the empty project created another chat")
	}
	// A title-only filter still keeps the new chat reachable.
	a.sidebarFilter = second.meta.Title
	tt.Frame()
	openProjectActions(t, tt, "project-b")
	if err := tt.ChooseMenuItem("新建聊天"); err != nil {
		t.Fatal(err)
	}
	if len(a.chats) != 3 || a.active().meta.ProjectID != "project-b" || a.sidebarFilter != "" || !tt.HasText("chat row "+a.active().meta.Title) {
		t.Fatal("filtered new-chat action did not create exactly one visible child")
	}
}

func TestSidebarProjectFilterKeepsParentsAndLegacyChats(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/app"}, {ID: "p2", Name: "Work", Machine: "workspace", Path: "/srv/work"}}
	first, second := newChatState("alpha", "p1"), newChatState("beta", "p2")
	legacy := newChatState("legacy chat", "")
	a.chats = []*chatState{first, second, legacy}
	a.loadActiveMirror(first)
	a.runs = []Run{{ID: "legacy-run", Name: "old worker", Terminal: "t7", State: "live"}}
	tt := ui.NewTester(a.View, 1100, 720)
	child, _ := tt.Find("chat row alpha")
	if child.H == 0 {
		t.Fatalf("the active project's chat is missing: %q", tt.Texts())
	}
	// The active project owns the list: the other project is reached through
	// the switcher, not by scrolling past rows from another context.
	if tt.HasText("chat row beta") {
		t.Fatal("another project's rows leaked into the active project's list")
	}
	if err := tt.Click("sidebar search"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("filter"); err != nil {
		t.Fatal(err)
	}
	tt.Command("selectAll")
	tt.Type("alpha")
	if !tt.HasText("chat row alpha") {
		t.Fatal("filter hid the active project's matching chat")
	}
	tt.Key(0, ui.KeyEscape)
	switchSidebarProjectAnyWidth(t, tt, "p2")
	tt.Frame()
	if tt.HasText("chat row alpha") || !tt.HasText("chat row beta") {
		t.Fatal("the switcher did not hand the list to Work")
	}
	if err := tt.Click("sidebar search"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("filter"); err != nil {
		t.Fatal(err)
	}
	tt.Command("selectAll")
	tt.Type("legacy")
	if !tt.HasText("未分组") || !tt.HasText("chat row legacy chat") {
		t.Fatal("filter hid the ungrouped chats")
	}
	tt.Key(0, ui.KeyEscape)
	if !tt.HasText("chat row legacy chat") || a.sidebarFilter != "" {
		t.Fatal("clearing the filter lost legacy chats")
	}
}

func TestSidebarProjectsRemainReachableAtMinimumWidth(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.sidebarWidth = minSidebarWidth
	a.chats = nil
	for i := 0; i < 24; i++ {
		id := fmt.Sprintf("p%d", i)
		a.projects = append(a.projects, Project{ID: id, Name: "Project " + id, Machine: "long-machine-name", Path: "/code/" + id,
			Bots: []Bot{DefaultBot(id, time.Unix(int64(i), 0))}})
		a.chats = append(a.chats, newChatState("Conversation "+id, id))
	}
	a.loadActiveMirror(a.chats[0])
	a.git.open, a.inspector.tab = true, inspectorFiles
	a.runs = []Run{{ID: "legacy", Name: "legacy worker", Terminal: "t7", State: "live"}}
	tt := ui.NewTester(a.View, 1400, 800)
	for _, label := range []string{"bot row Bot", "chat row Conversation p0"} {
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 || r.X < 0 || r.X+r.W > minSidebarWidth+1 {
			t.Fatalf("minimum sidebar cannot fit %q: %+v", label, r)
		}
	}
	chat, _ := tt.Find("chat pane")
	pane, _ := tt.Find("inspector pane")
	composer, _ := tt.Find("composer")
	if chat.W < 400 || chat.W > 1600 || pane.W != gitPanelWidth || composer.X < chat.X || composer.X+composer.W > pane.X {
		t.Fatalf("docked layout changed: chat=%+v pane=%+v composer=%+v", chat, pane, composer)
	}
	scroll, _ := tt.Find("sidebar scroll")
	chatsSection, _ := tt.Find("sidebar section 最近")
	if scroll.H <= 0 || chatsSection.Y <= scroll.Y {
		t.Fatalf("chats do not follow the Bot card in one scroll: scroll=%+v section=%+v",
			scroll, chatsSection)
	}
	// The last project is reached through the switcher's ⋯ menu, then its
	// own menu can start a chat.
	if err := tt.Click("sidebar all projects"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("project picker p23"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.active() != a.chats[23] || a.selectedProjectID != "p23" {
		t.Fatal("last project is not selectable from the switcher menu")
	}
	openProjectActions(t, tt, "p23")
	if err := tt.ChooseMenuItem("新建聊天"); err != nil {
		t.Fatal(err)
	}
	if len(a.chats) != 25 || a.active().meta.ProjectID != "p23" {
		t.Fatal("narrow project cannot start its own chat from the context menu")
	}
}

func TestSidebarProjectManagementEntries(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects, a.projectsLoaded = testProjects(), true
	tt := ui.NewTester(a.View, 1100, 720)
	if err := tt.Click("sidebar all projects"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("manage projects"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("new project"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.projectSettingsOpen() || !a.projectCreating || !tt.HasText("new project form") || !tt.HasText("browse project path") {
		t.Fatal("project manager did not open the project form with a directory picker")
	}
	if err := tt.Click("cancel new project"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("close settings"); err != nil {
		t.Fatal(err)
	}
	openProjectActions(t, tt, "abcdef01")
	if err := tt.ChooseMenuItem("编辑路径"); err != nil {
		t.Fatal(err)
	}
	if !a.projectPathEdit.open || a.projectPathEdit.id != "abcdef01" || !tt.HasText("browse project edit path") {
		t.Fatal("sidebar path action did not open the existing picker editor")
	}
	if err := tt.Click("close settings"); err != nil {
		t.Fatal(err)
	}
	openProjectActions(t, tt, "abcdef01")
	if err := tt.ChooseMenuItem("重命名"); err != nil {
		t.Fatal(err)
	}
	if !a.renameDialog.open || a.renameDialog.id != "abcdef01" {
		t.Fatal("sidebar rename targeted the wrong project")
	}
	a.renameDialog = renameDialogState{}
	active := a.active()
	active.meta.ProjectID, active.orchWorking = "abcdef01", true
	a.mirrorActive(active)
	tt.Frame()
	openProjectActions(t, tt, "abcdef01")
	if err := tt.ChooseMenuItem("删除"); err != nil {
		t.Fatal(err)
	}
	if !a.confirmDialog.open || a.confirmDialog.id != "abcdef01" || len(a.projects) != 2 {
		t.Fatal("project removal skipped its confirmation")
	}
	if err := tt.Click("confirm delete action"); err != nil {
		t.Fatal(err)
	}
	if len(a.projects) != 2 || !tt.HasText("编排器运行中") {
		t.Fatal("busy-project deletion protection was bypassed")
	}
}
