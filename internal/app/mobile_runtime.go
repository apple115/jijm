package app

import (
	"context"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

type mobileModule int

const (
	mobileModChat mobileModule = iota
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
}

type workbenchTab int

const (
	wbTabTerminal workbenchTab = iota
	wbTabGit
	wbTabFiles
	wbTabCron
)

// mobileUIState holds adaptive iPhone/iPad navigation and overlay state.
// Every field is read and written on the UI thread unless noted otherwise.
type mobileUIState struct {
	foreground atomic.Bool
	inTicker   atomic.Bool

	// Shared navigation state.
	activeMod mobileModule
	pairInput string
	pairErr   string
	pairing   bool

	// iPad wide workspace state.
	ipadSidebarOpen bool
	ipadFilter      string
	ipadShowArchive bool
	ipadShowTools   bool
	ipadBotTab      int // 0=chat, 1=board, 2=goals, 3=memory

	// iPhone compact stack state.
	phoneTab               phoneTab
	phoneRouter            *ui.Router
	phoneProjectFilter     string
	phoneProjectSheet      bool
	phoneSearchOn          bool
	phoneSearch            string
	phoneWBTab             workbenchTab
	phoneBotTab            int // 0=chat, 1=board, 2=goals, 3=memory
	phoneMoreOpen          bool
	phoneArchive           bool
	phoneHostSheet         bool
	phoneChatActionID      string
	phoneChatActionRect    ui.Rect
	phoneChatConfirmDelete bool
	phoneChatPressTimer    *time.Timer
	phoneChatPressGen      int
	phoneChatPressX        float32
	phoneChatPressY        float32
	phoneCollapsed         map[string]bool
	chatChangeOpen         map[string]bool
	confirmRemoveHostID    string
	// expandedHostID is the paired host whose detail block is open in
	// mobile settings; empty means every host row is collapsed.
	expandedHostID string
	scrubber       mobileScrubState

	// Overlays.
	// linkOpen is the in-chat web sheet (mobile_link_sheet.go): the thread
	// area shows the page while the composer keeps its place below it.
	linkOpen         bool
	linkURL          string
	linkErr          string
	linkLoading      bool
	linkChatID       string
	linkPeekText     string
	linkPeekBase     string // ID of the latest assistant row when the peeked message was sent
	qrOpen           bool
	qrStatus         string
	castOpen         bool
	castHostID       string
	sketchOpen       bool
	composerOptsOpen bool
	dictating        bool
	dictationText    string
	dictationBase    string
	dictationErr     string
	botMemFilter     int
}

// NewMobile creates the unified iPhone/iPad shell running in pure-remote mode
// with no local hc client or bundled host daemon.
func NewMobile() *App {
	a := New("")
	a.mobileMode = true
	a.mobileUI.ipadSidebarOpen = true
	a.mobileUI.foreground.Store(true)
	a.mobilePhoneRouter()
	return a
}

// StartMobile opens the sandbox local document library (localstore, in the
// gui-cache "docs" subdirectory), restores its chats and projects
// immediately, connects all paired hosts with live sync sessions against
// that library, and starts the adaptive housekeeping ticker.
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
			// Only wake the UI thread when there is time-driven work pending so
			// CADisplayLink stays paused at 0 Hz while idle.
			if a.mobileUI.inTicker.Load() {
				continue
			}
			a.mobileUI.inTicker.Store(true)
			a.submit(func() {
				defer a.mobileUI.inTicker.Store(false)
				if a.stopping {
					return
				}
				if a.mobileNeedsTick() {
					a.mobileHousekeepingPass()
				}
			})
		}
	}
}

func (a *App) mobileNeedsTick() bool {
	if len(a.deleting) > 0 || len(a.notices) > 0 {
		return true
	}
	for _, c := range a.chats {
		if c != nil && (c.sending || a.remoteChatWorking(c)) {
			return true
		}
	}
	return false
}

// mobileHousekeepingPass replaces startHousekeeping()'s unconditional 120 Hz
// ui.OnFrame loop on iOS/iPadOS.
func (a *App) mobileHousekeepingPass() {
	if a.stopping || a.uiCtx == nil {
		return
	}
	a.applyThemeIfChanged()
	a.syncBindings()
	a.syncFolds()
	a.viewSerial++
	a.publishUI()
	a.publishChatRows()
	a.applyPendingChatRef()
	a.applyPendingChatRefScroll()
	a.noteRenderedChat()
	a.tickDeletingChats(time.Now())
	a.drainNotices()
}

// SetMobileForeground pauses non-essential ticks in the background and wakes
// paired host links when returning to the foreground.
func (a *App) SetMobileForeground(active bool) {
	prev := a.mobileUI.foreground.Swap(active)
	if active && !prev {
		a.mobileReconnectAll()
		a.mobileHousekeepingPass()
	}
}

// mobilePrimaryHostID returns the best default host when a mobile chat or
// project carries an empty host ID.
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

// mobileHasPairedHosts reports whether at least one remote host is paired.
func (a *App) mobileHasPairedHosts() bool {
	return a.remoteHosts != nil && len(a.remoteHosts.registry.list()) > 0
}

// mobileConnectedHostCount returns how many paired host links are online.
func (a *App) mobileConnectedHostCount() int {
	n := 0
	for _, l := range a.remoteChats {
		if l != nil && l.State() == remoteChatOnline {
			n++
		}
	}
	return n
}

// HandleMobileURL handles jijm://pair?... and jijm://chat/<id> deep links.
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

// HandleIncomingPairingURL pairs with a host described by a jijm://pair?... URI.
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

// OpenChatFromDeepLink switches directly to chatID on both iPad and iPhone layouts.
func (a *App) OpenChatFromDeepLink(chatID string) {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return
	}
	a.selectChat(chatID)
	a.mobileUI.activeMod = mobileModChat
	a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: chatID})
	a.mobileHousekeepingPass()
}

// mobileRemoveHost removes a paired host and tears down its live link.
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

// mobileReconnectAll re-opens every paired host link (e.g. after returning from
// background or tapping reconnect in Settings).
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

// mobileOpenHostSelect picks a chat and opens it on the current layout.
func (a *App) mobileOpenChat(chatID string) {
	a.mobileUI.linkOpen = false
	a.mobileUI.composerOptsOpen = false
	a.mobileUI.phoneProjectSheet = false
	a.mobileUI.phoneChatActionID = ""
	a.mobileUI.phoneChatActionRect = ui.Rect{}
	a.mobileUI.phoneChatConfirmDelete = false
	a.mobileResetScrubber()
	a.selectChat(chatID)
	a.mobileUI.activeMod = mobileModChat
	a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: chatID})
	a.mobileHousekeepingPass()
}

// mobileNewChat creates a new chat in projectID (or a General chat when empty)
// and navigates directly to it on both iPhone and iPad layouts.
func (a *App) mobileNewChat(projectID string) {
	a.mobileNewChatOnHost(projectID, "")
}

// mobileNewChatOnHost creates a new chat in projectID (or a General chat on
// hostID when projectID is empty) without triggering desktop-only host picker
// popovers.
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

// mobileNotifyLocal posts a local notification on iOS/iPadOS when enabled.
func (a *App) mobileNotifyLocal(id, title, body string) {
	if !a.cfg.notificationsEnabled() {
		return
	}
	n := mygo.NewNotification(mygo.NotificationOptions{
		ID:    id,
		Title: title,
		Body:  body,
	})
	n.Show()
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
		a.openScreenCast(a.mobilePrimaryHostID())
		return
	case mobileModSketch:
		a.mobileUI.sketchOpen = true
		a.publishUI()
		return
	}
	a.mobileUI.activeMod = mod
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
	// The framework owns the slide direction (and fades instead under
	// reduced motion); the tokens own how long it takes and its curve.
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
		if a.mobileUI.castOpen || a.mobileUI.sketchOpen || a.mobileUI.qrOpen {
			return false
		}
		a.mobileUI.composerOptsOpen = false
		a.mobileUI.phoneProjectSheet = false
		a.mobileUI.phoneChatActionID = ""
		a.mobileUI.phoneChatActionRect = ui.Rect{}
		a.mobileUI.phoneChatConfirmDelete = false
		a.mobileResetScrubber()
		to := parsePhoneRoute(ev.To)
		if to.kind == phoneRouteChat && to.chatID != "" && to.chatID != a.activeChatID {
			a.selectChat(to.chatID)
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
	key := agentChangeKeyFor(origin, ref.Path)
	for _, f := range a.agentChangeFiles() {
		if f.key() == key || (f.Path == ref.Path && f.Origin.ChatID == origin.ChatID) {
			return f, f.key()
		}
	}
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
	a.mobileResetScrubber()
	a.mobilePhoneRouter().Back()
	a.publishUI()
}

func (a *App) phoneTopRoute() phoneRoute {
	return parsePhoneRoute(a.mobilePhoneRouter().Location())
}
