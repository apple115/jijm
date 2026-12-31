package app

import (
	"context"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/i18n"
	"jijm/internal/model"
	jui "jijm/internal/ui"
)

type mobileModule int

const (
	mobileModChat mobileModule = iota
	mobileModAsset
	mobileModBot
	mobileModGit
	mobileModFiles
	mobileModTerminal
	mobileModCron
	mobileModScreenCast
	mobileModSketch
	mobileModSettings
)

type phoneTab int

const (
	phoneTabChat phoneTab = iota
	phoneTabActivity
	phoneTabBot
)

type phoneRouteKind int

const (
	phoneRouteList phoneRouteKind = iota
	phoneRouteChat
	phoneRouteAsset
	phoneRouteTerminal
	phoneRouteWorkbench
	phoneRouteBot
	phoneRouteCron
	phoneRouteSettings
)

type phoneRoute struct {
	kind      phoneRouteKind
	chatID    string
	projectID string
	assetID   string
}

type workbenchTab int

const (
	wbTabTerminal workbenchTab = iota
	wbTabGit
	wbTabFiles
	wbTabCron
)

type mobileUIState struct {
	foreground atomic.Bool
	inTicker   atomic.Bool
	dirty      atomic.Bool

	activeMod mobileModule
	pairInput string
	pairErr   string
	pairing   bool

	ipadSidebarOpen bool
	ipadFilter      string
	ipadShowArchive bool
	ipadShowTools   bool
	ipadBotTab      int

	phoneTab               phoneTab
	phoneRouter            *ui.Router
	phoneProjectFilter     string
	phoneProjectSheet      bool
	phoneSearchOn          bool
	phoneSearch            string
	phoneWBTab             workbenchTab
	phoneBotTab            int
	phoneMoreOpen          bool
	phoneArchive           bool
	phoneHostSheet         bool
	phoneChatActionID      string
	phoneChatActionRect    ui.Rect
	phoneChatConfirmDelete bool
	phoneAssetActionID     string
	assetEditOpen          bool
	assetEditID            string
	assetEditProjectID     string
	assetEditChatID        string
	assetEditTitle         string
	assetEditURL           string
	assetEditErr           string
	phoneCollapsed         map[string]bool
	chatChangeOpen         map[string]bool
	confirmRemoveHostID    string

	expandedHostID string

	// Engine credential entries for the expanded host (values never held
	// on the client after the add call returns).
	engineEnvHostID  string
	engineEnvEntries []model.EngineEnvEntryView
	engineEnvErr     string
	engineEnvLoading bool
	engineEnvText    string // export-format text being edited for the expanded host

	scrubber mobileScrubState

	linkOpen         bool
	linkURL          string
	linkErr          string
	linkLoading      bool
	linkChatID       string
	linkPeekText     string
	linkPeekBase     string
	qrOpen           bool
	qrStatus         string
	castOpen         bool
	castHostSheet    bool
	castHostID       string
	sketchOpen       bool
	composerOptsOpen bool
	dictating        bool
	dictationText    string
	dictationBase    string
	dictationErr     string
	botMemFilter     int
}

func NewMobile() *App {
	a := New("")
	a.mobileMode = true
	a.mobileUI.ipadSidebarOpen = true
	a.mobileUI.foreground.Store(true)
	a.mobilePhoneRouter()
	return a
}

func (a *App) StartMobile(parent context.Context) {
	ctx := a.startContext(parent)
	if ctx == nil {
		return
	}
	a.runCtx = ctx
	a.mobileUI.foreground.Store(true)

	opened := a.mobileDocumentsOpener()()
	cfg, cfgErr := readSettings()
	a.applyConfig(cfg, cfgErr)
	_ = a.installLocalDocuments(opened)
	a.installChatBlobImageHook()
	a.startRemoteHosts()
	a.loadProjects()
	a.loadChats()
	a.loadWebAssets()
	a.mobileHousekeepingPass()
	a.publishUI()

	go a.startMobileHousekeepingLoop(ctx)
}

func (a *App) startMobileHousekeepingLoop(ctx context.Context) {
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !a.mobileUI.foreground.Load() {
				continue
			}

			if a.mobileUI.inTicker.Load() {
				continue
			}
			a.mobileUI.inTicker.Store(true)
			a.submitRaw(func() {
				defer a.mobileUI.inTicker.Store(false)
				if a.stopping {
					return
				}
				if a.mobileNeedsTick() || a.mobileUI.dirty.Load() {
					a.mobileHousekeepingPass()
				}
			})
		}
	}
}

func (a *App) mobileNeedsTick() bool {
	return len(a.deleting) > 0 || len(a.notices) > 0 || a.hasWorkingChat()
}

func (a *App) mobileHousekeepingPass() {
	if a.stopping || a.uiCtx == nil {
		return
	}
	a.mobileUI.dirty.Store(false)
	a.runHousekeepingPass(true)
}

func (a *App) SetMobileForeground(active bool) {
	prev := a.mobileUI.foreground.Swap(active)
	if !active && prev {
		a.sleepAllWebAssetViews()
	}
	if active && !prev {
		a.mobileReconnectAll()
		a.mobileHousekeepingPass()
	}
}

func (a *App) mobilePrimaryHostID() string {
	if a.remoteHosts == nil {
		return ""
	}
	records := a.remoteHosts.registry.list()
	if len(records) == 0 {
		return ""
	}
	for _, rec := range records {
		if l := a.remoteChats[rec.HostID]; l != nil && l.State() == remoteChatOnline {
			return rec.HostID
		}
	}
	return records[0].HostID
}

func (a *App) mobileHasPairedHosts() bool {
	return a.remoteHosts != nil && len(a.remoteHosts.registry.list()) > 0
}

func (a *App) mobileConnectedHostCount() int {
	n := 0
	for _, l := range a.remoteChats {
		if l != nil && l.State() == remoteChatOnline {
			n++
		}
	}
	return n
}

func (a *App) HandleMobileURL(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "jijm") {
		return
	}
	switch strings.ToLower(u.Host) {
	case "pair":
		a.HandleIncomingPairingURL(raw)
	case "chat":
		id := strings.Trim(strings.TrimSpace(u.Path), "/")
		if id != "" {
			a.OpenChatFromDeepLink(id)
		}
	}
}

func (a *App) HandleIncomingPairingURL(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		a.mobileUI.pairErr = "配对链接为空"
		a.publishUI()
		return
	}
	if a.remoteHosts == nil {
		a.mobileUI.pairErr = "存储尚未就绪，请稍后重试"
		a.publishUI()
		return
	}
	a.mobileUI.pairing = true
	a.mobileUI.pairErr = ""
	a.publishUI()

	rec, err := a.remoteHosts.addHost(raw)
	if err != nil {
		a.mobileUI.pairing = false
		a.mobileUI.pairErr = "配对失败：" + err.Error()
		a.notify(a.mobileUI.pairErr, true)
		a.publishUI()
		return
	}
	a.mobileUI.pairing = false
	a.mobileUI.pairErr = ""
	a.mobileUI.pairInput = ""
	a.mobileUI.qrOpen = false
	a.closeRemoteChatLink(rec.HostID)
	a.syncRemoteChatLink()
	name := rec.Name
	if name == "" {
		name = rec.HostID
	}
	a.notify("已配对 "+name+"，正在连接…", false)
	a.mobileHousekeepingPass()
}

// enterChatAtLatest makes entering a chat land on its latest message.
// A chat left scrolled up in its history keeps FollowEnd false, and
// re-selecting the already-active chat (back to the list keeps it
// active) skips the switch path that resets it, so the remounted
// transcript would otherwise open at its top.
func (a *App) enterChatAtLatest(chatID string) {
	if c := a.chatByID(chatID); c != nil && c.meta.ID == a.activeChatID {
		c.list.FollowEnd = true
		a.chatFollowEnd = true
	}
}

func (a *App) OpenChatFromDeepLink(chatID string) {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return
	}
	a.selectChat(chatID)
	a.enterChatAtLatest(chatID)
	a.mobileUI.activeMod = mobileModChat
	a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: chatID})
	a.mobileHousekeepingPass()
}

func (a *App) mobileRemoveHost(hostID string) {
	if a.remoteHosts == nil {
		return
	}
	a.closeRemoteChatLink(hostID)
	if err := a.remoteHosts.removeHost(hostID); err != nil {
		a.notify("移除主机失败："+err.Error(), true)
		return
	}
	a.syncRemoteChatLink()
	a.mobileHousekeepingPass()
}

func (a *App) mobileReconnectAll() {
	if a.remoteHosts == nil {
		return
	}
	for id, l := range a.remoteChats {
		if l == nil || l.State() != remoteChatOnline {
			a.closeRemoteChatLink(id)
		}
	}
	a.syncRemoteChatLink()
	a.publishUI()
}

func (a *App) mobileOpenChat(chatID string) {
	a.mobileUI.linkOpen = false
	a.mobileUI.composerOptsOpen = false
	a.mobileUI.phoneProjectSheet = false
	a.mobileUI.phoneChatActionID = ""
	a.mobileUI.phoneChatActionRect = ui.Rect{}
	a.mobileUI.phoneChatConfirmDelete = false
	a.mobileUI.phoneAssetActionID = ""
	a.clearActiveWebAsset()
	a.mobileResetScrubber()
	a.selectChat(chatID)
	a.enterChatAtLatest(chatID)
	a.mobileUI.activeMod = mobileModChat
	a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: chatID})
	a.mobileHousekeepingPass()
}

func (a *App) mobileNewChat(projectID string) {
	a.mobileNewChatOnHost(projectID, "")
}

// mobileNewChatForGroup creates a chat in the group the user tapped:
// project-less groups create on their own machine's host.
func (a *App) mobileNewChatForGroup(g historyGroup) {
	if g.projectID != "" {
		a.mobileNewChat(g.projectID)
		return
	}
	if id, ok := strings.CutPrefix(g.machine, "host:"); ok {
		a.mobileNewChatOnHost("", id)
		return
	}
	a.mobileNewChat("")
}

func (a *App) mobileNewChatOnHost(projectID, hostID string) {
	a.mobileUI.composerOptsOpen = false
	a.mobileUI.phoneProjectSheet = false
	a.mobileUI.phoneChatActionID = ""
	a.mobileUI.phoneChatActionRect = ui.Rect{}
	a.mobileUI.phoneChatConfirmDelete = false
	a.mobileResetScrubber()
	prevID := a.activeChatID
	if projectID != "" {
		a.newChatWithHost(projectID, "")
	} else {
		if hostID == "" {
			hostID = a.defaultChatHostID()
		}
		if hostID == "" {
			hostID = a.mobilePrimaryHostID()
		}
		a.newChatWithHost("", hostID)
	}
	if a.activeChatID != "" && a.activeChatID != prevID {
		a.syncRemoteChatLink()
		a.mobileUI.activeMod = mobileModChat
		a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: a.activeChatID})
	}
	a.mobileHousekeepingPass()
}

func (a *App) mobileSetTheme(theme string) {
	if theme == "system" {
		theme = ""
	}
	if theme == a.cfg.Theme {
		return
	}
	a.cfg.Theme = theme
	a.settingsForm.theme = a.cfg.themePreference()
	queueSettings(func(s *settingsState) { s.Theme = theme })
	a.applyTheme()
	a.publishUI()
}

func (a *App) mobileSetLanguage(lang string) {
	if lang == "system" {
		lang = ""
	}
	if lang == a.cfg.Language {
		return
	}
	a.cfg.Language = lang
	a.settingsForm.language = a.cfg.languagePreference()
	i18n.Set(i18n.Resolve(lang))
	queueSettings(func(s *settingsState) { s.Language = lang })
	a.publishUI()
}

func (a *App) mobileSetNotifications(on bool) {
	if on == a.cfg.notificationsEnabled() {
		return
	}
	a.cfg.Notifications = &on
	a.settingsForm.notifications = on
	queueSettings(func(s *settingsState) { s.Notifications = &on })
	a.notificationPreferenceChanged()
	a.publishUI()
}

func (a *App) mobileTerminalEnsureOpen() {
	chat, b := a.activeChatTerminalBucket()
	if chat == nil || b == nil {
		return
	}
	if !b.open || b.active == "" {
		a.openChatTerminalDock()
	}
}

func (a *App) mobileOpenModule(mod mobileModule) {
	switch mod {
	case mobileModScreenCast:
		a.mobileOpenScreenCast(a.mobileActiveChatCastHostID())
		return
	case mobileModSketch:
		a.mobileUI.sketchOpen = true
		a.publishUI()
		return
	}
	a.mobileUI.activeMod = mod
	if mod != mobileModAsset {
		a.clearActiveWebAsset()
	}
	switch mod {
	case mobileModGit:
		a.inspector.tab = inspectorGit
		a.git.open = true
		a.loadGit()
	case mobileModFiles:
		a.inspector.tab = inspectorFiles
		a.git.open = true
		a.loadFiles()
	case mobileModTerminal:
		a.mobileTerminalEnsureOpen()
	case mobileModCron:
		a.ensureSchedulesPage()
	}
	a.publishUI()
}

func (a *App) mobilePhoneRouter() *ui.Router {

	anim := ui.Animation{Duration: jui.ScaledMs(jui.Motion().TabDuration), Ease: jui.FastOut()}
	if a.mobileUI.phoneRouter != nil {
		a.mobileUI.phoneRouter.Animation = &anim
		return a.mobileUI.phoneRouter
	}
	r := ui.NewRouter("/")
	r.Transition = ui.PageSlide
	r.Animation = &anim
	r.SystemStack = false
	r.BeforeNavigate = func(ev ui.NavigationEvent) bool {
		if a.mobileUI.castOpen || a.mobileUI.castHostSheet || a.mobileUI.sketchOpen || a.mobileUI.qrOpen {
			return false
		}
		a.mobileUI.composerOptsOpen = false
		a.mobileUI.phoneProjectSheet = false
		a.mobileUI.phoneChatActionID = ""
		a.mobileUI.phoneChatActionRect = ui.Rect{}
		a.mobileUI.phoneChatConfirmDelete = false
		a.mobileUI.phoneAssetActionID = ""
		a.mobileResetScrubber()
		to := parsePhoneRoute(ev.To)
		if to.kind == phoneRouteAsset && to.assetID != "" {
			a.openWebAsset(to.assetID)
		} else if to.kind != phoneRouteAsset && a.assets.activeID != "" {
			a.clearActiveWebAsset()
		}
		if to.kind == phoneRouteChat && to.chatID != "" && to.chatID != a.activeChatID {
			a.selectChat(to.chatID)
		}
		if to.kind == phoneRouteChat {
			target := to.chatID
			if target == "" {
				target = a.activeChatID
			}
			a.enterChatAtLatest(target)
		}
		return true
	}
	a.mobileUI.phoneRouter = r
	return r
}

func phoneRoutePath(route phoneRoute) string {
	switch route.kind {
	case phoneRouteChat:
		if route.chatID != "" {
			return "/chat/" + url.PathEscape(route.chatID)
		}
		return "/chat"
	case phoneRouteAsset:
		if route.assetID != "" {
			return "/asset/" + url.PathEscape(route.assetID)
		}
		return "/asset"
	case phoneRouteTerminal:
		if route.chatID != "" {
			return "/terminal/" + url.PathEscape(route.chatID)
		}
		return "/terminal"
	case phoneRouteWorkbench:
		if route.chatID != "" {
			return "/workbench/" + url.PathEscape(route.chatID)
		}
		return "/workbench"
	case phoneRouteBot:
		if route.projectID != "" {
			return "/bot/" + url.PathEscape(route.projectID)
		}
		return "/bot"
	case phoneRouteCron:
		return "/cron"
	case phoneRouteSettings:
		return "/settings"
	default:
		return "/"
	}
}

func parsePhoneRoute(loc string) phoneRoute {
	u, err := url.Parse(loc)
	if err != nil {
		return phoneRoute{kind: phoneRouteList}
	}
	trimmed := strings.Trim(u.EscapedPath(), "/")
	if trimmed == "" {
		return phoneRoute{kind: phoneRouteList}
	}
	parts := strings.Split(trimmed, "/")
	arg := ""
	if len(parts) > 1 {
		if unescaped, err := url.PathUnescape(parts[1]); err == nil {
			arg = unescaped
		} else {
			arg = parts[1]
		}
	}
	switch parts[0] {
	case "chat":
		return phoneRoute{kind: phoneRouteChat, chatID: arg}
	case "asset":
		return phoneRoute{kind: phoneRouteAsset, assetID: arg}
	case "terminal":
		return phoneRoute{kind: phoneRouteTerminal, chatID: arg}
	case "workbench":
		return phoneRoute{kind: phoneRouteWorkbench, chatID: arg}
	case "bot":
		return phoneRoute{kind: phoneRouteBot, projectID: arg}
	case "cron":
		return phoneRoute{kind: phoneRouteCron}
	case "settings":
		return phoneRoute{kind: phoneRouteSettings}
	default:
		return phoneRoute{kind: phoneRouteList}
	}
}

func (a *App) phonePush(route phoneRoute) {
	r := a.mobilePhoneRouter()
	if route.kind == phoneRouteList {
		r.Reset("/")
		return
	}
	r.Push(phoneRoutePath(route))
}

func (a *App) mobileTogglePhoneGroup(key string) {
	if a.mobileUI.phoneCollapsed == nil {
		a.mobileUI.phoneCollapsed = make(map[string]bool)
	}
	a.mobileUI.phoneCollapsed[key] = !a.mobileUI.phoneCollapsed[key]
	a.publishUI()
}

func (a *App) mobileIsWide() bool {
	return a.uiCtx != nil && a.uiCtx.Size().Get().Width >= mobileWideBreakpoint
}

func (a *App) mobileRevealFilesPanel() {
	if !a.mobileMode {
		return
	}
	if a.mobileIsWide() {
		if a.uiCtx != nil && a.uiCtx.Size().Get().Width >= 1000 && a.mobileUI.activeMod == mobileModChat {
			a.mobileUI.ipadShowTools = true
		} else {
			a.mobileUI.activeMod = mobileModFiles
		}
	} else {
		a.mobileUI.phoneWBTab = wbTabFiles
		if a.phoneTopRoute().kind != phoneRouteWorkbench {
			a.phonePush(phoneRoute{kind: phoneRouteWorkbench, chatID: a.activeChatID})
		}
	}
	a.publishUI()
}

func (a *App) mobileInlineChangeFile(origin chatFileOrigin, ref chatFileRef) (agentChangeFile, string) {
	// The inline row is one turn's change (+3/−3 in its counts), so expand
	// only this ref's ops, not every edit to the file in the conversation.
	abs := ref.Path
	if !isRemoteFilesTarget(origin.Target) {
		abs = resolvedChatFile(origin.Target.Root, ref.Path)
	}
	ops := ref.Ops
	if len(ops) == 0 && strings.TrimSpace(ref.Patch) != "" {
		ops = []chatFileEdit{{Kind: "patch", Patch: ref.Patch}}
	}
	f := agentChangeFile{
		Path:           ref.Path,
		Abs:            abs,
		Origin:         origin,
		Ops:            ops,
		BeforeSnapshot: ref.BeforeSnapshot,
		AfterSnapshot:  ref.AfterSnapshot,
		BeforeText:     ref.BeforeText,
		AfterText:      ref.AfterText,
		HasSnapshot:    ref.BeforeSnapshot != "" && ref.AfterSnapshot != "",
		Confidence:     ref.Confidence,
	}
	return f, f.key()
}

func (a *App) mobileToggleInlineChange(rowKey string, origin chatFileOrigin, ref chatFileRef) {
	if a.mobileUI.chatChangeOpen == nil {
		a.mobileUI.chatChangeOpen = make(map[string]bool)
	}
	if !a.mobileUI.chatChangeOpen[rowKey] {
		a.mobileUI.chatChangeOpen[rowKey] = true
		f, _ := a.mobileInlineChangeFile(origin, ref)
		a.loadAgentChangeFile(f)
	} else {
		delete(a.mobileUI.chatChangeOpen, rowKey)
	}
	a.publishUI()
}

func (a *App) mobileSetPhoneProjectFilter(key string) {
	a.mobileUI.phoneProjectFilter = key
	a.publishUI()
}

func (a *App) phonePop() {
	a.mobileUI.composerOptsOpen = false
	a.mobileUI.phoneProjectSheet = false
	a.mobileUI.phoneChatActionID = ""
	a.mobileUI.phoneChatActionRect = ui.Rect{}
	a.mobileUI.phoneChatConfirmDelete = false
	a.mobileUI.phoneAssetActionID = ""
	a.mobileResetScrubber()
	a.mobilePhoneRouter().Back()
	a.publishUI()
}

func (a *App) mobileOpenWebAsset(assetID string) {
	asset, _, ok := a.webAssetByID(assetID)
	if !ok || asset.EffectiveKind() != core.AssetKindWeb {
		return
	}
	a.mobileUI.phoneAssetActionID = ""
	a.mobileUI.phoneProjectSheet = false
	a.mobileUI.phoneChatActionID = ""
	a.mobileUI.phoneChatActionRect = ui.Rect{}
	a.mobileUI.phoneChatConfirmDelete = false
	a.mobileUI.linkOpen = false
	a.mobileResetScrubber()
	a.openWebAsset(asset.ID)
	if a.mobileIsWide() {
		a.mobileUI.activeMod = mobileModAsset
	} else {
		cur := a.phoneTopRoute()
		if cur.kind == phoneRouteAsset && cur.assetID == asset.ID {
			a.publishUI()
			return
		}
		a.phonePush(phoneRoute{kind: phoneRouteAsset, assetID: asset.ID})
	}
	a.publishUI()
}

func (a *App) mobileQuickCreateWebAssetForProject(projectID string) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return
	}
	if a.mobileUI.phoneCollapsed != nil {
		a.mobileUI.phoneCollapsed[projectID] = false
	}
	if a.sidebarView().collapsed[projectID] {
		a.sidebarView().collapsed[projectID] = false
	}
	item := core.Asset{
		ID:        core.NewAssetID(),
		Kind:      core.AssetKindWeb,
		Title:     defaultQuickWebAssetTitle,
		URL:       defaultQuickWebAssetURL,
		ProjectID: projectID,
		Created:   time.Now().Unix(),
	}
	a.assets.items = append(a.assets.items, item)
	a.syncUpsertWebAsset(item)
	a.mobileOpenWebAsset(item.ID)
}

func (a *App) mobileQuickCreateWebAssetForChat(chatID string) {
	chat := a.chatByID(chatID)
	if chat == nil {
		return
	}
	projID := strings.TrimSpace(chat.meta.ProjectID)
	item := core.Asset{
		ID:        core.NewAssetID(),
		Kind:      core.AssetKindWeb,
		Title:     defaultQuickWebAssetTitle,
		URL:       defaultQuickWebAssetURL,
		ProjectID: projID,
		ChatID:    chat.meta.ID,
		Created:   time.Now().Unix(),
	}
	a.assets.items = append(a.assets.items, item)
	a.syncUpsertWebAsset(item)
	a.mobileOpenWebAsset(item.ID)
}

func (a *App) openMobileAssetEditSheet(assetID, projectID, chatID string) {
	a.mobileUI.phoneAssetActionID = ""
	a.mobileUI.assetEditOpen = true
	a.mobileUI.assetEditID = ""
	a.mobileUI.assetEditProjectID = strings.TrimSpace(projectID)
	a.mobileUI.assetEditChatID = strings.TrimSpace(chatID)
	a.mobileUI.assetEditTitle = ""
	a.mobileUI.assetEditURL = ""
	a.mobileUI.assetEditErr = ""
	if asset, _, ok := a.webAssetByID(assetID); ok && asset.EffectiveKind() == core.AssetKindWeb {
		a.mobileUI.assetEditID = asset.ID
		a.mobileUI.assetEditProjectID = asset.ProjectID
		a.mobileUI.assetEditChatID = asset.ChatID
		a.mobileUI.assetEditTitle = asset.Title
		a.mobileUI.assetEditURL = a.webAssetLiveURL(asset)
	}
	a.syncBindings()
	a.publishUI()
}

func (a *App) closeMobileAssetEditSheet() {
	a.mobileUI.assetEditOpen = false
	a.mobileUI.assetEditErr = ""
	a.publishUI()
}

func (a *App) submitMobileAssetEditSheet() {
	a.syncBindings()
	normURL, err := core.NormalizeAssetURL(a.mobileUI.assetEditURL)
	if err != nil {
		a.mobileUI.assetEditErr = err.Error()
		a.publishUI()
		return
	}
	title := strings.TrimSpace(a.mobileUI.assetEditTitle)
	var savedID string
	if editID := a.mobileUI.assetEditID; editID != "" {
		if existing, idx, ok := a.webAssetByID(editID); ok {
			urlChanged := existing.URL != normURL
			existing.Kind = core.AssetKindWeb
			existing.URL = normURL
			if urlChanged && title == defaultQuickWebAssetTitle {
				title = ""
			}
			existing.Title = title
			a.assets.items[idx] = existing
			savedID = existing.ID
			a.syncUpsertWebAsset(existing)
			if urlChanged {
				if view := a.assets.views[existing.ID]; view != nil && view.web != nil {
					view.baseURL = normURL
					view.url = normURL
					view.tunnelURL = ""
					view.tunnelHost = ""
					view.title = ""
					view.loaded = false
					a.ensureWebAssetView(existing)
				}
			}
		}
	} else {
		item := core.Asset{
			ID:        core.NewAssetID(),
			Kind:      core.AssetKindWeb,
			Title:     title,
			URL:       normURL,
			ProjectID: a.mobileUI.assetEditProjectID,
			ChatID:    a.mobileUI.assetEditChatID,
			Created:   time.Now().Unix(),
		}
		a.assets.items = append(a.assets.items, item)
		savedID = item.ID
		a.syncUpsertWebAsset(item)
	}
	a.mobileUI.assetEditOpen = false
	a.mobileUI.assetEditErr = ""
	if savedID != "" {
		a.mobileOpenWebAsset(savedID)
		return
	}
	a.publishUI()
}

func (a *App) phoneTopRoute() phoneRoute {
	return parsePhoneRoute(a.mobilePhoneRouter().Location())
}
