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
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected compact mobile control %q to be rendered", want)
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

	for _, want := range []string{"phone.dock", "phone.tab.bot", "phone.tab.chat", "phone.tab.activity"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected bottom dock element %q", want)
		}
	}
	for _, bottomAction := range []string{"phone.searchToggle", "phone.newChat", "phone.more"} {
		rect, ok := tt.Find(bottomAction)
		if !ok {
			t.Fatalf("expected dock action %q", bottomAction)
		}
		if rect.Y <= 750 {
			t.Fatalf("expected %q lowered in bottom dock (Y > 750), got rect %+v", bottomAction, rect)
		}
	}
	if _, ok := tt.Find("phone.screenCast"); !ok {
		t.Fatal("expected prominent phone.screenCast button in top header")
	}
	swRect, ok := tt.Find("phone.projectSwitch.p1")
	if !ok {
		t.Fatal("expected left-aligned project switcher phone.projectSwitch.p1")
	}
	if swRect.X > 24 {
		t.Fatalf("expected phone.projectSwitch.p1 left-aligned (X <= 24), got %+v", swRect)
	}
	if _, ok := tt.Find("phone.projectNewChat.p1"); ok {
		t.Fatal("per-project inline '+' button phone.projectNewChat.p1 should be removed")
	}
	if _, ok := tt.Find("phone.chat." + c1.meta.ID); !ok {
		t.Fatalf("expected chat row %s to be visible", c1.meta.ID)
	}

	// Filtering by another project hides Alpha's chats until cleared.
	a.projects = append(a.projects, Project{ID: "p2", Name: "Beta"})
	c3 := newChatState("Beta chat", "p2")
	a.chats = append(a.chats, c3)
	a.viewSerial++
	a.mobileSetPhoneProjectFilter("p2")
	tt.Frame()
	if _, ok := tt.Find("phone.chat." + c1.meta.ID); ok {
		t.Fatal("expected p1 chat hidden when filtered to p2")
	}
	if _, ok := tt.Find("phone.chat." + c3.meta.ID); !ok {
		t.Fatal("expected p2 chat visible when filtered to p2")
	}
	a.mobileSetPhoneProjectFilter("")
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

	// 1. Standalone multi-tab Terminal route (separate from Workbench).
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
	for _, want := range []string{
		"term.back",
		"select terminal term-1",
		"close terminal term-1",
		"select terminal term-2",
		"close terminal term-2",
		"new chat terminal",
		"term key esc",
	} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected standalone terminal control %q", want)
		}
	}
	for _, wbID := range []string{"wb.tab.0", "wb.tab.1", "wb.tab.2", "wb.tab.3"} {
		if _, ok := tt.Find(wbID); ok {
			t.Fatalf("workbench tab %q must not appear inside standalone Terminal view", wbID)
		}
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
	a.mobileUI.castOpen = false
	a.castClient.keyboardOpen = false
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
