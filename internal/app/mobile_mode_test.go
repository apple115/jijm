package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/memory"
	"jijm/internal/remote"
)

func TestNewMobilePureRemoteGuards(t *testing.T) {
	a := NewMobile()
	if !a.mobileMode {
		t.Fatal("NewMobile() did not set mobileMode")
	}
	if !a.mobileUI.ipadSidebarOpen {
		t.Fatal("expected iPad sidebar open by default")
	}
	if !a.mobileUI.foreground.Load() {
		t.Fatal("expected mobile foreground true by default")
	}
	if a.isLocalHostID("local") || a.isLocalHostID("") {
		t.Fatal("mobileMode must never treat a host ID as local")
	}
	// startHousekeeping must be a no-op in mobileMode even without a UI context.
	a.startHousekeeping()
}

func TestHandleMobileURLAndNavigation(t *testing.T) {
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	a := NewMobile()
	// Invalid pairing URL must set an error message without panicking.
	a.HandleMobileURL("jijm://pair?bad=1")
	if a.mobileUI.pairErr == "" {
		t.Fatal("expected pairErr for invalid pairing URL")
	}

	// Empty or unrelated URLs are ignored cleanly.
	prevErr := a.mobileUI.pairErr
	a.HandleMobileURL("https://example.com/chat/abc")
	if a.mobileUI.pairErr != prevErr {
		t.Fatal("unrelated URL should not change pairErr")
	}

	// Deep linking to a chat pushes onto phoneStack and switches activeMod.
	a.HandleMobileURL("jijm://chat/chat-123")
	top := a.phoneTopRoute()
	if top.kind != phoneRouteChat || top.chatID != "chat-123" {
		t.Fatalf("unexpected phoneTopRoute: %+v", top)
	}
	if a.mobileUI.activeMod != mobileModChat {
		t.Fatalf("expected activeMod mobileModChat, got %v", a.mobileUI.activeMod)
	}

	a.phonePop()
	if got := a.phoneTopRoute().kind; got != phoneRouteList {
		t.Fatalf("expected phoneRouteList after pop, got %v", got)
	}
}

func TestMobileNewChatForProjectAndGeneral(t *testing.T) {
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	store, err := openProjectionStore(filepath.Join(dir, "cache"))
	if err != nil {
		t.Fatalf("openProjectionStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const (
		primaryHostID = "0123456789abcdef"
		secondHostID  = "fedcba9876543210"
	)

	if err := store.UpsertProject(core.Project{ID: "proj-bound", Name: "Bound", HostID: secondHostID}); err != nil {
		t.Fatalf("UpsertProject(proj-bound): %v", err)
	}
	if err := store.UpsertProject(core.Project{ID: "proj-legacy", Name: "Legacy"}); err != nil {
		t.Fatalf("UpsertProject(proj-legacy): %v", err)
	}

	validHost := func(id, name, kind string) remoteHostRecord {
		return remoteHostRecord{
			HostID:          id,
			Name:            name,
			Kind:            kind,
			Addrs:           []string{"127.0.0.1:47800"},
			CertFingerprint: strings.Repeat("ab", 32),
			PSK:             base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, remote.PSKSize)),
			WorkspaceID:     "ws-test",
			DeviceID:        "dev-test",
		}
	}

	reg := newRemoteHostRegistry(filepath.Join(dir, "hosts.json"))
	if err := reg.upsert(validHost(primaryHostID, "Primary", "macos")); err != nil {
		t.Fatalf("upsert(primaryHostID): %v", err)
	}
	if err := reg.upsert(validHost(secondHostID, "Second", "linux")); err != nil {
		t.Fatalf("upsert(secondHostID): %v", err)
	}

	a := NewMobile()
	a.localDocs = store
	a.remoteHosts = newRemoteHostManager(reg, nil, remoteHostManagerConfig{})
	a.mobileNewChat("proj-bound")
	c := a.active()
	if c == nil || c.meta.ProjectID != "proj-bound" || c.meta.HostID != secondHostID {
		t.Fatalf("proj-bound chat = %+v, want project=proj-bound host=%s", c, secondHostID)
	}
	if top := a.phoneTopRoute(); top.kind != phoneRouteChat || top.chatID != c.meta.ID {
		t.Fatalf("phoneTopRoute after proj-bound = %+v, want chat %s", top, c.meta.ID)
	}

	a.mobileNewChat("proj-legacy")
	c = a.active()
	if c == nil || c.meta.ProjectID != "proj-legacy" || c.meta.HostID != primaryHostID {
		t.Fatalf("proj-legacy chat = %+v, want project=proj-legacy host=%s", c, primaryHostID)
	}

	a.mobileNewChat("")
	c = a.active()
	if c == nil || c.meta.ProjectID != "" || c.meta.HostID == "" {
		t.Fatalf("general chat = %+v, want empty project and non-empty host", c)
	}
	if a.newChatHostPicker {
		t.Fatal("mobileNewChat(\"\") must not open desktop host picker")
	}

	a.mobileNewChatOnHost("", secondHostID)
	c = a.active()
	if c == nil || c.meta.ProjectID != "" || c.meta.HostID != secondHostID {
		t.Fatalf("general chat on secondHostID = %+v, want empty project and host=%s", c, secondHostID)
	}
}

func TestMobileComposerSummaryAndCompactLayout(t *testing.T) {
	a := NewMobile()

	claudeDefault := newChatState("Default", "")
	if got := a.mobileComposerSummary(claudeDefault); got != "Claude · high" {
		t.Fatalf("claude default summary = %q, want %q", got, "Claude · high")
	}
	claudeDefault.meta.Effort = ""
	if got := a.mobileComposerSummary(claudeDefault); got != "Claude · Auto" {
		t.Fatalf("claude inherited effort summary = %q, want %q", got, "Claude · Auto")
	}

	sonnet := newChatState("Sonnet", "")
	sonnet.modelsLoaded = true
	sonnet.models = []claude.ModelInfo{{Value: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5"}}
	sonnet.meta.Model = "claude-sonnet-4-5"
	sonnet.meta.Effort = "high"
	if got := a.mobileComposerSummary(sonnet); got != "Sonnet 4.5 · high" {
		t.Fatalf("sonnet high summary = %q, want %q", got, "Sonnet 4.5 · high")
	}

	opus := newChatState("Opus", "")
	opus.modelsLoaded = true
	opus.models = []claude.ModelInfo{{Value: "claude-opus-4-6", DisplayName: "Claude Opus 4.6"}}
	opus.meta.Model = "claude-opus-4-6"
	opus.meta.Effort = ""
	opus.meta.Mode = "bypassPermissions"
	if got := a.mobileComposerSummary(opus); got != "Opus 4.6 · Bypass" {
		t.Fatalf("opus bypass summary = %q, want %q", got, "Opus 4.6 · Bypass")
	}

	codex := newChatState("Codex", "")
	codex.meta.Engine = "codex"
	codex.meta.Effort = ""
	if got := a.mobileComposerSummary(codex); got != "Codex · Auto" {
		t.Fatalf("codex default summary = %q, want %q", got, "Codex · Auto")
	}

	a.chats = []*chatState{sonnet}
	a.activeChatID = sonnet.meta.ID
	a.loadActiveMirror(sonnet)
	a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: sonnet.meta.ID})

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()

	for _, want := range []string{"composer.mobile.add", "composer.mobile.options", "send"} {
		rect, ok := tt.Find(want)
		if !ok {
			t.Fatalf("expected compact mobile control %q to be rendered", want)
		}
		if rect.X <= 200 {
			t.Fatalf("expected compact control %q grouped in right-hand easy zone (X > 200), got %+v", want, rect)
		}
	}
	capsule, ok := tt.Find("mobile composer capsule")
	if !ok {
		t.Fatal("expected mobile composer capsule to be rendered")
	}
	if capsule.H > 56 {
		t.Fatalf("expected single-row stadium capsule (H <= 56), got %+v", capsule)
	}
	if capsule.Y+capsule.H < 830 {
		t.Fatalf("expected capsule seated near bottom (Y+H >= 830), got %+v", capsule)
	}
	if capsule.X < 8 || capsule.W > 374 {
		t.Fatalf("expected horizontal margin around capsule (X >= 8, W <= 374), got %+v", capsule)
	}
	for _, unwanted := range []string{
		"chat engine", "chat model", "chat effort", "chat permission",
		"composer attach image", "composer attach file",
		"composer camera", "composer paste image", "composer sketch", "composer dictation",
	} {
		if _, ok := tt.Find(unwanted); ok {
			t.Fatalf("desktop/expanded control %q must not appear directly in compact mobile composer", unwanted)
		}
	}

	if err := tt.Click("composer.mobile.options"); err != nil {
		t.Fatalf("click composer.mobile.options: %v", err)
	}
	tt.Frame()
	if !a.mobileUI.composerOptsOpen {
		t.Fatal("expected composerOptsOpen to become true after clicking options pill")
	}
	if _, ok := tt.Find("mobile composer options"); !ok {
		t.Fatal("expected mobile composer options panel to open")
	}
}

func TestMobileComposerExpandedDecision(t *testing.T) {
	cases := []struct {
		name  string
		draft string
		width float32
		font  float32
		want  bool
	}{
		{"empty", "", 390, 13, false},
		{"short CJK fits the single row", strings.Repeat("优化", 5), 390, 13, false},
		{"long CJK wraps the single row", strings.Repeat("那我觉得需要优化一下", 8), 390, 13, true},
		{"short ASCII", strings.Repeat("hello ", 3), 390, 13, false},
		{"long ASCII", strings.Repeat("hello world ", 6), 390, 13, true},
		{"explicit newline", "a\nb", 390, 13, true},
		{"same draft fits a wide window", strings.Repeat("那我觉得需要优化一下", 2), 800, 13, false},
		{"unknown window stays single row", strings.Repeat("那我觉得需要优化一下", 8), 0, 13, false},
	}
	for _, tc := range cases {
		if got := mobileComposerExpanded(tc.draft, tc.width, tc.font); got != tc.want {
			t.Errorf("%s: mobileComposerExpanded(%q, %v, %v) = %v, want %v", tc.name, tc.draft, tc.width, tc.font, got, tc.want)
		}
	}
}

// A long draft must not wrap inside the left-hand column the trailing
// controls leave behind: the capsule stacks, the field takes the full
// width, and the controls move below it. Clearing the draft returns to the
// single row.
func TestMobileComposerLongDraftStacksFullWidth(t *testing.T) {
	a := NewMobile()
	sonnet := newChatState("Sonnet", "")
	sonnet.modelsLoaded = true
	sonnet.models = []claude.ModelInfo{{Value: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5"}}
	sonnet.meta.Model = "claude-sonnet-4-5"
	sonnet.meta.Effort = "high"
	a.chats = []*chatState{sonnet}
	a.activeChatID = sonnet.meta.ID
	a.loadActiveMirror(sonnet)
	a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: sonnet.meta.ID})

	tt := ui.NewTester(a.MobileView, 390, 844)
	a.draft = strings.Repeat("那我觉得需要优化一下的", 8)
	tt.Frame()

	field, ok := tt.Find("message")
	if !ok {
		t.Fatal("expected composer text field to be rendered")
	}
	send, ok := tt.Find("send")
	if !ok {
		t.Fatal("expected send button to be rendered")
	}
	if field.W <= 300 {
		t.Fatalf("expected long draft field to take the full capsule width (W > 300), got %+v", field)
	}
	if send.Y <= field.Y {
		t.Fatalf("expected send button below the stacked field, field %+v send %+v", field, send)
	}
	if send.X <= 300 {
		t.Fatalf("expected send button in the right-hand zone below the field, got %+v", send)
	}

	a.draft = ""
	tt.Frame()
	capsule, ok := tt.Find("mobile composer capsule")
	if !ok {
		t.Fatal("expected mobile composer capsule to be rendered after clearing draft")
	}
	if capsule.H > 56 {
		t.Fatalf("expected cleared draft to return to the single-row capsule (H <= 56), got %+v", capsule)
	}
	field, _ = tt.Find("message")
	send, _ = tt.Find("send")
	if send.Y < field.Y || send.Y > field.Y+field.H {
		t.Fatalf("expected send button beside the field in single-row mode, field %+v send %+v", field, send)
	}
}

func TestMobilePhoneBottomDockAndCollapsibleFlatList(t *testing.T) {
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	a := NewMobile()
	a.projects = []Project{{ID: "p1", Name: "Alpha"}}
	c1 := newChatState("First chat", "p1")
	c2 := newChatState("Second chat", "p1")
	a.chats = []*chatState{c1, c2}
	a.activeChatID = c1.meta.ID

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()

	for _, want := range []string{"phone.dock", "phone.tab.chat", "phone.tab.activity", "phone.scrubber.edge"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected element %q", want)
		}
	}
	if _, ok := tt.Find("phone.header"); ok {
		t.Fatal("headerless Home must not render phone.header")
	}
	if _, ok := tt.Find("phone.screenCast"); ok {
		t.Fatal("phone.screenCast moved into right-edge scrubber, not top header")
	}
	moreRect, ok := tt.Find("phone.more")
	if !ok || moreRect.Y <= 750 || moreRect.X >= 60 {
		t.Fatalf("expected low-frequency phone.more far bottom-left (X < 60, Y > 750), got ok=%v rect=%+v", ok, moreRect)
	}
	for _, rightAction := range []string{"phone.tab.chat", "phone.tab.activity", "phone.searchToggle", "phone.newChat"} {
		rect, ok := tt.Find(rightAction)
		if !ok {
			t.Fatalf("expected right-aligned dock action %q", rightAction)
		}
		if rect.Y <= 750 || rect.X < 100 {
			t.Fatalf("expected %q in right-hand bottom dock (X >= 100, Y > 750), got rect %+v", rightAction, rect)
		}
	}
	if newRect, ok := tt.Find("phone.newChat"); !ok || newRect.X <= 320 {
		t.Fatalf("expected phone.newChat rightmost (X > 320), got ok=%v rect=%+v", ok, newRect)
	}
	swRect, ok := tt.Find("phone.group.p1")
	if !ok {
		t.Fatal("expected left-aligned project group header phone.group.p1")
	}
	if swRect.X > 24 {
		t.Fatalf("expected phone.group.p1 left-aligned (X <= 24), got %+v", swRect)
	}
	if _, ok := tt.Find("phone.projectNewChat.p1"); ok {
		t.Fatal("per-project inline '+' button phone.projectNewChat.p1 should be removed")
	}
	hdrRect, ok := tt.Find("phone.oneuiHeader")
	if !ok || hdrRect.H < 180 {
		t.Fatalf("expected One UI breathing header phone.oneuiHeader (H >= 180), got ok=%v rect=%+v", ok, hdrRect)
	}
	c1Rect, ok := tt.Find("phone.chat." + c1.meta.ID)
	if !ok {
		t.Fatalf("expected chat row %s to be visible", c1.meta.ID)
	}
	if c1Rect.Y < 200 {
		t.Fatalf("expected first chat row pushed into reachable zone (Y >= 200), got %+v", c1Rect)
	}

	// Breathing header collapses automatically while searching or viewing Archive.
	a.mobileUI.phoneSearchOn = true
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("phone.oneuiHeader"); ok {
		t.Fatal("phone.oneuiHeader must collapse while search is active")
	}
	a.mobileUI.phoneSearchOn = false
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("phone.oneuiHeader"); !ok {
		t.Fatal("expected phone.oneuiHeader restored after closing search")
	}
	a.mobileUI.phoneArchive = true
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("phone.oneuiHeader"); ok {
		t.Fatal("phone.oneuiHeader must collapse while viewing archive")
	}
	a.mobileUI.phoneArchive = false
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("phone.oneuiHeader"); !ok {
		t.Fatal("expected phone.oneuiHeader restored after exiting archive")
	}

	// Tapping a group header collapses/expands that group instead of opening the sheet.
	a.projects = append(a.projects, Project{ID: "p2", Name: "Beta"})
	c3 := newChatState("Beta chat", "p2")
	a.chats = append(a.chats, c3)
	a.viewSerial++
	tt.Frame()
	if err := tt.Click("phone.group.p1"); err != nil {
		t.Fatalf("collapse p1 group: %v", err)
	}
	tt.Frame()
	if a.mobileUI.phoneProjectSheet {
		t.Fatal("group header click must not open phone.projectSheet")
	}
	if !a.mobileUI.phoneCollapsed["p1"] {
		t.Fatal("expected p1 group collapsed after clicking phone.group.p1")
	}
	if _, ok := tt.Find("phone.chat." + c1.meta.ID); ok {
		t.Fatal("expected p1 chat hidden while p1 group is collapsed")
	}
	if _, ok := tt.Find("phone.chat." + c3.meta.ID); !ok {
		t.Fatal("expected p2 chat to remain visible while p1 group is collapsed")
	}
	if err := tt.Click("phone.group.p1"); err != nil {
		t.Fatalf("expand p1 group: %v", err)
	}
	tt.Frame()
	if a.mobileUI.phoneCollapsed["p1"] {
		t.Fatal("expected p1 group expanded after second click")
	}
	if _, ok := tt.Find("phone.chat." + c1.meta.ID); !ok {
		t.Fatal("expected p1 chat visible again after expanding p1 group")
	}

	// Opening the bottom project sheet programmatically still filters projects cleanly.
	a.mobileUI.phoneProjectSheet = true
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("phone.projectSheet"); !ok {
		t.Fatal("expected phone.projectSheet to open")
	}
	if err := tt.Click("phone.projectSheet.item.p2"); err != nil {
		t.Fatalf("select Beta project in sheet: %v", err)
	}
	tt.Frame()
	if a.mobileUI.phoneProjectSheet {
		t.Fatal("expected project sheet to close after selecting project")
	}
	if _, ok := tt.Find("phone.chat." + c1.meta.ID); ok {
		t.Fatal("expected p1 chat hidden when filtered to p2")
	}
	if _, ok := tt.Find("phone.chat." + c3.meta.ID); !ok {
		t.Fatal("expected p2 chat visible when filtered to p2")
	}
	if err := tt.Click("phone.clearProjectFilter"); err != nil {
		t.Fatalf("clear project filter pill: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("phone.chat." + c1.meta.ID); !ok {
		t.Fatal("expected p1 chat visible again after clearing project filter")
	}
}

func TestMobilePhoneInteractiveSwipeBack(t *testing.T) {
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	a := NewMobile()
	c1 := newChatState("Swipe chat", "")
	c2 := newChatState("Second chat", "")
	a.chats = []*chatState{c1, c2}
	a.activeChatID = c1.meta.ID
	a.loadActiveMirror(c1)

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()

	a.mobileOpenChat(c1.meta.ID)
	tt.Advance(time.Second)

	r := a.mobilePhoneRouter()
	if r.Transition != ui.PageSlide || r.SystemStack {
		t.Fatalf("unexpected router config: Transition=%v SystemStack=%v", r.Transition, r.SystemStack)
	}
	if got := r.Path(); got != "/chat/"+c1.meta.ID {
		t.Fatalf("router path after open = %q, want /chat/%s", got, c1.meta.ID)
	}

	// Interactive back gesture peeks the previous list route underneath, and
	// cancelling snaps back to the chat page.
	back := r.BeginBack()
	if back == nil {
		t.Fatal("expected BeginBack() to return a live gesture on /chat")
	}
	back.Update(0.4)
	tt.Frame()
	if _, ok := tt.Find("phone.dock"); !ok {
		t.Fatal("expected list view phone.dock peeking underneath during interactive back gesture")
	}
	back.Cancel()
	tt.Advance(time.Second)
	if got := a.phoneTopRoute().kind; got != phoneRouteChat {
		t.Fatalf("cancelled interactive back popped route unexpectedly: %v (path=%q)", got, r.Path())
	}

	// Edge swipe and programmatic router navigation must be disabled while
	// Sketch overlay is open.
	a.mobileUI.sketchOpen = true
	a.publishUI()
	tt.Frame()
	if !r.DisableEdgeSwipe {
		t.Fatal("expected DisableEdgeSwipe=true while sketchOpen is true")
	}
	tt.Key(0, ui.KeyBack)
	tt.Advance(time.Second)
	if got := a.phoneTopRoute().kind; got != phoneRouteChat {
		t.Fatalf("back key during sketch overlay popped router: %v (path=%q)", got, r.Path())
	}

	a.mobileUI.sketchOpen = false
	a.publishUI()
	tt.Frame()
	if r.DisableEdgeSwipe {
		t.Fatal("expected DisableEdgeSwipe=false after closing sketch overlay")
	}

	// Completing the interactive back gesture pops back to the list route.
	back = r.BeginBack()
	if back == nil {
		t.Fatal("expected BeginBack() to return a live gesture after closing overlay")
	}
	back.Update(0.75)
	tt.Frame()
	back.Finish()
	tt.Advance(time.Second)
	if got := r.Path(); got != "/" {
		t.Fatalf("finished interactive back path = %q, want /", got)
	}
	if got := a.phoneTopRoute().kind; got != phoneRouteList {
		t.Fatalf("finished interactive back route = %v, want phoneRouteList", got)
	}

	// System/hardware back key also pops pushed routes back to root.
	a.mobileOpenChat(c2.meta.ID)
	tt.Advance(time.Second)
	tt.Key(0, ui.KeyBack)
	tt.Advance(time.Second)
	if got := r.Path(); got != "/" {
		t.Fatalf("KeyBack path = %q, want /", got)
	}
}

func TestMobileRefactoredScreensLayoutAndReachability(t *testing.T) {
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	a := NewMobile()
	a.projects = []Project{{ID: "p1", Name: "Alpha"}}
	c1 := newChatState("Alpha chat", "p1")
	botChat := newChatState("Ops", "p1")
	botChat.meta.Role = ChatRoleBot
	botChat.meta.BotID = "b1"
	a.chats = []*chatState{c1, botChat}
	a.activeChatID = c1.meta.ID
	a.loadActiveMirror(c1)

	reg := newRemoteHostRegistry(filepath.Join(dir, "hosts.json"))
	_ = reg.upsert(remoteHostRecord{
		HostID:          "0123456789abcdef",
		Name:            "Studio",
		Kind:            "macos",
		Addrs:           []string{"100.64.0.1:47800"},
		CertFingerprint: strings.Repeat("cd", 32),
		PSK:             base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{2}, remote.PSKSize)),
		WorkspaceID:     "ws-1",
		DeviceID:        "dev-1",
	})
	a.remoteHosts = newRemoteHostManager(reg, nil, remoteHostManagerConfig{})

	// 1. Standalone headerless Terminal route (tabs live in right-edge scrubber, Keyboard pinned right).
	bucket := a.chatTerminalBucketFor(c1.meta.ID)
	bucket.open = true
	bucket.active = "term-1"
	bucket.items = []chatTerminalInfo{
		{Address: "term-1", Name: "zsh 1", Status: "running"},
		{Address: "term-2", Name: "logs", Status: "running"},
	}
	a.phonePush(phoneRoute{kind: phoneRouteTerminal, chatID: c1.meta.ID})
	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Advance(time.Second)
	for _, removed := range []string{"mobile.terminal.tabBar", "term.back", "wb.tab.0", "wb.tab.1", "wb.tab.2", "wb.tab.3"} {
		if _, ok := tt.Find(removed); ok {
			t.Fatalf("element %q must not appear inside headerless phone Terminal view", removed)
		}
	}
	if _, ok := tt.Find("term key esc"); !ok {
		t.Fatal("expected term key esc in terminal accessory bar")
	}
	kbRect, ok := tt.Find("term key focus")
	if !ok || kbRect.X <= 290 {
		t.Fatalf("expected term key focus pinned far right (X > 290), got ok=%v rect=%+v", ok, kbRect)
	}
	if _, ok := tt.Find("phone.scrubber.edge"); !ok {
		t.Fatal("expected right-edge scrubber on Terminal view")
	}

	// 1a. Chat header keeps only low-frequency chat.more (switching lives in right-edge scrubber).
	a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: c1.meta.ID})
	tt.Advance(time.Second)
	if _, ok := tt.Find("chat.more"); !ok {
		t.Fatal("expected low-frequency chat.more in Chat header")
	}
	for _, removed := range []string{"chat.back", "chat.terminal", "chat.screenCast"} {
		if _, ok := tt.Find(removed); ok {
			t.Fatalf("high-frequency control %q should move off Chat header into right-edge scrubber", removed)
		}
	}
	if _, ok := tt.Find("phone.scrubber.edge"); !ok {
		t.Fatal("expected right-edge scrubber on Chat view")
	}

	// 1b. Workbench holds Changes / Files / Cron only (no Terminal tab).
	a.mobileUI.phoneWBTab = wbTabGit
	a.phonePush(phoneRoute{kind: phoneRouteWorkbench, chatID: c1.meta.ID})
	tt.Advance(time.Second)
	if _, ok := tt.Find("wb.back"); !ok {
		t.Fatal("expected wb.back in workbench header")
	}
	if _, ok := tt.Find("wb.tab.0"); ok {
		t.Fatal("Terminal tab wb.tab.0 must not appear inside Workbench")
	}
	for _, id := range []string{"wb.tab.1", "wb.tab.2", "wb.tab.3"} {
		rect, ok := tt.Find(id)
		if !ok {
			t.Fatalf("expected workbench bottom tab %q", id)
		}
		if rect.Y <= 750 {
			t.Fatalf("expected workbench tab %q at bottom (Y > 750), got %+v", id, rect)
		}
	}

	// 1c. Redesigned portrait Remote Control (detached trackpad + camera math).
	a.mobileUI.castOpen = true
	a.castClient.phase = castPlaying
	a.castClient.sourceAspect = 1000.0 / 1320.0
	a.castClient.camera = newCastCamera()
	a.publishUI()
	tt.Frame()
	for _, want := range []string{
		"cast.apps",
		"cast.keyboardToggle",
		"cast.lockToggle",
		"cast.close",
		"cast.trackpad",
		"cast.panHandle",
	} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected portrait remote control element %q", want)
		}
	}
	if err := tt.Click("cast.keyboardToggle"); err != nil {
		t.Fatalf("click cast.keyboardToggle: %v", err)
	}
	tt.Frame()
	for _, want := range []string{"cast.textInput", "cast.sendText", "cast.keyboardHide"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected keyboard control %q when cast keyboard is open", want)
		}
	}
	// A two-finger pinch on the cast stage zooms in. iOS/Android and
	// macOS deliver pinch only as OnPinch, never as raw Touch events.
	stageRect, ok := tt.Find("cast.stageOverlay")
	if !ok {
		t.Fatal("expected cast stage overlay")
	}
	tt.Pinch(ui.Point{X: stageRect.X + stageRect.W/2, Y: stageRect.Y + stageRect.H/4}, 2)
	tt.Frame()
	if a.castClient.camera.zoom <= 1 {
		t.Fatalf("expected pinch to zoom the cast stage, zoom=%v", a.castClient.camera.zoom)
	}
	if _, ok := tt.Find("cast.resetZoom"); !ok {
		t.Fatal("expected 1x reset-zoom chip after pinch")
	}

	a.mobileUI.castOpen = false
	a.castClient.keyboardOpen = false
	a.castClient.camera = newCastCamera()
	a.publishUI()

	// Verify castCamera zoom/viewport & pointer acceleration helpers.
	cam := newCastCamera()
	fit := cam.image(1.6, 378, 500)
	if fit.W <= 0 || fit.H <= 0 || fit.X < 0 || fit.Y < 0 {
		t.Fatalf("unexpected fitted cast image rect: %+v", fit)
	}
	cam.zoomTo(2, 1.6, 378, 500)
	vp := cam.viewport(1.6, 378, 500, 2)
	if vp.Region.Width <= 0 || vp.Region.Width > 1 || vp.PixelsWide < 16 {
		t.Fatalf("unexpected zoomed viewport: %+v", vp)
	}
	slowDX, _ := castDetachedDelta(10, 0, 390, 378, fit.W, fit.H, 1.35, 0)
	fastDX, _ := castDetachedDelta(10, 0, 390, 378, fit.W, fit.H, 1.35, 1000)
	if !(fastDX > slowDX) {
		t.Fatalf("expected pointer acceleration fastDX (%v) > slowDX (%v)", fastDX, slowDX)
	}

	// 2. Sketch top-right close/actions and bottom thumb bar + clear confirmation.
	a.mobileUI.sketchOpen = true
	a.publishUI()
	tt.Frame()
	closeRect, ok := tt.Find("sketch.close")
	if !ok || closeRect.X <= 300 || closeRect.Y >= 60 {
		t.Fatalf("expected sketch.close top-right, got ok=%v rect=%+v", ok, closeRect)
	}
	sendRect, ok := tt.Find("sketch.send")
	if !ok || sendRect.X <= 250 || sendRect.Y <= 700 {
		t.Fatalf("expected sketch.send bottom-right, got ok=%v rect=%+v", ok, sendRect)
	}
	for _, want := range []string{"sketch.undo", "sketch.redo", "sketch.more", "sketch.tool.pen", "sketch.tool.eraser"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected sketch control %q", want)
		}
	}
	a.mobileSketch.confirmClear = true
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("sketch.clear.confirm"); !ok {
		t.Fatal("expected sketch.clear.confirm when confirmClear is true")
	}
	if err := tt.Click("sketch.clear.confirm"); err != nil {
		t.Fatalf("click sketch.clear.confirm: %v", err)
	}
	tt.Frame()
	if a.mobileSketch.confirmClear {
		t.Fatal("expected confirmClear to reset after confirming clear")
	}
	a.mobileUI.sketchOpen = false

	// 3. Mobile Settings reachability.
	a.phonePush(phoneRoute{kind: phoneRouteSettings})
	tt.Advance(time.Second)
	for _, want := range []string{
		"settings.host.more.0123456789abcdef",
		"settings.scanQR",
		"settings.pairField",
		"settings.pairSubmit",
		"settings.theme.dark",
		"settings.lang.en",
		"settings.notifications",
	} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected mobile settings control %q", want)
		}
	}
	if _, ok := tt.Find("phone.scrubber.edge"); ok {
		t.Fatal("right-edge scrubber must stay hidden on Settings")
	}

	// 4. iPad 4 primary module tabs + More menu + inline Bot Goals tab.
	a.botSurface = botSurfaceState{
		goalsProjectID: "p1",
		goalsBotID:     "b1",
		goalsLoaded:    true,
		goals: []memory.Goal{{
			ID:        "g-ipad",
			ProjectID: "p1",
			Title:     "Inline mobile goal",
			Status:    memory.GoalActive,
			Plan:      []memory.PlanStep{{Text: "Step 1", Done: true}, {Text: "Step 2"}},
			Updated:   time.Now(),
		}},
	}
	a.mobileUI.activeMod = mobileModBot
	a.mobileUI.ipadBotTab = 2
	a.activeChatID = botChat.meta.ID
	a.publishUI()

	ttPad := ui.NewTester(a.MobileView, 1024, 768)
	ttPad.Frame()
	for _, want := range []string{"pad.mod.chat", "pad.mod.bot", "pad.mod.git", "pad.mod.terminal", "pad.mod.more"} {
		if _, ok := ttPad.Find(want); !ok {
			t.Fatalf("expected iPad module bar control %q", want)
		}
	}
	for _, removed := range []string{"pad.mod.files", "pad.mod.cron", "pad.mod.screencast", "pad.mod.sketch", "pad.mod.settings"} {
		if _, ok := ttPad.Find(removed); ok {
			t.Fatalf("secondary module %q should live inside pad.mod.more menu, not directly in bar", removed)
		}
	}
	if a.botSurface.goalsOpen {
		t.Fatal("inline Bot Goals tab must not open the modal dialog")
	}
	if _, ok := ttPad.Find("goal title g-ipad Inline mobile goal"); !ok {
		t.Fatalf("expected inline goal to render inside Bot Goals tab, texts=%q", ttPad.Texts())
	}
}

// TestMobileSettingsHostMoreTapSurvivesPublish: a finger held on the
// paired-host ⋯ past the scroll press delay still opens its menu when
// publishUI ticks (housekeeping every 350ms while a chat works) land
// between the press and the lift. The host rows rebuild only when the
// host signature changes, so the tick recreates nothing under the finger.
func TestMobileSettingsHostMoreTapSurvivesPublish(t *testing.T) {
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	reg := newRemoteHostRegistry(filepath.Join(dir, "hosts.json"))
	_ = reg.upsert(remoteHostRecord{
		HostID:          "0123456789abcdef",
		Name:            "Studio",
		Kind:            "macos",
		Addrs:           []string{"100.64.0.1:47800"},
		CertFingerprint: strings.Repeat("cd", 32),
		PSK:             base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{2}, remote.PSKSize)),
		WorkspaceID:     "ws-1",
		DeviceID:        "dev-1",
	})
	a := NewMobile()
	a.remoteHosts = newRemoteHostManager(reg, nil, remoteHostManagerConfig{})

	a.phonePush(phoneRoute{kind: phoneRouteSettings})
	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Advance(time.Second)

	rect, ok := tt.Find("settings.host.more.0123456789abcdef")
	if !ok {
		t.Fatalf("expected the host ⋯ button, texts=%q", tt.Texts())
	}
	tt.FingerDown(rect.Center())
	tt.Advance(150 * time.Millisecond) // past the 100ms scroll press delay
	for range 3 {
		a.publishUI()
		tt.Frame()
	}
	tt.FingerUp(rect.Center())
	tt.Frame()
	if !tt.HasText("Reconnect") {
		t.Fatalf("host ⋯ tap lost to a publish tick: texts=%q", tt.Texts())
	}

	item, ok := tt.Find("Details")
	if !ok {
		t.Fatalf("expected a Details menu item, texts=%q", tt.Texts())
	}
	tt.FingerDown(item.Center())
	tt.Frame()
	tt.FingerUp(item.Center())
	tt.Frame()
	if a.mobileUI.expandedHostID != "0123456789abcdef" {
		t.Fatalf("Details tap did not expand the host: %q", a.mobileUI.expandedHostID)
	}
}

func TestAgentChangeFilesRemotePathNormalization(t *testing.T) {
	a := NewMobile()
	a.projects = []Project{{ID: "p1", Name: "remote", Path: "/srv/project", HostID: "0123456789abcdef"}}
	a.projectsLoaded = true
	chat := newChatState("work", "p1")
	chat.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "edit"},
		{ID: "t1", Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"/srv/project/internal/app/view.go","old_string":"one\n","new_string":"two\n"}`)},
		{ID: "t2", Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true,
			ToolInput: json.RawMessage(`{"file_path":"internal/app/view.go","old_string":"two\n","new_string":"three\n"}`)},
	}
	chat.touchItems()
	a.chats = []*chatState{chat}
	a.activeChatID = chat.meta.ID
	a.loadActiveMirror(chat)

	origin := a.chatFileOriginFor(chat)
	if !isRemoteFilesTarget(origin.Target) {
		t.Fatalf("expected remote target, got %+v", origin.Target)
	}
	files := a.agentChangeFiles()
	if len(files) != 1 {
		t.Fatalf("expected absolute and relative remote edits to merge into 1 file, got %d: %+v", len(files), files)
	}
	wantKey := agentChangeKeyFor(origin, "internal/app/view.go")
	if files[0].key() != wantKey {
		t.Fatalf("remote file key = %q, want %q", files[0].key(), wantKey)
	}
	if len(files[0].Ops) != 2 {
		t.Fatalf("expected 2 merged ops, got %+v", files[0].Ops)
	}
}

func TestMobileChatChangedFilesInlineExpand(t *testing.T) {
	settingsFile(t)
	root := t.TempDir()
	a := NewMobile()
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: root}}
	a.projectsLoaded = true
	chat := newChatState("mobile inline diff", "p1")
	origin := a.chatFileOriginFor(chat)
	files := []chatFileRef{
		{
			Path:           filepath.Join(root, "f1.go"),
			Tool:           true,
			Counted:        true,
			Added:          1,
			Deleted:        1,
			BeforeSnapshot: "b1",
			AfterSnapshot:  "a1",
			BeforeText:     "package p\nvar x = 1\n",
			AfterText:      "package p\nvar x = 2\n",
			Ops:            []chatFileEdit{{Kind: "replace", OldText: "var x = 1\n", NewText: "var x = 2\n"}},
		},
		{
			Path:    filepath.Join(root, "f2.go"),
			Tool:    true,
			Counted: true,
			Added:   1,
			Deleted: 1,
			Ops:     []chatFileEdit{{Kind: "replace", OldText: "oldLine()\n", NewText: "newLine()\n"}},
		},
	}
	for i := 3; i <= 7; i++ {
		files = append(files, chatFileRef{
			Path:    filepath.Join(root, fmt.Sprintf("f%d.go", i)),
			Tool:    true,
			Counted: true,
			Added:   1,
			Ops:     []chatFileEdit{{Kind: "replace", OldText: "a\n", NewText: "b\n"}},
		})
	}
	chat.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "edit files"},
		{ID: "tool:batch", Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true, FileOrigin: origin, Files: files},
		{ID: "as:files", Kind: ChatAssistant, Text: "done", FileOrigin: origin},
	}
	chat.touchItems()
	a.chats = []*chatState{chat}

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()
	a.mobileOpenChat(chat.meta.ID)
	tt.Frame()
	tt.Advance(time.Second)

	if !tt.HasText("改动 7 个文件") {
		t.Fatalf("expected collapsed 7-file summary, texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("chat file f1.go"); ok {
		t.Fatalf("expected 7-file list to start collapsed, texts=%q", tt.Texts())
	}

	if err := tt.Click("chat changes as:files"); err != nil {
		t.Fatalf("expand changed files list: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("chat file f1.go"); !ok {
		t.Fatalf("expected f1.go row after expanding list, texts=%q", tt.Texts())
	}

	// Expand snapshot-backed f1.go inline without leaving the chat route.
	if err := tt.Click("chat file f1.go"); err != nil {
		t.Fatalf("expand f1.go inline: %v", err)
	}
	tt.Frame()
	if a.phoneTopRoute().kind != phoneRouteChat {
		t.Fatalf("expected to stay on phoneRouteChat, got %+v", a.phoneTopRoute())
	}
	if _, ok := tt.Find("agent change diff f1.go"); !ok {
		t.Fatalf("expected inline diff for f1.go, texts=%q", tt.Texts())
	}

	// Expand non-snapshot f2.go while offline: should fall back to edit snippets instead of hiding ops.
	if err := tt.Click("chat file f2.go"); err != nil {
		t.Fatalf("expand f2.go inline: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("agent change diff f2.go"); !ok {
		t.Fatalf("expected inline diff container for f2.go, texts=%q", tt.Texts())
	}
	if !tt.HasText("newLine()") {
		t.Fatalf("expected snippet fallback for offline f2.go, texts=%q", tt.Texts())
	}

	// Collapse f1.go again with a second tap.
	if err := tt.Click("chat file f1.go"); err != nil {
		t.Fatalf("collapse f1.go inline: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("agent change diff f1.go"); ok {
		t.Fatalf("expected f1.go inline diff to collapse on second tap")
	}

	// Re-expand f1.go and tap "open file" to navigate to Workbench Files.
	if err := tt.Click("chat file f1.go"); err != nil {
		t.Fatalf("re-expand f1.go inline: %v", err)
	}
	tt.Frame()
	if err := tt.Click("agent change open file f1.go"); err != nil {
		t.Fatalf("click open file inside inline diff: %v", err)
	}
	tt.Frame()
	if a.phoneTopRoute().kind != phoneRouteWorkbench || a.mobileUI.phoneWBTab != wbTabFiles {
		t.Fatalf("expected navigation to Workbench Files, route=%+v wbTab=%v", a.phoneTopRoute(), a.mobileUI.phoneWBTab)
	}
}

func TestMobileRightEdgeHairlineScrubber(t *testing.T) {
	// Pure vertical column geometry: Level 1 puts items above bottom × cancel.
	m1 := mobileVMenuLayout(620, 390, 844, 4, false)
	if m1.Right != 380 || m1.Left != 204 || m1.Top < 66 || m1.Top+m1.Height > 758 {
		t.Fatalf("unexpected L1 menu rect: %+v", m1)
	}
	midX := (m1.Left + m1.Right) / 2
	for i := 0; i < 4; i++ {
		ry := m1.Top + scrubMenuPad + float32(i)*scrubRowHeight + scrubRowHeight/2
		if got := mobileVMenuResolve(midX, ry, m1); got != i {
			t.Fatalf("L1 resolve row %d at y=%v = %d, want %d", i, ry, got, i)
		}
	}
	cancelY1 := m1.Top + scrubMenuPad + 4*scrubRowHeight + scrubSepHeight + scrubRowHeight/2
	if got := mobileVMenuResolve(midX, cancelY1, m1); got != -1 {
		t.Fatalf("L1 bottom cancel row = %d, want -1", got)
	}
	if got := mobileVMenuResolve(m1.Left-scrubHorizCancelLeft-10, m1.Top+20, m1); got != -1 {
		t.Fatalf("L1 far-left cancel = %d, want -1", got)
	}

	// Level 2 puts neutral × cancel header at top when short, sub-items below.
	m2 := mobileVMenuLayout(460, 390, 844, 4, true)
	cancelY2 := m2.Top + scrubMenuPad + scrubRowHeight/2
	if got := mobileVMenuResolve(midX, cancelY2, m2); got != -1 {
		t.Fatalf("L2 top cancel header = %d, want -1", got)
	}
	for i := 0; i < 4; i++ {
		ry := m2.Top + scrubMenuPad + scrubRowHeight + scrubSepHeight + float32(i)*scrubRowHeight + scrubRowHeight/2
		if got := mobileVMenuResolve(midX, ry, m2); got != i {
			t.Fatalf("L2 resolve row %d at y=%v = %d, want %d", i, ry, got, i)
		}
	}

	// Tall Level-2 menu (11 items) grows across the screen and anchors neutral
	// × cancel in the middle right under the finger.
	mTall := mobileVMenuLayout(450, 390, 844, 11, true)
	if mTall.Top < 58 || mTall.Top+mTall.Height > 786 {
		t.Fatalf("tall L2 menu out of screen bounds: %+v", mTall)
	}
	if mTall.CancelSlot <= 0 || mTall.CancelSlot >= 11 {
		t.Fatalf("expected middle CancelSlot for tall L2 menu, got %+v", mTall)
	}
	if got := mobileVMenuResolve(midX, 450, mTall); got != -1 {
		t.Fatalf("finger position on tall L2 menu should resolve to neutral cancel (-1), got %d", got)
	}
	_, _, afterStart := mobileVMenuCancelBounds(mTall)
	for i := 0; i < 11; i++ {
		var ry float32
		if i < mTall.CancelSlot {
			ry = mTall.Top + scrubMenuPad + float32(i)*scrubRowHeight + scrubRowHeight/2
		} else {
			ry = mTall.Top + scrubMenuPad + afterStart + float32(i-mTall.CancelSlot)*scrubRowHeight + scrubRowHeight/2
		}
		if got := mobileVMenuResolve(midX, ry, mTall); got != i {
			t.Fatalf("tall L2 resolve item %d at y=%v = %d, want %d (menu=%+v)", i, ry, got, i, mTall)
		}
	}

	// Home proj submenu lists more than 3 projects (All + default General + 8 projects = 10 items).
	aMany := NewMobile()
	aMany.mobileUI.scrubber.viewH = 844
	for i := 1; i <= 8; i++ {
		pid := fmt.Sprintf("pm%d", i)
		aMany.projects = append(aMany.projects, Project{ID: pid, Name: fmt.Sprintf("Proj %d", i)})
		aMany.chats = append(aMany.chats, newChatState(fmt.Sprintf("Chat %d", i), pid))
	}
	homeItems := aMany.mobileScrubItemsForRoute(phoneRoute{kind: phoneRouteList})
	if len(homeItems) == 0 || homeItems[0].subItems == nil {
		t.Fatalf("expected Home proj item with subItems, got %+v", homeItems)
	}
	wantSubs := 1 + len(aMany.historyGroups())
	if subs := homeItems[0].subItems(); len(subs) != wantSubs || wantSubs < 9 {
		t.Fatalf("expected %d Level-2 project items (All + %d groups), got %d", wantSubs, len(aMany.historyGroups()), len(subs))
	}

	a := NewMobile()
	fired := ""
	items := []mobileScrubItem{
		{id: "wb", label: "工作区", run: func() { fired = "wb" }},
		{id: "term", label: "终端", run: func() { fired = "term" }},
		{id: "cast", label: "远程控制", run: func() { fired = "cast" }},
		{id: "back", label: "返回列表", run: func() { fired = "back" }},
	}

	// Instant press-to-open: begins expanded at bottom × cancel.
	a.mobileScrubBegin(380, 620, 390, 844, items)
	if !a.mobileUI.scrubber.expanded || a.mobileUI.scrubber.level != 1 || a.mobileUI.scrubber.activeIdx != -1 {
		t.Fatalf("expected instant expanded L1 at bottom cancel, got %+v", a.mobileUI.scrubber)
	}
	// Sliding up onto row 1 and releasing executes "term" and resets state.
	m := a.mobileUI.scrubber.menu
	row1Y := m.Top + scrubMenuPad + scrubRowHeight + scrubRowHeight/2
	a.mobileScrubMove(m.Left+40, row1Y)
	if a.mobileUI.scrubber.activeIdx != 1 {
		t.Fatalf("expected activeIdx 1 at row 1, got %+v", a.mobileUI.scrubber)
	}
	a.mobileScrubEnd(false)
	if fired != "term" {
		t.Fatalf("release on row 1 fired %q, want \"term\"", fired)
	}
	if a.mobileUI.scrubber.expanded || a.mobileUI.scrubber.dragging {
		t.Fatalf("expected scrubber reset after release: %+v", a.mobileUI.scrubber)
	}

	// Sliding up then back down to bottom × cancel aborts cleanly.
	fired = ""
	a.mobileScrubBegin(380, 620, 390, 844, items)
	m = a.mobileUI.scrubber.menu
	a.mobileScrubMove(m.Left+40, m.Top+scrubMenuPad+scrubRowHeight/2)
	a.mobileScrubMove(m.Left+40, m.Top+m.Height-scrubMenuPad-scrubRowHeight/2)
	if a.mobileUI.scrubber.activeIdx != -1 {
		t.Fatalf("expected bottom cancel (-1), got %+v", a.mobileUI.scrubber)
	}
	a.mobileScrubEnd(false)
	if fired != "" {
		t.Fatalf("cancelled scrub must not fire any action, fired %q", fired)
	}

	// End-to-end dwell Level-2 project switching on Home (one continuous gesture).
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	a = NewMobile()
	a.projects = []Project{{ID: "p1", Name: "Alpha"}, {ID: "p2", Name: "Beta"}}
	c1 := newChatState("Alpha chat", "p1")
	c2 := newChatState("Beta chat", "p2")
	a.chats = []*chatState{c1, c2}
	a.activeChatID = c1.meta.ID
	a.loadActiveMirror(c1)

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()

	edge, ok := tt.Find("phone.scrubber.edge")
	if !ok {
		t.Fatal("expected right-edge scrubber on Home view")
	}
	ec := edge.Center()
	tt.FingerDown(ec)
	tt.Frame()
	if !a.mobileUI.scrubber.expanded || a.mobileUI.scrubber.level != 1 || a.mobileUI.scrubber.activeIdx != -1 {
		t.Fatalf("expected instant expanded L1 on FingerDown, got %+v", a.mobileUI.scrubber)
	}
	if _, ok := tt.Find("phone.scrubber.menu"); !ok {
		t.Fatal("expected phone.scrubber.menu vertical column")
	}
	if _, ok := tt.Find("phone.scrubber.cancel"); !ok {
		t.Fatal("expected phone.scrubber.cancel row")
	}
	projRect, ok := tt.Find("phone.scrubber.item.proj")
	if !ok {
		t.Fatal("expected phone.scrubber.item.proj in L1 vertical menu")
	}
	tt.FingerMove(projRect.Center())
	tt.Frame()
	if a.mobileUI.scrubber.activeIdx != 0 || a.mobileUI.scrubber.dwellIdx != 0 {
		t.Fatalf("expected dwelling on item 0 (proj), got active=%d dwell=%d", a.mobileUI.scrubber.activeIdx, a.mobileUI.scrubber.dwellIdx)
	}
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if a.mobileUI.scrubber.level != 2 || a.mobileUI.scrubber.activeIdx != -1 {
		t.Fatalf("expected L2 neutral cancel header after dwell, got level=%d active=%d", a.mobileUI.scrubber.level, a.mobileUI.scrubber.activeIdx)
	}
	betaRect, ok := tt.Find("phone.scrubber.item.p:p2")
	if !ok {
		t.Fatalf("expected Beta project row in L2 vertical menu, items=%+v", a.mobileUI.scrubber.items)
	}
	tt.FingerMove(betaRect.Center())
	tt.Frame()
	tt.FingerUp(betaRect.Center())
	tt.Frame()
	if a.mobileUI.phoneProjectFilter != "p2" {
		t.Fatalf("expected project filter p2 after one-swipe dwell switch, got %q", a.mobileUI.phoneProjectFilter)
	}
	if a.mobileUI.scrubber.expanded || a.mobileUI.scrubber.dragging {
		t.Fatalf("expected scrubber reset after L2 release: %+v", a.mobileUI.scrubber)
	}
}

// TestMobileScrubberEdgeReleaseDoesNotStick guards the stuck-expanded bug:
// the edge capture element used to live inside the overlay Dynamic, so the
// republish on expand rebuilt it mid-touch, the finger's release never
// reached the handler, and the expanded scrubber (PassThrough off, scrim
// over the page) stayed up eating taps on the Chat page.
func TestMobileScrubberEdgeReleaseDoesNotStick(t *testing.T) {
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	a := NewMobile()
	a.projects = []Project{{ID: "p1", Name: "Alpha"}}
	c1 := newChatState("Alpha chat", "p1")
	a.chats = []*chatState{c1}
	a.activeChatID = c1.meta.ID
	a.loadActiveMirror(c1)

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()
	a.mobileOpenChat(c1.meta.ID)
	tt.Advance(time.Second)
	tt.Frame()

	edge, ok := tt.Find("phone.scrubber.edge")
	if !ok {
		t.Fatal("expected right-edge scrubber on Chat view")
	}
	ec := edge.Center()

	tapStarter := func(step string) {
		t.Helper()
		a.draft = ""
		// Clearing the draft settles the composer height (a long draft stacks
		// its controls below the text), which recentres the empty-chat
		// column; frame once so the tap below aims at settled rects, as a
		// real tap after a send would.
		tt.Frame()
		r, ok := tt.Find("starter Explore codebase")
		if !ok {
			t.Fatalf("%s: starter chip not found", step)
		}
		tt.FingerDown(r.Center())
		tt.Frame()
		tt.FingerUp(r.Center())
		tt.Frame()
		if a.draft == "" {
			t.Fatalf("%s: tap on Chat page content was eaten (scrubber=%+v)", step, a.mobileUI.scrubber)
		}
	}

	// Expand instantly on press, drag up into the menu, return to bottom
	// cancel row, release: the scrubber must reset and the page must take taps again.
	tt.FingerDown(ec)
	tt.Frame()
	if !a.mobileUI.scrubber.expanded {
		t.Fatalf("expected scrubber expanded immediately on edge press, got %+v", a.mobileUI.scrubber)
	}
	tt.FingerMove(ui.Point{X: ec.X - 60, Y: ec.Y - 80})
	tt.Frame()
	tt.FingerMove(ec)
	tt.Frame()
	tt.FingerUp(ec)
	tt.Frame()
	if a.mobileUI.scrubber.expanded || a.mobileUI.scrubber.dragging {
		t.Fatalf("scrubber stuck after release: %+v", a.mobileUI.scrubber)
	}
	if got := a.phoneTopRoute().kind; got != phoneRouteChat {
		t.Fatalf("cancelled scrub left Chat route: %v", got)
	}
	tapStarter("after scrubber release")

	// Expand again, then the system takes the finger away (cancel): same
	// reset, same live page afterwards. The starter tap focused the
	// composer, which hides the edge by design, so move focus off text
	// first by tapping the header menu button.
	if err := tt.Click("chat.more"); err != nil {
		t.Fatalf("blur composer via chat.more: %v", err)
	}
	tt.CloseMenu()
	tt.Frame()
	tt.FingerDown(ec)
	tt.Frame()
	if !a.mobileUI.scrubber.expanded {
		t.Fatalf("expected scrubber expanded immediately on second press, got %+v", a.mobileUI.scrubber)
	}
	tt.FingerMove(ui.Point{X: ec.X - 60, Y: ec.Y - 20})
	tt.Frame()
	tt.FingerCancel()
	tt.Frame()
	if a.mobileUI.scrubber.expanded || a.mobileUI.scrubber.dragging {
		t.Fatalf("scrubber stuck after cancel: %+v", a.mobileUI.scrubber)
	}
	tapStarter("after scrubber cancel")
}

func TestMobilePhoneChatRowLongPressActionSheet(t *testing.T) {
	// Near the bottom of the viewport, popover flips above the pressed row.
	if top := mobileChatActionPopoverTop(740, 800, 844, 180); top >= 740 {
		t.Fatalf("expected bottom-row popover to flip above rowTop=740, got top=%v", top)
	}

	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	a := NewMobile()
	a.projects = []Project{{ID: "p1", Name: "Alpha"}}
	c1 := newChatState("Alpha chat 1", "p1")
	c2 := newChatState("Alpha chat 2", "p1")
	a.chats = []*chatState{c1, c2}
	a.activeChatID = c1.meta.ID
	a.loadActiveMirror(c1)

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()

	// Short tap opens Chat.
	row1, ok := tt.Find("phone.chat." + c1.meta.ID)
	if !ok {
		t.Fatal("expected row for c1")
	}
	tt.FingerDown(row1.Center())
	tt.Frame()
	tt.FingerUp(row1.Center())
	tt.Advance(time.Second)
	tt.Frame()
	if a.phoneTopRoute().kind != phoneRouteChat {
		t.Fatalf("short tap should open Chat, got route=%+v", a.phoneTopRoute())
	}
	a.phonePop()
	tt.Advance(time.Second)
	tt.Frame()

	// Long press opens action sheet without navigating into Chat.
	longPressRow := func(chatID string) {
		t.Helper()
		r, ok := tt.Find("phone.chat." + chatID)
		if !ok {
			t.Fatalf("row for %s not found", chatID)
		}
		tt.FingerDown(r.Center())
		// The row answers at two thirds of the system long-press delay on a
		// real clock, before the finger lifts (the click guard then keeps
		// the release from opening the chat).
		waitFor(t, "chat action sheet", 2*time.Second, func() bool {
			tt.Frame()
			return a.mobileUI.phoneChatActionID == chatID
		})
		tt.FingerUp(r.Center())
		tt.Frame()
		if a.phoneTopRoute().kind != phoneRouteList {
			t.Fatalf("long press should stay on Home list, got route=%+v", a.phoneTopRoute())
		}
		if a.mobileUI.phoneChatActionID != chatID {
			t.Fatalf("expected action sheet for %s, got %q", chatID, a.mobileUI.phoneChatActionID)
		}
		if _, ok := tt.Find("phone.chatActionSheet"); !ok {
			t.Fatal("expected phone.chatActionSheet overlay")
		}
		menuRect, ok := tt.Find("phone.chatActionMenu")
		if !ok {
			t.Fatal("expected anchored phone.chatActionMenu popover")
		}
		if menuRect.Y < r.Y+r.H || menuRect.Y > r.Y+r.H+16 {
			t.Fatalf("expected popover anchored right below pressed row (%+v), got %+v", r, menuRect)
		}
	}

	// Archive active chat.
	longPressRow(c1.meta.ID)
	if err := tt.Click("phone.chatAction.archive"); err != nil {
		t.Fatalf("click archive: %v", err)
	}
	tt.Frame()
	if !chatArchived(c1) {
		t.Fatal("expected c1 to be archived")
	}
	if a.mobileUI.phoneChatActionID != "" {
		t.Fatalf("expected action sheet closed after archive, got %q", a.mobileUI.phoneChatActionID)
	}

	// Switch to archive view and restore c1.
	a.mobileUI.phoneArchive = true
	a.publishUI()
	tt.Frame()
	longPressRow(c1.meta.ID)
	if err := tt.Click("phone.chatAction.archive"); err != nil {
		t.Fatalf("click restore: %v", err)
	}
	tt.Frame()
	if chatArchived(c1) {
		t.Fatal("expected c1 to be restored")
	}

	// Switch back to active list and verify 2-step delete on c2.
	a.mobileUI.phoneArchive = false
	a.publishUI()
	tt.Frame()
	longPressRow(c2.meta.ID)
	if err := tt.Click("phone.chatAction.delete"); err != nil {
		t.Fatalf("click delete step 1: %v", err)
	}
	tt.Frame()
	if !a.mobileUI.phoneChatConfirmDelete || a.deleting[c2.meta.ID] != nil {
		t.Fatalf("expected delete confirmation state before second tap: confirm=%v deleting=%v", a.mobileUI.phoneChatConfirmDelete, a.deleting[c2.meta.ID] != nil)
	}
	if err := tt.Click("phone.chatAction.delete"); err != nil {
		t.Fatalf("click delete step 2: %v", err)
	}
	tt.Frame()
	if a.deleting[c2.meta.ID] == nil {
		t.Fatal("expected c2 deletion started on second tap")
	}
	if a.mobileUI.phoneChatActionID != "" || a.mobileUI.phoneChatConfirmDelete {
		t.Fatalf("expected action sheet reset after delete: id=%q confirm=%v", a.mobileUI.phoneChatActionID, a.mobileUI.phoneChatConfirmDelete)
	}

	// Long press c1 and open Rename dialog.
	longPressRow(c1.meta.ID)
	if err := tt.Click("phone.chatAction.rename"); err != nil {
		t.Fatalf("click rename: %v", err)
	}
	tt.Frame()
	if !a.renameDialog.open || a.renameDialog.id != c1.meta.ID {
		t.Fatalf("expected rename dialog for %s, got %+v", c1.meta.ID, a.renameDialog)
	}
	if a.mobileUI.phoneChatActionID != "" {
		t.Fatalf("expected action sheet closed after rename, got %q", a.mobileUI.phoneChatActionID)
	}

	// The pink Cancel pill below the panel dismisses the sheet.
	a.renameDialog.open = false
	a.publishUI()
	tt.Frame()
	longPressRow(c1.meta.ID)
	if err := tt.Click("phone.chatAction.cancel"); err != nil {
		t.Fatalf("click cancel: %v", err)
	}
	tt.Frame()
	if a.mobileUI.phoneChatActionID != "" {
		t.Fatalf("expected action sheet closed after cancel, got %q", a.mobileUI.phoneChatActionID)
	}

	// Moving the held finger past the slop cancels the pending sheet: the
	// press is a scroll, not a hold.
	r, ok := tt.Find("phone.chat." + c1.meta.ID)
	if !ok {
		t.Fatal("expected row for c1 after move-cancel setup")
	}
	tt.FingerDown(r.Center())
	tt.FingerMove(ui.Point{X: r.Center().X, Y: r.Center().Y + 40})
	time.Sleep(450 * time.Millisecond)
	tt.Frame()
	if a.mobileUI.phoneChatActionID != "" {
		t.Fatalf("expected no action sheet after move, got %q", a.mobileUI.phoneChatActionID)
	}
	tt.FingerUp(ui.Point{X: r.Center().X, Y: r.Center().Y + 40})
	tt.Frame()
}

// TestMobileEmptyChatGuideFitsPhoneWidth guards the empty-chat guide on a
// phone: the starter chips used to sit in one unwrapped row (the last one
// cut off-screen at 390pt) and carried desktop shortcut text a phone has
// no keyboard for.
func TestMobileEmptyChatGuideFitsPhoneWidth(t *testing.T) {
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	a := NewMobile()
	a.projects = []Project{{ID: "p1", Name: "Alpha"}}
	c1 := newChatState("Alpha chat", "p1")
	a.chats = []*chatState{c1}
	a.activeChatID = c1.meta.ID
	a.loadActiveMirror(c1)

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()
	a.mobileOpenChat(c1.meta.ID)
	tt.Advance(time.Second)
	tt.Frame()

	for _, label := range []string{
		"starter Explore codebase",
		"starter Review changes",
		"starter / Commands",
		"starter Command palette",
	} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("starter chip %q not found", label)
		}
		if r.X < 0 || r.X+r.W > 390 {
			t.Fatalf("starter chip %q overflows phone width: %+v", label, r)
		}
		if r.H < 36 {
			t.Fatalf("starter chip %q below touch height: %+v", label, r)
		}
	}
	if _, ok := tt.Find("starter Command palette (⌘⇧P)"); ok {
		t.Fatal("phone shows desktop shortcut on the command palette chip")
	}
}

// TestMobileListTapSurvivesRepublishMidTap guards the eaten-tap bug: the
// phone lists used to render inside Dynamic(rev), which rebuilds every
// row on any publishUI. A finger-down followed by a publish (host sync,
// streaming updates — constant for a running chat) destroyed the pressed
// row node, so the release clicked nothing and the chat could not be
// tapped into. Rows are now ui.For-keyed with sel-bound content.
func TestMobileListTapSurvivesRepublishMidTap(t *testing.T) {
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	a := NewMobile()
	a.projects = []Project{{ID: "p1", Name: "Alpha"}, {ID: "p2", Name: "Beta"}}
	c1 := newChatState("First chat", "p1")
	c2 := newChatState("Second chat", "p1")
	c3 := newChatState("Beta chat", "p2")
	a.chats = []*chatState{c1, c2, c3}
	a.activeChatID = c1.meta.ID
	a.loadActiveMirror(c1)

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()

	fingerTapWithRepublish := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("tap %q: not found", label)
		}
		tt.FingerDown(r.Center())
		tt.Frame()
		a.publishUI()
		tt.Frame()
		tt.FingerUp(r.Center())
		tt.Frame()
	}

	// Chat row: press, republish (as a sync/stream update would), release.
	fingerTapWithRepublish("phone.chat." + c2.meta.ID)
	tt.Advance(time.Second)
	if a.activeChatID != c2.meta.ID {
		t.Fatalf("chat row tap across republish opened %q, want %q", a.activeChatID, c2.meta.ID)
	}
	if got := a.phoneTopRoute().kind; got != phoneRouteChat {
		t.Fatalf("route after row tap = %v, want chat", got)
	}
	a.phonePop()
	tt.Advance(time.Second)
	tt.Frame()

	// Project sheet item: same press/republish/release shape.
	a.mobileUI.phoneProjectSheet = true
	a.publishUI()
	tt.Frame()
	fingerTapWithRepublish("phone.projectSheet.item.p2")
	tt.Frame()
	if a.mobileUI.phoneProjectSheet {
		t.Fatal("expected project sheet closed after item tap")
	}
	if a.mobileUI.phoneProjectFilter != "p2" {
		t.Fatalf("project filter = %q, want p2", a.mobileUI.phoneProjectFilter)
	}
}

// On a wide iPad stage the settings column stops at 640 and must sit in the
// middle of the stage, not hug the sidebar with a dead band on the right.
// Voice dictation is a near-every-message action, so its button lives in
// the composer capsule itself; photos/files stay behind the "+" menu.
func TestIPadSettingsColumnCenteredAndVoiceButtonOutside(t *testing.T) {
	a := NewMobile()
	a.mobileUI.activeMod = mobileModSettings
	a.publishUI()

	tt := ui.NewTester(a.MobileView, 1180, 820)
	tt.Frame()
	col, ok := tt.Find("mobile.settings.column")
	if !ok {
		t.Fatal("expected settings column to render")
	}
	// Sidebar is 300 wide; the 880 stage centers the 640 column at x=420.
	if col.W < 600 || col.W > 680 {
		t.Fatalf("expected ~640-wide settings column, got %+v", col)
	}
	if col.X < 380 || col.X > 460 {
		t.Fatalf("expected settings column centered in the stage (X ~420), got %+v", col)
	}

	// Voice dictation is a direct composer control, left of Send.
	sonnet := newChatState("Sonnet", "")
	sonnet.modelsLoaded = true
	a.chats = []*chatState{sonnet}
	a.activeChatID = sonnet.meta.ID
	a.loadActiveMirror(sonnet)
	a.mobileUI.activeMod = mobileModChat
	a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: sonnet.meta.ID})
	a.publishUI()

	ttPhone := ui.NewTester(a.MobileView, 390, 844)
	ttPhone.Frame()
	add, ok := ttPhone.Find("composer.mobile.add")
	if !ok {
		t.Fatal("expected add button in composer")
	}
	dict, ok := ttPhone.Find("composer.mobile.dictation")
	if !ok {
		t.Fatal("expected voice dictation button outside the add menu")
	}
	send, ok := ttPhone.Find("send")
	if !ok {
		t.Fatal("expected send button in composer")
	}
	if !(add.X < dict.X && dict.X < send.X) {
		t.Fatalf("expected add < dictation < send left to right, got add=%+v dict=%+v send=%+v", add, dict, send)
	}
	if err := ttPhone.Click("composer.mobile.add"); err != nil {
		t.Fatalf("click composer.mobile.add: %v", err)
	}
	ttPhone.Frame()
	if ttPhone.HasText("语音输入") {
		t.Fatal("voice dictation must not also hide in the add menu")
	}
}

// The iPad chat carries the desktop composer's status line above its
// (rectangular) composer: workspace chip left, Changes/Git/Terminal right.
// Git and Changes drive the iPad tools drawer; Terminal switches to the
// Terminal module. Phones have no status line.
func TestIPadChatStatusLineAboveComposer(t *testing.T) {
	a := NewMobile()
	sonnet := newChatState("Sonnet", "")
	sonnet.modelsLoaded = true
	// A second chat keeps the iPad stage off the onboarding page.
	a.chats = []*chatState{sonnet, newChatState("Other", "")}
	a.activeChatID = sonnet.meta.ID
	a.loadActiveMirror(sonnet)
	a.mobileUI.activeMod = mobileModChat
	a.publishUI()

	tt := ui.NewTester(a.MobileView, 1180, 820)
	tt.Frame()
	for _, want := range []string{"ipad composer status line", "chat workspace trigger", "agent changes toggle", "chat git toggle", "chat terminal toggle", "mobile composer capsule"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected iPad chat status-line control %q, texts=%q", want, tt.Texts())
		}
	}
	ws, _ := tt.Find("chat workspace trigger")
	term, _ := tt.Find("chat terminal toggle")
	if !(ws.X < term.X) {
		t.Fatalf("expected workspace chip left of terminal toggle, got ws=%+v term=%+v", ws, term)
	}

	if err := tt.Click("chat git toggle"); err != nil {
		t.Fatalf("click chat git toggle: %v", err)
	}
	tt.Frame()
	if !a.mobileUI.ipadShowTools {
		t.Fatal("expected Git toggle to open the iPad tools drawer")
	}

	if err := tt.Click("chat terminal toggle"); err != nil {
		t.Fatalf("click chat terminal toggle: %v", err)
	}
	tt.Frame()
	if a.mobileUI.activeMod != mobileModTerminal {
		t.Fatalf("expected Terminal toggle to open the Terminal module, activeMod=%v", a.mobileUI.activeMod)
	}

	// Phones keep the stadium capsule and no status line.
	a.mobileUI.activeMod = mobileModChat
	a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: sonnet.meta.ID})
	a.publishUI()
	ttPhone := ui.NewTester(a.MobileView, 390, 844)
	ttPhone.Frame()
	if _, ok := ttPhone.Find("mobile composer capsule"); !ok {
		t.Fatal("expected phone stadium composer capsule")
	}
	if _, ok := ttPhone.Find("ipad composer status line"); ok {
		t.Fatal("phone composer must not grow an iPad status line")
	}
}
