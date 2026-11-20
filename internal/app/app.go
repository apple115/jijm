// Package app is the jijm native-UI shell. It owns no business state: the
// terminal projection is a disposable copy of hc's truth, and background
// goroutines only hand plain data to Window.Update (docs/architecture.md
// 4.1, 10.3).
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
	"jijm/internal/transcript"
	"jijm/internal/workflow"
)

const (
	defaultSidebarWidth = 200
	reconcileEvery      = 30 * time.Second
	pollEvery           = time.Second
	listTimeout         = 5 * time.Second
	readTimeout         = 10 * time.Second
	sendTimeout         = 20 * time.Second
	historyLines        = 200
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

// Machine is one sidebar row: the local core or a remote core.
type Machine struct {
	Name    string
	Host    string
	Version string
	State   string // connected / connecting / needs_login / unreachable / unknown
	Local   bool
	Why     string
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
	text  string
	isErr bool
}

// ChatKind says what one row of the conversation is.
type ChatKind string

const (
	ChatUser       ChatKind = "user"
	ChatAssistant  ChatKind = "assistant"
	ChatTool       ChatKind = "tool"
	ChatNotice     ChatKind = "notice"
	ChatRun        ChatKind = "run"
	ChatPermission ChatKind = "permission"
)

// ChatItem is one row of the conversation: a person's message, the
// orchestrator's Markdown, a tool activity line, a system notice, or the
// single card that stands for a run (docs/architecture.md 8.4, 10.1).
type ChatItem struct {
	ID string
	// DocID is the row's id in the chat document. It is empty for run cards
	// and transcript-replay rows, which are not persisted.
	DocID string
	Kind  ChatKind
	Text  string
	RunID string // only for ChatRun
	// Time is when the transcript recorded the row. A live row is stamped
	// as it is appended; a replayed one keeps the session's timestamp. It
	// is zero for rows that predate the field or were assembled in memory.
	Time time.Time
	// Subagent marks a row a subagent produced inside a Task/Agent call.
	// The row stays in the chat and its document so replay and the model's
	// record are untouched, but the conversation view folds it away
	// (chat_rows.go) and it never becomes a Bot run's reply.
	Subagent bool

	// Images are the pictures attached to a person's message. They live in
	// memory only: never in settings, the chats document or the transcript.
	// A replayed transcript item carries placeholders with no Data.
	Images []ChatImage

	FileOrigin chatFileOrigin
	Files      []chatFileRef

	ToolName    string // Bash
	ToolDetail  string // the command
	ToolSummary string // shortened tool result
	// ToolInput is the raw tool_use input kept in the chat document so the
	// detail and file refs can be recomputed. It is drawn only in an
	// expanded tool row.
	ToolInput json.RawMessage
	ToolDone  bool
	ToolOK    bool
	// ToolEnd is when the call's result arrived. With Time it gives the
	// fold line's duration; it is zero for a call with no recorded finish.
	ToolEnd time.Time
	// ToolUnknown marks a replayed call whose transcript has no result.
	// It is not running, so the view must not spin forever.
	ToolUnknown bool

	IsErr bool // only for ChatNotice
	// Action is an optional control on a notice row: new-session or
	// open-log (orchestrator.go).
	Action string
	// ExecState is the host-owned execution state of a person's row
	// (M5 item.exec): queued, waiting_blob, running, done, error or
	// interrupted. Empty means the row was never queued. The phone renders
	// it as 排队中/等待附件/运行中/完成/失败/已中断.
	ExecState   string
	ExecAttempt int
	ExecError   string
	// Undelivered marks a person's message the sidecar never accepted. It
	// stays visible and can be sent again.
	Undelivered bool

	// A permission card is the in-chat approval channel. PermissionID is the
	// sidecar request id, PermissionState is pending / allowed / denied /
	// expired, and PermissionNote carries the SDK's prompt or decision reason.
	// The tool name and the full input live in ToolName / ToolDetail so the
	// card can be read before it is approved.
	PermissionID    int
	PermissionState string
	PermissionNote  string
	PermissionError string

	// Questions turns the permission row into an AskUserQuestion card. The
	// draft holds the in-memory selections and free text; Answers is kept
	// once submitted so the settled card shows what was chosen. All three
	// live only in memory.
	Questions       []ChatQuestion
	QuestionDraft   chatQuestionDraft
	QuestionAnswers map[string]string
}

// ChatQuestion is one AskUserQuestion question as the UI renders it.
type ChatQuestion struct {
	Header      string
	Question    string
	MultiSelect bool
	Options     []ChatQuestionOption
}

// ChatQuestionOption is one choice in a ChatQuestion.
type ChatQuestionOption struct {
	Label       string
	Description string
}

// App is the window's state. All fields except win and hc are read and
// written on the UI thread only.
type App struct {
	win         *mygo.Window
	resizeTimer *time.Timer // debounces window size saves
	hcPath      string
	// hcResolveErr explains an empty hcPath: the locations searched and how
	// to set the path in settings. UI thread only.
	hcResolveErr error
	// post is a test seam. Production leaves it nil and uses win.Update.
	post func(func())
	// appVersion, updaterEnabled and openUpdater are test seams. Production
	// leaves them nil: mygo.App.Version, mygo.Updater.Enabled and the native
	// updater window.
	appVersion     func() string
	updaterEnabled func() bool
	openUpdater    func()

	hc     *hc.Client
	cancel context.CancelFunc
	// hcReconnecting is set while reconnectHC swaps the hc client. The
	// streams are already ended, so a shell or terminal must not attach to
	// the client being closed. UI thread only.
	hcReconnecting bool
	// newHC is a test seam for the client startHCClient installs.
	// Production leaves it nil and uses hc.New with a.hcPath.
	newHC func(path string) *hc.Client

	conn     hc.ConnStatus
	state    hc.State
	runs     []Run
	chat     []ChatItem
	machines []Machine
	cwd      string

	selectedRun        string
	pendingSelect      string
	pendingReveal      string // a notification click waiting for its run
	restoringSelection bool   // pendingSelect came from the saved settings
	savedSelection     string // the last run id written to disk
	selectedIdx        int
	machinesList       ui.ListState
	chatList           ui.ListState
	openCards          map[string]*bool
	toolGroups         map[string]bool
	// lastToolFold is the fold the person opened most recently: Escape
	// closes it while it is still open. kind names the row that owns key,
	// so the fold can be described without searching the transcript.
	lastToolFold toolFoldRef
	// holdChatList asks the next chat frame to keep the list's place
	// instead of following its end, as a fold closing under the pointer
	// removes rows above the footer.
	holdChatList bool
	fileMore     map[string]bool
	sidebarWidth float32
	// sidebarAccent is the base theme's accent, recorded by sidebar() before
	// it wraps the pane in sidebarAppearance. That wrapper remaps Accent to a
	// neutral fill for list selection, so status ink drawn inside the sidebar
	// must read this instead of c.Theme().Accent. UI thread only.
	sidebarAccent ui.Color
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
	chatNavigation chatNavigationState
	chatFileEpoch  int

	// sidebarFilter narrows the chat list, the runs and the project list.
	sidebarFilter string
	renameDialog  renameDialogState
	confirmDialog confirmDialogState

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

	botAvatars botAvatarStore // decoded per-bot avatar files; UI thread only (bot_avatar_store.go)
	// botAvatarThemes is the default robot decoded per palette, keyed by the
	// five colors it was built from, so a light→dark switch builds a second
	// source instead of reusing the first (bot_avatar_default.go). UI thread
	// only.
	botAvatarThemes map[string]ui.ImageSource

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

	// botImageCalls keys an image-carrying bot tool call that is reading its
	// files off the UI thread. A duplicate frame for the same chat and
	// request id is ignored instead of creating a second chat or turn.
	// UI thread only.
	botImageCalls map[string]bool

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
	git gitPanelState

	// inspector is the right column's tab state, terminal is the Terminal
	// tab's live stream, files is the Files tab's own projection, browser
	// is the window's WebViews, computer mirrors one window of this Mac,
	// projectMemory is the Memory tab's read-only projection, github is the
	// GitHub tab's repository snapshot, terminals is the person's own
	// terminals (the sidebar list and its page), and shell is what those
	// terminals share (inspector.go, terminal_panel.go, files_panel.go,
	// browser_panel.go, computer_panel.go, project_memory_panel.go,
	// github_panel.go, terminals.go, shell.go).
	inspector         inspectorState
	terminal          terminalPanelState
	terminalWorkspace terminalWorkspaceState
	files             filesPanelState
	browser           browserPanelState
	previewTunnels    previewTunnelsState
	diagrams          diagramState
	diagramModal      diagramViewState
	computer          computerPanelState
	projectMemory     projectMemoryPanelState
	// github is the account-level GitHub tab (github_panel.go). It reads
	// local checkouts and gh, so it stays available for remote chats.
	github githubPanelState
	// mobileComputer is the phone's frame encoder and pending-frame handoff
	// (mobile_computer.go). It shares computer's Manager.
	mobileComputer mobileComputer
	terminals      terminalsState
	shell          shellRuntime
	// runTerminals are the screens this Mac streams to paired clients'
	// run-terminal attachments, keyed by connection and run
	// (mobile_runterm.go).
	runTerminals map[string]*runTerminalHost

	draft       string
	draftImages []ChatImage // attached to the active chat's composer
	// clipboardBusy guards the background read of a pasteboard picture, so
	// a held paste key does not start a helper per repeat.
	clipboardBusy bool
	sending       bool

	// hcWorker is the hc surface the run card's controls use. Production
	// leaves it nil, which means a.hc; tests install a fake
	// (worker_actions.go).
	hcWorker workerAPI
	// worker is the run card's control state (worker_actions.go).
	worker    workerState
	workflows *workflow.Service

	// orch is the Claude Agent SDK session (docs/architecture.md 4.3).
	// A nil orch means the chat cannot send yet: it is starting, failed,
	// or the sidecar exited.
	orch         claudeSession
	orchErr      string
	orchWorking  bool
	orchStarting bool
	orchActing   bool
	orchQueued   int
	sessionID    string
	stopping     bool
	runCtx       context.Context

	// orchLog is the sidecar stderr file shared by every chat
	// (orchestrator.go). Created lazily on the first write.
	orchLog *sidecarLog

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

	// bots caches one BotRuntime per project (bot.go). A runtime is opened
	// lazily on first use, which is also where the engine's crash recovery
	// runs; the zero value is ready to use.
	bots botRuntimeStore
	// botsLive turns on the automatic bot-chat creation during project and
	// chat loads. It is set by Start, so a test App that installs documents
	// directly keeps them exactly as written and only the explicit
	// EnsureProjectBotChat path runs.
	botsLive bool
	// botChatsPending records that a project apply skipped the bot-chat pass
	// because the chat document was still being read (botChatsReady). The
	// chat apply runs that pass once instead, after the list is installed.
	// UI thread only.
	botChatsPending bool
	// botSurface is the project bot page's board, Goals and Memory surfaces'
	// transient state (bot_board_view.go, bot_goals_view.go,
	// bot_memory_view.go). UI thread only.
	botSurface botSurfaceState

	// chats is the tab list. Only the active chat is mirrored into the
	// legacy chat/orch fields above; a background chat keeps its runtime
	// in its chatState. The version is the CAS token for jijm.chats.
	chats         []*chatState
	activeChatID  string
	startupChatID string // only this chat may inherit the legacy session on an empty document
	// restoreChatID is the saved active_chat, held until jijm.chats
	// arrives. It is separate from activeChatID because a snapshot can hit
	// first and a fallback must not forget the saved choice.
	restoreChatID string
	// restoreSessionID is the legacy settings.session_id. It seeds the
	// first chat when the chats document is empty, then is folded into
	// that chat's own session_id.
	restoreSessionID string
	// newChatHostPicker is open while the new-session popover asks which
	// host a projectless chat binds to. lastNewChatHostID remembers that
	// choice for the next projectless chat; both live in App memory only.
	newChatHostPicker bool
	lastNewChatHostID string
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

	// localDocs is the private workspace document service. Start opens it
	// before hc; a test leaves it nil and injects docsOverride instead.
	localDocs *localDocsService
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
	// chatExec is the document-fed host executor (chat_executor.go). It is
	// UI-thread only: document hooks post their scans through submit.
	chatExec chatExecState
	// syncHost holds one sync engine per authenticated phone. Its mutex
	// serializes Handle calls, which the engine does not make safe itself
	// (sync_handler.go).
	syncHost syncHostState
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
	// parkWoken dedupes wait wakes by (address, turn, state). Every
	// snapshot seeds terminals that are already finished or lost, so a
	// wait that ended while jijm was not watching is baseline, not news
	// (docs/companion.md 6.2). Memory only.
	parkWoken map[string]bool

	// cfg is the persisted settings loaded at Start; the settings modal
	// edits it and queues the same patch to disk. UI thread only.
	cfg          settingsState
	settingsOpen bool
	settingsForm settingsFormState
	// updateCheck is the last manual update check. Settings → About runs it;
	// the sidebar keeps only a quiet hint when it finds a release. UI thread
	// only.
	updateCheck updateCheckState
	// archive is the 归档 page's transient state; the chats themselves stay
	// in a.chats and the stamp lives in their metadata.
	archive      archiveUIState
	capabilities capabilityManagerState

	// mobile is the persisted mobile listener (mobile.go). The server is
	// replaced through newMobileServer in tests, and the publish loop is
	// cancelled by closing mobilePublishStop. UI thread only.
	mobile            mobileConfig
	mobileServer      mobileServerAPI
	mobileRelay       mobileRelayAPI
	mobileRelayErr    string
	mobilePairing     mobilePairingState
	mobileLastError   string
	mobilePublishStop chan struct{}
	// mobileRestore is the bounded in-run retry after a launch restore fails
	// to bind (mobile.go). UI thread only.
	mobileRestoreTimer    *time.Timer
	mobileRestoreGen      int
	mobileRestoreAttempts int
	// mobileLoaded records that mobile.json was read, so the headless CLI can
	// inspect or pair before Start without loading it twice.
	mobileLoaded bool
	// mobileHostAddrs is the interface list sampled when the listener last
	// started or a pairing link was built; the status row must not walk the
	// interfaces every frame.
	mobileHostAddrs []string
	// headlessStop ends the serial executor that stands in for the window's
	// UI thread (headless.go). headlessDone closes when that executor exits,
	// and headlessOwnsPost records that StartHeadless installed a.post.
	headlessStop     chan struct{}
	headlessDone     chan struct{}
	headlessOwnsPost bool
	// headlessNotices is the stderr sink a windowless host installs before
	// Start, so notices are not queued for a window that will never drain
	// them (headless.go).
	headlessNotices headlessNoticeSink

	// Notification permission, delivery and turn tracking stay UI-owned.
	notifications notificationState
	windowActive  func() bool // fake foreground state in notification tests

	notices []notice
}

// New creates the shell. hcPath may be empty when hc is not installed.
func New(hcPath string) *App {
	cwd, _ := os.Getwd()
	a := &App{
		hcPath:       hcPath,
		state:        hc.EmptyState(),
		selectedIdx:  -1,
		openCards:    make(map[string]*bool),
		toolGroups:   make(map[string]bool),
		fileMore:     make(map[string]bool),
		sidebarWidth: defaultSidebarWidth,
		// The docked inspector is the launch presentation; the tool rail
		// folds to itself and remembers a person's choice of card.
		inspector:        inspectorState{docked: true, width: gitPanelWidth},
		outputs:          make(map[string]*TerminalOutput),
		reading:          make(map[string]bool),
		readKeys:         make(map[string]string),
		readAgain:        make(map[string]int),
		notified:         make(map[string]bool),
		parkWoken:        make(map[string]bool),
		historyTried:     make(map[string]bool),
		templates:        make(map[string]*templateCheckState),
		newWorker:        newWorkerForm{Kind: "pi"},
		projectForm:      projectForm{Machine: "local"},
		chatImageCache:   make(map[string]chatImageEntry),
		orchLog:          &sidecarLog{},
		chatImageLoading: make(map[string]bool),
		chatExec:         newChatExecState(),
		browser:          browserPanelState{tabs: []*browserTab{{}}},
		cwd:              cwd,
		deleteDwell:      260 * time.Millisecond,
		deleting:         make(map[string]*chatDeleteState),
	}

	a.machinesList.Key = func(i int) any { return a.machines[i].Name }
	a.machinesList.Label = func(i int) string { return a.machines[i].Name }

	a.chatList.Key = func(i int) any { return chatRowKey(a.chat, i) }
	a.chatList.FollowEnd = true
	a.chatList.FollowAnimation = &ui.Smooth

	// One in-memory chat keeps the composer usable before jijm.chats
	// answers; applyLoadedChats replaces or keeps it. It is a placeholder
	// so an untouched one does not survive a document that has chats.
	initial := a.freshChatState(defaultChatTitle(1), "")
	initial.placeholder = true
	a.chats = []*chatState{initial}
	a.activeChatID = initial.meta.ID
	a.startupChatID = initial.meta.ID

	a.git.statusList.Key = func(i int) any {
		if i <= 0 {
			return "all-changes"
		}
		e := a.git.data.Status.Entries[i-1]
		return e.X + e.Y + "\x00" + e.Orig + "\x00" + e.Path
	}
	a.git.statusList.Label = func(i int) string {
		if i <= 0 {
			return "all changes"
		}
		return a.git.data.Status.Entries[i-1].Path
	}
	a.git.logList.Key = func(i int) any { return a.git.data.Log.Commits[i].Hash }
	a.git.logList.Label = func(i int) string { return a.git.data.Log.Commits[i].Subject }

	return a
}

// AttachWindow gives the shell the window used to submit background
// results and to make the Browser tabs' WebViews. Call it before Start.
func (a *App) AttachWindow(w *mygo.Window) {
	a.win = w
	w.OnResize(a.noteWindowSize)
	// A WebView belongs to its window. AttachWindow records how a tab makes
	// one; the tab creates it on its first navigation and only places it in
	// the view afterwards.
	a.attachBrowser(w)
	a.attachDiagrams(w)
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
	if a.hc != nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	a.cancel = cancel
	a.runCtx = ctx

	a.loadConfig()
	a.loadMobileConfig()
	// The workspace document is the metadata source; open and read it
	// before hc starts so the UI has projects and chats without waiting
	// for a connection. A service that fails to open leaves the legacy hc
	// document path in place.
	a.openLocalDocuments()
	// From here on, a project or chat load also makes sure each project has
	// its bot chat and starts the lazy crash recovery for its bot runtime.
	a.botsLive = true
	// A picture stored by a phone upload or a sync fetch must appear in the
	// frame that is already drawing its placeholder.
	a.installChatBlobImageHook()
	// Client sessions for other hosts start once this process owns the
	// documents; with no paired hosts the manager opens no socket.
	a.startRemoteHosts()
	a.loadProjects()
	a.loadChats()
	// A turn typed before Start installed the run context is still pending;
	// start the sidecars that can now deliver it.
	a.startPendingChatOrchestrators()
	a.startHCClient(ctx)
	a.startMobileIfEnabled()
	go a.reconcileLoop(ctx)
	go a.pollLoop(ctx)
}

// loadConfig installs the saved settings. A damaged file falls back to
// defaults and reports one notice instead of blocking the start.
func (a *App) loadConfig() {
	cfg, err := readSettings()
	if err != nil {
		cfg = settingsState{}
		a.notify("设置文件损坏，已使用默认值", true)
	}
	a.cfg = cfg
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
	a.workflows.Close()
	if a.localDocs != nil {
		root, err := workflowDirForDocs(a.localDocs.dir)
		if err != nil {
			a.notify("编排目录不可用："+err.Error(), true)
		} else {
			a.workflows = workflow.Start(ctx, root, client)
		}
	}
	client.Start(ctx)
}

// Stop closes the hc connections and every chat's sidecar. Workers keep
// running in hc.
func (a *App) Stop() {
	a.stopping = true
	// A headless app owns no window, so its executor must stop before the
	// resources its callbacks read are closed. Wait for the callback in
	// flight; queued work is abandoned on shutdown.
	a.stopHeadless()
	// Quitting stops the listener without clearing mobile.json's enabled
	// flag, so the phone reconnects on the next launch.
	a.stopMobile()
	a.stopTerminal()
	a.closeRunTerminals()
	a.stopBrowser()
	a.closePreviewTunnels()
	a.stopDiagrams()
	a.stopComputer()
	a.stopShell()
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
	for _, c := range a.chats {
		if c.orch != nil {
			_ = c.orch.Close()
			c.orch = nil
		}
	}
	a.orch = nil
	if a.orchLog != nil {
		_ = a.orchLog.Close()
	}
	if a.hc != nil {
		a.hc.Close()
	}
	// Closing the RPC transport also releases a writer blocked on hc. Wait
	// for workflow reconciliation before releasing the document-owner lock.
	a.workflows.Close()
	// Every host link holds a connection; close them before the client
	// sessions and the document service they read.
	a.stopRemoteChatLinks()
	// Client sessions write documents, so they stop before the service closes.
	a.stopRemoteHosts()
	if a.localDocs != nil {
		_ = a.localDocs.Close()
	}
}

// submit runs fn on the UI thread. The background side only ever holds
// plain data, never *ui.Context or ui.Element (docs/architecture.md 10.3).
func (a *App) submit(fn func()) {
	if a.post != nil {
		a.post(fn)
		return
	}
	win := a.win
	if win == nil {
		return
	}
	win.Update(fn)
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
	// The 30s reconcile is also the bot's low-frequency timer hook: a project
	// whose follow-up became due (or whose inbox still has crash-recovered
	// events) gets one tick. Reusing this loop avoids a second polling
	// goroutine; event sources trigger their own tick immediately. The check
	// runs before submitting, so an idle app queues no callback.
	if a.botWorkDue(time.Now()) {
		a.submit(func() { a.tickDueProjectBots(ctx) })
	}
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
	a.workflows.Wake()
	a.state = hc.StateFrom(s.Seq, s.Terminals)
	// A snapshot is a baseline for parked waits: one that already ended is
	// not replayed, while a live one still wakes on its own event.
	a.seedParkWakes()
	// This snapshot belongs to the current client; terminals left by an
	// earlier jijm run may now be adopted from its label row.
	a.terminals.stale = false
	a.refresh()
	a.syncTerminals()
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
	if ev.Type == "finished" || ev.Type == "lost" || ev.Type == "turn" {
		a.workflows.Wake()
	}
	if ev.Seq <= a.state.Seq {
		return
	}
	a.notifyRemoved(ev)
	a.wakeParkedWait(ev)
	a.state = a.state.Apply(ev)
	a.refresh()
	a.watchNotifications(false)
}

// refresh projects the hc state into what the window shows. It runs on
// the UI thread.
func (a *App) refresh() {
	a.runs = runsFrom(a.state)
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
	// Terminal rows follow hc's projection, and a terminal an earlier launch
	// left running is adopted here.
	a.syncTerminals()
	// A notification click can name a run whose snapshot had not arrived
	// yet; retry it once the run list is current.
	a.applyPendingReveal()
}

func (a *App) runByID(id string) (Run, bool) {
	for _, r := range a.runs {
		if r.ID == id {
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
	if text == "" && len(images) == 0 {
		return
	}
	c := a.active()
	if c == nil {
		return
	}
	a.adoptLegacyOrch(c)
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
	a.chatSessionFor(c).Send(text, images)
}

// composerSendReady is the single readiness predicate behind the send
// button and the Enter key. A live sidecar takes the turn at once. A chat
// whose sidecar is down can still send while this App has a run context to
// start one, and the note says the send will start it. Without either, no
// control may pretend a turn can leave; the note is the reason to show.
func (a *App) composerSendReady(chat *chatState) (bool, string) {
	if chat == nil {
		return false, "没有打开的聊天"
	}
	if chat.sending {
		return false, "上一条消息还在处理，稍后再发送"
	}
	if a.chatIsRemote(chat) {
		// The bound host executes this chat. A draft with text or pictures
		// is all this machine needs to write the row; no sidecar is
		// involved (spec 9, 11.2).
		text, images := chat.draft, chat.images
		if chat.meta.ID == a.activeChatID {
			text, images = a.draft, a.draftImages
		}
		if strings.TrimSpace(text) == "" && len(images) == 0 {
			return false, "输入消息后发送"
		}
		return true, ""
	}
	if chat.orch != nil || a.orch != nil {
		return true, ""
	}
	if a.stopping {
		return false, "正在退出，无法发送"
	}
	// No sidecar yet: the turn waits in pending. A run context that is not
	// installed yet (the App is still starting) only delays that start;
	// Start kicks every queued chat once it has one.
	return true, "将启动编排器"
}

// composerStopReady says whether the stop control has a live sidecar to
// interrupt. While one is starting there is nothing to cancel, so the
// control is disabled rather than silently doing nothing. A remote chat's
// turn lives on its host: the link must be online and must have delivered
// this chat's projection before the control can promise anything.
func (a *App) composerStopReady(chat *chatState) (bool, string) {
	if chat != nil && a.chatIsRemote(chat) {
		l := a.remoteChatLinkForHost(chat.meta.HostID)
		if l == nil || l.ChatID() != chat.meta.ID || l.State() != remoteChatOnline {
			return false, "host 未连接，无法中断"
		}
		if !l.projected() {
			return false, "等待 host 同步，无法中断"
		}
		return true, "中断 host 上正在运行的任务"
	}
	if chat == nil || (chat.orch == nil && a.orch == nil) {
		return false, "编排器启动中，无法中断"
	}
	if chat.orchActing {
		return false, "正在中断"
	}
	return true, "中断编排器当前任务"
}

// resendUndelivered queues a user row's exact text and images again. It
// reuses the row id, so the existing delivery callbacks clear the
// undelivered mark when the turn finally reaches a sidecar; a second
// failure marks that same row again and leaves it re-sendable.
func (a *App) resendUndelivered(c *chatState, item ChatItem) {
	if c == nil || item.Kind != ChatUser || !item.Undelivered {
		return
	}
	if c.sending || c.flushing {
		if !c.busyNotified {
			c.busyNotified = true
			a.notify("上一条消息还在处理，稍后再发送", true)
		}
		return
	}
	if strings.TrimSpace(item.Text) == "" && len(item.Images) == 0 {
		return
	}
	if c.orch == nil && a.stopping {
		a.notify("正在退出，无法发送", true)
		return
	}
	// A failed send keeps its turn in pending. Replace that copy instead of
	// adding another, so a retry cannot deliver the same message twice.
	kept := c.pending[:0]
	for _, turn := range c.pending {
		if turn.id != item.ID {
			kept = append(kept, turn)
		}
	}
	c.pending = append(kept, pendingTurn{
		text: item.Text, images: item.Images, id: item.ID,
		phone: item.DocID != "" && item.ID == item.DocID,
	})
	a.markPhoneItemQueued(c, item.ID)
	a.deriveChatTitle(c, item.Text)
	if c.orch != nil {
		a.mirrorActive(c)
		a.armTurnWatchdog(c, item.ID)
		a.flushChatPending(c, c.orch, c.generation)
		return
	}
	c.resultErrorShown = false
	c.orchWorking = true
	c.orchErr = ""
	c.sending = true
	a.mirrorActive(c)
	a.startChatOrchestrator(c)
	// startChatOrchestrator bumps the generation; the flush that delivers
	// this turn runs under the new one.
	c.sendingGen = c.generation
	a.armTurnWatchdog(c, item.ID)
}

// sendTurn queues one turn typed on this desktop.
func (a *App) sendTurn(c *chatState, text string, images []ChatImage) {
	a.sendTurnFor(c, text, images, "")
}

// sendTurnFor queues one turn on c. The caller has checked sending and
// readiness; a nil c.orch means the turn waits in pending while the sidecar
// starts. itemID carries the phone's document item id for a queued message.
func (a *App) sendTurnFor(c *chatState, text string, images []ChatImage, itemID string) {
	// A turn makes the chat real, so the legacy migration must no longer
	// keep it out of the workspace document. It also ends an archive: work
	// that moves again must be visible again.
	c.noteUsed()
	a.unarchiveChatForTurn(c)
	if text != "" {
		a.deriveChatTitle(c, text)
	}
	if c.orch == nil {
		id := a.appendUserDocFor(c, text, images, itemID)
		if itemID != "" {
			a.markPhoneItemQueued(c, id)
		}
		c.pending = append(c.pending, pendingTurn{
			text: text, images: images, id: id, phone: itemID != "",
		})
		c.resultErrorShown = false
		c.orchWorking = true
		c.orchErr = ""
		c.sending = true
		a.mirrorActive(c)
		a.startChatOrchestrator(c)
		// startChatOrchestrator bumps the generation; the flush that
		// delivers this turn runs under the new one.
		c.sendingGen = c.generation
		a.armTurnWatchdog(c, id)
		return
	}

	id := a.appendUserDocFor(c, text, images, itemID)
	if itemID != "" {
		a.markPhoneItemQueued(c, id)
	}
	c.resultErrorShown = false
	c.orchWorking = true
	c.orchErr = ""
	c.sending = true
	c.sendingGen = c.generation
	a.armTurnWatchdog(c, id)

	session := c.orch
	gen := c.generation
	// Wait for the latest model control to reach the sidecar before this
	// turn: the sidecar orders the turn behind that control's
	// acknowledgement, and the turn write must not overtake its command.
	modelWrite, effortWrite := c.modelWriteDone, c.effortWriteDone
	a.mirrorActive(c)
	if itemID != "" {
		a.markPhoneItemRunning(c, id)
	}
	go func() {
		if modelWrite != nil {
			<-modelWrite
		}
		if effortWrite != nil {
			<-effortWrite
		}
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		err := session.Turn(ctx, botTurnText(c.meta.Role, text, time.Now()), claudeImages(images)...)
		a.submit(func() {
			// The chat may have been restarted or closed meanwhile; its
			// old sidecar no longer owns these flags. A failed write means
			// the new sidecar must deliver the turn; an accepted one must
			// not be sent twice, so keep the row and say the reply may be
			// gone.
			if c.generation != gen {
				if err != nil {
					a.restorePendingFor(c, gen, []pendingTurn{{
						text: text, images: images, id: id, phone: itemID != "",
					}})
					a.pumpChatExec(c.meta.ID)
					return
				}
				a.clearSendingFor(c, gen)
				a.markDeliveredFor(c, id)
				a.markPhoneItemDone(c, id)
				a.appendOrchErrorFor(c, "消息已送达，但会话已被重启，回复可能丢失", chatActionOpenLog)
				a.mirrorActive(c)
				a.pumpChatExec(c.meta.ID)
				return
			}
			c.sending = false
			c.sendingGen = 0
			if err != nil {
				// The write failed, so the sidecar never accepted this
				// turn. Keep it in pending and mark the row, so the next
				// start or restart delivers the message the person can
				// still see. A rejected stdin also means this sidecar is
				// unusable; drop it so the retry starts a fresh one.
				c.orchWorking = false
				c.pending = append(c.pending, pendingTurn{
					text: text, images: images, id: id, phone: itemID != "",
				})
				a.markUndeliveredFor(c, id)
				a.markPhoneItemFailed(c, id, err)
				a.appendOrchErrorFor(c, "发送失败（消息未送达，可重发）："+err.Error(), chatActionOpenLog)
				if c.orch == session {
					c.generation++
					c.orch = nil
					c.orchActing = false
					c.orchQueued = 0
					go func() { _ = session.Close() }()
				}
				a.mirrorActive(c)
				a.notify("发送失败："+err.Error(), true)
				a.startChatOrchestrator(c)
				a.pumpChatExec(c.meta.ID)
				return
			}
			c.meta.Updated = time.Now().UnixMilli()
			a.markPhoneItemDone(c, id)
			a.alignChatProject(c)
			a.mirrorActive(c)
			a.pumpChatExec(c.meta.ID)
		})
	}()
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
		return "缺少模板 jijm-" + kind + "（~/.config/herdr-core/templates）"
	}
	return "启动失败：" + err.Error()
}

func (a *App) notify(text string, isErr bool) {
	// A headless host has no window to drain the toast queue: write the
	// notice to its log instead of letting an unread queue grow.
	if a.headlessNotices.write(text, isErr) {
		return
	}
	a.notices = append(a.notices, notice{text: text, isErr: isErr})
}

// newRunID is 16 lowercase hex (docs/architecture.md 7.4). It is a label
// value, never a secret.
func newRunID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%016x", uint64(time.Now().UnixNano()))
	}
	return hex.EncodeToString(b[:])
}

// stripANSI drops escape sequences so terminal text shows as text. v1
// does not need colors (docs/architecture.md 10.1); parsing it minimally
// keeps control bytes out of the view.
func stripANSI(s string) string {
	return transcript.StripANSI(s)
}
