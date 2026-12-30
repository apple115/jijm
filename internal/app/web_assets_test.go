package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo"

	"jijm/internal/core"
)

func newWebAssetTestApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := New("")
	return a
}

func TestWebAssetsQuickCreateOpensGoogle(t *testing.T) {
	a := newWebAssetTestApp(t)
	proj := Project{ID: "proj-1", Name: "win-pay-app", Path: t.TempDir()}
	a.projects = append(a.projects, proj)
	a.newChatForProject(proj.ID)
	chat := a.active()
	if chat == nil {
		t.Fatal("expected chat")
	}
	// Without a bound host newChatForProject leaves its placeholder chat
	// active (see newChatWithHost); assets inherit the project from the
	// chat meta, so state it directly.
	chat.meta.ProjectID = proj.ID

	a.createQuickWebAssetForChat(chat.meta.ID)
	if len(a.assets.items) != 1 {
		t.Fatalf("expected 1 chat web asset, got %d", len(a.assets.items))
	}
	chatAsset := a.assets.items[0]
	if chatAsset.URL != "https://www.google.com" || chatAsset.Title != "Google" || chatAsset.ChatID != chat.meta.ID || chatAsset.ProjectID != proj.ID {
		t.Fatalf("unexpected quick chat asset: %+v", chatAsset)
	}
	if a.deskSurfaceMode() != deskAsset || a.assets.activeID != chatAsset.ID {
		t.Fatalf("expected quick chat asset opened immediately")
	}

	a.createQuickWebAssetForProject(proj.ID)
	if len(a.assets.items) != 2 {
		t.Fatalf("expected 2 web assets, got %d", len(a.assets.items))
	}
	projAsset := a.assets.items[1]
	if projAsset.URL != "https://www.google.com" || projAsset.ChatID != "" || projAsset.ProjectID != proj.ID {
		t.Fatalf("unexpected quick project asset: %+v", projAsset)
	}
	if a.assets.activeID != projAsset.ID {
		t.Fatalf("expected quick project asset opened immediately")
	}
}

func TestWebAssetsInlineAddPromoteDelete(t *testing.T) {
	a := newWebAssetTestApp(t)
	proj := Project{ID: "proj-1", Name: "win-pay-app", Path: t.TempDir()}
	a.projects = append(a.projects, proj)
	a.newChatForProject(proj.ID)
	chat := a.active()
	if chat == nil {
		t.Fatal("expected chat")
	}
	chat.meta.ProjectID = proj.ID // see TestWebAssetsQuickCreateOpensGoogle

	// Open inline add under the chat and reject an unsafe URL.
	a.openWebAssetInlineAddForChat(chat.meta.ID)
	if !a.assets.inline.open || a.assets.inline.scope != "chat" {
		t.Fatalf("unexpected inline state: %+v", a.assets.inline)
	}
	a.assets.inline.url = "javascript:alert(1)"
	a.submitWebAssetInline()
	if !a.assets.inline.open || a.assets.inline.err == "" {
		t.Fatalf("expected inline validation error, got %+v", a.assets.inline)
	}
	if len(a.assets.items) != 0 {
		t.Fatalf("invalid asset should not be saved: %+v", a.assets.items)
	}

	// Add a valid localhost webpage; it should normalize and switch desk to deskAsset.
	a.assets.inline.url = "localhost:5173/checkout"
	a.assets.inline.title = "本地预览"
	a.submitWebAssetInline()
	if a.assets.inline.open {
		t.Fatalf("expected inline form to close after save")
	}
	if len(a.assets.items) != 1 {
		t.Fatalf("expected 1 asset, got %d", len(a.assets.items))
	}
	asset := a.assets.items[0]
	if asset.URL != "http://localhost:5173/checkout" || asset.Title != "本地预览" || asset.ChatID != chat.meta.ID || asset.ProjectID != proj.ID {
		t.Fatalf("unexpected saved asset: %+v", asset)
	}
	if a.deskSurfaceMode() != deskAsset || a.assets.activeID != asset.ID {
		t.Fatalf("expected deskAsset for %s, got mode=%v active=%s", asset.ID, a.deskSurfaceMode(), a.assets.activeID)
	}
	if a.activeChatHighlightKey() != "" {
		t.Fatalf("chat row should not stay highlighted while web asset is active")
	}

	// Selecting the chat returns to deskChat.
	a.selectChat(chat.meta.ID)
	if a.deskSurfaceMode() != deskChat || a.assets.activeID != "" {
		t.Fatalf("expected return to deskChat, got mode=%v active=%s", a.deskSurfaceMode(), a.assets.activeID)
	}

	// Promoting moves the asset from chat scope to project scope.
	a.promoteWebAssetToProject(asset.ID)
	if got := a.chatWebAssets(chat.meta.ID); len(got) != 0 {
		t.Fatalf("expected 0 chat assets after promote, got %+v", got)
	}
	if got := a.projectWebAssets(proj.ID); len(got) != 1 || got[0].ID != asset.ID {
		t.Fatalf("expected 1 project asset after promote, got %+v", got)
	}

	// Inline edit updates title and URL.
	a.openWebAssetInlineEdit(asset.ID)
	a.assets.inline.title = "收银台联调"
	a.assets.inline.url = "127.0.0.1:5174"
	a.submitWebAssetInline()
	updated, _, ok := a.webAssetByID(asset.ID)
	if !ok || updated.Title != "收银台联调" || updated.URL != "http://127.0.0.1:5174" || updated.ChatID != "" {
		t.Fatalf("unexpected updated asset: %+v ok=%v", updated, ok)
	}

	// Deleting the active asset returns to chat.
	a.deleteWebAsset(asset.ID)
	if len(a.assets.items) != 0 || a.assets.activeID != "" || a.deskSurfaceMode() != deskChat {
		t.Fatalf("expected clean delete, items=%d active=%q mode=%v", len(a.assets.items), a.assets.activeID, a.deskSurfaceMode())
	}
}

func TestWebAssetsCleanupOnChatDeleteKeepsProjectAssets(t *testing.T) {
	a := newWebAssetTestApp(t)
	a.restoreWebAssets([]core.Asset{
		{ID: core.NewAssetID(), URL: "http://localhost:5173", ProjectID: "p1", ChatID: "deadbeef"},
		{ID: core.NewAssetID(), URL: "https://staging.example.com", ProjectID: "p1"},
	})
	if len(a.assets.items) != 2 {
		t.Fatalf("expected 2 restored assets, got %d", len(a.assets.items))
	}
	a.assets.activeID = a.assets.items[0].ID
	a.cleanupChatWebAssets("deadbeef")
	if len(a.assets.items) != 1 || a.assets.items[0].ChatID != "" {
		t.Fatalf("expected only project asset to remain, got %+v", a.assets.items)
	}
	if a.assets.activeID != "" {
		t.Fatalf("expected active asset cleared when its chat was cleaned up")
	}
}

func TestWebAssetNavigationAndPopupPolicy(t *testing.T) {
	allowed := []string{
		"",
		"about:blank",
		"http://localhost:5173/app",
		"https://accounts.google.com/signin",
		"blob:https://example.com/123",
		"data:text/html,hi",
	}
	for _, u := range allowed {
		if !webAssetNavigationAllowed(u) {
			t.Errorf("expected navigation allowed for %q", u)
		}
	}
	denied := []string{
		"file:///etc/passwd",
		"javascript:alert(1)",
		"custom://secret",
	}
	for _, u := range denied {
		if webAssetNavigationAllowed(u) {
			t.Errorf("expected navigation denied for %q", u)
		}
	}

	if opts := webAssetPopupOptions(mygo.WindowOpenRequest{URL: "https://accounts.google.com/o/oauth2/auth", Width: 500, Height: 600, UserInitiated: true}); opts == nil || opts.Width != 500 || opts.Height != 600 {
		t.Fatalf("expected oauth popup allowed with size, got %+v", opts)
	}
	if opts := webAssetPopupOptions(mygo.WindowOpenRequest{URL: "https://example.com/article", UserInitiated: true}); opts == nil || opts.Width != 1080 || opts.Height != 760 {
		t.Fatalf("expected user-initiated new window allowed, got %+v", opts)
	}
	if opts := webAssetPopupOptions(mygo.WindowOpenRequest{URL: "https://spam.example", UserInitiated: false}); opts != nil {
		t.Fatalf("expected unrequested background popup denied, got %+v", opts)
	}
	if opts := webAssetPopupOptions(mygo.WindowOpenRequest{URL: "file:///etc/passwd", UserInitiated: true}); opts != nil {
		t.Fatalf("expected file:// popup denied, got %+v", opts)
	}
}

func TestWebAssetLiveTitleAndHostFollowNavigation(t *testing.T) {
	a := newWebAssetTestApp(t)
	quick := core.Asset{ID: core.NewAssetID(), Title: defaultQuickWebAssetTitle, URL: defaultQuickWebAssetURL, ProjectID: "p1"}
	custom := core.Asset{ID: core.NewAssetID(), Title: "lark", URL: "https://www.larksuite.com", ProjectID: "p1"}
	a.assets.items = []core.Asset{quick, custom}
	a.assets.views = map[string]*webAssetView{
		quick.ID:  {url: "https://dwebad.larkgame.site/home", title: "LarkGame 控制台"},
		custom.ID: {url: "https://open.larksuite.com/docs", title: "Open Docs"},
	}

	if got := a.webAssetLiveTitle(quick); got != "LarkGame 控制台" {
		t.Fatalf("quick asset title should follow live page title, got %q", got)
	}
	if got := a.webAssetLiveHostHint(quick); got != "dwebad.larkgame.s…" {
		t.Fatalf("quick asset host hint should follow live URL, got %q", got)
	}
	if got := a.webAssetLiveTitle(custom); got != "lark" {
		t.Fatalf("custom asset title should stay user-named, got %q", got)
	}
	if got := a.webAssetLiveHostHint(custom); got != "open.larksuite.com" {
		t.Fatalf("custom asset host hint should follow live URL, got %q", got)
	}
}

func TestWebAssetSaveCurrentPage(t *testing.T) {
	a := newWebAssetTestApp(t)
	quick := core.Asset{ID: core.NewAssetID(), Title: defaultQuickWebAssetTitle, URL: defaultQuickWebAssetURL, ProjectID: "p1"}
	a.assets.items = []core.Asset{quick}
	a.assets.views = map[string]*webAssetView{
		quick.ID: {baseURL: quick.URL, url: "https://dwebad.larkgame.site/home", title: "LarkGame 控制台", loaded: true},
	}

	if !a.canSaveCurrentWebAsset(quick.ID) {
		t.Fatal("expected save current page to be available after navigation")
	}
	a.saveCurrentWebAsset(quick.ID)
	saved, _, ok := a.webAssetByID(quick.ID)
	if !ok {
		t.Fatal("expected saved asset")
	}
	if saved.URL != "https://dwebad.larkgame.site/home" || saved.Title != "LarkGame 控制台" {
		t.Fatalf("unexpected saved asset: %+v", saved)
	}
	if a.canSaveCurrentWebAsset(quick.ID) {
		t.Fatal("expected save current page hidden once URL matches saved URL")
	}
}

func TestWebAssetSleepTimerScheduling(t *testing.T) {
	a := newWebAssetTestApp(t)
	defer func() {
		if a.assets.sleepTimer != nil {
			a.assets.sleepTimer.Stop()
		}
	}()
	a.assets.views = map[string]*webAssetView{
		"a": {url: "https://example.com", title: "Example", sleeping: true},
	}
	if a.reclaimWebAssetViews(time.Now()) {
		t.Fatal("already-sleeping view should not trigger reclaim")
	}
	if a.assets.sleepTimer != nil {
		t.Fatal("no timer should be scheduled when no live inactive views exist")
	}
}
