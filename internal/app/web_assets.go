package app

import (
	"net/url"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"jijm/internal/core"
	"jijm/internal/i18n"
)

const (
	webAssetIdleSleepAfter     = 10 * time.Minute
	webAssetMaxLiveViews       = 3
	webAssetMaxLiveViewsMobile = 2
)

type webAssetView struct {
	web        *mygo.WebView
	baseURL    string
	url        string
	tunnelURL  string
	tunnelHost string
	tunnelSeq  uint64
	title      string
	snapshot   []byte
	lastUsed   time.Time
	loaded     bool
	loading    bool
	sleeping   bool
	err        string
}

type webAssetInlineForm struct {
	open             bool
	editingID        string
	kind             core.AssetKind // web, rdp, vnc
	projectID        string
	chatID           string
	scope            string // "chat" or "project"
	anchorKey        string // where the inline form renders ("chat:<id>" or "proj:<id>")
	url              string
	host             string
	username         string
	password         string
	hasSavedPassword bool
	title            string
	urlFocused       bool
	err              string
}

type webAssetsState struct {
	items           []core.Asset
	migrated        bool
	activeID        string
	views           map[string]*webAssetView
	favicons        map[string]*webAssetFaviconEntry
	faviconRev      uint64
	factory         func(sessionState []byte) (*mygo.WebView, error)
	sleepTimer      *time.Timer
	inline          webAssetInlineForm
	secrets         assetSecretStore
	trustedRDPCerts map[string]string
	rd              *remoteDesktopManager
}

const safariUserAgentSuffix = "Version/18.0 Safari/605.1.15"

func webAssetUserAgentSuffix() string {
	if runtime.GOOS == "darwin" {
		return safariUserAgentSuffix
	}
	return ""
}

func webAssetNavigationAllowed(rawURL string) bool {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return true
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "about", "blob", "data":
		return true
	default:
		return false
	}
}

func webAssetPopupOptions(req mygo.WindowOpenRequest) *mygo.WindowOptions {
	if !webAssetNavigationAllowed(req.URL) {
		return nil
	}
	isPopup := req.Width > 0 || req.Height > 0 || req.URL == "" || strings.EqualFold(req.URL, "about:blank")
	if !req.UserInitiated && !isPopup {
		return nil
	}
	w, h := req.Width, req.Height
	if w <= 0 {
		if isPopup {
			w = 520
		} else {
			w = 1080
		}
	}
	if h <= 0 {
		if isPopup {
			h = 680
		} else {
			h = 760
		}
	}
	return &mygo.WindowOptions{
		Width:  w,
		Height: h,
		Page: mygo.PageOptions{
			UserAgentSuffix: webAssetUserAgentSuffix(),
			DevTools:        mygo.DevToolsEnabled,
		},
	}
}

func (a *App) attachWebAssets(w *mygo.Window) {
	a.assets.factory = func(sessionState []byte) (*mygo.WebView, error) {
		return w.NewWebView(mygo.WebViewOptions{
			Page: mygo.PageOptions{
				Untrusted:       true,
				UserAgentSuffix: webAssetUserAgentSuffix(),
				DevTools:        mygo.DevToolsEnabled,
				SessionState:    sessionState,
			},
		})
	}
}

func (a *App) restoreWebAssets(items []core.Asset) {
	a.assets.items = core.NormalizeAssets(items)
}

func (a *App) persistWebAssets() {
	snapshot := core.CloneAssets(a.assets.items)
	queueSettings(func(s *settingsState) {
		s.Assets = snapshot
	})
}

func (a *App) syncUpsertWebAsset(asset core.Asset) {
	a.persistWebAssets()
	store := a.localDocs
	if store == nil {
		return
	}
	if _, proxied := store.(*localHostDocStore); proxied {
		go func(s localDocsAPI, item core.Asset) {
			_ = s.UpsertAsset(item)
		}(store, asset)
		return
	}
	_ = store.UpsertAsset(asset)
}

func (a *App) syncDeleteWebAsset(id string) {
	a.persistWebAssets()
	store := a.localDocs
	if store == nil {
		return
	}
	if _, proxied := store.(*localHostDocStore); proxied {
		go func(s localDocsAPI, assetID string) {
			_ = s.DeleteAsset(assetID)
		}(store, id)
		return
	}
	_ = store.DeleteAsset(id)
}

func (a *App) loadWebAssets() {
	if a.localDocs == nil {
		return
	}
	synced := a.localDocs.Assets()
	if synced == nil {
		// Remote host RPC unavailable right now; keep local settings cache until online.
		return
	}
	if !a.assets.migrated && !a.mobileMode && len(a.assets.items) > 0 {
		have := make(map[string]bool, len(synced))
		for _, it := range synced {
			have[it.ID] = true
		}
		migratedAny := false
		for _, localItem := range a.assets.items {
			if !have[localItem.ID] {
				if err := a.localDocs.UpsertAsset(localItem); err == nil {
					migratedAny = true
				}
			}
		}
		if migratedAny {
			if refreshed := a.localDocs.Assets(); refreshed != nil {
				synced = refreshed
			}
		}
	}
	a.assets.migrated = true
	a.applySyncedWebAssets(synced)
}

func (a *App) refreshWebAssets() {
	if a.localDocs == nil {
		return
	}
	synced := a.localDocs.Assets()
	if synced == nil {
		return
	}
	a.assets.migrated = true
	a.applySyncedWebAssets(synced)
}

func (a *App) applySyncedWebAssets(synced []core.Asset) {
	norm := core.NormalizeAssets(synced)
	if slices.Equal(a.assets.items, norm) {
		return
	}
	alive := make(map[string]bool, len(norm))
	for _, it := range norm {
		alive[it.ID] = true
	}
	for _, old := range a.assets.items {
		if !alive[old.ID] {
			a.destroyWebAssetView(old.ID)
			a.destroyRemoteDesktopSession(old.ID)
			if a.assets.activeID == old.ID {
				a.assets.activeID = ""
			}
			if a.assets.inline.editingID == old.ID {
				a.assets.inline = webAssetInlineForm{}
			}
		}
	}
	a.assets.items = norm
	a.persistWebAssets()
	a.publishUI()
}

func (a *App) mobileProjectWebAssets(projectID string) []core.Asset {
	projectID = strings.TrimSpace(projectID)
	var out []core.Asset
	for _, item := range a.assets.items {
		if item.EffectiveKind() != core.AssetKindWeb {
			continue
		}
		if item.ChatID == "" && item.ProjectID == projectID {
			out = append(out, item)
		}
	}
	return out
}

func (a *App) chatAssetsFiltered(chatID string, webOnly bool) []core.Asset {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return nil
	}
	var out []core.Asset
	for _, item := range a.assets.items {
		if webOnly && item.EffectiveKind() != core.AssetKindWeb {
			continue
		}
		if item.ChatID == chatID {
			out = append(out, item)
		}
	}
	return out
}

func (a *App) mobileChatWebAssets(chatID string) []core.Asset {
	return a.chatAssetsFiltered(chatID, true)
}

func (a *App) webAssetMaxLiveLimit() int {
	if a.mobileMode {
		return webAssetMaxLiveViewsMobile
	}
	return webAssetMaxLiveViews
}

func (a *App) sleepAllWebAssetViews() {
	changed := false
	for _, view := range a.assets.views {
		if view == nil || view.web == nil {
			continue
		}
		page := view.web.Page()
		if strings.TrimSpace(view.url) == "" {
			view.url = strings.TrimSpace(page.URL())
		}
		if snap, err := page.SessionState(); err == nil && len(snap) > 0 {
			view.snapshot = snap
		}
		view.web.Destroy()
		view.web = nil
		view.loaded = false
		view.loading = false
		view.sleeping = true
		changed = true
	}
	if a.assets.sleepTimer != nil {
		a.assets.sleepTimer.Stop()
		a.assets.sleepTimer = nil
	}
	if changed {
		a.publishUI()
	}
}

func (a *App) mobileWebAssetHostID(asset core.Asset) string {
	if asset.ChatID != "" {
		if chat := a.chatByID(asset.ChatID); chat != nil && strings.TrimSpace(chat.meta.HostID) != "" {
			return strings.TrimSpace(chat.meta.HostID)
		}
	}
	if asset.ProjectID != "" && a.localDocs != nil {
		if hid := strings.TrimSpace(a.localDocs.ProjectHostBinding(asset.ProjectID)); hid != "" {
			return hid
		}
	}
	if asset.ProjectID != "" {
		if p, ok := a.projectByID(asset.ProjectID); ok && strings.TrimSpace(p.HostID) != "" {
			return strings.TrimSpace(p.HostID)
		}
	}
	return a.mobilePrimaryHostID()
}

func (a *App) webAssetByID(id string) (core.Asset, int, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return core.Asset{}, -1, false
	}
	for i, item := range a.assets.items {
		if item.ID == id {
			return item, i, true
		}
	}
	return core.Asset{}, -1, false
}

func (a *App) activeWebAsset() (core.Asset, bool) {
	if a.assets.activeID == "" {
		return core.Asset{}, false
	}
	asset, _, ok := a.webAssetByID(a.assets.activeID)
	return asset, ok
}

func (a *App) projectWebAssets(projectID string) []core.Asset {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil
	}
	var out []core.Asset
	for _, item := range a.assets.items {
		if item.ChatID == "" && item.ProjectID == projectID {
			out = append(out, item)
		}
	}
	return out
}

func (a *App) chatWebAssets(chatID string) []core.Asset {
	return a.chatAssetsFiltered(chatID, false)
}

func (a *App) projectHasWebAssets(projectID string) bool {
	return len(a.projectWebAssets(projectID)) > 0
}

func (a *App) projectAllWebAssetsSnapshot(projectID string, chats []*chatState) []core.Asset {
	var out []core.Asset
	out = append(out, a.projectWebAssets(projectID)...)
	for _, chat := range chats {
		if chat == nil {
			continue
		}
		out = append(out, a.chatWebAssets(chat.meta.ID)...)
	}
	return out
}

func (a *App) noteWebAssetInactive(id string, now time.Time) {
	view := a.assets.views[id]
	if view == nil {
		return
	}
	view.lastUsed = now
	if view.web != nil {
		view.web.Page().SetMemoryTarget(mygo.MemoryLow)
	}
}

func (a *App) clearActiveWebAsset() {
	prev := a.assets.activeID
	a.assets.activeID = ""
	if prev != "" {
		now := time.Now()
		a.noteWebAssetInactive(prev, now)
		a.noteRemoteDesktopInactive(prev, now)
		a.reclaimWebAssetViews(now)
		a.reclaimRemoteDesktopSessions(now)
	}
}

func (a *App) sleepWebAssetView(id string) {
	view := a.assets.views[id]
	if view == nil || view.web == nil || id == a.assets.activeID {
		return
	}
	page := view.web.Page()
	if strings.TrimSpace(view.url) == "" {
		view.url = strings.TrimSpace(page.URL())
	}
	if snap, err := page.SessionState(); err == nil && len(snap) > 0 {
		view.snapshot = snap
	}
	view.web.Destroy()
	view.web = nil
	view.loaded = false
	view.loading = false
	view.sleeping = true
}

func (a *App) reclaimWebAssetViews(now time.Time) bool {
	type liveEntry struct {
		id       string
		lastUsed time.Time
	}
	var inactive []liveEntry
	liveCount := 0
	for id, view := range a.assets.views {
		if view == nil || view.web == nil {
			continue
		}
		liveCount++
		if id == a.assets.activeID {
			continue
		}
		inactive = append(inactive, liveEntry{id: id, lastUsed: view.lastUsed})
	}
	slices.SortFunc(inactive, func(x, y liveEntry) int {
		return x.lastUsed.Compare(y.lastUsed)
	})

	changed := false
	maxLive := a.webAssetMaxLiveLimit()
	for _, entry := range inactive {
		overCap := liveCount > maxLive
		idleTooLong := !entry.lastUsed.IsZero() && now.Sub(entry.lastUsed) >= webAssetIdleSleepAfter
		if !overCap && !idleTooLong {
			continue
		}
		a.sleepWebAssetView(entry.id)
		liveCount--
		changed = true
	}
	a.scheduleWebAssetSleepTimer(now)
	return changed
}

func (a *App) scheduleWebAssetSleepTimer(now time.Time) {
	if a.assets.sleepTimer != nil {
		a.assets.sleepTimer.Stop()
		a.assets.sleepTimer = nil
	}
	var nextWake time.Time
	for id, view := range a.assets.views {
		if view == nil || view.web == nil || id == a.assets.activeID {
			continue
		}
		last := view.lastUsed
		if last.IsZero() {
			last = now
			view.lastUsed = now
		}
		due := last.Add(webAssetIdleSleepAfter)
		if nextWake.IsZero() || due.Before(nextWake) {
			nextWake = due
		}
	}
	if nextWake.IsZero() {
		return
	}
	delay := max(time.Until(nextWake), time.Second)
	a.assets.sleepTimer = time.AfterFunc(delay, func() {
		a.submit(func() {
			if a.reclaimWebAssetViews(time.Now()) {
				a.publishUI()
			}
		})
	})
}

func (a *App) ensureWebAssetView(asset core.Asset) *webAssetView {
	if a.assets.views == nil {
		a.assets.views = make(map[string]*webAssetView)
	}
	view := a.assets.views[asset.ID]
	if view == nil {
		view = &webAssetView{}
		a.assets.views[asset.ID] = view
	}
	now := time.Now()
	view.lastUsed = now
	if view.web == nil && a.assets.factory != nil {
		restoring := len(view.snapshot) > 0
		snap := view.snapshot
		v, err := a.assets.factory(snap)
		if err != nil {
			view.err = err.Error()
			return view
		}
		view.web = v
		view.snapshot = nil
		view.sleeping = false
		view.err = ""
		a.watchWebAssetView(asset.ID, v)
		if restoring {
			// SessionState already restores URL, history, scroll, and form fields.
			view.loaded = true
			if view.baseURL == "" {
				view.baseURL = asset.URL
			}
			if view.url == "" {
				view.url = asset.URL
			}
		}
	}
	if view.web != nil {
		page := view.web.Page()
		page.SetMemoryTarget(mygo.MemoryNormal)
		page.Resume()
	}
	if view.web != nil && (!view.loaded || view.baseURL != asset.URL) {
		target := asset.URL
		if !view.loaded && view.url != "" && view.baseURL == asset.URL {
			target = view.url
		}
		view.err = ""
		view.loading = true
		view.loaded = true
		view.sleeping = false
		view.baseURL = asset.URL
		view.url = target
		view.tunnelURL = ""
		view.tunnelHost = ""
		if a.mobileMode {
			if pt, ok := chatPreviewURL(target); ok {
				a.loadMobileTunneledWebAsset(asset, view, target, pt)
				return view
			}
			if problem := previewURLProblem(target); problem != "" {
				view.loading = false
				view.err = problem
				return view
			}
		}
		if err := view.web.Page().LoadURL(target); err != nil {
			view.loading = false
			view.err = err.Error()
		}
	}
	return view
}

func (a *App) loadMobileTunneledWebAsset(asset core.Asset, view *webAssetView, rawURL string, target previewTarget) {
	hostID := a.mobileWebAssetHostID(asset)
	hostName := a.previewHostName(hostID)
	if reason := previewTunnelRefusal(a.previewHostState(hostID)); reason != "" {
		view.loading = false
		view.err = reason
		return
	}
	view.tunnelSeq++
	seq := view.tunnelSeq
	view.tunnelHost = hostName
	a.resolveRemotePreviewURL(hostID, hostName, rawURL, target, func(localURL, errMsg string) {
		a.submit(func() {
			cur := a.assets.views[asset.ID]
			if cur == nil || cur.tunnelSeq != seq {
				return
			}
			if errMsg != "" {
				cur.loading = false
				cur.err = errMsg
				a.publishUI()
				return
			}
			cur.tunnelURL = localURL
			cur.err = ""
			if cur.web != nil {
				if err := cur.web.Page().LoadURL(localURL); err != nil {
					cur.loading = false
					cur.err = err.Error()
				}
			}
			a.publishUI()
		})
	})
}

func (a *App) webAssetLiveURL(asset core.Asset) string {
	if asset.IsRemoteDesktop() {
		return asset.Endpoint()
	}
	if view := a.assets.views[asset.ID]; view != nil {
		if u := strings.TrimSpace(view.url); u != "" {
			return u
		}
	}
	return asset.URL
}

func (a *App) webAssetLiveTitle(asset core.Asset) string {
	if asset.IsRemoteDesktop() {
		return asset.DisplayTitle()
	}
	custom := strings.TrimSpace(asset.Title)
	if custom != "" && custom != defaultQuickWebAssetTitle {
		return custom
	}
	if view := a.assets.views[asset.ID]; view != nil {
		if t := strings.TrimSpace(view.title); t != "" {
			return t
		}
	}
	if custom != "" {
		return custom
	}
	return core.DefaultAssetTitle(a.webAssetLiveURL(asset))
}

func (a *App) webAssetLiveHostHint(asset core.Asset) string {
	if asset.IsRemoteDesktop() {
		return asset.RemoteHint()
	}
	return core.AssetHostHint(a.webAssetLiveURL(asset))
}

func normalizeWebAssetDisplayURL(view *webAssetView, rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || view == nil || view.tunnelURL == "" || view.baseURL == "" {
		return rawURL
	}
	tu, err1 := url.Parse(view.tunnelURL)
	gu, err2 := url.Parse(rawURL)
	bu, err3 := url.Parse(view.baseURL)
	if err1 != nil || err2 != nil || err3 != nil {
		return rawURL
	}
	if strings.EqualFold(tu.Host, gu.Host) && bu.Scheme != "" && bu.Host != "" {
		gu.Scheme = bu.Scheme
		gu.Host = bu.Host
		return gu.String()
	}
	return rawURL
}

func (a *App) watchWebAssetView(id string, v *mygo.WebView) {
	page := v.Page()
	// Untrusted pages block cross-origin navigation, popups, and downloads
	// unless explicit handlers are attached.
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if !webAssetNavigationAllowed(e.URL) {
			e.PreventDefault()
		}
	})
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if a.mobileMode {
			if webAssetNavigationAllowed(req.URL) && strings.TrimSpace(req.URL) != "" {
				a.submit(func() {
					if cur := a.assets.views[id]; cur != nil && cur.web == v {
						_ = cur.web.Page().LoadURL(req.URL)
					}
				})
			}
			return nil
		}
		return webAssetPopupOptions(req)
	})
	page.OnWillDownload(func(*mygo.DownloadEvent) {})
	page.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		if e == nil {
			return
		}
		title := strings.TrimSpace(e.Title)
		if title == "" {
			return
		}
		a.submit(func() {
			view := a.assets.views[id]
			if view == nil || view.web != v || view.title == title {
				return
			}
			view.title = title
			a.publishUI()
		})
	})
	page.OnDidNavigate(func(rawURL string) {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" {
			return
		}
		a.submit(func() {
			view := a.assets.views[id]
			if view == nil || view.web != v {
				return
			}
			displayURL := normalizeWebAssetDisplayURL(view, rawURL)
			prevHost := core.AssetHostHint(view.url)
			nextHost := core.AssetHostHint(displayURL)
			changed := view.url != displayURL
			view.url = displayURL
			if prevHost != "" && nextHost != "" && prevHost != nextHost {
				view.title = ""
				changed = true
			}
			if changed {
				a.publishUI()
			}
		})
	})
	page.OnDidFinishLoad(func() {
		a.submit(func() {
			view := a.assets.views[id]
			if view == nil || view.web != v {
				return
			}
			view.loading = false
			view.err = ""
			if got := page.URL(); got != "" {
				view.url = normalizeWebAssetDisplayURL(view, got)
			}
			a.probeWebAssetFavicon(v, view.url)
			a.publishUI()
		})
	})
	page.OnDidFailLoad(func(loadErr *mygo.LoadError) {
		a.submit(func() {
			view := a.assets.views[id]
			if view == nil || view.web != v {
				return
			}
			view.loading = false
			// Ignore NSURLErrorCancelled (-999) from normal redirects / fast clicks.
			if loadErr != nil && loadErr.Code != -999 {
				view.err = loadErr.Error()
			}
			a.publishUI()
		})
	})
}

func (a *App) canSaveCurrentWebAsset(id string) bool {
	asset, _, ok := a.webAssetByID(id)
	if !ok {
		return false
	}
	view := a.assets.views[id]
	if view == nil {
		return false
	}
	raw := strings.TrimSpace(view.url)
	if raw == "" && view.web != nil {
		raw = strings.TrimSpace(view.web.Page().URL())
	}
	norm, err := core.NormalizeAssetURL(raw)
	if err != nil {
		return false
	}
	return norm != asset.URL
}

func (a *App) saveCurrentWebAsset(id string) {
	asset, idx, ok := a.webAssetByID(id)
	if !ok {
		return
	}
	view := a.assets.views[id]
	if view == nil {
		return
	}
	raw := strings.TrimSpace(view.url)
	if raw == "" && view.web != nil {
		raw = strings.TrimSpace(view.web.Page().URL())
	}
	normURL, err := core.NormalizeAssetURL(raw)
	if err != nil {
		return
	}
	asset.URL = normURL
	if asset.Title == "" || asset.Title == defaultQuickWebAssetTitle {
		if t := strings.TrimSpace(view.title); t != "" {
			asset.Title = t
		} else {
			asset.Title = ""
		}
	}
	view.baseURL = normURL
	view.url = normURL
	a.assets.items[idx] = asset
	a.syncUpsertWebAsset(asset)
	a.notify(i18n.T("Saved current page", "已保存当前页"), false)
	a.publishUI()
}

func (a *App) toggleWebAssetDevTools(id string) {
	asset, _, ok := a.webAssetByID(id)
	if !ok {
		return
	}
	view := a.assets.views[id]
	if view == nil || view.web == nil {
		a.openWebAsset(id)
		view = a.assets.views[asset.ID]
	}
	if view != nil && view.web != nil {
		view.web.Page().ToggleDevTools()
	}
}

func (a *App) goBackWebAsset(id string) {
	if view := a.assets.views[id]; view != nil && view.web != nil {
		view.web.Page().GoBack()
	}
}

func (a *App) goForwardWebAsset(id string) {
	if view := a.assets.views[id]; view != nil && view.web != nil {
		view.web.Page().GoForward()
	}
}

func (a *App) destroyWebAssetView(id string) {
	view := a.assets.views[id]
	if view == nil {
		return
	}
	if view.web != nil {
		view.web.Destroy()
	}
	delete(a.assets.views, id)
	a.scheduleWebAssetSleepTimer(time.Now())
}

func (a *App) openWebAsset(id string) {
	asset, _, ok := a.webAssetByID(id)
	if !ok {
		return
	}
	if a.settingsOpen {
		a.closeSettings()
		if a.settingsOpen {
			return
		}
	}
	if a.archive.open {
		a.closeArchive()
	}
	if a.workbenchPage == pageScreenCast {
		a.stopDesktopScreenCastSession()
	}
	now := time.Now()
	prev := a.assets.activeID
	a.workbenchPage = pageChat
	a.assets.activeID = asset.ID
	if prev != "" && prev != asset.ID {
		a.noteWebAssetInactive(prev, now)
		a.noteRemoteDesktopInactive(prev, now)
	}
	if asset.IsRemoteDesktop() {
		a.ensureRemoteDesktopOpen(asset)
		a.reclaimWebAssetViews(now)
		a.reclaimRemoteDesktopSessions(now)
	} else {
		a.ensureWebAssetView(asset)
		a.reclaimWebAssetViews(now)
		a.reclaimRemoteDesktopSessions(now)
	}
	a.publishUI()
}

func (a *App) refreshWebAsset(id string) {
	asset, _, ok := a.webAssetByID(id)
	if !ok {
		return
	}
	view := a.assets.views[asset.ID]
	if view == nil || view.web == nil {
		a.openWebAsset(id)
		return
	}
	view.err = ""
	view.loading = true
	if !view.loaded || view.url == "" {
		view.loaded = true
		view.baseURL = asset.URL
		view.url = asset.URL
		if a.mobileMode {
			if pt, ok := chatPreviewURL(asset.URL); ok {
				a.loadMobileTunneledWebAsset(asset, view, asset.URL, pt)
				a.publishUI()
				return
			}
		}
		if err := view.web.Page().LoadURL(asset.URL); err != nil {
			view.loading = false
			view.err = err.Error()
		}
	} else if a.mobileMode && view.tunnelURL == "" {
		if pt, ok := chatPreviewURL(view.url); ok {
			a.loadMobileTunneledWebAsset(asset, view, view.url, pt)
			a.publishUI()
			return
		}
		view.web.Page().Reload()
	} else {
		view.web.Page().Reload()
	}
	a.publishUI()
}

func (a *App) openWebAssetExternal(id string) {
	asset, _, ok := a.webAssetByID(id)
	if !ok {
		return
	}
	target := asset.URL
	if view := a.assets.views[id]; view != nil && strings.TrimSpace(view.url) != "" {
		target = view.url
	}
	_ = openLocalPath(target)
}

func (a *App) promoteWebAssetToProject(id string) {
	asset, idx, ok := a.webAssetByID(id)
	if !ok || asset.ChatID == "" {
		return
	}
	projectID := strings.TrimSpace(asset.ProjectID)
	if projectID == "" {
		if chat := a.chatByID(asset.ChatID); chat != nil {
			projectID = strings.TrimSpace(chat.meta.ProjectID)
		}
	}
	if projectID == "" {
		return
	}
	asset.ProjectID = projectID
	asset.ChatID = ""
	a.assets.items[idx] = asset
	a.syncUpsertWebAsset(asset)
	a.publishUI()
}

func (a *App) deleteWebAsset(id string) {
	_, idx, ok := a.webAssetByID(id)
	if !ok {
		return
	}
	a.destroyWebAssetView(id)
	a.destroyRemoteDesktopSession(id)
	a.deleteAssetPassword(id)
	a.assets.items = slices.Delete(a.assets.items, idx, idx+1)
	if a.assets.activeID == id {
		a.assets.activeID = ""
	}
	if a.assets.inline.editingID == id {
		a.assets.inline = webAssetInlineForm{}
	}
	a.syncDeleteWebAsset(id)
	a.publishUI()
}

func (a *App) cleanupChatWebAssets(chatID string) {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" || len(a.assets.items) == 0 {
		return
	}
	kept := a.assets.items[:0]
	changed := false
	var deletedIDs []string
	for _, item := range a.assets.items {
		if item.ChatID == chatID {
			a.destroyWebAssetView(item.ID)
			a.destroyRemoteDesktopSession(item.ID)
			a.deleteAssetPassword(item.ID)
			if a.assets.activeID == item.ID {
				a.assets.activeID = ""
			}
			deletedIDs = append(deletedIDs, item.ID)
			changed = true
			continue
		}
		kept = append(kept, item)
	}
	if changed {
		a.assets.items = kept
		a.persistWebAssets()
		for _, id := range deletedIDs {
			a.syncDeleteWebAsset(id)
		}
	}
}

func webAssetChatAnchor(chatID string) string {
	return "chat:" + strings.TrimSpace(chatID)
}

func webAssetProjectAnchor(projectID string) string {
	if id := strings.TrimSpace(projectID); id != "" {
		return "proj:" + id
	}
	return "proj:general"
}

const (
	defaultQuickWebAssetURL   = "https://www.google.com"
	defaultQuickWebAssetTitle = "Google"
)

func (a *App) createQuickWebAssetForChat(chatID string) {
	chat := a.chatByID(chatID)
	if chat == nil {
		return
	}
	if a.sidebarView().collapsed[chat.meta.ProjectID] {
		a.sidebarView().collapsed[chat.meta.ProjectID] = false
	}
	item := core.Asset{
		ID:        core.NewAssetID(),
		Title:     defaultQuickWebAssetTitle,
		URL:       defaultQuickWebAssetURL,
		ProjectID: strings.TrimSpace(chat.meta.ProjectID),
		ChatID:    chat.meta.ID,
		Created:   time.Now().Unix(),
	}
	a.assets.items = append(a.assets.items, item)
	a.syncUpsertWebAsset(item)
	a.openWebAsset(item.ID)
}

func (a *App) createQuickWebAssetForProject(projectID string) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return
	}
	if a.sidebarView().collapsed[projectID] {
		a.sidebarView().collapsed[projectID] = false
	}
	item := core.Asset{
		ID:        core.NewAssetID(),
		Title:     defaultQuickWebAssetTitle,
		URL:       defaultQuickWebAssetURL,
		ProjectID: projectID,
		Created:   time.Now().Unix(),
	}
	a.assets.items = append(a.assets.items, item)
	a.syncUpsertWebAsset(item)
	a.openWebAsset(item.ID)
}

func (a *App) openWebAssetInlineAddForChat(chatID string) {
	a.openAssetInlineAddForChat(chatID, core.AssetKindWeb)
}

func (a *App) openWebAssetInlineAddForProject(projectID string) {
	a.openAssetInlineAddForProject(projectID, core.AssetKindWeb)
}

func (a *App) openAssetInlineAddForChat(chatID string, kind core.AssetKind) {
	chat := a.chatByID(chatID)
	if chat == nil {
		return
	}
	if a.sidebarView().collapsed[chat.meta.ProjectID] {
		a.sidebarView().collapsed[chat.meta.ProjectID] = false
	}
	a.assets.inline = webAssetInlineForm{
		open:      true,
		kind:      core.NormalizeAssetKind(kind),
		projectID: strings.TrimSpace(chat.meta.ProjectID),
		chatID:    chat.meta.ID,
		scope:     "chat",
		anchorKey: webAssetChatAnchor(chat.meta.ID),
	}
	a.publishUI()
}

func (a *App) openAssetInlineAddForProject(projectID string, kind core.AssetKind) {
	projectID = strings.TrimSpace(projectID)
	if a.sidebarView().collapsed[projectID] {
		a.sidebarView().collapsed[projectID] = false
	}
	a.assets.inline = webAssetInlineForm{
		open:      true,
		kind:      core.NormalizeAssetKind(kind),
		projectID: projectID,
		scope:     "project",
		anchorKey: webAssetProjectAnchor(projectID),
	}
	a.publishUI()
}

func (a *App) openWebAssetInlineEdit(id string) {
	asset, _, ok := a.webAssetByID(id)
	if !ok {
		return
	}
	scope := "project"
	anchor := webAssetProjectAnchor(asset.ProjectID)
	if asset.ChatID != "" {
		scope = "chat"
		anchor = webAssetChatAnchor(asset.ChatID)
	}
	projectID := asset.ProjectID
	if projectID == "" && asset.ChatID != "" {
		if chat := a.chatByID(asset.ChatID); chat != nil {
			projectID = strings.TrimSpace(chat.meta.ProjectID)
		}
	}
	kind := asset.EffectiveKind()
	hostVal := asset.Host
	if asset.IsRemoteDesktop() && asset.Port > 0 && asset.Port != core.DefaultPortForKind(kind) {
		hostVal = asset.Endpoint()
	}
	userVal := asset.Username
	if asset.Domain != "" && userVal != "" {
		userVal = asset.Domain + `\` + userVal
	}
	hasPW := false
	if asset.IsRemoteDesktop() {
		if pw, err := a.loadAssetPassword(asset.ID); err == nil && pw != "" {
			hasPW = true
		}
	}
	a.assets.inline = webAssetInlineForm{
		open:             true,
		editingID:        asset.ID,
		kind:             kind,
		projectID:        projectID,
		chatID:           asset.ChatID,
		scope:            scope,
		anchorKey:        anchor,
		url:              asset.URL,
		host:             hostVal,
		username:         userVal,
		hasSavedPassword: hasPW,
		title:            asset.Title,
	}
	a.publishUI()
}

func (a *App) cancelWebAssetInline() {
	a.assets.inline = webAssetInlineForm{}
	a.publishUI()
}

func splitDomainUser(raw string) (domain, user string) {
	raw = strings.TrimSpace(raw)
	if idx := strings.IndexByte(raw, '\\'); idx >= 0 {
		return strings.TrimSpace(raw[:idx]), strings.TrimSpace(raw[idx+1:])
	}
	return "", raw
}

func (a *App) submitWebAssetInline() {
	a.syncBindings()
	f := &a.assets.inline
	if !f.open {
		return
	}
	kind := core.NormalizeAssetKind(f.kind)
	title := strings.TrimSpace(f.title)
	scope := f.scope
	if scope != "project" {
		scope = "chat"
	}
	projectID := strings.TrimSpace(f.projectID)
	chatID := strings.TrimSpace(f.chatID)
	if scope == "project" && projectID != "" {
		chatID = ""
	} else if chatID == "" && projectID != "" {
		chatID = ""
	}

	if kind == core.AssetKindRDP || kind == core.AssetKindVNC {
		host, port, err := core.ParseRemoteEndpoint(kind, f.host, 0)
		if err != nil {
			f.err = err.Error()
			a.publishUI()
			return
		}
		domain, user := splitDomainUser(f.username)
		if kind == core.AssetKindVNC {
			domain, user = "", ""
		}
		password := f.password
		var savedID string
		reconnect := false
		if f.editingID != "" {
			if existing, idx, ok := a.webAssetByID(f.editingID); ok {
				changed := existing.EffectiveKind() != kind || existing.Host != host || existing.Port != port ||
					existing.Username != user || existing.Domain != domain || password != ""
				existing.Kind = kind
				existing.URL = ""
				existing.Host = host
				existing.Port = port
				existing.Username = user
				existing.Domain = domain
				existing.Title = title
				existing.ProjectID = projectID
				existing.ChatID = chatID
				a.assets.items[idx] = existing
				savedID = existing.ID
				reconnect = changed
			}
		} else {
			item := core.Asset{
				ID:        core.NewAssetID(),
				Kind:      kind,
				Title:     title,
				Host:      host,
				Port:      port,
				Username:  user,
				Domain:    domain,
				ProjectID: projectID,
				ChatID:    chatID,
				Created:   time.Now().Unix(),
			}
			a.assets.items = append(a.assets.items, item)
			savedID = item.ID
		}
		if savedID != "" && password != "" {
			if err := a.saveAssetPassword(savedID, password); err != nil {
				f.err = err.Error()
				a.publishUI()
				return
			}
		}
		a.assets.inline = webAssetInlineForm{}
		if saved, _, ok := a.webAssetByID(savedID); ok {
			a.syncUpsertWebAsset(saved)
		} else {
			a.persistWebAssets()
		}
		if savedID != "" {
			if reconnect {
				a.reconnectRemoteDesktopAsset(savedID)
			} else {
				a.openWebAsset(savedID)
			}
			return
		}
		a.publishUI()
		return
	}

	normURL, err := core.NormalizeAssetURL(f.url)
	if err != nil {
		f.err = err.Error()
		a.publishUI()
		return
	}

	var savedID string
	if f.editingID != "" {
		if existing, idx, ok := a.webAssetByID(f.editingID); ok {
			urlChanged := existing.URL != normURL
			existing.Kind = core.AssetKindWeb
			existing.URL = normURL
			if urlChanged && title == defaultQuickWebAssetTitle {
				title = ""
			}
			existing.Title = title
			existing.ProjectID = projectID
			existing.ChatID = chatID
			a.assets.items[idx] = existing
			savedID = existing.ID
			if urlChanged {
				if view := a.assets.views[existing.ID]; view != nil && view.web != nil {
					view.baseURL = normURL
					view.url = normURL
					view.title = ""
					view.loaded = true
					view.err = ""
					view.loading = true
					if err := view.web.Page().LoadURL(normURL); err != nil {
						view.loading = false
						view.err = err.Error()
					}
				}
			}
		}
	} else {
		item := core.Asset{
			ID:        core.NewAssetID(),
			Kind:      core.AssetKindWeb,
			Title:     title,
			URL:       normURL,
			ProjectID: projectID,
			ChatID:    chatID,
			Created:   time.Now().Unix(),
		}
		a.assets.items = append(a.assets.items, item)
		savedID = item.ID
	}

	a.assets.inline = webAssetInlineForm{}
	if saved, _, ok := a.webAssetByID(savedID); ok {
		a.syncUpsertWebAsset(saved)
	} else {
		a.persistWebAssets()
	}
	if savedID != "" {
		a.openWebAsset(savedID)
		return
	}
	a.publishUI()
}
