// Package app is the jijm native-UI shell. It owns no business state: the
// terminal projection is a disposable copy of hc's truth, and background
// goroutines only hand plain data to Window.Update (docs/architecture.md
// 4.1, 10.3).
package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/hc"
	"jijm/internal/i18n"
	"jijm/internal/remote"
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

// TerminalOutput is one terminal.read projection. It is keyed by address,
// not run id, so the screen follows the terminal even when a run takes
// over another address.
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

// projectForm is the create form on the project page. Machine is a legacy
// hc machine's name, "local" for this machine, and HostID is the paired jijm
// host that owns the project. The two identity kinds are exclusive: a host
// is never spelled as a machine name.
type projectForm struct {
	Name    string
	Machine string
	HostID  string
	Path    string
}

type notice struct {
	text     string
	isErr    bool
	action   string
	onAction func()
	timeout  time.Duration
}

// App is the window's state. All fields except win and hc are read and
// written on the UI thread only.
type App struct {
	sshResources sshResourcePanel
	win          *mygo.Window
	frames       *frameLoop
	themeSig     string
	uiRev        *ui.Store[uint64]
	uiCtx        *uiContext
	chatRows     *ui.Signal[[]chatRow]
	// chatListRows is the virtual list's row identity. Process rows stay the
	// same list item while their steps change, so the window can animate new
	// steps in place instead of remounting the whole process block.
	chatListRows *ui.Signal[[]chatListRow]
	diagramRev   *ui.Signal[int]
	chatRowsChat string
	chatRowsRev  int
	binds        uiBindings
	folds        map[string]*foldState
	power        powerState
	resizeTimer  *time.Timer // debounces window size saves
	hcPath       string
	// hcResolveErr explains an empty hcPath: the locations searched and how
	// to set the path in settings. UI thread only.
	hcResolveErr error
	// post is a test seam. Production leaves it nil and uses win.Update.
	post func(func())
	// appVersion, updaterEnabled and async are test seams. Production leaves
	// them nil: mygo.App.Version, mygo.Updater.Enabled and a goroutine.
	appVersion     func() string
	updaterEnabled func() bool
	async          func(func())

	hc     *hc.Client
	cancel context.CancelFunc
	// hcReconnecting is set while reconnectHC swaps the hc client. The
	// streams are already ended, so a shell or terminal must not attach to
	// the client being closed. UI thread only.
	hcReconnecting bool
	// newHC is a test seam for the client startHCClient installs.
	// Production leaves it nil and uses hc.New with a.hcPath.
	newHC func(path string) *hc.Client

	conn          hc.ConnStatus
	state         hc.State
	runs          []Run
	hasWorkingRun atomic.Bool
	chat          []ChatItem
	machines      []Machine
	cwd           string
	homeDir       string

	selectedRun        string
	pendingSelect      string
	pendingReveal      string // a notification click waiting for its run
	restoringSelection bool   // pendingSelect came from the saved settings
	savedSelection     string // the last run id written to disk
	selectedIdx        int
	appViewState
	openCards  map[string]*bool
	toolGroups map[string]bool
	// lastToolFold is the fold the person opened most recently: Escape
	// closes it while it is still open. kind names the row that owns key,
	// so the fold can be described without searching the transcript.
	lastToolFold toolFoldRef
	// holdChatList asks the next chat frame to keep the list's place
	// instead of following its end, as a fold closing under the pointer
	// removes rows above the footer.
	holdChatList   bool
	fileMore       map[string]bool
	sidebarWidth   float32
	workbenchPage  workbenchPage
	peek           workbenchPeekState
	commandPalette commandPaletteState
	// workbenchChatFilter narrows the chat list without touching the rail's
	// own filter; workbenchActivity swaps the list for the Activity inbox.
	workbenchChatFilter     string
	workbenchChatFilterOpen bool
	workbenchActivity       bool
	// activityPendingRead holds chats opened from the Activity inbox whose
	// unread mark is deferred until the inbox closes, so the row the
	// person is looking at does not change state (and jump away) mid-look.
	activityPendingRead map[string]bool
	// sidebarCollapsed hides the sidebar for a full-width conversation; the
	// width it had is kept for the next reveal.
	sidebarCollapsed    bool
	sidebarRestoreWidth float32
	viewSerial          int
	sidebarMemo         sidebarFrameMemo
	// sidebarState is the tree's transient state: folded projects, the
	// filter's keyboard handoff and its arrow-key choice. It is rebuilt
	// each frame, so it lives here rather than in a document.
	sidebarState sidebarViewState

	// deleteDwell is the shortest time a confirmed chat deletion keeps its
	// row on screen. The sidecar closes in the background; the row leaves
	// at the later of that close and this dwell. Tests shorten it.
	deleteDwell time.Duration
	// deleting holds chats whose deletion is confirmed but not yet applied
	// to a.chats. Their rows stay visible and inert until the sidecar has
	// closed and the dwell passed. UI thread only.
	deleting map[string]*chatDeleteState

	// chatSearch is the conversation's find bar (chat_search.go).
	chatSearch     chatSearchState
	chatFileEpoch  int
	chatRefPending *chatRefTarget
	chatRefScroll  *chatRefScroll
	chatRefCache   map[string]chatRefCacheEntry
	chatRefOrder   []string

	// sidebarFilter narrows the chat list, the runs and the project list.
	sidebarFilter     string
	renameDialog      renameDialogState
	schedules         *scheduleDialog
	newBotDialog      newBotDialogState
	botProjectsDialog botProjectsDialogState
	confirmDialog     confirmDialogState

	// chatImageCache holds decoded pictures named by a reply or a tool
	// row, keyed by resolved path (chat_images.go). chatImageOrder is the
	// LRU list (oldest first), chatImageBytes the bytes they account for,
	// and chatImageLoading the paths a background decode is reading.
	// chatImageSem bounds how many of those decodes run at once.
	// chatImageBudget overrides the byte budget in tests; zero uses the
	// default. chatImageGen moves when a chat switch releases the caches,
	// so a decode started before the release cannot install its result.
	// UI thread only.
	chatImageCache   map[string]chatImageEntry
	chatImageOrder   []string
	chatImageBytes   int
	chatImageLoading map[string]bool
	chatImageSem     chan struct{}
	chatImageBudget  int
	chatImageGen     uint64
	chatImageRev     *ui.Store[uint64]

	botAvatars botAvatarStore // decoded per-bot avatar files; UI thread only (bot_avatar_store.go)

	// chatBlobImages caches decoded pictures restored from chat documents,
	// keyed by blob id (images.go). chatBlobImageOrder is the LRU list
	// (oldest first) and chatBlobImageBytes what the entries account for.
	// A blob the store lacks is remembered in chatBlobImageWaiting and one
	// whose bytes cannot decode in chatBlobImageFailed, so a frame draws the
	// icon without rereading either. chatBlobImageChat is the chat the last
	// ask came from and chatBlobImageGen moves when a blob lands or another
	// chat is shown, so a stale "missing" answer cannot install over newer
	// store state. UI thread only.
	chatBlobImages       map[string]chatBlobImageEntry
	chatBlobImageOrder   []string
	chatBlobImageBytes   int
	chatBlobImageLoading map[string]bool
	chatBlobImageWaiting map[string]bool
	chatBlobImageFailed  map[string]bool
	chatBlobImageChat    string
	chatBlobImageGen     uint64

	// outputs is the disposable text projection of terminal.read; the maps
	// only exist on the UI thread. reading guards one request per address.
	outputs  map[string]*TerminalOutput
	reading  map[string]bool
	readKeys map[string]string
	// readAgain holds one follow-up read per address that was requested
	// while another read was in flight. The widest line count wins.
	readAgain map[string]int

	// git is the read-only right column. It follows the selected run and
	// lives on the UI thread only (git_panel.go).
	git     gitPanelState
	liveGit *liveGitState
	// remoteGitWatch is the active remote host's repository watch (UI thread
	// plus its serialized async setup calls; see remotegit_watch.go).
	remoteGitWatch remoteGitWatchState
	// workspace is the chat workspace picker above the composer: its open
	// state, current page and inline branch input/error (chat_workspace.go).
	workspace workspaceMenuState

	// inspector is the right column's tab state, terminal is the Terminal
	// tab's live stream, files is the Files tab's own projection,
	// projectMemory is the Memory tab's read-only projection, github is the
	// GitHub tab's repository snapshot, terminals is the person's own
	// terminals (the sidebar list and its page), and shell is what those
	// terminals share (inspector.go, terminal_panel.go, files_panel.go,
	// project_memory_panel.go, github_panel.go, terminals.go, shell.go).
	inspector    inspectorState
	agentChanges agentChangesState
	chatTerm     chatTerminalDockState
	files        filesPanelState
	diagrams     diagramState
	diagramModal diagramViewState
	// linkWeb is the mobile link sheet's one WebView (mobile_link_sheet.go),
	// made lazily by linkWebFactory at AttachWindow like the diagram pages.
	linkWeb        *mygo.WebView
	linkWebFactory func() (*mygo.WebView, error)
	uiBlocks       uiBlockState
	uiBlockViews   *uiBlockViewState
	projectMemory  projectMemoryPanelState
	// github is the account-level GitHub tab (github_panel.go). It reads
	// local checkouts and gh, so it stays available for remote chats.
	github githubPanelState

	draft               string
	draftImages         []ChatImage // attached to the active chat's composer
	draftImageKeys      []uint64
	draftAttachments    []ChatAttachment // non-image files attached to the composer
	draftAttachmentKeys []uint64
	nextDraftImageKey   uint64
	// clipboardBusy guards the background read of a pasteboard picture, so
	// a held paste key does not start a helper per repeat.
	clipboardBusy bool
	// sending is set while a worker launch owns the composer of the chat
	// that started it (app.go launch).
	sending bool

	// hcWorker is the hc surface the run card's controls use. Production
	// leaves it nil, which means a.hc; tests install a fake
	// (worker_actions.go).
	hcWorker workerAPI
	// worker is the run card's control state (worker_actions.go).
	worker workerState

	stopping bool
	runCtx   context.Context

	newWorker     newWorkerForm
	newWorkerOpen bool

	// pathPicker is the shared directory chooser used by every path field
	// (path_picker.go). It writes back only on confirm.
	pathPicker pathPickerState

	// imagePreview is the click-to-enlarge overlay (image_preview.go). It
	// holds the decoded picture a chat already drew, never a file to read.
	imagePreview imagePreviewState

	// projects is the hc document copy the sidebar row and Settings show. The
	// version is what a save compares against; both live on the UI thread.
	projects        []Project
	projectsVersion uint64
	// projectsBaseline is the list last read from or written to the
	// document. A CAS conflict merges remote, baseline and local so entries
	// another instance added survive.
	projectsBaseline  []Project
	selectedProjectID string
	projectCreating   bool
	projectForm       projectForm
	projectPathEdit   projectPathEditState
	projectsLoading   bool
	projectsLoadAgain bool
	projectsLoaded    bool
	projectSaving     bool
	// projectsEpoch identifies the project document server. A reconnect
	// bumps it so reads and writes still in flight from the old hc client
	// cannot install their state or CAS token.
	projectsEpoch uint64
	// projectSaveSeq identifies the project write or path check holding
	// projectSaving. A reconnect or a migration bumps it, so an old round's
	// callback can neither release the new round's busy flag nor leave its
	// own behind. It mirrors chatsSaveSeq for the project list.
	projectSaveSeq int
	// projectsLoadErrShown dedupes the load-failure toast for one streak.
	projectsLoadErrShown bool

	// botSurface is the project bot page's board, Goals and Memory surfaces'
	// transient state (bot_board_view.go, bot_goals_view.go,
	// bot_memory_view.go). UI thread only.
	botSurface botSurfaceState

	// chats is the tab list. Only the active chat is mirrored into the
	// legacy chat/orch fields above; a background chat keeps its runtime
	// in its chatState. The version is the CAS token for jijm.chats.
	chats         []*chatState
	activeChatID  string
	startupChatID string // the chat New made before the document arrived
	// restoreChatID is the saved active_chat, held until jijm.chats
	// arrives. It is separate from activeChatID because a snapshot can hit
	// first and a fallback must not forget the saved choice.
	restoreChatID string
	// newChatHostPicker is open while the new-session popover asks which
	// host a projectless chat binds to. lastNewChatHostID remembers that
	// choice for the next projectless chat; both live in App memory only.
	newChatHostPicker bool
	lastNewChatHostID string
	// botsPicker is open while the compact desk bar lists the projects' bots:
	// the history rail is out of the window there, and a bot must stay one
	// click away.
	botsPicker bool
	// chatsBaseline is the list last read from or written to the
	// document. A CAS conflict merges remote, baseline and local so a chat
	// another instance added survives.
	chatsBaseline     []Chat
	chatsVersion      uint64
	chatsLoading      bool
	chatsLoadAgain    docLoadMode
	chatsLoadAfter    []func()
	chatsLoaded       bool
	chatsSaving       bool
	chatsDirty        bool
	chatsSaveRetried  bool        // the delayed save retry already ran
	chatsSaveTimer    *time.Timer // pending delayed save retry; stopped on exit
	chatsLoadErrShown bool        // one notice per failure streak
	// chatsLoadSeq and chatsSaveSeq are epochs for the in-flight document
	// read and write. An hc path change bumps both, so an old server's
	// callback can neither clear the new client's busy flags nor install
	// its version and baseline.
	chatsLoadSeq int
	chatsSaveSeq int

	// localDocs is the workspace document service: this shell's read
	// projection cache of the host's documents.
	// Start opens it before hc; a test leaves it nil and injects
	// docsOverride instead.
	localDocs  localDocsAPI
	projection *projectionStore
	outboxBusy map[string]bool
	// localHostEndpoint is this machine's host discovery, read at startup.
	localHostEndpoint *remote.LocalEndpoint
	localMobile       localMobileClient
	// remoteHosts is the client-side manager for paired remote hosts
	// (remotehosts.go). Start creates it after localDocs opens; Stop ends
	// every session before localDocs closes.
	remoteHosts *remoteHostManager
	// projectHost is the project page's connection to a paired host. It
	// is separate from remoteChats because a project form may have no chat.
	projectHost projectHostLink
	// remoteChats holds one live link per paired host (remotechat.go),
	// keyed by host id. A link follows its host's active chat; links whose
	// host has no active chat stay connected.
	remoteChats map[string]*remoteChatLink
	// engineCatalogs is what each host last reported about each engine's
	// models, keyed host id + engine (remotechat.go). A chat opened in this
	// window has no host row yet, so this is what names the model it runs
	// before that host answers for the chat itself.
	engineCatalogs map[string]engineCatalog
	previewTunnels previewTunnelsState
	// localDocsFailed means the private document layer could not open. The
	// app must then not write hc documents: local history would never read
	// those writes back, and the spec keeps hc read-only after migration.
	localDocsFailed bool
	// legacyMigrationRunning is set while one legacy migration attempt is in
	// flight, so a reconnect cannot start a second one. UI thread only.
	legacyMigrationRunning bool
	// legacyDocs is the read-only hc document store the migration reads.
	// Production leaves it nil and uses a.hc; tests install a fake.
	legacyDocs DocStore
	// docsOverride is the document store a test injects instead of hc.
	docsOverride DocStore
	// execOverride is the machine.exec caller a test injects instead of hc,
	// as for validating an edited project path.
	execOverride execCaller

	// historyTried marks the chats whose Claude transcript replay has
	// already been attempted in this process. The notice for a missing
	// transcript is likewise once per chat.
	historyTried map[string]bool

	machineInfo     []hc.MachineView
	machinesLoaded  bool
	loadingMachines bool

	// templates caches one precheck per machine, keyed by machine name
	// with a separate key for this machine (templates_ui.go). The modal
	// names the machine it is showing; both live on the UI thread only.
	templates         map[string]*templateCheckState
	templateModalOpen bool
	templateModalOn   string

	// notified dedupes worker notifications by (address, turn). It is
	// memory only; a restart seeds it from the current state
	// (docs/architecture.md 9.3).
	notified     map[string]bool
	notifySeeded bool

	// cfg is the persisted settings loaded at Start; the settings modal
	// edits it and queues the same patch to disk. UI thread only.
	cfg          settingsState
	motionTuner  motionTunerState
	toast        motionToastState
	settingsOpen bool
	settingsForm settingsFormState
	unread       map[string]bool
	// updateCheck is the feed's update state, mirrored by WatchUpdates and
	// shared by the sidebar hint and Settings → About. updateUnwatch drops the
	// feed subscription on Stop. UI thread only.
	updateCheck   updateCheckState
	updateUnwatch func()
	// archive is the 归档 page's transient state; the chats themselves stay
	// in a.chats and the stamp lives in their metadata.
	archive archiveUIState

	mobile          mobileSettings
	mobilePairing   mobilePairingState
	mobileMode      bool
	mobileUI        mobileUIState
	castClient      mobileCastState
	mobileSketch    mobileSketchState
	mobileDictation mobileDictationState
	// Notification permission, delivery and turn tracking stay UI-owned.
	notifications notificationState
	windowActive  func() bool // fake foreground state in notification tests

	notices []notice
}

// New creates the shell. hcPath may be empty when hc is not installed. The
// shell is the desktop UI only: a separate host owns the documents and
// executes chats.
func New(hcPath string) *App {
	cwd, _ := os.Getwd()
	homeDir, _ := os.UserHomeDir()
	a := &App{
		hcPath:           hcPath,
		state:            hc.EmptyState(),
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

	// One in-memory chat keeps the composer usable before jijm.chats
	// answers; applyLoadedChats replaces or keeps it. It is a placeholder
	// so an untouched one does not survive a document that has chats.
	initial := a.freshChatState(defaultChatTitle(1), "")
	initial.placeholder = true
	a.chats = []*chatState{initial}
	a.activeChatID = initial.meta.ID
	a.startupChatID = initial.meta.ID

	return a
}

// AttachWindow gives the shell the window used to submit background
// results and to make diagram WebViews. Call it before Start.
func (a *App) AttachWindow(w *mygo.Window) {
	a.win = w
	a.frames = newFrameLoop(w.Update)
	w.OnResize(a.noteWindowSize)
	a.attachDiagrams(w)
	a.attachLinkWeb(w)
	// A notification click on a cold start arrives before the window; apply
	// the one it remembered now that the UI thread can take it.
	a.applyPendingReveal()
}

// noteWindowSize saves the window's size after a resize, once the user
// stops dragging. It runs on the UI thread; the write itself happens in
// the background (docs/architecture.md 8.3).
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

// Start connects to hc and begins the 30s terminal.list reconcile. A
// missing hc is reported in the sidebar; it is never started by the GUI
// (docs/architecture.md 13).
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
	// A picture stored by a phone upload or a sync fetch must appear in the
	// frame that is already drawing its placeholder.
	a.installChatBlobImageHook()
	// Client sessions for other hosts start once this process owns the
	// documents; with no paired hosts the manager opens no socket.
	a.startRemoteHosts()
	a.loadProjects()
	a.loadChats()
	a.startHCClient(ctx)
	a.startPower()
	go a.reconcileLoop(ctx)
	go a.pollLoop(ctx)
}

// loadConfig installs the saved settings. A damaged file falls back to
// defaults and reports one notice instead of blocking the start.
func (a *App) loadConfig() {
	cfg, err := readSettings()
	a.applyConfig(cfg, err)
}

func (a *App) applyConfig(cfg settingsState, err error) {
	if err != nil {
		cfg = settingsState{}
		a.notify(i18n.T("Settings file is corrupted; using defaults", "设置文件损坏，已使用默认值"), true)
	}
	a.cfg = cfg
	i18n.Set(i18n.Resolve(cfg.Language))
	a.unread = nil
	if len(cfg.UnreadChats) > 0 {
		a.unread = make(map[string]bool, len(cfg.UnreadChats))
		for id, unread := range cfg.UnreadChats {
			if unread {
				a.unread[id] = true
			}
		}
	}
	// JIJM_HC is an explicit override, then the saved path. With neither,
	// keep the autodetected path (hc.FindPath) that New received.
	switch {
	case strings.TrimSpace(os.Getenv("JIJM_HC")) != "":
		a.hcPath = hc.FindPath()
	case strings.TrimSpace(cfg.HCPath) != "":
		a.hcPath = strings.TrimSpace(cfg.HCPath)
	}
	if a.hcPath == "" {
		_, a.hcResolveErr = hc.Find("")
	} else {
		a.hcResolveErr = nil
	}
	a.restoreSettings(cfg)
}

// startHCClient installs the hc handlers and starts one client. Handlers
// check that they still belong to the current client, so a callback from
// a client replaced by a new hc path cannot overwrite the new state.
func (a *App) startHCClient(ctx context.Context) {
	var client *hc.Client
	if a.newHC != nil {
		client = a.newHC(a.hcPath)
	} else {
		client = hc.New(hc.Options{Path: a.hcPath})
	}
	client.SetHandlers(hc.Handlers{
		// These run on hc connection goroutines: plain data in, and the
		// state is changed on the UI thread by Window.Update.
		OnSnapshot: func(s hc.Snapshot) {
			a.submit(func() {
				if a.hc != client {
					return
				}
				a.applySnapshot(s)
			})
		},
		OnEvent: func(ev hc.Event) {
			a.submit(func() {
				if a.hc != client {
					return
				}
				a.applyEvent(ev)
			})
		},
		OnMissed: func(m hc.Missed) {
			a.submit(func() {
				if a.hc != client {
					return
				}
				a.applyMissedNotifications(m)
			})
		},
		OnStatus: func(st hc.ConnStatus) {
			a.submit(func() {
				if a.hc != client {
					return
				}
				a.conn = st
				if st.Connected() {
					if !a.machinesLoaded {
						a.loadMachines()
					}
					// With local docs open these read the private workspace
					// document, not hc. The one-time hc-document read belongs
					// to the legacy migration, so a connection must not start
					// a second hc document path here.
					a.loadProjects()
					a.loadChats()
					a.maybeMigrateLegacy()
				}
			})
		},
	})
	a.hc = client
	client.Start(ctx)
}

// Stop closes the hc connections and every host link. Workers keep running
// in hc.
func (a *App) Stop() {
	a.stopping = true
	a.stopPower()
	if a.updateUnwatch != nil {
		a.updateUnwatch()
		a.updateUnwatch = nil
	}
	a.detachChatTerminal()
	a.stopScreenCastSession()
	if a.mobileSketch.canvas != nil {
		_ = a.mobileSketch.canvas.Close()
		a.mobileSketch.canvas = nil
	}
	if a.mobileDictation.svc != nil {
		a.mobileDictation.svc.Cancel()
		a.mobileDictation.svc = nil
	}
	a.stopDiagrams()
	a.stopUIBlocks()
	if a.chatsSaveTimer != nil {
		a.chatsSaveTimer.Stop()
		a.chatsSaveTimer = nil
	}
	for _, st := range a.deleting {
		stopChatDeleteTimer(st)
	}
	if a.cancel != nil {
		a.cancel()
	}
	if a.hc != nil {
		a.hc.Close()
	}
	// Every host link holds a connection; close them before the client
	// sessions and the document service they read.
	a.closePreviewTunnels()
	a.stopRemoteChatLinks()
	// Client sessions write documents, so they stop before the service closes.
	a.stopRemoteHosts()
	if a.localDocs != nil {
		_ = a.localDocs.Close()
	}
	flushCtx, flushCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = flushChatEngineStore(flushCtx)
	_ = flushChatContextStore(flushCtx)
	flushCancel()
	a.frames.close()
}

func (a *App) runOnUI(fn func()) {
	if fn == nil {
		return
	}
	if a.post != nil {
		a.post(fn)
		return
	}
	if a.win == nil {
		return
	}
	mygo.RunOnMain(fn)
}

// submit runs fn on the UI thread. The background side only ever holds
// plain data, never *ui.Context or ui.Element (docs/architecture.md 10.3).
func (a *App) submit(fn func()) {
	wrap := fn
	if a.mobileMode && fn != nil {
		wrap = func() {
			fn()
			if !a.stopping {
				a.mobileHousekeepingPass()
			}
		}
	}
	if a.post != nil {
		a.post(wrap)
		return
	}
	if a.frames != nil {
		a.frames.post(wrap)
		return
	}
	win := a.win
	if win == nil {
		return
	}
	win.Update(wrap)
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

// reconcileTick is one periodic reconcile pass. The client that answered is
// captured before the call and checked again on the UI thread: a reconnect
// may have replaced it, and an event may have moved the projection past
// this list while the call was in flight. Either result is stale and must
// not replace the newer state.
func (a *App) reconcileTick(ctx context.Context) {
	client := a.hc
	if client == nil {
		// A headless host may have no hc connection at all. Its document
		// still changes through sync, so the chat metadata reconcile must
		// not depend on terminal.list answering.
		a.submit(func() {
			a.refreshChats()
			a.flushRemoteChatPermissionModes()
		})
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, listTimeout)
	result, err := client.List(callCtx)
	cancel()
	if err != nil {
		// The events stream keeps the UI current; the document list is
		// independent. A mode written by another replica must still reach
		// a live sidecar when hc is unavailable.
		a.submit(func() {
			if a.hc != client {
				return
			}
			a.refreshChats()
			a.flushRemoteChatPermissionModes()
		})
		return
	}
	a.submit(func() {
		if a.hc != client || result.Seq < a.state.Seq {
			return
		}
		// A reconcile list is not a reconnect: it keeps the
		// notification seeds and reloads a document only when its
		// version moved, so another instance's writes show up
		// without re-reading on every tick.
		a.applySnapshot(hc.Snapshot{
			Seq:       result.Seq,
			Terminals: result.Terminals,
		})
		if !a.machinesLoaded {
			a.loadMachines()
		}
		a.refreshProjects()
		a.refreshChats()
		a.flushRemoteChatPermissionModes()
		a.syncPowerAwake()
	})
}

// pollLoop reads the selected worker's screen once a second while it is
// working, so the card follows the run without a manual refresh
// (docs/architecture.md 10.2).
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

func (a *App) applySnapshot(s hc.Snapshot) {
	a.state = hc.StateFrom(s.Seq, s.Terminals)
	a.refresh()
	a.watchNotifications(s.Reconnected)
	a.applyNotificationTarget()
	if s.Reconnected {
		// The connection was lost and came back. Anything the document
		// gained while jijm was disconnected must be read even when its
		// version happens to match the cached one.
		a.loadMachines()
		a.reloadProjects()
		a.reloadChats()
	}
}

func (a *App) applyEvent(ev hc.Event) {
	if ev.Seq <= a.state.Seq {
		return
	}
	a.state = a.state.Apply(ev)
	a.refresh()
	a.watchNotifications(false)
}

// refresh projects the hc state into what the window shows. It runs on
// the UI thread.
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

	// Keep a card's open state with its run id, and drop runs that left.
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
	// A notification click can name a run whose snapshot had not arrived
	// yet; retry it once the run list is current.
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

// runByTerminal finds the run one hc terminal belongs to, so an activity can
// hand its stop to the run's own kill path.
func (a *App) runByTerminal(address string) (Run, bool) {
	for _, r := range a.runs {
		if r.Terminal == address {
			return r, true
		}
	}
	return Run{}, false
}

// refreshMachines merges machine.list with the hosts seen in run
// addresses, so a remote still shows before machine.list answers.
func (a *App) refreshMachines() {
	machines := []Machine{{
		Name:  "local",
		Local: true,
		State: "disconnected",
	}}
	if a.conn.Connected() {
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

// syncSelection keeps the chosen run by ID, not by row index, so a run
// added above does not move the choice. A just-started run is remembered
// until its terminal shows up in the snapshot. A run restored from the
// saved settings is treated the same way, but if the first non-empty
// snapshot does not list it, it is gone and the first run takes over.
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
			// The start call returned before the created event did.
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

// persistSelection writes the chosen run in the background. An empty
// selection keeps the last saved run, so an empty snapshot at startup does
// not forget it.
func (a *App) persistSelection() {
	if a.selectedRun == "" || a.selectedRun == a.savedSelection {
		return
	}
	id := a.selectedRun
	a.savedSelection = id
	queueSettings(func(s *settingsState) { s.SelectedRun = id })
}

// revealRunInChat shows a run where it belongs: the run's own chat becomes
// active and its card opens. A sidebar click used to select the run behind
// an unrelated conversation, where its card was neither visible nor open.
func (a *App) revealRunInChat(id string) {
	r, ok := a.runByID(id)
	if !ok {
		return
	}
	if r.ChatID != "" && a.chatByID(r.ChatID) != nil {
		a.selectChat(r.ChatID)
	}
	open := a.openCards[id]
	if open == nil {
		open = new(bool)
		a.openCards[id] = open
	}
	*open = true
	a.selectRun(id)
}

// selectRun points the chat and the composer at one run and reads its
// screen if its card is open.
func (a *App) selectRun(id string) {
	a.pendingSelect = ""
	a.restoringSelection = false
	a.selectedRun = id
	a.syncSelection()
	delete(a.readKeys, id)
	a.syncOutput()
	a.syncHostPanelsForActive()
}

// selected returns the run the chat is following.
func (a *App) selected() (Run, bool) {
	for _, r := range a.runs {
		if r.ID == a.selectedRun {
			return r, true
		}
	}
	return Run{}, false
}

// cardOpen reports whether a run's card is expanded.
func (a *App) cardOpen(id string) bool {
	open := a.openCards[id]
	return open != nil && *open
}

// syncOutput reads the selected run on a turn/status change while its
// card is open (docs/architecture.md 10.2).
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

// readLines asks for history only once a worker has stopped working: while
// it works a full-screen program is not scrolled, so only the screen is
// trustworthy (docs/architecture.md 5.3).
func readLines(r Run) int {
	if r.Status == "working" || r.Status == "blocked" {
		return 0
	}
	return historyLines
}

// readTerminal is (*hc.Client).Read in production. Tests replace it to
// drive the read state machine without a connection.
var readTerminal = func(client *hc.Client, ctx context.Context, address string, lines int) (hc.ReadResult, error) {
	return client.Read(ctx, address, lines)
}

// readLater reads a terminal in the background and stores the projection
// on the UI thread. One read per address is in flight at a time; a request
// that arrives meanwhile is remembered as a single follow-up, so a done
// state seen while a screen read runs is not lost.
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

// finishRead installs one read's projection and performs the single
// follow-up that was requested while it was in flight.
func (a *App) finishRead(address string, result hc.ReadResult, err error) {
	delete(a.reading, address)
	out := a.outputs[address]
	if out == nil {
		out = &TerminalOutput{}
		a.outputs[address] = out
	}
	out.Loading = false
	out.At = time.Now()
	if err != nil {
		out.Err = err.Error()
	} else {
		out.Err = ""
		out.Text = stripANSI(result.Text)
		out.Complete = result.Complete
		out.How = result.How
		out.Why = ""
		if result.Why != nil {
			out.Why = *result.Why
		}
	}
	if lines, ok := a.readAgain[address]; ok {
		delete(a.readAgain, address)
		a.readLater(address, lines)
	}
}

// send adds the message to the active chat and queues it for that chat's
// orchestrator. A chat whose sidecar has not started yet gets one now, and
// the turn waits in pending until it is ready. A message sent while a turn
// runs becomes the next turn (docs/architecture.md 9.2).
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
	// When /btw is open (A1) or the message starts with /btw, route to the
	// ephemeral side-query session even while the main conversation is busy.
	if ChatRoleOf(c.meta) != ChatRoleBot {
		if c.btw.open {
			if len(attachments) > 0 {
				a.notify(i18n.T("Asides do not support attachments", "旁白不支持附件"), true)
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
					a.notify(i18n.T("Type your aside question after /btw", "请在 /btw 后输入想顺手问的问题"), true)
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
	// The send button and Enter share this one answer, so they cannot
	// disagree about whether a turn can leave.
	if ready, note := a.composerSendReady(c); !ready {
		if c.sending {
			// Say why once instead of swallowing the message silently.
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
	a.chatSessionFor(c).Send(text, images, attachments)
	a.noteSentWhileLinkOpen(c, text)
}

// composerSendReady is the single readiness predicate behind the send
// button and the Enter key. The bound host executes the chat, so a draft
// with text or pictures is all this machine needs to write the row and no
// sidecar is involved (spec 9, 11.2).
func (a *App) composerSendReady(chat *chatState) (bool, string) {
	if chat == nil {
		return false, i18n.T("No open chat", "没有打开的聊天")
	}
	if chat.btw.open {
		if chat.btw.working {
			return false, i18n.T("Aside is still replying", "旁白还在回复中")
		}
		return true, ""
	}
	if chat.sending {
		return false, i18n.T("Previous message is still processing; send again shortly", "上一条消息还在处理，稍后再发送")
	}
	if a.localDocs == nil || a.chatHostID(chat) == "" {
		return false, i18n.T("Wait for the workspace connection, then send", "等待工作区连接后再发送")
	}
	text, images, attachments := chat.draft, chat.images, chat.attachments
	if chat.meta.ID == a.activeChatID {
		text, images, attachments = a.draft, a.draftImages, a.draftAttachments
	}
	if strings.TrimSpace(text) == "" && len(images) == 0 && len(attachments) == 0 {
		return false, i18n.T("Type a message to send", "输入消息后发送")
	}
	if len(attachments) > remote.MaxChatAttachments {
		return false, errAttachmentCount.Error()
	}
	if len(images) > remote.MaxChatImages {
		return false, errImageCount.Error()
	}
	if limit := a.draftImageBudget(chat); totalImageBytes(images) > limit {
		return false, draftImagesFull(limit).Error()
	}
	return true, ""
}

// stopActiveChatTurn asks the host running the active chat to interrupt its
// current turn.
func (a *App) stopActiveChatTurn() {
	if c := a.active(); c != nil {
		a.interruptRemoteChatTurn(c)
	}
}

// composerStopReady says whether the stop control has a live sidecar to
// interrupt. While one is starting there is nothing to cancel, so the
// control is disabled rather than silently doing nothing. A remote chat's
// turn lives on its host: the link must be online and must have delivered
// this chat's projection before the control can promise anything.
func (a *App) composerStopReady(chat *chatState) (bool, string) {
	if chat == nil {
		return false, i18n.T("No open chat", "没有打开的聊天")
	}
	l := a.remoteChatLinkForHost(chat.meta.HostID)
	if l == nil || l.ChatID() != chat.meta.ID || l.State() != remoteChatOnline {
		return false, i18n.T("Host not connected; cannot interrupt", "host 未连接，无法中断")
	}
	if !l.projected() {
		return false, i18n.T("Waiting for host sync; cannot interrupt", "等待 host 同步，无法中断")
	}
	return true, i18n.T("Interrupt the task running on the host", "中断 host 上正在运行的任务")
}

// launchSpec is one worker startup, from the composer or the form.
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

// launch tries the jijm template first, because only a template delivers
// the task as the agent's first message (docs/architecture.md ADR 12).
// Without a template it starts the agent directly, waits for it to be
// ready, then sends the task (the fallback the architecture allows).
func (a *App) launch(spec launchSpec) {
	c := a.active()
	if a.hc == nil || strings.TrimSpace(spec.task) == "" {
		return
	}
	if c != nil && c.sending {
		return
	}
	if c == nil && a.sending {
		return
	}
	client := a.hc
	if c != nil {
		c.sending = true
		a.mirrorActive(c)
	} else {
		a.sending = true
	}
	labels := map[string]string{"jijm.run": spec.runID, "jijm.kind": spec.kind}
	if c != nil {
		labels["jijm.chat"] = c.meta.ID
	}
	if p, ok := a.chatProject(); ok {
		labels["jijm.project"] = p.ID
	}
	base := hc.RunSpec{
		Name:     spec.name,
		Cwd:      spec.cwd,
		On:       spec.on,
		Labels:   labels,
		NoParent: true,
	}
	templateSpec := base
	templateSpec.Argv = []string{"jijm-" + spec.kind, spec.task}
	directSpec := base
	directSpec.Argv = directArgv(spec.kind)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		_, err := client.Run(ctx, templateSpec)
		if err != nil {
			if !isNotFound(err) {
				a.finishLaunch(spec, c, err)
				return
			}
			result, runErr := client.Run(ctx, directSpec)
			if runErr != nil {
				a.finishLaunch(spec, c, runErr)
				return
			}
			if waitErr := waitReady(ctx, client, result.Address); waitErr != nil {
				a.finishLaunch(spec, c, waitErr)
				return
			}
			if _, sendErr := client.Send(ctx, result.Address, spec.task, false); sendErr != nil {
				a.finishLaunch(spec, c, sendErr)
				return
			}
		}

		a.submit(func() {
			if c != nil {
				c.sending = false
				a.mirrorActive(c)
			} else {
				a.sending = false
			}
			if spec.selectIt {
				a.pendingSelect = spec.runID
				a.syncSelection()
			}
			if spec.fromModal {
				a.newWorkerOpen = false
				a.newWorker.Task = ""
				a.newWorker.Name = ""
			}
		})
	}()
}

// directArgv is the command for starting an agent without its template.
// codex must keep --no-daemon, exactly like the built-in template, or its
// commands run outside hc's terminal.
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

// waitReady waits until a directly started agent can take a message:
// reported status must have left working, or a program that never reports
// gets a few seconds to draw its first screen.
func waitReady(ctx context.Context, client *hc.Client, address string) error {
	started := time.Now()
	for {
		if term, err := client.Get(ctx, address); err == nil {
			if term.Reported {
				if term.Status == nil || term.Status.State != "working" {
					return nil
				}
			} else if time.Since(started) > 6*time.Second {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func isNotFound(err error) bool {
	var rpc *hc.RPCError
	return errors.As(err, &rpc) && strings.Contains(rpc.Message, "not_found")
}

// openNewWorker opens the create form with the current run's directory.
// The host always names a machine, "local" for this one, so the form can
// show a Select and the path picker knows which filesystem it lists.
func (a *App) openNewWorker() {
	a.newWorkerOpen = true
	if a.newWorker.Name == "" {
		a.newWorker.Name = "run-" + newRunID()[:8]
	}
	if p, ok := a.selectedProject(); ok {
		// A path taken from the project also takes its machine; otherwise
		// the picker would list the path on the wrong host.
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
}

// startWorker starts a worker from the form.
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
		// The Select says "local"; hc means this machine by "".
		on:        pathPickerOn(f.On),
		task:      task,
		runID:     newRunID(),
		selectIt:  true,
		fromModal: true,
	})
}

// loadMachines asks the core for its remotes. A failure keeps the sidebar
// projection derived from run addresses.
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

// runError names the missing template, which is the one setup a person
// must do by hand (docs/architecture.md 4.5).
func runError(kind string, err error) string {
	var rpc *hc.RPCError
	if errors.As(err, &rpc) && strings.Contains(rpc.Message, "not_found") {
		return i18n.T("Missing template jijm-", "缺少模板 jijm-") + kind + i18n.T(" (~/.config/herdr-core/templates)", "（~/.config/herdr-core/templates）")
	}
	return i18n.T("Startup failed: ", "启动失败：") + err.Error()
}

func (a *App) notify(text string, isErr bool) {
	a.notices = append(a.notices, notice{text: text, isErr: isErr})
}

// notifyUndo queues a non-blocking toast with an immediate undo action.
func (a *App) notifyUndo(text, action string, onAction func()) {
	a.notices = append(a.notices, notice{
		text:     text,
		action:   action,
		onAction: onAction,
		timeout:  6 * time.Second,
	})
}

// newRunID is 16 lowercase hex (docs/architecture.md 7.4). It is a label
// value, never a secret.
func newRunID() string { return core.NewHexID(8) }

// stripANSI drops escape sequences so terminal text shows as text. v1
// does not need colors (docs/architecture.md 10.1); parsing it minimally
// keeps control bytes out of the view.
func stripANSI(s string) string {
	return transcript.StripANSI(s)
}

func (a *App) connConnecting() bool {
	return a.conn.RPC == hc.Connecting || a.conn.Events == hc.Connecting
}

// connHint is the connection's meaning for the plug's tooltip and toast.
func (a *App) connHint() (label, hint string) {
	if a.conn.Connected() {
		return "hc", ""
	}
	if errors.Is(a.conn.Err, hc.ErrHCPath) {
		if a.hcResolveErr != nil {
			return "hc", a.hcResolveErr.Error()
		}
		return "hc", i18n.T("hc is not installed; install herdr-core and restart jijm", "未安装 hc；安装 herdr-core 后重启 jijm")
	}
	if a.conn.Err != nil {
		return "hc", a.conn.Err.Error()
	}
	return "hc", i18n.T("Run hc server start in a terminal", "在终端运行 hc server start")
}
