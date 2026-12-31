package app

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/i18n"
	"jijm/internal/model"
	"jijm/internal/transcript"
)

const (
	reconcileEvery = 30 * time.Second
	pollEvery      = time.Second
	listTimeout    = 5 * time.Second
	readTimeout    = 10 * time.Second
	sendTimeout    = 20 * time.Second
	historyLines   = 200
)

type TerminalOutput struct {
	Text     string
	Complete bool
	How      string
	Why      string
	Err      string
	Loading  bool
	At       time.Time
}

type newWorkerForm struct {
	Name string
	Kind string
	Cwd  string
	On   string
	Task string
}

type projectForm struct {
	Name    string
	Machine string
	HostID  string
	Env     string
	Path    string
}

type notice struct {
	text     string
	isErr    bool
	action   string
	onAction func()
	timeout  time.Duration
}

type App struct {
	sshResources sshResourcePanel
	win          *mygo.Window
	frames       *frameLoop
	idleMu       sync.Mutex
	idleHidden   bool
	idleHiddenAt time.Time
	idleStage    int
	idleTimer    *time.Timer
	// windowFactory recreates the main window after the deep idle stage
	// destroyed it; snapshotWin is the frozen-frame placeholder shown
	// meanwhile, and winDestroyed marks the between state.
	windowFactory func()
	snapshotWin   *mygo.Window
	winDestroyed  bool
	themeSig      themeSignature
	uiRev         *ui.Store[uint64]
	uiCtx         *uiContext
	chatRows      *ui.Signal[[]chatRow]

	chatListRows *ui.Signal[[]chatListRow]
	diagramRev   *ui.Signal[int]
	chatRowsChat string
	chatRowsRev  int
	chatViewSeq  uint64

	docRefreshBusy  map[string]bool
	docRefreshAgain map[string]bool
	binds           uiBindings
	lastSyncedDraft string
	rebindSelCtx    *uiContext
	rebindSel       *ui.Selector[hostRebindSelKey]
	confirmSelCtx   *uiContext
	confirmSel      *ui.Selector[confirmDeleteSelKey]
	folds           map[string]*foldState
	power           powerState
	resizeTimer     *time.Timer
	hcPath          string

	hcResolveErr error

	post func(func())

	appVersion     func() string
	updaterEnabled func() bool
	async          func(func())

	hc     *hcClient
	cancel context.CancelFunc

	hcReconnecting bool

	newHC func(path string) *hcClient

	conn          hcConnStatus
	state         hcState
	runs          []Run
	hasWorkingRun atomic.Bool
	chat          []ChatItem
	machines      []Machine
	cwd           string
	homeDir       string

	selectedRun        string
	pendingSelect      string
	pendingReveal      string
	restoringSelection bool
	savedSelection     string
	selectedIdx        int
	appViewState
	openCards  map[string]*bool
	toolGroups map[string]bool

	lastToolFold toolFoldRef

	holdChatList   bool
	fileMore       map[string]bool
	sidebarWidth   float32
	workbenchPage  workbenchPage
	commandPalette commandPaletteState

	workbenchChatFilter     string
	workbenchChatFilterOpen bool
	workbenchActivity       bool

	activityPendingRead map[string]bool

	sidebarCollapsed    bool
	compactRailOpen     bool
	compactBoardOpen    bool
	sidebarRestoreWidth float32
	viewSerial          int
	sidebarMemo         sidebarFrameMemo

	sidebarState sidebarViewState

	deleteDwell time.Duration

	deleting map[string]*chatDeleteState

	chatSearch     chatSearchState
	chatFileEpoch  int
	chatRefPending *chatRefTarget
	chatRefScroll  *chatRefScroll
	chatRefCache   map[string]chatRefCacheEntry
	chatRefOrder   []string

	sidebarFilter     string
	renameDialog      renameDialogState
	schedules         *scheduleDialog
	newBotDialog      newBotDialogState
	botProjectsDialog botProjectsDialogState
	confirmDialog     confirmDialogState

	chatImageCache   map[string]chatImageEntry
	chatImageOrder   []string
	chatImageBytes   int
	chatImageLoading map[string]bool
	chatImageSem     chan struct{}
	chatImageBudget  int
	chatImageGen     uint64
	chatImageRev     *ui.Store[uint64]

	botAvatars botAvatarStore

	chatBlobImages       map[string]chatBlobImageEntry
	chatBlobImageOrder   []string
	chatBlobImageBytes   int
	chatBlobImageLoading map[string]bool
	chatBlobImageWaiting map[string]bool
	chatBlobImageFailed  map[string]bool
	chatBlobImageChat    string
	chatBlobImageGen     uint64

	outputs  map[string]*TerminalOutput
	reading  map[string]bool
	readKeys map[string]string

	readAgain map[string]int

	git     gitPanelState
	liveGit *liveGitState

	remoteGitWatch remoteGitWatchState

	workspace workspaceMenuState

	inspector    inspectorState
	agentChanges agentChangesState
	paper        paperState
	chatTerm     chatTerminalDockState
	files        filesPanelState
	diagrams     diagramState
	diagramModal diagramViewState

	linkWeb        *mygo.WebView
	linkWebFactory func() (*mygo.WebView, error)
	assets         webAssetsState
	uiBlocks       uiBlockState
	uiBlockViews   *uiBlockViewState
	projectMemory  projectMemoryPanelState

	github githubPanelState

	draft               string
	draftImages         []ChatImage
	draftImageKeys      []uint64
	draftAttachments    []ChatAttachment
	draftAttachmentKeys []uint64
	nextDraftImageKey   uint64

	clipboardBusy bool

	sending bool

	hcWorker workerAPI

	worker workerState

	stopping bool
	runCtx   context.Context

	newWorker     newWorkerForm
	newWorkerOpen bool

	pathPicker pathPickerState

	imagePreview imagePreviewState

	projects          []Project
	selectedProjectID string
	projectCreating   bool
	projectForm       projectForm
	hostEnvs          map[string][]model.HostEnvironment
	hostEnvsLoading   map[string]bool
	projectPathEdit   projectPathEditState
	projectsLoading   bool
	projectsLoadAgain bool
	projectsLoaded    bool
	projectSaving     bool

	projectsEpoch uint64

	projectSaveSeq int

	projectsLoadErrShown bool

	botSurface botSurfaceState

	chats         []*chatState
	chatIndex     map[string]int
	botChatIndex  map[botChatKey]int
	activeChatID  string
	startupChatID string

	restoreChatID string

	newChatHostPicker bool
	lastNewChatHostID string
	screenCastHostID  string

	botsPicker bool

	lastSavedChats    map[string]Chat
	savingChatIDs     map[string]bool
	chatsLoading      bool
	chatsLoadAgain    docLoadMode
	chatsLoadAfter    []func()
	chatsLoaded       bool
	chatsSaving       bool
	chatsDirty        bool
	chatsSaveRetried  bool
	chatsSaveTimer    *time.Timer
	chatsLoadErrShown bool

	chatsLoadSeq int
	chatsSaveSeq int

	localDocs localDocsAPI

	localHostEndpoint *localHostEndpoint
	localMobile       localMobileClient

	remoteHosts *remoteHostManager

	projectHost projectHostLink

	remoteChats map[string]*remoteChatLink

	engineCatalogs map[string]engineCatalog
	previewTunnels previewTunnelsState

	docsOverride DocStore

	execOverride execCaller

	historyTried map[string]bool

	machineInfo     []hcMachineView
	machinesLoaded  bool
	loadingMachines bool

	templates         map[string]*templateCheckState
	templateModalOpen bool
	templateModalOn   string

	notified     map[string]bool
	notifySeeded bool

	cfg          settingsState
	motionTuner  motionTunerState
	toast        motionToastState
	settingsOpen bool
	settingsForm settingsFormState
	unread       map[string]bool

	updateCheck   updateCheckState
	updateUnwatch func()

	archive archiveUIState

	mobile          mobileSettings
	mobilePairing   mobilePairingState
	mobileMode      bool
	mobileUI        mobileUIState
	castClient      mobileCastState
	mobileSketch    mobileSketchState
	mobileDictation mobileDictationState

	notifications notificationState
	windowActive  func() bool

	notices []notice

	desktopHousekeepLoop    *ui.FrameLoop
	desktopHousekeepDirty   bool
	desktopHousekeepPublish bool
	publishCount            uint64
	inDesktopHousekeep      bool
	desktopTickFast         bool
	desktopTickResched      func()
}

func New(hcPath string) *App {
	cwd, homeDir := appCwdHome()
	a := &App{
		hcPath:           hcPath,
		state:            emptyHCState(),
		selectedIdx:      -1,
		openCards:        make(map[string]*bool),
		toolGroups:       make(map[string]bool),
		fileMore:         make(map[string]bool),
		sidebarWidth:     workbenchRailWidth,
		inspector:        inspectorState{},
		chatRows:         ui.NewSignalFunc[[]chatRow](nil, nil),
		chatListRows:     ui.NewSignalFunc[[]chatListRow](nil, nil),
		diagramRev:       ui.NewSignal(0),
		outputs:          make(map[string]*TerminalOutput),
		reading:          make(map[string]bool),
		readKeys:         make(map[string]string),
		readAgain:        make(map[string]int),
		notified:         make(map[string]bool),
		historyTried:     make(map[string]bool),
		templates:        make(map[string]*templateCheckState),
		newWorker:        newWorkerForm{Kind: "pi"},
		projectForm:      projectForm{Machine: "local"},
		chatImageCache:   make(map[string]chatImageEntry),
		chatImageLoading: make(map[string]bool),
		cwd:              cwd,
		homeDir:          homeDir,
		deleteDwell:      260 * time.Millisecond,
		deleting:         make(map[string]*chatDeleteState),
	}

	a.initViewState()

	initial := a.freshChatState(defaultChatTitle(1), "")
	initial.placeholder = true
	a.chats = []*chatState{initial}
	a.activeChatID = initial.meta.ID
	a.startupChatID = initial.meta.ID

	return a
}

func (a *App) AttachWindow(w *mygo.Window) {
	a.win = w
	if a.frames == nil {
		a.frames = newFrameLoop(w.Update)
	} else {
		a.frames.setRun(w.Update)
	}
	// A WebView from a previous (destroyed) window is dead; the mobile link
	// sheet recreates it lazily via the factory bound below.
	a.linkWeb = nil
	w.OnResize(a.noteWindowSize)
	w.OnFileDrop(func(e *mygo.FileDropEvent) { a.handleDroppedFiles(e.Paths) })
	w.OnHide(func() { a.noteWindowHidden(true) })
	w.OnBlur(func() { a.releaseAllRemoteDesktopInput() })
	w.OnShow(func() { a.noteWindowHidden(false) })
	w.OnMinimize(func() { a.noteWindowHidden(true) })
	w.OnRestore(func() { a.noteWindowHidden(false) })
	w.OnReadyToShow(func() { a.closeSnapshotWindow() })
	a.attachDiagrams(w)
	a.attachLinkWeb(w)
	a.attachWebAssets(w)

	a.noteWindowHidden(false)
	a.applyPendingReveal()
}

func (a *App) noteWindowSize() {
	if a.win == nil || a.runCtx == nil {
		return
	}
	width, height := a.win.Size()
	if width <= 0 || height <= 0 {
		return
	}
	if a.resizeTimer != nil {
		a.resizeTimer.Stop()
	}
	a.resizeTimer = time.AfterFunc(250*time.Millisecond, func() {
		queueSettings(func(s *settingsState) {
			s.Window = &settingsWindow{W: width, H: height}
		})
	})
}

func (a *App) Start(parent context.Context) {
	ctx := a.startContext(parent)
	if ctx != nil {
		cfg, err := readSettings()
		a.finishStart(ctx, a.localDocumentsOpener()(), cfg, err)
	}
}

func (a *App) StartDesktop(parent context.Context, attachWindow func()) {
	ctx := a.startContext(parent)
	if ctx == nil {
		return
	}
	a.windowFactory = attachWindow
	open := a.localDocumentsOpener()
	post := mygo.RunOnMain
	if a.post != nil {
		post = a.post
	}
	go func() {
		opened := open()
		cfg, cfgErr := readSettings()
		if ctx.Err() != nil {
			opened.close()
			return
		}
		var pending atomic.Pointer[localDocumentsOpen]
		pending.Store(&opened)
		abandon := context.AfterFunc(ctx, func() {
			if result := pending.Swap(nil); result != nil {
				result.close()
			}
		})
		post(func() {
			result := pending.Swap(nil)
			abandon()
			if result == nil {
				return
			}
			if ctx.Err() != nil || a.stopping {
				go result.close()
				return
			}
			attachWindow()
			a.finishStart(ctx, *result, cfg, cfgErr)
		})
	}()
}

func (a *App) startContext(parent context.Context) context.Context {
	if a.hc != nil || a.cancel != nil || a.stopping {
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	a.cancel = cancel
	return ctx
}

func (a *App) finishStart(ctx context.Context, opened localDocumentsOpen, cfg settingsState, cfgErr error) {
	a.runCtx = ctx
	a.applyConfig(cfg, cfgErr)
	_ = a.installLocalDocuments(opened)

	a.installChatBlobImageHook()

	a.startRemoteHosts()
	if _, proxied := a.localDocs.(*localHostDocStore); !proxied {
		a.loadProjects()
		a.loadChats()
		a.loadWebAssets()
	}
	a.startHCClient(ctx)
	a.startPower()
	go a.reconcileLoop(ctx)
	go a.pollLoop(ctx)
}

func (a *App) loadConfig() {
	cfg, err := readSettings()
	a.applyConfig(cfg, err)
}

func (a *App) submit(fn func()) {
	wrap := fn
	if fn != nil {
		if a.mobileMode {
			wrap = func() {
				fn()
				if !a.stopping {
					a.mobileUI.dirty.Store(true)
				}
			}
		} else {
			wrap = func() {
				pub := a.publishCount
				fn()
				if !a.stopping {
					if a.publishCount == pub {
						a.wakeHousekeeping()
					} else {
						a.wakeHousekeepingDeferred()
					}
				}
			}
		}
	}
	a.submitRaw(wrap)
}

func (a *App) submitRaw(fn func()) {
	if a.post != nil {
		a.post(fn)
		return
	}
	if a.frames != nil {
		a.frames.post(fn)
		return
	}
	win := a.win
	if win == nil {
		return
	}
	win.Update(fn)
}

func (a *App) runAsync(fn func()) {
	if a.async != nil {
		a.async(fn)
		return
	}
	go fn()
}

func (a *App) reconcileLoop(ctx context.Context) {
	ticker := time.NewTicker(reconcileEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.reconcileTick(ctx)
		}
	}
}

func (a *App) pollLoop(ctx context.Context) {
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !a.hasWorkingRun.Load() {
				continue
			}
			a.submit(a.pollSelected)
		}
	}
}

func (a *App) pollSelected() {
	r, ok := a.selected()
	if !ok || a.hc == nil || r.Status != "working" {
		return
	}
	a.readLater(r.Terminal, 0)
}

func (a *App) refresh() {
	a.runs = runsFrom(a.state)
	working := false
	for _, r := range a.runs {
		if r.Status == "working" {
			working = true
			break
		}
	}
	a.hasWorkingRun.Store(working)
	a.syncPowerAwake()
	a.syncChats()
	a.refreshMachines()

	nextCards := make(map[string]*bool, len(a.runs))
	for _, r := range a.runs {
		if open, ok := a.openCards[r.ID]; ok {
			nextCards[r.ID] = open
			continue
		}
		closed := false
		nextCards[r.ID] = &closed
	}
	a.openCards = nextCards

	a.syncSelection()
	a.syncOutput()
	a.syncHostPanelsForActive()

	a.applyPendingReveal()
	a.publishUI()
}

func (a *App) runByID(id string) (Run, bool) {
	for _, r := range a.runs {
		if r.ID == id {
			return r, true
		}
	}
	return Run{}, false
}

func (a *App) runByTerminal(address string) (Run, bool) {
	for _, r := range a.runs {
		if r.Terminal == address {
			return r, true
		}
	}
	return Run{}, false
}

func (a *App) refreshMachines() {
	machines := []Machine{{
		Name:  "local",
		Local: true,
		State: "disconnected",
	}}
	// The desktop GUI talks to its embedded local host even when the
	// hc connection is down, so "local" is up whenever the local host
	// is known (endpoint discovered or doc store device), not only
	// when hc is connected.
	if a.conn.Connected() || a.localHostEndpoint != nil || a.localDeviceID() != "" {
		machines[0].State = "connected"
	}

	seen := map[string]bool{"local": true}
	for _, m := range a.machineInfo {
		state := m.State
		if state == "" {
			state = "unknown"
		}
		why := ""
		if m.Why != nil {
			why = *m.Why
		}
		machines = append(machines, Machine{
			Name:    m.Name,
			Host:    m.Host,
			Version: m.Version,
			State:   state,
			Why:     why,
		})
		seen[m.Name] = true
	}

	var extra []string
	for _, r := range a.runs {
		if r.Host != "" && !seen[r.Host] {
			seen[r.Host] = true
			extra = append(extra, r.Host)
		}
	}
	sort.Strings(extra)
	for _, host := range extra {
		machines = append(machines, Machine{Name: host, State: "unknown"})
	}
	a.machines = machines
}

func (a *App) syncSelection() {
	defer a.persistSelection()

	if a.pendingSelect != "" {
		for i, r := range a.runs {
			if r.ID == a.pendingSelect {
				a.pendingSelect = ""
				a.restoringSelection = false
				a.selectedRun = r.ID
				a.selectedIdx = i
				return
			}
		}
		if a.restoringSelection {
			if len(a.runs) == 0 {
				a.selectedIdx = -1
				return
			}
			a.pendingSelect = ""
			a.restoringSelection = false
		} else {

			a.selectedIdx = -1
			return
		}
	}
	index := -1
	for i, r := range a.runs {
		if r.ID == a.selectedRun {
			index = i
			break
		}
	}
	if index < 0 {
		a.selectedRun = ""
		for i, r := range a.runs {
			if a.runMatchesActiveChat(r) {
				a.selectedRun, index = r.ID, i
				break
			}
		}
	}
	if len(a.runs) == 0 {
		a.selectedRun = ""
	}
	a.selectedIdx = index
}

func (a *App) persistSelection() {
	if a.selectedRun == "" || a.selectedRun == a.savedSelection {
		return
	}
	id := a.selectedRun
	a.savedSelection = id
	queueSettings(func(s *settingsState) { s.SelectedRun = id })
}

func (a *App) selectRun(id string) {
	a.pendingSelect = ""
	a.restoringSelection = false
	a.selectedRun = id
	a.syncSelection()
	delete(a.readKeys, id)
	a.syncOutput()
	a.syncHostPanelsForActive()
}

func (a *App) selected() (Run, bool) {
	for _, r := range a.runs {
		if r.ID == a.selectedRun {
			return r, true
		}
	}
	return Run{}, false
}

func (a *App) cardOpen(id string) bool {
	open := a.openCards[id]
	return open != nil && *open
}

func (a *App) syncOutput() {
	r, ok := a.selected()
	if !ok || a.hc == nil || !a.cardOpen(r.ID) {
		return
	}
	key := fmt.Sprintf("%s|%d|%s", r.Terminal, r.Turn, r.Status)
	if a.readKeys[r.ID] == key {
		return
	}
	a.readKeys[r.ID] = key
	a.readLater(r.Terminal, readLines(r))
}

func (a *App) readLater(address string, lines int) {
	if address == "" {
		return
	}
	if a.reading[address] {
		if cur, ok := a.readAgain[address]; !ok || lines > cur {
			a.readAgain[address] = lines
		}
		return
	}
	if a.hc == nil {
		return
	}
	a.reading[address] = true
	out := a.outputs[address]
	if out == nil {
		out = &TerminalOutput{}
		a.outputs[address] = out
	}
	out.Loading = true

	client := a.hc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		result, err := readTerminal(client, ctx, address, lines)
		a.submit(func() { a.finishRead(address, result, err) })
	}()
}

func (a *App) send(text string) {
	text = strings.TrimSpace(text)
	images := a.draftImages
	attachments := a.draftAttachments
	if text == "" && len(images) == 0 && len(attachments) == 0 {
		return
	}
	c := a.active()
	if c == nil {
		return
	}

	if ChatRoleOf(c.meta) != ChatRoleBot {
		if c.btw.open {
			if len(attachments) > 0 {
				a.notify(i18n.T("No attachments in aside", "旁白不支持附件"), true)
				return
			}
			if q, ok := parseBtwCommand(text); ok {
				text = q
			}
			if text == "" {
				return
			}
			a.clearDraft(c)
			a.sendBtw(c, text)
			return
		}
		if len(attachments) == 0 {
			if q, ok := parseBtwCommand(text); ok {
				if q == "" {
					a.notify(i18n.T("Usage: /btw <question>", "用法：/btw <问题>"), true)
					return
				}
				a.clearDraft(c)
				a.sendBtw(c, q)
				return
			}
		}
		if len(images) == 0 && len(attachments) == 0 && a.handleLocalSlashCommand(c, text) {
			a.clearDraft(c)
			return
		}
	}

	if ready, note := a.composerSendReady(c); !ready {
		if c.sending {

			if !c.busyNotified {
				c.busyNotified = true
				a.notify(note, true)
			}
			return
		}
		a.notify(note, true)
		return
	}
	c.busyNotified = false
	a.clearDraft(c)
	a.restoreStashedDraftAfterSend(c)
	a.chatSessionFor(c).Send(text, images, attachments)
	a.noteSentWhileLinkOpen(c, text)
}

func (a *App) stopActiveChatTurn() {
	if c := a.active(); c != nil {
		a.interruptRemoteChatTurn(c)
	}
}

func (a *App) composerStopReady(chat *chatState) (bool, string) {
	if chat == nil {
		return false, i18n.T("No chat", "无打开对话")
	}
	l := a.remoteChatLinkForHost(chat.meta.HostID)
	if l == nil || l.ChatID() != chat.meta.ID || l.State() != remoteChatOnline {
		return false, i18n.T("Host offline", "主机离线")
	}
	if !l.projected() {
		return false, i18n.T("Syncing…", "同步中…")
	}
	return true, i18n.T("Interrupt", "中断")
}

type launchSpec struct {
	kind      string
	name      string
	cwd       string
	on        string
	task      string
	runID     string
	selectIt  bool
	fromModal bool
}

func directArgv(kind string) []string {
	if kind == "codex" {
		return []string{"codex", "--no-daemon"}
	}
	return []string{kind}
}

func (a *App) finishLaunch(spec launchSpec, c *chatState, err error) {
	a.submit(func() {
		if c != nil {
			c.sending = false
			a.mirrorActive(c)
		} else {
			a.sending = false
		}
		a.notify(runError(spec.kind, err), true)
	})
}

func (a *App) openNewWorker() {
	a.newWorkerOpen = true
	if a.newWorker.Name == "" {
		a.newWorker.Name = "run-" + newRunID()[:8]
	}
	if p, ok := a.selectedProject(); ok {

		if a.newWorker.Cwd == "" {
			a.newWorker.Cwd = p.Path
			a.newWorker.On = formMachine(p.Machine)
		}
		if a.newWorker.On == "" {
			a.newWorker.On = formMachine(p.Machine)
		}
	}
	if a.newWorker.Cwd == "" {
		if r, ok := a.selected(); ok && r.Cwd != "" {
			a.newWorker.Cwd = r.Cwd
		} else {
			a.newWorker.Cwd = a.cwd
		}
	}
	if a.newWorker.On == "" {
		a.newWorker.On = "local"
	}
	a.publishUI()
}

func (a *App) startWorker() {
	f := &a.newWorker
	name := strings.TrimSpace(f.Name)
	task := strings.TrimSpace(f.Task)
	if name == "" || task == "" {
		return
	}
	kind := strings.TrimSpace(f.Kind)
	if kind == "" {
		kind = "pi"
	}
	a.launch(launchSpec{
		kind: kind,
		name: name,
		cwd:  strings.TrimSpace(f.Cwd),

		on:        pathPickerOn(f.On),
		task:      task,
		runID:     newRunID(),
		selectIt:  true,
		fromModal: true,
	})
}

func (a *App) loadMachines() {
	if a.hc == nil || a.loadingMachines {
		return
	}
	a.loadingMachines = true
	client := a.hc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		list, err := client.Machines(ctx)
		a.submit(func() {
			a.loadingMachines = false
			if err != nil {
				return
			}
			a.machineInfo = list
			a.machinesLoaded = true
			a.refreshMachines()
			a.precheckAllTemplates()
		})
	}()
}

func (a *App) notify(text string, isErr bool) {
	a.notices = append(a.notices, notice{text: text, isErr: isErr})
	a.wakeHousekeeping()
}

func (a *App) notifyUndo(text, action string, onAction func()) {
	a.notices = append(a.notices, notice{
		text:     text,
		action:   action,
		onAction: onAction,
		timeout:  6 * time.Second,
	})
	a.wakeHousekeeping()
}

func newRunID() string { return core.NewHexID(8) }

func stripANSI(s string) string {
	return transcript.StripANSI(s)
}
