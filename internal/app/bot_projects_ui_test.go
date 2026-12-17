package app

import (
	"context"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	"jijm/internal/remote"
)

func TestBotProjectDialogShowsLocalOwnersAndTransfers(t *testing.T) {
	settingsFile(t)
	a, _ := appWithDocs(newMemDocStore())
	a.localHostEndpoint = &remote.LocalEndpoint{HostID: "execution-host"}
	a.projects = []Project{
		{ID: "lead-home", Name: "Lead storage", BotHome: true, Bots: []Bot{{ID: "lead", ProjectID: "lead-home", Name: "Lead"}}},
		{ID: "helper-home", Name: "Helper storage", BotHome: true, Bots: []Bot{{ID: "helper", ProjectID: "helper-home", Name: "Helper"}}},
		{ID: "client", Name: "Client", Path: "/code/client", HostID: "execution-host",
			OwnerHomeID: "lead-home", OwnerBotID: "lead"},
		{ID: "server", Name: "Server", Path: "/code/server"},
		{ID: "remote", Name: "Remote", Path: "/code/remote", HostID: "other-host"},
		{ID: "ssh", Name: "SSH", Path: "/code/ssh", Machine: "ssh"},
	}
	a.projectsLoaded = true
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	a.openBotProjects("lead-home", "lead")
	tt.Frame()
	for _, label := range []string{"manage bot projects", "bot project client", "bot project server", "change bot owner client", "change bot owner server"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("project manager is missing %s: %v", label, tt.Texts())
		}
	}
	for _, id := range []string{"lead-home", "helper-home", "remote", "ssh"} {
		if _, ok := tt.Find("bot project " + id); ok {
			t.Fatalf("project manager listed ineligible project %q", id)
		}
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), i18n.T("Current owner: Lead", "当前负责人：Lead")) {
		t.Fatalf("current owner is missing: %v", tt.Texts())
	}
	if err := tt.Click("change bot owner client"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), i18n.T("Remove owner", "解除负责")) {
		t.Fatalf("already-owned project did not offer the clear: %v", tt.Texts())
	}
	if a.projects[2].OwnerBotID != "lead" {
		t.Fatal("opening the confirmation changed ownership")
	}

	a.openBotProjects("helper-home", "helper")
	tt.Frame()
	if err := tt.Click("change bot owner client"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	words := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(words, i18n.T("Transfer ownership", "转移所有权")) ||
		!strings.Contains(words, i18n.T("from Lead to Helper", "从 Lead 转给 Helper")) {
		t.Fatalf("transfer did not identify both Bots: %v", tt.Texts())
	}
}

func TestBotProjectDialogAssignsAnUnassignedProject(t *testing.T) {
	settingsFile(t)
	a, _ := appWithDocs(newMemDocStore())
	a.localHostEndpoint = &remote.LocalEndpoint{HostID: "execution-host"}
	a.projects = []Project{
		{ID: "home", Name: "Lead storage", BotHome: true, Bots: []Bot{{ID: "home", ProjectID: "home", Name: "Lead"}}},
		{ID: "server", Name: "Server", Path: "/code/server", HostID: "execution-host"},
	}
	a.projectsLoaded = true
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	a.openBotProjects("home", "home")
	tt.Frame()
	if err := tt.Click("change bot owner server"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	words := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(words, i18n.T("Assign owner", "指派负责人")) ||
		!strings.Contains(words, i18n.T("Lead will own this project", "Lead 将负责这个项目")) {
		t.Fatalf("assignment wording is missing: %v", tt.Texts())
	}
}

func TestStandaloneBotRemainsVisibleWithoutAProject(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects = []Project{{ID: "lead-home", Name: "Lead storage", BotHome: true, Bots: []Bot{{ID: "lead", ProjectID: "lead-home", Name: "Lead"}}}}
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	tt.Frame()
	if _, ok := tt.Find("bot row Lead"); !ok {
		t.Fatalf("standalone Bot is missing from history: %v", tt.Texts())
	}
	if _, ok := tt.Find("history project lead-home"); ok {
		t.Fatal("standalone storage appears as a project in history")
	}
	if err := tt.Click("bot row Lead"); err != nil {
		t.Fatal(err)
	}
}

func TestStandaloneBotCreationInCompactSidebarWithNoProjects(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.sidebarCollapsed = true
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	tt.Frame()
	for _, label := range []string{"workbench project switcher", "sidebar new standalone bot"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if _, ok := tt.Find("new bot name"); !ok {
		t.Fatalf("standalone creation form did not open: %v", tt.Texts())
	}
}

func TestStandaloneBotsTrayAndDelete(t *testing.T) {
	settingsFile(t)
	store := newMemDocStore()
	a, posted := appWithDocs(store)
	t.Cleanup(func() { drainPosts(t, posted) })
	bot := func(id, name string) Project {
		return Project{ID: id, Name: name, BotHome: true, Bots: []Bot{{ID: id, ProjectID: id, Name: name}}}
	}
	a.projects = []Project{
		bot("lead-home", "Lead"),
		bot("default-home", "Bot"),
		bot("idle-home", "Idle"),
		{ID: "api", Name: "api", Path: "/code/api", OwnerHomeID: "lead-home", OwnerBotID: "lead-home"},
		{ID: "jijm", Name: "jijm", Path: "/code/jijm", OwnerHomeID: "default-home", OwnerBotID: "default-home"},
	}
	if _, err := SaveProjects(context.Background(), store, a.projects, 0, nil); err != nil {
		t.Fatal(err)
	}
	a.projectsLoaded, a.chatsLoaded = true, true
	chats := map[string]*chatState{}
	for _, home := range []string{"lead-home", "default-home", "idle-home"} {
		c := newChatState(home, home)
		c.meta.Role, c.meta.BotID = ChatRoleBot, home
		chats[home] = c
		a.chats = append(a.chats, c)
	}
	work := newChatState("task", "api")
	work.meta.Role, work.meta.BotID, work.meta.ParentChat = ChatRoleWork, "lead-home", chats["lead-home"].meta.ID
	a.chats = append(a.chats, work)
	a.activeChatID = chats["lead-home"].meta.ID
	a.loadActiveMirror(chats["lead-home"])

	tt := ui.NewTester(a.View, float32(1512), float32(960))
	frame := func() { tt.Frame(); tt.Advance(time.Second); tt.Frame() }
	frame()
	shot := func(name string) {
		if dir := os.Getenv("JIJM_DESK_SHOTS"); dir != "" {
			saveShotCrop(t, filepath.Join(dir, name+".png"), tt, image.Rect(0, 0, 1512, 420))
		}
	}
	shot("bots-tray-light")

	tray, ok := tt.Find("bots tray")
	list, ok2 := tt.Find("workbench chat list scroll")
	if !ok || !ok2 || tray.Y+tray.H > list.Y {
		t.Fatalf("tray %+v must sit above the chat list %+v", tray, list)
	}
	rail, _ := tt.Find("workbench chat list")
	for _, name := range []string{"Lead", "Bot", "Idle"} {
		r, ok := tt.Find("bot row " + name)
		if !ok {
			t.Fatalf("missing bot row %s: %v", name, tt.Texts())
		}
		if r.X+r.W > rail.X+rail.W || r.Y < tray.Y || r.Y+r.H > tray.Y+tray.H {
			t.Fatalf("%s pill %+v escapes the tray %+v / rail %+v", name, r, tray, rail)
		}
	}
	if !tt.HasText("· jijm") {
		t.Fatalf("default-named bot does not say which project it owns: %v", tt.Texts())
	}
	if !tt.HasText("api") {
		t.Fatalf("header does not name the assigned project: %v", tt.Texts())
	}
	if _, ok := tt.Find("delete bot header"); !ok {
		t.Fatalf("bot header has no delete: %v", tt.Texts())
	}

	if err := tt.Click("bots section toggle"); err != nil {
		t.Fatal(err)
	}
	frame()
	if _, ok := tt.Find("bot row Idle"); ok {
		t.Fatal("collapsing the tray left the pills drawn")
	}
	if err := tt.Click("bots section toggle"); err != nil {
		t.Fatal(err)
	}
	frame()

	if err := tt.RightClick("bot row Bot"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if info, ok := tt.AccessNamed("Delete Bot"); !ok || info.Disabled {
		t.Fatalf("a standalone bot whose key equals its home id cannot be deleted: %+v %v", info, ok)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	if err := tt.RightClick("bot row Idle"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Delete Bot"); err != nil {
		t.Fatal(err)
	}
	frame()
	shot("bots-tray-delete-confirm")
	if !a.confirmDialog.open || a.confirmDialog.kind != deleteBotKind {
		t.Fatalf("delete did not ask first: %+v", a.confirmDialog)
	}
	if err := tt.Click("confirm delete action"); err != nil {
		t.Fatal(err)
	}
	frame()
	shot("bots-tray-after-delete")
	if _, ok := tt.Find("bot row Idle"); ok {
		t.Fatal("the deleted bot is still in the tray")
	}
	if c := a.chatByID(chats["idle-home"].meta.ID); c == nil || !chatArchived(c) {
		t.Fatalf("the deleted bot's chat was not archived: %+v", c)
	}
	if _, ok := a.projectByID("idle-home"); ok {
		t.Fatal("the deleted bot's home is still a project")
	}

	// Deleting an owner releases its projects and archives its work chats.
	if err := tt.RightClick("bot row Bot"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Delete Bot"); err != nil {
		t.Fatal(err)
	}
	frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "jijm") {
		t.Fatalf("confirmation does not name the project it releases: %v", tt.Texts())
	}
	if err := tt.Click("confirm delete action"); err != nil {
		t.Fatal(err)
	}
	frame()
	if p, _ := a.projectByID("jijm"); p.OwnerHomeID != "" || p.OwnerBotID != "" {
		t.Fatalf("the released project kept its owner: %+v", p)
	}
}

func TestProjectionPrunesDeletedBotHome(t *testing.T) {
	store, err := openProjectionStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	home := func(id string) remote.ProjectSummary {
		return remote.ProjectSummary{ID: id, Name: id, BotHome: true, HostID: "host-a"}
	}
	store.UpdateHostProjects("host-a", []remote.ProjectSummary{home("one"), home("two")})
	store.UpdateHostProjects("host-b", []remote.ProjectSummary{{ID: "three", Name: "three", BotHome: true, HostID: "host-b"}})
	store.UpdateHostProjects("host-a", []remote.ProjectSummary{home("two")})
	got := map[string]bool{}
	for _, p := range store.ProjectList() {
		got[p.ID] = true
	}
	if got["one"] || !got["two"] || !got["three"] {
		t.Fatalf("projects after host-a dropped one = %v", got)
	}
}

// A human press spans frames. The dialog content must keep its nodes while
// nothing it shows changed, or the button is replaced between pointer down
// and up and the click never lands.
func TestBotProjectDialogButtonsTakeSlowClicks(t *testing.T) {
	settingsFile(t)
	a, _ := appWithDocs(newMemDocStore())
	a.localHostEndpoint = &remote.LocalEndpoint{HostID: "execution-host"}
	a.projects = []Project{
		{ID: "lead-home", Name: "Lead storage", BotHome: true, Bots: []Bot{{ID: "lead", ProjectID: "lead-home", Name: "Lead"}}},
		{ID: "helper-home", Name: "Helper storage", BotHome: true, Bots: []Bot{{ID: "helper", ProjectID: "helper-home", Name: "Helper"}}},
		{ID: "client", Name: "Client", Path: "/code/client", HostID: "execution-host", OwnerHomeID: "lead-home", OwnerBotID: "lead"},
	}
	a.projectsLoaded = true
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	a.openBotProjects("helper-home", "helper")
	tt.Frame()
	slowClick := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %s among %v", label, tt.Texts())
		}
		tt.PressButton(r.Center(), 0, 1)
		tt.Frame()
		tt.ReleaseButton(r.Center(), 0)
		tt.Frame()
	}
	slowClick("change bot owner client")
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), i18n.T("Transfer ownership", "转移所有权")) {
		t.Fatalf("slow click on Change owner did not open the confirmation: %v", tt.Texts())
	}
	slowClick("cancel bot owner")
	if _, ok := tt.Find("change bot owner client"); !ok {
		t.Fatalf("slow click on Cancel did not return to the project list: %v", tt.Texts())
	}
	slowClick("close bot projects")
	tt.Frame()
	if a.botProjectsDialog.open {
		t.Fatal("slow click on Done did not close the dialog")
	}
	if _, ok := tt.Find("bot project client"); ok {
		t.Fatal("the closed dialog is still drawn")
	}
}
