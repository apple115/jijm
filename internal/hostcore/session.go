package hostcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/fileutil"
	"jijm/internal/model"
)

type SessionConfig struct {
	Docs          core.DocService
	Context       context.Context
	Post          func(func())
	Notice        func(string, bool)
	BlobWanted    func(string, []string)
	Changed       func()
	ClaudePath    string
	Model         string
	Cwd           string
	Settings      string
	BotPrompt     func(core.Chat) (string, string)
	BotTool       func(context.Context, string, string, json.RawMessage) (any, error)
	ChatTurnEnded func(meta core.Chat, turnID, state, sourceBotID string)
	TurnCompleted func(meta core.Chat, turnID, state, lastText string, idle bool)
	// SuggestTitle generates a chat's one stable sidebar title at the end
	// of its first turn. Nil disables automatic title generation.
	SuggestTitle func(ctx context.Context, input core.ChatTitleInput) (title string, changed bool, err error)
	ChatArchived func(chatID string)
	// WatchPaths starts recursive filesystem watches for workspace
	// monitors. Nil disables workspace watching.
	WatchPaths func(roots []string, send func([]string, bool, error)) (func(), error)
	// SSHLogs is the SSH log bridge port. Nil disables SSH log resources.
	SSHLogs SSHLogsPort
	// Engine opens chat engine sessions and reports their catalogs.
	// Nil falls back to the startRuntimeSession seam (tests).
	Engine EnginePort
	// Runs is the host's terminal snapshot. It lets the host's own half of
	// the activity chip (hc workers) travel with the engine's half to
	// remote clients; a host without it serves engine activities only.
	Runs func() []core.Run
}

type chatSession = core.Turn

type runtimeSession struct {
	meta        core.Chat
	items       []core.ChatItem
	streamItems []core.ChatItem
	rev         uint64
	// observedRepo/observedWorktree is the checkout the agent most
	// recently wrote in (see workspace_observed.go); observedRev bumps
	// on every change and observedScanRev indexes the last tool scan.
	observedRepo     string
	observedWorktree string
	observedRev      uint64
	observedScanRev  uint64
	summaryOK        bool
	preview          string
	assistantTurns   int
	lastExecError    string
	execRunning      bool
	docIDs           map[string]string
	// toolDocIDs maps a live engine tool-call id to its persisted document
	// item id. loadItems replaces runtime item IDs with "doc:<id>", so
	// completion and change attribution must follow the stable DocID.
	toolDocIDs      map[string]string
	commands        []model.EngineCommand
	models          []model.EngineModel
	loaded          bool
	cmdLoaded       bool
	modelsOK        bool
	modelProbe      *model.EngineID
	cmdRev          uint64
	cmdErr          string
	cmdStart        time.Time
	cmdBusy         bool
	cmdRefreshing   bool
	modelsErr       string
	modelName       string
	dirty           bool
	started         bool
	ready           bool
	working         bool
	starting        bool
	sending         bool
	settingsPending bool
	modelPending    bool
	// sessionReset marks a workspace change whose old engine session must not
	// write its native id or turn bookkeeping back into the new workspace.
	// restartIdle clears it once the old engine is closed.
	sessionReset    bool
	gen             int
	loopInitGen     int
	autoTurnSeq     uint64
	orch            chatSession
	turnEngine      model.EngineID
	turn            *runtimeTurn
	pending         []runtimePending
	btw             runtimeBtw
	agentStatus     runtimeAgentStatus
	sshLogs         bool
	sshClose        func()
	sshPending      bool
	botWait         *runtimeBotWait
	completedTurnID string
	replyAttention  *model.ChatReplyAttention
	lastActivity    time.Time
}

// hibernated reports a resting chat with no engine process resident: the
// idle sweep reclaimed it, the engine exited, or this host never started one.
// The row reads quieter for it, and the next turn starts the engine again.
func (c *runtimeSession) hibernated() bool {
	return c != nil && c.orch == nil && !c.starting && core.ChatRoleOf(c.meta) != core.ChatRoleBot
}

// turnRunning is the stop signal clients read: the host is executing this
// chat's own turn right now. It is deliberately the same condition InterruptChat
// accepts, and worker activity never sets it — busy is the one that folds in a
// sidecar still starting, so neither projection may re-derive it.
func (c *runtimeSession) turnRunning() bool {
	return c != nil && c.orch != nil && (c.working || c.sending)
}

// busy reports the chat moving on its own: a turn in flight or a sidecar still
// starting. Queued input is a different question — it is waiting for this to
// clear — so it is added by the caller that asks about it.
func (c *runtimeSession) busy() bool {
	return c != nil && (c.working || c.sending || c.starting)
}

type runtimePending struct {
	text           string
	images         []core.ChatImage
	attachments    []core.ChatAttachment
	id             string
	earlierItemIDs []string
	userInput      bool
	exec           *core.ChatExecTurn
	phone          bool
	bot            *runtimeBotWait
	sourceBotID    string
}

type runtimeTurn struct {
	pending        runtimePending
	exec           *core.ChatExecTurn
	replyAttention *model.ChatReplyAttention
}

type runtimeBotWait struct {
	reply strings.Builder
	sent  bool
	done  chan runtimeBotResult
}

type runtimeBotResult struct {
	result core.BotTurnResult
	err    error
}

type runtimeBtw struct {
	open    bool
	working bool
	err     string
	version uint64
	turns   []runtimeBtwTurn
	orch    chatSession
	gen     int
	seq     int
	timer   *time.Timer
}

type runtimeBtwTurn struct {
	id       string
	question string
	answer   string
	tools    []string
	working  bool
	err      string
}

type commandScopeKey struct {
	projectID string
	engineID  model.EngineID
}

type scopeCommandState struct {
	commands []model.EngineCommand
	loaded   bool
	busy     bool
	err      string
	rev      uint64
	started  time.Time
}

type ChatRuntime struct {
	cfg                SessionConfig
	ctx                context.Context
	cancel             context.CancelFunc
	exec               core.ChatExecState
	chats              map[string]*runtimeSession
	unread             map[string]bool
	engineModels       map[model.EngineID][]model.EngineModel
	scopeCommands      map[commandScopeKey]*scopeCommandState
	started            bool
	stopped            bool
	execIDs            map[string]bool
	loopStore          map[string][]model.ChatActivity
	resumeOverride     map[string]string
	toolCtx            context.Context
	toolCancel         context.CancelFunc
	toolWG             sync.WaitGroup
	completed          map[string]string
	completedMu        sync.Mutex
	monitorMu          sync.Mutex
	monitors           map[string]*workspaceMonitor
	titleSeq           map[string]uint64
	workspaceClaims    []*workspaceToolClaim
	snapshotOnce       sync.Once
	snapshotStoreValue *changeSnapshots
	// docChangeMu guards docChangeBroadcaster: SetDocChangeBroadcaster
	// runs on the composition root's goroutine while DocumentsChanged
	// runs on the host loop.
	docChangeMu          sync.Mutex
	docChangeBroadcaster func(docID string)
}

type runtimeStart struct {
	id   model.EngineID
	opts core.EngineOptions
}

var startRuntimeSession = func(ctx context.Context, start runtimeStart) (chatSession, error) {
	return nil, model.ErrEngineUnsupported
}

// openRuntimeSession prefers the injected engine port and falls back to
// the startRuntimeSession seam tests override.
func (r *ChatRuntime) openRuntimeSession(ctx context.Context, start runtimeStart) (chatSession, error) {
	if r != nil && r.cfg.Engine != nil {
		return r.cfg.Engine.Open(ctx, start.id, start.opts)
	}
	return startRuntimeSession(ctx, start)
}

var (
	runtimeTurnTimeout   = 10 * time.Second
	runtimeBtwIdle       = 15 * time.Minute
	runtimeIdleHibernate = 5 * time.Minute
	runtimeIdleEvery     = 30 * time.Second
)

const (
	runtimeHandoffRunes        = 8000
	runtimeHandoffSummaryRunes = 4000
	handoffOmittedMarker       = "（更早的对话未包含在本次转交中）"
)

func NewChatRuntime(cfg SessionConfig) *ChatRuntime {
	ctx := cfg.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	toolCtx, toolCancel := context.WithCancel(ctx)
	rt := &ChatRuntime{
		cfg:        cfg,
		ctx:        ctx,
		cancel:     cancel,
		chats:      make(map[string]*runtimeSession),
		execIDs:    make(map[string]bool),
		toolCtx:    toolCtx,
		toolCancel: toolCancel,
	}
	rt.unread = loadRuntimeUnreadChats(rt.unreadPath())
	rt.loopStore = loadRuntimeLoops(rt.loopStorePath())
	rt.exec = core.NewChatExecState()
	if cfg.Docs != nil {
		rt.exec.Bind(cfg.Docs, core.ChatExecEffects{
			Chat: func(chatID string) bool { return rt.chat(chatID) != nil },
			Begin: func(chatID string, item core.ChatExecItem, turn *core.ChatExecTurn) {
				rt.beginExecTurn(chatID, item, turn)
			},
			StateWritten: func(chatID, itemID, state string, attempt int, errText string) {
				rt.stateWritten(chatID, itemID, state, attempt, errText)
			},
			Released: func(chatID string) { rt.changed() },
			BlobWanted: func(author string, ids []string) {
				if rt.cfg.BlobWanted != nil {
					rt.cfg.BlobWanted(author, ids)
				}
			},
			Schedule: func(d time.Duration, fn func()) { time.AfterFunc(d, fn) },
			Post:     rt.post,
			Pump:     func(chatID string) { rt.pump(chatID) },
			StoreError: func(err error) {
				rt.notice("保存执行状态失败："+err.Error(), true)
			},
			Now:       time.Now,
			CanExpire: func() bool { return rt.cfg.Docs != nil && !rt.stopped },
		})
	}
	return rt
}

func (r *ChatRuntime) Start() {
	if r == nil || r.started || r.stopped || r.cfg.Docs == nil {
		return
	}
	r.started = true
	go r.idleLoop()
	if candidates, err := r.cfg.Docs.StartupChatExecScan(); err == nil {
		for _, chatID := range candidates {
			r.execIDs[chatID] = true
		}
	} else {
		r.notice("恢复会话执行状态失败："+err.Error(), true)
	}
	for _, meta := range r.cfg.Docs.ChatList() {
		r.chat(meta.ID)
	}
	r.restoreRestartResume()
	r.resumePersistedLoops()
	for chatID := range r.execIDs {
		r.pump(chatID)
	}
}

func (r *ChatRuntime) Stop() {
	if r == nil || r.stopped {
		return
	}
	r.stopped = true
	r.saveRestartResume()
	if r.cancel != nil {
		r.cancel()
	}
	if r.toolCancel != nil {
		r.toolCancel()
	}
	r.stopWorkspaceMonitors()
	for _, c := range r.chats {
		r.stopBtw(c)
		if c.btw.orch != nil {
			_ = c.btw.orch.Close()
			c.btw.orch = nil
		}
		r.closeSSH(c)
		if c.orch != nil {
			_ = c.orch.Close()
			c.orch = nil
		}
	}
}

func (r *ChatRuntime) DocumentsChanged(docID string) {
	if r == nil || r.stopped || r.cfg.Docs == nil {
		return
	}
	docID = strings.TrimSpace(docID)
	// Forward local document changes to the docs.changed broadcaster
	// the composition root installed, in localstore's doc id vocabulary
	// ("workspace" or "chat-<id>"). The empty and chats-document ids
	// below are reload signals, not document ids a client can fetch.
	if docID == "workspace" || strings.HasPrefix(docID, "chat-") {
		r.broadcastDocChanged(docID)
	}
	if docID == "" || docID == core.ChatsDoc {
		metas := r.cfg.Docs.ChatList()
		for _, meta := range metas {
			c := r.chat(meta.ID)
			if c == nil {
				continue
			}
			if c.meta.Updated != meta.Updated || c.meta.Title != meta.Title ||
				c.meta.SessionID != meta.SessionID || c.meta.Model != meta.Model ||
				c.meta.RepoPath != meta.RepoPath || c.meta.WorktreePath != meta.WorktreePath {
				r.syncChatMeta(c, meta)
			}
			c.dirty = true
			c.summaryOK = false
		}
		r.pruneUnreadChats(metas)
		for _, chatID := range r.cfg.Docs.ExecChatIDs() {
			r.execIDs[chatID] = true
		}
		for chatID := range r.execIDs {
			r.pump(chatID)
		}
		r.changed()
		return
	}
	if docID == "workspace" {
		metas := r.cfg.Docs.ChatList()
		var pumpIDs []string
		for _, meta := range metas {
			_, existed := r.chats[meta.ID]
			c := r.chat(meta.ID)
			if c == nil {
				continue
			}
			if !existed {
				pumpIDs = append(pumpIDs, meta.ID)
			} else {
				hostChanged := c.meta.HostID != meta.HostID
				r.syncChatMeta(c, meta)
				if hostChanged {
					pumpIDs = append(pumpIDs, meta.ID)
				}
			}
		}
		r.pruneUnreadChats(metas)
		for _, chatID := range pumpIDs {
			r.execIDs[chatID] = true
			r.pump(chatID)
		}
		r.changed()
		return
	}
	if strings.HasPrefix(docID, "chat-") {
		chatID := strings.TrimPrefix(docID, "chat-")
		if c := r.chat(chatID); c != nil {
			c.dirty = true
			c.summaryOK = false
		}
		r.execIDs[chatID] = true
		r.pump(chatID)
		r.changed()
	}
}

// syncChatMeta installs a document row into a live session. A workspace
// move resets the native engine session so the next turn starts in the new
// directory, while the chat document keeps every message.
func (r *ChatRuntime) syncChatMeta(c *runtimeSession, meta core.Chat) {
	if c == nil {
		return
	}
	modelChanged := c.meta.Model != meta.Model
	workspaceChanged := (c.meta.RepoPath != meta.RepoPath || c.meta.WorktreePath != meta.WorktreePath) &&
		r.workspaceCwdChanged(c.meta, meta)
	c.meta = meta
	if workspaceChanged {
		c.sessionReset = true
		if strings.TrimSpace(c.meta.SessionID) != "" {
			c.meta.SessionID = ""
			if r.cfg.Docs != nil {
				_ = r.cfg.Docs.UpdateChatFields(c.meta)
			}
		}
		r.resetEngineSessions(c)
	}
	if workspaceChanged || modelChanged {
		r.restartIdle(c)
	}
}

// workspaceCwdChanged reports whether two chat rows resolve to different
// engine directories. Filling the repository field with the project root
// itself keeps the same cwd and must not reset a session.
func (r *ChatRuntime) workspaceCwdChanged(old, next core.Chat) bool {
	if r.cfg.Docs != nil && strings.TrimSpace(next.ProjectID) != "" {
		for _, project := range r.cfg.Docs.ProjectList() {
			if project.ID != next.ProjectID {
				continue
			}
			if runtimeProjectLocal(project, r.cfg.Docs.DeviceID()) && strings.TrimSpace(project.Path) != "" {
				p := project
				return core.ChatWorkspaceCwd(&p, old) != core.ChatWorkspaceCwd(&p, next)
			}
			break
		}
	}
	return core.ChatWorkspacePath(old) != core.ChatWorkspacePath(next)
}

// resetEngineSessions forgets the non-Claude native session references for
// one chat after a workspace move. Claude's id lives on the chat row and is
// cleared with it above.
func (r *ChatRuntime) resetEngineSessions(c *runtimeSession) {
	if r == nil || c == nil || c.meta.ID == "" {
		return
	}
	c.agentStatus.ClearLoops()
	r.clearPersistedLoops(c.meta.ID)
	store := loadRuntimeEngineStore(r.settingsPath())
	record, ok := store.Chats[c.meta.ID]
	if !ok || record == nil || len(record.Engines) == 0 {
		return
	}
	changed := false
	for id, ref := range record.Engines {
		if ref.ID == "" && ref.Through == "" && ref.Turns == 0 {
			continue
		}
		ref.ID, ref.Through, ref.Turns = "", "", 0
		record.Engines[id] = ref
		changed = true
	}
	if !changed {
		return
	}
	if err := saveRuntimeEngineStore(r.settingsPath(), store); err != nil {
		r.notice("保存引擎会话失败："+err.Error(), true)
	}
}

func (r *ChatRuntime) BlobStored(blobID string) {
	if r == nil || r.stopped || r.cfg.Docs == nil {
		return
	}
	for _, chatID := range r.cfg.Docs.ChatsReferencingBlob(blobID) {
		r.execIDs[chatID] = true
		r.pump(chatID)
	}
}

func (r *ChatRuntime) ensureSummary(c *runtimeSession) {
	if c == nil || c.summaryOK || r.cfg.Docs == nil {
		return
	}
	if summary, ok := r.cfg.Docs.ChatSummary(c.meta.ID); ok {
		c.preview = summary.Preview
		c.assistantTurns = summary.AssistantTurns
		c.lastExecError = summary.LastExecError
		c.execRunning = summary.ExecRunning
		c.summaryOK = true
	}
}

// SummaryListState returns every chat's compact summary for workspace snapshots
// and bot boards without loading cold chats' full item lists from disk or FTS.
func (r *ChatRuntime) SummaryListState() []ChatListState { return r.listState(false) }

// ListState is the same projection with every chat's items loaded: the full
// form of one chat list, used where a caller needs the rows themselves.
func (r *ChatRuntime) ListState() []ChatListState { return r.listState(true) }

// listState writes the one chat summary both forms share. full only decides
// whether every chat's items are read from disk: every field is filled here,
// once, so no field can exist in one projection and be missing from the other
// — a client reading the snapshot only ever sees this one.
func (r *ChatRuntime) listState(full bool) []ChatListState {
	if r == nil || r.cfg.Docs == nil {
		return nil
	}
	metas := r.cfg.Docs.ChatList()
	out := make([]ChatListState, 0, len(metas))
	for _, meta := range metas {
		c := r.chat(meta.ID)
		if c == nil {
			continue
		}
		c.meta = meta
		state := ChatListState{
			Meta:            meta,
			Working:         c.busy(),
			TurnRunning:     c.turnRunning(),
			Hibernated:      c.hibernated(),
			Unread:          r.unread[meta.ID],
			CompletedTurnID: c.completedTurnID,
			ReplyAttention:  c.replyAttention,
		}
		switch {
		case full:
			r.loadItems(c)
			state.Items = append([]core.ChatItem(nil), c.items...)
			state.PendingApproval = pendingPermission(c.items)
			state.PendingQuestion = pendingQuestion(c.items)
			state.ExecRunning = c.execRunning
		case c.loaded:
			if c.dirty {
				r.loadItems(c)
			}
			state.Preview, state.AssistantTurns, state.LastExecError, state.ExecRunning = core.ChatBoardSummary(c.items)
			state.PendingApproval = pendingPermission(c.items)
			state.PendingQuestion = pendingQuestion(c.items)
			if state.PendingApproval || state.PendingQuestion {
				for _, item := range c.items {
					if item.Kind == core.ChatPermission && item.PermissionState == core.PermissionPending && item.DocID != "" {
						state.Items = append(state.Items, item)
					}
				}
			}
		default:
			r.ensureSummary(c)
			state.Preview, state.AssistantTurns, state.LastExecError = c.preview, c.assistantTurns, c.lastExecError
			state.ExecRunning = c.execRunning
		}
		// The durable exec marker is a running fact even where this host has
		// no live session for the chat, so it joins Working rather than
		// being replaced by the local session's idleness.
		if state.ExecRunning {
			state.Working = true
		}
		out = append(out, state)
	}
	return out
}

func (r *ChatRuntime) WorkChatState(chatID string) (BotToolChatState, bool) {
	if r == nil {
		return BotToolChatState{}, false
	}
	c := r.chat(chatID)
	if c == nil {
		return BotToolChatState{}, false
	}
	r.loadItems(c)
	pendingPerm := pendingPermission(c.items)
	pendingQues := pendingQuestion(c.items)
	state := BotToolChatState{
		Running: c.busy() || len(c.pending) > 0,
		Waiting: pendingPerm || pendingQues,
	}
	if pendingQues {
		state.WaitKind = "question"
	} else if pendingPerm {
		state.WaitKind = "permission"
	}
	return state, true
}

func (r *ChatRuntime) Chat(chatID string) (model.ChatSnapshot, error) {
	snapshot, resolve, err := r.CaptureChat(chatID)
	if resolve != nil {
		resolve(snapshot.Items)
	}
	return snapshot, err
}

func (r *ChatRuntime) CaptureChat(chatID string) (model.ChatSnapshot, func([]model.ChatItem), error) {
	c := r.chat(chatID)
	if c == nil {
		return model.ChatSnapshot{}, nil, model.ErrRemoteUnknownChat
	}
	r.loadItems(c)
	items := c.items
	if len(c.streamItems) > 0 {
		items = make([]core.ChatItem, len(c.items), len(c.items)+len(c.streamItems))
		copy(items, c.items)
		seen := make(map[string]bool, len(items))
		for _, item := range items {
			if item.ID != "" {
				seen[item.ID] = true
			}
		}
		for _, s := range c.streamItems {
			if s.ID != "" && seen[s.ID] {
				continue
			}
			items = core.InsertTurnOrderedItem(items, s)
		}
	}
	r.scanObservedCheckout(c, items)
	origin := func() core.ChatFileOrigin { return r.fileOrigin(c.meta) }
	snapshot, resolve := CaptureChat(c.rev, items, origin)
	snapshot.ObservedRepo, snapshot.ObservedWorktree, snapshot.ObservedRev = c.observedRepo, c.observedWorktree, c.observedRev
	if len(c.pending) > 0 {
		// Direct sends already have a transcript row but do not use the
		// document executor. Project their queue state from the live queue.
		waiting := make(map[string]bool, len(c.pending))
		for _, input := range c.pending {
			if input.userInput {
				waiting[input.id] = true
			}
		}
		for i := range snapshot.Items {
			item := &snapshot.Items[i]
			if waiting[item.ID] && item.ExecState == "" {
				item.ExecState = "queued"
			}
		}
	}
	return snapshot, resolve, nil
}

func (r *ChatRuntime) ChatVersion(chatID string) uint64 {
	c := r.chat(chatID)
	if c == nil {
		return 0
	}
	r.loadItems(c)
	return c.rev
}

func (r *ChatRuntime) ChatImage(chatID, itemID string, index int) (model.ChatImageResult, error) {
	if r == nil || r.cfg.Docs == nil {
		return model.ChatImageResult{}, model.ErrNotReady
	}
	if _, ok := r.cfg.Docs.ChatMeta(chatID); !ok {
		return model.ChatImageResult{}, model.ErrRemoteUnknownChat
	}
	items, err := r.cfg.Docs.LoadChatItems(chatID)
	if err != nil {
		return model.ChatImageResult{}, model.ErrNotReady
	}
	meta, _ := r.cfg.Docs.ChatMeta(chatID)
	request, err := CaptureImage(items, itemID, index, func(core.ChatItem) core.ChatFileOrigin {
		return r.fileOrigin(meta)
	})
	if err != nil {
		return model.ChatImageResult{}, err
	}
	return request.Load(r.cfg.Docs.Blob)
}

func (r *ChatRuntime) ChatFile(chatID, refPath string) (model.ChatFileResult, error) {
	if r == nil || r.cfg.Docs == nil {
		return model.ChatFileResult{}, model.ErrNotReady
	}
	meta, ok := r.cfg.Docs.ChatMeta(chatID)
	if !ok {
		return model.ChatFileResult{}, model.ErrRemoteUnknownChat
	}
	return LoadChatFile(r.fileOrigin(meta), refPath)
}

func (r *ChatRuntime) SubscribeChat(chatID string) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	c.dirty = true
	r.loadItems(c)
	r.discoverOnOpen(c)
	return nil
}

// discoverOnOpen settles what a chat's engine can run as soon as the chat is
// opened, without starting it: Claude reads its settings file, and the other
// engines read their catalog in a throwaway process that never creates a
// session or a turn. That is what lets the composer name a model before the
// first message. A catalog this host already read for the same engine answers
// from memory instead of another process, one failed read keeps its error
// until the picker's retry asks again, and a bot chat is never touched because
// its model comes from the bot's own snapshot.
func (r *ChatRuntime) discoverOnOpen(c *runtimeSession) {
	if c == nil || c.modelsOK || c.modelsErr != "" || c.modelProbe != nil {
		return
	}
	if core.ChatRoleOf(c.meta) != core.ChatRoleUser {
		return
	}
	r.seedEngineModels(c)
	if c.modelsOK {
		return
	}
	_ = r.RefreshChatModels(c.meta.ID)
}

func (r *ChatRuntime) Send(chatID, text, itemID string, uploads []model.ChatImageUpload, attachmentUploads []model.ChatAttachmentUpload) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	text = strings.TrimSpace(text)
	if text == "" && len(uploads) == 0 && len(attachmentUploads) == 0 {
		return nil
	}
	images := make([]core.ChatImage, 0, len(uploads))
	var inline []core.ChatImage
	for _, upload := range uploads {
		if upload.BlobID != "" {
			if !core.ValidBlobID(upload.BlobID) {
				return model.ErrBlobInvalid
			}
			data, err := r.cfg.Docs.Blob(upload.BlobID)
			if err != nil {
				return model.ErrNotReady
			}
			images = append(images, core.ChatImage{
				Name: upload.Name, MediaType: upload.MediaType, Data: data, BlobID: upload.BlobID,
			})
			continue
		}
		inline = append(inline, core.ChatImage{Name: upload.Name, MediaType: upload.MediaType, Data: upload.Data})
		images = append(images, core.ChatImage{Name: upload.Name, MediaType: upload.MediaType, Data: upload.Data})
	}
	attachments := make([]core.ChatAttachment, 0, len(attachmentUploads))
	for _, upload := range attachmentUploads {
		if !core.ValidBlobID(upload.BlobID) {
			return model.ErrBlobInvalid
		}
		if !r.cfg.Docs.HasBlob(upload.BlobID) {
			return model.ErrNotReady
		}
		size, err := r.cfg.Docs.BlobSize(upload.BlobID)
		if err != nil {
			return model.ErrNotReady
		}
		name := strings.TrimSpace(upload.Name)
		if name == "" {
			name = "attachment"
		}
		mediaType := strings.TrimSpace(upload.MediaType)
		if mediaType == "" {
			mediaType = "application/octet-stream"
		}
		attachments = append(attachments, core.ChatAttachment{
			Name: name, MediaType: mediaType, Size: size, BlobID: upload.BlobID, Placeholder: true,
		})
	}
	itemID = strings.TrimSpace(itemID)
	if itemID != "" && r.cfg.Docs != nil {
		state, exists, err := r.cfg.Docs.ChatItemExec(chatID, itemID)
		if err != nil {
			return err
		}
		if !exists {
			return model.ErrNotReady
		}
		if len(inline) > 0 {
			if err := r.cfg.Docs.PutChatBlobs(chatID, inline); err != nil {
				return err
			}
		}
		if state != "" {
			return nil
		}
		r.loadItems(c)
		r.adoptRow(c, itemID)
		if c.sending {
			return model.ErrBusy
		}
		r.setPhoneExec(c, itemID, "queued", 0, "")
		r.clearChatUnread(chatID)
		if c.agentStatus.onNewUserTurn() {
			r.changed()
		}
		r.enqueue(c, runtimePending{text: text, images: images, attachments: attachments, id: itemID, phone: true})
		return nil
	}
	if c.sending && core.ChatRoleOf(c.meta) == core.ChatRoleBot {
		return model.ErrBusy
	}
	id := r.appendUser(c, text, images, attachments)
	if id == "" {
		return model.ErrNotReady
	}
	r.clearChatUnread(chatID)
	r.enqueue(c, runtimePending{text: text, images: images, attachments: attachments, id: id, userInput: true})
	return nil
}

func (r *ChatRuntime) NewChat(projectID string) (string, error) {
	return r.newChat(projectID, "", "")
}

func (r *ChatRuntime) CreateChat(params model.NewChatParams) (string, error) {
	return r.createChat(params.ProjectID, params.ChatID, params.Title, "", params.Settings)
}

func (r *ChatRuntime) OpenScheduledChat(projectID, title, message string, bypass bool) error {
	mode := "auto"
	if bypass {
		mode = "bypassPermissions"
	}
	id, err := r.newChat(projectID, title, mode)
	if err != nil {
		return err
	}
	return r.Send(id, message, "", nil, nil)
}

func (r *ChatRuntime) newChat(projectID, title, mode string) (string, error) {
	return r.createChat(projectID, "", title, mode, nil)
}

func (r *ChatRuntime) createChat(projectID, chatID, title, mode string, settings *model.NewChatSettings) (string, error) {
	if r == nil || r.stopped || r.cfg.Docs == nil {
		return "", model.ErrNotReady
	}
	projectID = strings.TrimSpace(projectID)
	chatID = strings.ToLower(strings.TrimSpace(chatID))
	title = strings.TrimSpace(title)
	if chatID != "" {
		if !core.ValidChatID(chatID) {
			return "", errors.New("invalid chat_id")
		}
		if existing := r.chat(chatID); existing != nil {
			if title != "" {
				existing.meta.Title = title
				r.saveChat(existing)
			}
			return existing.meta.ID, nil
		}
	} else {
		chatID = core.NewChatID()
	}
	now := time.Now()
	if title == "" {
		title = core.DefaultChatTitle(len(r.cfg.Docs.ChatList()) + 1)
	}
	meta := core.Chat{
		ID:        chatID,
		Title:     title,
		Mode:      mode,
		Engine:    core.DefaultChatEngine,
		Effort:    core.DefaultEffort,
		ProjectID: projectID,
		Created:   now.Unix(),
		Updated:   now.UnixMilli(),
		Role:      core.ChatRoleUser,
	}
	// A chat created from a local draft carries the settings chosen before
	// the host had a row for it; otherwise the row's defaults would replace
	// them. Nil fields keep the defaults above.
	if settings != nil {
		if settings.Engine != nil {
			switch value := strings.ToLower(strings.TrimSpace(*settings.Engine)); value {
			case "", "claude":
				meta.Engine = ""
			default:
				meta.Engine = value
			}
		}
		if settings.Model != nil {
			meta.Model = strings.TrimSpace(*settings.Model)
		}
		if settings.Effort != nil {
			meta.Effort = strings.TrimSpace(*settings.Effort)
		}
		if settings.Mode != nil {
			meta.Mode = strings.TrimSpace(*settings.Mode)
		}
	}
	if err := r.cfg.Docs.CreateChatRow(meta); err != nil {
		return "", err
	}
	c := &runtimeSession{meta: meta, docIDs: map[string]string{}, loaded: true, rev: 1}
	r.seedEngineModels(c)
	r.chats[meta.ID] = c
	r.changed()
	return meta.ID, nil
}

func (r *ChatRuntime) ChatSettings(chatID string) (model.ChatSettings, error) {
	c := r.chat(chatID)
	if c == nil {
		return model.ChatSettings{}, model.ErrRemoteUnknownChat
	}
	engineID := runtimeEngine(c.meta)
	mode := core.NormalizePermissionMode(c.meta.Mode)
	efforts := r.runtimeEffortChoices(c)
	settings := model.ChatSettings{
		Engine:         string(engineID),
		EngineName:     engineID.Name(),
		Model:          c.meta.Model,
		ModelName:      r.runtimeModelName(c),
		EffectiveModel: r.runtimeEffectiveModel(c),
		DefaultModel:   r.runtimeCatalogDefaultValue(c),
		ModelsLoaded:   c.modelsOK,
		Models:         []model.ChatSettingsChoice{{Name: "默认"}},
		Effort:         c.meta.Effort,
		EffortName:     runtimeEffortName(c.meta.Effort),
		Efforts:        make([]model.ChatSettingsChoice, 0, len(efforts)),
		Mode:           mode,
		ModeName:       runtimePermissionName(mode),
		Modes:          make([]model.ChatSettingsMode, 0, len(runtimePermissionChoices)),
		ModelError:     c.modelsErr,
		ModelPending:   c.starting || (c.orch == nil && c.sending) || c.modelPending,
	}
	if core.ChatRoleOf(c.meta) == core.ChatRoleUser {
		settings.Engines = make([]model.ChatSettingsChoice, 0, len(runtimeEngineChoices))
		for _, choice := range runtimeEngineChoices {
			settings.Engines = append(settings.Engines, model.ChatSettingsChoice{Value: string(choice), Name: choice.Name()})
		}
	}
	for _, modelName := range c.models {
		name := modelName.DisplayName
		if name == "" {
			name = modelName.Value
		}
		settings.Models = append(settings.Models, model.ChatSettingsChoice{Value: modelName.Value, Name: name})
	}
	for _, choice := range efforts {
		settings.Efforts = append(settings.Efforts, model.ChatSettingsChoice{Value: choice, Name: runtimeEffortName(choice)})
	}
	for _, choice := range runtimePermissionChoices {
		settings.Modes = append(settings.Modes, model.ChatSettingsMode{
			Value: choice, Name: runtimePermissionName(choice), Description: runtimePermissionDescription(choice),
		})
	}
	return settings, nil
}

// RefreshChatModels publishes the result through chat.settings. Concurrent
// opens share the probe, and a failed refresh leaves the last catalog usable.
func (r *ChatRuntime) RefreshChatModels(chatID string) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	id := runtimeEngine(c.meta)
	if c.modelProbe != nil && *c.modelProbe == id {
		return nil
	}
	_, cwd := r.prompt(c.meta)
	c.modelProbe = &id
	if c.modelsErr != "" {
		c.modelsErr = ""
		r.changed()
	}
	go func() {
		ctx, cancel := context.WithTimeout(r.ctx, 20*time.Second)
		defer cancel()
		var models []model.EngineModel
		var err error
		if r.cfg.Engine == nil {
			err = model.ErrEngineUnsupported
		} else {
			models, err = r.cfg.Engine.DiscoverModels(ctx, id, cwd)
		}
		r.post(func() {
			if c.modelProbe != &id {
				return
			}
			c.modelProbe = nil
			if r.stopped || r.chats[chatID] != c || runtimeEngine(c.meta) != id {
				return
			}
			if err != nil {
				c.modelsErr = err.Error()
				r.changed()
				return
			}
			r.setModels(c, models)
		})
	}()
	return nil
}

func (r *ChatRuntime) setModels(c *runtimeSession, models []model.EngineModel) {
	c.models = append([]model.EngineModel(nil), models...)
	c.modelsOK = true
	c.modelsErr = ""
	id := runtimeEngine(c.meta)
	if len(models) > 0 {
		if r.engineModels == nil {
			r.engineModels = make(map[model.EngineID][]model.EngineModel)
		}
		r.engineModels[id] = c.models
	} else {
		delete(r.engineModels, id)
	}
	r.changed()
}

func (r *ChatRuntime) SetChatModel(chatID, value string) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	value = strings.TrimSpace(value)
	if r.runtimeCatalogEngine(c.meta) {
		if choices := core.EngineEffortChoices(c.models, value); choices != nil && !slices.Contains(choices, c.meta.Effort) {
			c.meta.Effort = ""
		}
	}
	c.meta.Model = value
	if c.busy() {
		c.modelPending = true
	}
	r.saveChat(c)
	r.restartIdle(c)
	return nil
}

func (r *ChatRuntime) SetChatEffort(chatID, value string) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	if !slices.Contains(r.runtimeEffortChoices(c), value) {
		return model.ErrUnsupported
	}
	c.meta.Effort = strings.TrimSpace(value)
	r.saveChat(c)
	r.restartIdle(c)
	return nil
}

func (r *ChatRuntime) runtimeEffortChoices(c *runtimeSession) []string {
	if !r.runtimeCatalogEngine(c.meta) {
		return core.EffortChoices
	}
	modelName := c.meta.Model
	if modelName == "" {
		modelName = c.modelName
	}
	if choices := core.EngineEffortChoices(c.models, modelName); choices != nil {
		return choices
	}
	return []string{""}
}

func (r *ChatRuntime) SetChatPermission(chatID, value string) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	if !validRuntimePermission(value) {
		return model.ErrUnsupported
	}
	c.meta.Mode = value
	r.saveChat(c)
	r.restartIdle(c)
	return nil
}

func (r *ChatRuntime) SetChatEngine(chatID, value string) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	id := model.EngineID(strings.ToLower(strings.TrimSpace(value)))
	switch id {
	case "", model.Claude, model.Agy, model.Codex, model.Pi:
	default:
		return model.ErrUnsupported
	}
	if id == "" {
		id = model.Claude
	}
	if core.ChatRoleOf(c.meta) != core.ChatRoleUser {
		return model.ErrUnsupported
	}
	current := runtimeEngine(c.meta)
	if current == id {
		return nil
	}
	store := loadRuntimeEngineStore(r.settingsPath())
	record := store.record(chatID)
	ref := record.Engines[string(current)]
	if current == model.Claude {
		ref.ID = c.meta.SessionID
	}
	if ref.Turns > 0 || current == model.Claude {
		ref.Through = lastAssistantRowID(c.items)
	}
	ref.Model = c.meta.Model
	record.Engines[string(current)] = ref
	record.CarryOff = false
	if err := saveRuntimeEngineStore(r.settingsPath(), store); err != nil {
		return err
	}
	if current == model.Claude && id != model.Claude {
		c.agentStatus.ClearLoops()
		r.clearPersistedLoops(chatID)
	}
	if id == model.Claude {
		c.meta.Engine = ""
	} else {
		c.meta.Engine = string(id)
	}
	next := record.Engines[string(id)]
	c.meta.Model = next.Model
	c.modelName = ""
	c.modelPending = false
	c.models = nil
	c.modelProbe = nil
	c.modelsOK = false
	c.modelsErr = ""
	c.commands = nil
	c.cmdLoaded = false
	c.cmdBusy = false
	c.cmdErr = ""
	r.seedEngineModels(c)
	r.saveChat(c)
	r.restartIdle(c)
	if !c.modelsOK && !c.busy() {
		_ = r.RefreshChatCommands(chatID)
	}
	return nil
}

func (r *ChatRuntime) seedEngineModels(c *runtimeSession) {
	if r == nil || c == nil || len(r.engineModels) == 0 {
		return
	}
	cached := r.engineModels[runtimeEngine(c.meta)]
	if len(cached) == 0 {
		return
	}
	c.models = append([]model.EngineModel(nil), cached...)
	c.modelsOK = true
	c.modelsErr = ""
}

func (r *ChatRuntime) ResolveApproval(chatID string, permissionID int, allow bool) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrStale
	}
	for i := range c.items {
		item := &c.items[i]
		if item.Kind != core.ChatPermission || item.PermissionID != permissionID || item.PermissionState != core.PermissionPending {
			continue
		}
		if len(item.Questions) > 0 {
			return model.ErrUnsupported
		}
		if c.orch == nil {
			return model.ErrUnsupported
		}
		state := "denied"
		if allow {
			state = "allowed"
		}
		item.PermissionState = state
		r.persistFields(c, item.DocID, map[string]any{"permission_state": state})
		r.persistItems(c)
		if err := c.orch.Decide(permissionID, allow); err != nil {
			item.PermissionState = core.PermissionPending
			item.PermissionError = err.Error()
			r.persistFields(c, item.DocID, map[string]any{
				"permission_state": core.PermissionPending, "permission_error": err.Error(),
			})
			r.persistItems(c)
			r.notice("发送批准失败："+err.Error(), true)
		}
		r.clearChatUnread(chatID)
		r.changed()
		return nil
	}
	return model.ErrStale
}

func (r *ChatRuntime) AnswerQuestion(chatID string, permissionID int, answers map[string]string) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrStale
	}
	for i := range c.items {
		item := &c.items[i]
		if item.Kind != core.ChatPermission || item.PermissionID != permissionID {
			continue
		}
		if len(item.Questions) == 0 {
			return model.ErrUnsupported
		}
		if item.PermissionState != core.PermissionPending {
			return model.ErrStale
		}
		valid, ok := core.NormalizeAnswers(item.Questions, answers)
		if !ok {
			return model.ErrStale
		}
		if c.orch == nil {
			return model.ErrUnsupported
		}
		item.PermissionState = "answered"
		item.QuestionAnswers = valid
		r.persistFields(c, item.DocID, map[string]any{
			"permission_state": "answered", "question_answers": valid,
		})
		r.persistItems(c)
		if err := c.orch.Answer(permissionID, valid); err != nil {
			item.PermissionState = core.PermissionPending
			item.PermissionError = err.Error()
			r.persistFields(c, item.DocID, map[string]any{
				"permission_state": core.PermissionPending, "permission_error": err.Error(),
			})
			r.persistItems(c)
			r.notice("发送回答失败："+err.Error(), true)
		}
		r.clearChatUnread(chatID)
		r.changed()
		return nil
	}
	return model.ErrStale
}

func (r *ChatRuntime) InterruptChat(chatID string) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	if c.orch == nil || (!c.sending && !c.working) {
		return model.ErrNotReady
	}
	orch := c.orch
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), runtimeTurnTimeout)
		defer cancel()
		_ = orch.Interrupt(ctx)
	}()
	return nil
}

func (r *ChatRuntime) RestartChat(chatID string) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	r.restart(c)
	r.flush(c)
	return nil
}

func remoteChatCommandsResult(cmds []model.EngineCommand, loaded bool, errText string, rev uint64) model.ChatCommandsResult {
	commands := withRuntimeBtwCommand(cmds)
	result := model.ChatCommandsResult{
		Commands: make([]model.ChatCommand, 0, len(commands)),
		Loaded:   loaded,
		Error:    errText,
		Revision: rev,
	}
	for _, command := range commands {
		result.Commands = append(result.Commands, model.ChatCommand{
			Name: command.Name, Description: command.Description, ArgumentHint: command.ArgumentHint,
			Aliases: append([]string(nil), command.Aliases...), Builtin: command.Builtin,
		})
	}
	return result
}

func (r *ChatRuntime) commandScope(projectID string, engineID model.EngineID) commandScopeKey {
	return commandScopeKey{projectID: strings.TrimSpace(projectID), engineID: engineID}
}

func (r *ChatRuntime) parseCommandScope(projectID, engineName string) commandScopeKey {
	engineID := model.Claude
	switch model.EngineID(strings.ToLower(strings.TrimSpace(engineName))) {
	case model.Agy:
		engineID = model.Agy
	case model.Codex:
		engineID = model.Codex
	case model.Pi:
		engineID = model.Pi
	}
	return r.commandScope(projectID, engineID)
}

func (r *ChatRuntime) ensureScopeCommands(scope commandScopeKey) *scopeCommandState {
	if r.scopeCommands == nil {
		r.scopeCommands = make(map[commandScopeKey]*scopeCommandState)
	}
	st := r.scopeCommands[scope]
	if st == nil {
		st = &scopeCommandState{}
		r.scopeCommands[scope] = st
	}
	return st
}

func (r *ChatRuntime) recordScopeCommands(projectID string, engineID model.EngineID, cmds []model.EngineCommand) {
	if r == nil {
		return
	}
	scope := r.commandScope(projectID, engineID)
	st := r.ensureScopeCommands(scope)
	st.commands = append([]model.EngineCommand(nil), cmds...)
	st.loaded = true
	st.busy = false
	st.err = ""
	st.rev++
}

func (r *ChatRuntime) recordScopeCommandError(projectID string, engineID model.EngineID, errText string) {
	if r == nil {
		return
	}
	scope := r.commandScope(projectID, engineID)
	st := r.scopeCommands[scope]
	if st == nil {
		return
	}
	st.busy = false
	if !st.loaded {
		st.err = strings.TrimSpace(errText)
		if st.err == "" {
			st.err = "命令加载失败"
		}
		st.rev++
	}
}

func (r *ChatRuntime) finishScopeCommandProbe(scope commandScopeKey, st *scopeCommandState, cmds []model.EngineCommand, errText string) {
	if r == nil || r.stopped || r.scopeCommands[scope] != st {
		return
	}
	st.busy = false
	if errText == "" {
		st.commands = append([]model.EngineCommand(nil), cmds...)
		st.loaded = true
		st.err = ""
	} else if !st.loaded {
		st.err = strings.TrimSpace(errText)
		if st.err == "" {
			st.err = "命令加载失败"
		}
	}
	st.rev++
	r.changed()
}

func (r *ChatRuntime) ChatCommandsSnapshot(chatID string) (model.ChatCommandsResult, error) {
	c := r.chat(chatID)
	if c == nil {
		return model.ChatCommandsResult{}, model.ErrRemoteUnknownChat
	}
	if !c.cmdLoaded && !c.cmdBusy && c.cmdErr == "" {
		if sc := r.scopeCommands[r.commandScope(c.meta.ProjectID, runtimeEngine(c.meta))]; sc != nil && sc.loaded && sc.err == "" {
			c.commands = append([]model.EngineCommand(nil), sc.commands...)
			c.cmdLoaded = true
			c.cmdRev++
		}
	}
	result := remoteChatCommandsResult(c.commands, c.cmdLoaded, c.cmdErr, c.cmdRev)
	if c.cmdErr == "" && !c.cmdLoaded && c.modelsErr != "" {
		result.Error = c.modelsErr
	}
	return result, nil
}

func (r *ChatRuntime) RefreshChatCommands(chatID string) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	if (c.cmdLoaded && c.modelsOK) || (c.cmdBusy && time.Since(c.cmdStart) < 6*time.Second) {
		return nil
	}
	c.cmdBusy = true
	c.cmdRefreshing = false
	c.cmdErr = ""
	c.modelsErr = ""
	c.cmdRev++
	c.cmdStart = time.Now()
	if c.orch == nil {
		r.flush(c)
	} else if refresher, ok := c.orch.(core.CommandRefresher); ok {
		if c.ready {
			r.refreshSessionCommands(c, refresher)
		}
	} else if refresher, ok := c.orch.(core.ModelRefresher); ok && r.runtimeCatalogEngine(c.meta) {
		go refresher.RefreshModels()
	}
	return nil
}

func (r *ChatRuntime) refreshSessionCommands(c *runtimeSession, refresher core.CommandRefresher) {
	if c == nil || refresher == nil || c.cmdRefreshing {
		return
	}
	c.cmdRefreshing = true
	gen := c.gen
	go func() {
		if err := refresher.RefreshCommands(); err != nil {
			r.post(func() {
				if r == nil || r.stopped || c.gen != gen {
					return
				}
				c.cmdBusy = false
				c.cmdRefreshing = false
				c.cmdErr = err.Error()
				c.cmdRev++
				r.recordScopeCommandError(c.meta.ProjectID, runtimeEngine(c.meta), c.cmdErr)
				r.changed()
			})
		}
	}()
}

func (r *ChatRuntime) ProjectCommandsSnapshot(projectID, engineName string) (model.ChatCommandsResult, error) {
	if r == nil || r.stopped || r.cfg.Docs == nil {
		return model.ChatCommandsResult{}, model.ErrNotReady
	}
	scope := r.parseCommandScope(projectID, engineName)
	st := r.scopeCommands[scope]
	if st == nil || !st.loaded {
		for _, c := range r.chats {
			if strings.TrimSpace(c.meta.ProjectID) == scope.projectID && runtimeEngine(c.meta) == scope.engineID && c.cmdLoaded && c.cmdErr == "" {
				r.recordScopeCommands(scope.projectID, scope.engineID, c.commands)
				st = r.scopeCommands[scope]
				break
			}
		}
	}
	if st == nil {
		return remoteChatCommandsResult(nil, false, "", 0), nil
	}
	return remoteChatCommandsResult(st.commands, st.loaded, st.err, st.rev), nil
}

func (r *ChatRuntime) RefreshProjectCommands(projectID, engineName string) error {
	if r == nil || r.stopped || r.cfg.Docs == nil {
		return model.ErrNotReady
	}
	scope := r.parseCommandScope(projectID, engineName)
	st := r.ensureScopeCommands(scope)
	if st.loaded && st.err == "" {
		return nil
	}
	if st.busy && time.Since(st.started) < 8*time.Second {
		return nil
	}
	if scope.engineID != model.Claude {
		var cmds []model.EngineCommand
		for _, c := range r.chats {
			if strings.TrimSpace(c.meta.ProjectID) == scope.projectID && runtimeEngine(c.meta) == scope.engineID && c.cmdLoaded {
				cmds = c.commands
				break
			}
		}
		r.recordScopeCommands(scope.projectID, scope.engineID, cmds)
		r.changed()
		return nil
	}
	for _, c := range r.chats {
		if strings.TrimSpace(c.meta.ProjectID) == scope.projectID && runtimeEngine(c.meta) == scope.engineID && c.orch != nil {
			st.busy = true
			st.err = ""
			st.started = time.Now()
			st.rev++
			return r.RefreshChatCommands(c.meta.ID)
		}
	}
	st.busy = true
	st.err = ""
	st.started = time.Now()
	st.rev++
	_, cwd := r.prompt(core.Chat{ProjectID: scope.projectID})
	go r.probeProjectCommands(scope, st, cwd)
	return nil
}

func (r *ChatRuntime) probeProjectCommands(scope commandScopeKey, st *scopeCommandState, cwd string) {
	probeCtx, cancel := context.WithTimeout(r.ctx, 8*time.Second)
	defer cancel()
	sess, err := r.openRuntimeSession(probeCtx, runtimeStart{
		id: model.Claude,
		opts: core.EngineOptions{
			Cwd:                  cwd,
			PermissionMode:       "auto",
			NoSessionPersistence: true,
			ClaudePath:           r.cfg.ClaudePath,
			Stderr:               io.Discard,
		},
	})
	if err != nil {
		r.post(func() {
			r.finishScopeCommandProbe(scope, st, nil, err.Error())
		})
		return
	}
	defer func() { _ = sess.Close() }()
	if refresher, ok := sess.(core.CommandRefresher); ok {
		if err := refresher.RefreshCommands(); err != nil {
			r.post(func() {
				r.finishScopeCommandProbe(scope, st, nil, err.Error())
			})
			return
		}
	}
	for {
		select {
		case <-probeCtx.Done():
			errText := "命令加载超时"
			if r.ctx.Err() != nil {
				errText = r.ctx.Err().Error()
			}
			r.post(func() {
				r.finishScopeCommandProbe(scope, st, nil, errText)
			})
			return
		case ev, ok := <-sess.Events():
			if !ok {
				r.post(func() {
					r.finishScopeCommandProbe(scope, st, nil, "命令探测已关闭")
				})
				return
			}
			switch ev.Kind {
			case model.Commands:
				cmds := append([]model.EngineCommand(nil), ev.Commands...)
				r.post(func() {
					r.finishScopeCommandProbe(scope, st, cmds, "")
				})
				return
			case model.Error:
				if ev.Scope == "commands" || ev.Scope == "" {
					errText := strings.TrimSpace(ev.Error)
					if errText == "" {
						errText = "命令加载失败"
					}
					r.post(func() {
						r.finishScopeCommandProbe(scope, st, nil, errText)
					})
					return
				}
			}
		}
	}
}

func (r *ChatRuntime) ChatBtwSnapshot(chatID string) (model.ChatBtwState, error) {
	c := r.chat(chatID)
	if c == nil {
		return model.ChatBtwState{}, model.ErrRemoteUnknownChat
	}
	turns := make([]model.ChatBtwTurn, 0, len(c.btw.turns))
	for _, turn := range c.btw.turns {
		turns = append(turns, model.ChatBtwTurn{
			ID: turn.id, Question: turn.question, Answer: turn.answer,
			Tools: append([]string(nil), turn.tools...), Working: turn.working, Error: turn.err,
		})
	}
	return model.ChatBtwState{
		ChatID: chatID, Version: c.btw.version, Open: c.btw.open,
		Working: c.btw.working, Error: c.btw.err, Turns: turns,
	}, nil
}

func (r *ChatRuntime) ChatAgentStatusSnapshot(chatID string) (model.ChatAgentStatus, error) {
	c := r.chat(chatID)
	if c == nil {
		return model.ChatAgentStatus{}, model.ErrRemoteUnknownChat
	}
	now := time.Now()
	c.agentStatus.pruneExpired(now)
	r.persistLoops(c)
	status := c.agentStatus.snapshot(chatID, now)
	if r.cfg.Runs != nil {
		status.Activities = MergeActivities(status.Activities, HostActivities(r.cfg.Runs(), chatID, time.Now()))
	}
	return status, nil
}

func (r *ChatRuntime) SendChatBtw(chatID, text string) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	r.sendBtw(c, text)
	return nil
}

func (r *ChatRuntime) InterruptChatBtw(chatID string) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	if !c.btw.working {
		return nil
	}
	c.btw.working = false
	if n := len(c.btw.turns); n > 0 {
		c.btw.turns[n-1].working = false
	}
	c.btw.version++
	if c.btw.orch != nil {
		ctx, cancel := context.WithTimeout(context.Background(), runtimeTurnTimeout)
		_ = c.btw.orch.Interrupt(ctx)
		cancel()
	}
	r.changed()
	return nil
}

func (r *ChatRuntime) CloseChatBtw(chatID string) error {
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	r.closeBtw(c)
	return nil
}

func (r *ChatRuntime) chat(chatID string) *runtimeSession {
	if r == nil || r.cfg.Docs == nil || r.stopped {
		return nil
	}
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return nil
	}
	if c := r.chats[chatID]; c != nil {
		return c
	}
	meta, ok := r.cfg.Docs.ChatMeta(chatID)
	if !ok {
		return nil
	}
	c := &runtimeSession{meta: meta, docIDs: map[string]string{}, toolDocIDs: map[string]string{}, rev: 1, dirty: true}
	r.seedEngineModels(c)
	r.chats[chatID] = c
	return c
}

func (r *ChatRuntime) loadItems(c *runtimeSession) {
	if c == nil || r.cfg.Docs == nil || (!c.dirty && c.loaded) {
		return
	}
	items, err := r.cfg.Docs.LoadChatItems(c.meta.ID)
	if err != nil {
		c.dirty = false
		return
	}
	c.items = items
	c.docIDs = make(map[string]string, len(items))
	for _, item := range items {
		if item.DocID != "" && item.ID != "" {
			c.docIDs[item.ID] = item.DocID
		}
	}
	c.loaded = true
	c.dirty = false
	c.preview, c.assistantTurns, c.lastExecError, c.execRunning = core.ChatBoardSummary(items)
	c.summaryOK = true
}

func (r *ChatRuntime) pump(chatID string) {
	if r == nil || r.stopped || r.cfg.Docs == nil {
		return
	}
	c := r.chat(chatID)
	if c == nil {
		return
	}
	if c.sending || c.starting {
		return
	}
	r.exec.Pump(chatID)
}

func (r *ChatRuntime) beginExecTurn(chatID string, item core.ChatExecItem, turn *core.ChatExecTurn) {
	c := r.chat(chatID)
	if c == nil {
		r.exec.Settle(chatID, turn, "error", "chat_not_loaded")
		return
	}
	images, attachments, err := r.loadUserBlobs(item.Blobs)
	if err != nil {
		r.exec.Settle(chatID, turn, "error", err.Error())
		return
	}
	r.loadItems(c)
	r.ensureRow(c, item, turn.Attempt)
	text := item.Text
	if override, ok := r.resumeOverride[item.ItemID]; ok {
		delete(r.resumeOverride, item.ItemID)
		if strings.TrimSpace(override) != "" {
			text = override
		}
	}
	r.enqueue(c, runtimePending{text: text, images: images, attachments: attachments, id: item.ItemID, exec: turn, phone: true})
}

func (r *ChatRuntime) loadUserBlobs(blobs []doc.BlobRef) ([]core.ChatImage, []core.ChatAttachment, error) {
	var images []core.ChatImage
	var attachments []core.ChatAttachment
	for _, blob := range blobs {
		if strings.HasPrefix(strings.ToLower(blob.MediaType), "image/") {
			data, err := r.cfg.Docs.Blob(blob.BlobID)
			if err != nil {
				return nil, nil, fmt.Errorf("读取附件失败：%w", err)
			}
			images = append(images, core.ChatImage{Name: blob.Name, MediaType: blob.MediaType, Data: data, BlobID: blob.BlobID})
			continue
		}
		attachments = append(attachments, core.ChatAttachment{
			Name: blob.Name, MediaType: blob.MediaType, Size: blob.Size, BlobID: blob.BlobID, Placeholder: true,
		})
	}
	return images, attachments, nil
}

func (r *ChatRuntime) ensureRow(c *runtimeSession, item core.ChatExecItem, attempt int) {
	for i := range c.items {
		if c.items[i].DocID != item.ItemID && c.items[i].ID != item.ItemID {
			continue
		}
		if c.items[i].DocID == "" {
			c.items[i].DocID = item.ItemID
			c.docIDs[c.items[i].ID] = item.ItemID
		}
		c.items[i].ExecState = "running"
		c.items[i].ExecAttempt = attempt
		c.items[i].ExecError = ""
		c.rev++
		return
	}
	row := core.ChatItem{
		ID: item.ItemID, DocID: item.ItemID, Kind: core.ChatUser, Text: item.Text,
		ExecState: "running", ExecAttempt: attempt,
	}
	if item.CreatedMS != 0 {
		row.Time = time.UnixMilli(item.CreatedMS)
	}
	for _, blob := range item.Blobs {
		if strings.HasPrefix(strings.ToLower(blob.MediaType), "image/") {
			row.Images = append(row.Images, core.ChatImage{
				Name: blob.Name, MediaType: blob.MediaType, Placeholder: true, BlobID: blob.BlobID,
			})
			continue
		}
		row.Attachments = append(row.Attachments, core.ChatAttachment{
			Name: blob.Name, MediaType: blob.MediaType, Size: blob.Size, Placeholder: true, BlobID: blob.BlobID,
		})
	}
	c.items = append(c.items, row)
	c.docIDs[item.ItemID] = item.ItemID
	c.rev++
}

func (r *ChatRuntime) enqueue(c *runtimeSession, pending runtimePending) {
	if c == nil {
		return
	}
	c.pending = append(c.pending, pending)
	if c.sending || c.starting {
		return
	}
	r.flush(c)
}

func (r *ChatRuntime) flush(c *runtimeSession) {
	if r == nil || c == nil || c.sending || c.starting || r.stopped {
		return
	}
	if c.orch == nil {
		r.start(c)
		return
	}
	if !c.ready {
		return
	}
	r.next(c)
}

func (r *ChatRuntime) start(c *runtimeSession) {
	if c == nil || c.starting || c.orch != nil || r.stopped || r.cfg.Docs == nil {
		return
	}
	engineID := runtimeEngine(c.meta)
	if core.ChatRoleOf(c.meta) == core.ChatRoleBot {
		engineID = model.Claude
	}
	options := r.options(c, engineID)
	resume := options.Resume
	c.turnEngine = engineID
	c.gen++
	gen := c.gen
	sshProject, sshChat := c.meta.ProjectID, c.meta.ID
	c.starting = true
	c.modelsErr = ""
	c.lastActivity = time.Now()
	r.changed()
	go func() {
		var session chatSession
		var err error
		var sshConfig string
		var sshClose func()
		if err == nil {
			sshConfig, sshClose = r.sshBridge(sshProject, sshChat, gen)
			options.SSHLogsMCPConfig = sshConfig
			session, err = r.openRuntimeSession(r.ctx, runtimeStart{id: engineID, opts: options})
		}
		if err != nil && session != nil {
			_ = session.Close()
			session = nil
		}
		if r.ctx.Err() != nil {
			if session != nil {
				_ = session.Close()
			}
			if sshClose != nil {
				sshClose()
			}
			return
		}
		if err != nil && sshClose != nil {
			sshClose()
			sshClose = nil
		}
		r.post(func() {
			if r.stopped || c.gen != gen {
				if session != nil {
					_ = session.Close()
				}
				if sshClose != nil {
					sshClose()
				}
				return
			}
			c.starting = false
			if err != nil {
				c.orch = nil
				// A session the engine no longer has restarted the chat under a
				// new id; the start error itself says nothing the person can act
				// on, so it must not become a second, contradictory toast.
				lost := strings.TrimSpace(resume) != "" && core.SessionMissing(err)
				r.activeErr(c, err, resume)
				c.modelsErr = err.Error()
				if c.cmdBusy && !c.cmdLoaded {
					c.cmdBusy = false
					c.cmdErr = err.Error()
					c.cmdRev++
					r.recordScopeCommandError(c.meta.ProjectID, runtimeEngine(c.meta), c.cmdErr)
				}
				if !lost {
					r.notice("Claude 编排器启动失败，可重试："+err.Error(), true)
				}
				r.changed()
				return
			}
			c.orch = session
			c.ready = false
			c.sshClose = sshClose
			c.sshLogs = sshConfig != ""
			r.readEvents(c, session, gen)
			r.changed()
		})
	}()
}

func (r *ChatRuntime) options(c *runtimeSession, engineID model.EngineID) core.EngineOptions {
	prompt, cwd := r.prompt(c.meta)
	modelName := strings.TrimSpace(c.meta.Model)
	effort := strings.TrimSpace(c.meta.Effort)
	if core.ChatRoleOf(c.meta) == core.ChatRoleBot {
		snap := r.botSnapshot(c.meta, cwd)
		if modelName == "" {
			modelName = strings.TrimSpace(snap.Bot.Model)
		}
		if effort == "" {
			effort = strings.TrimSpace(snap.Bot.Effort)
		}
	}
	if modelName == "" && string(engineID) == "claude" {
		modelName = strings.TrimSpace(r.cfg.Model)
	}
	resume, handoff := "", ""
	if string(engineID) == "claude" {
		if core.ChatRoleOf(c.meta) != core.ChatRoleBot {
			resume = strings.TrimSpace(c.meta.SessionID)
		}
	} else {
		store := loadRuntimeEngineStore(r.settingsPath())
		record := store.record(c.meta.ID)
		ref := record.Engines[string(engineID)]
		resume = ref.ID
		if ref.ID == "" || ref.Through != "" || ref.Turns == 0 {
			skip := make([]string, 0, len(c.pending))
			for _, pending := range c.pending {
				skip = append(skip, pending.id)
			}
			handoff = runtimeHandoff(c.items, ref.Through, record.CarryOff, skip...)
		}
	}
	botChat := core.ChatRoleOf(c.meta) == core.ChatRoleBot
	var botContextProvider func() string
	if botChat {
		metaCopy := c.meta
		botContextProvider = func() string {
			fresh, _ := r.prompt(metaCopy)
			return fresh
		}
	}
	return core.EngineOptions{
		Cwd:                cwd,
		Resume:             resume,
		Handoff:            handoff,
		SystemPrompt:       prompt,
		Model:              modelName,
		Effort:             effort,
		PermissionMode:     core.NormalizePermissionMode(c.meta.Mode),
		ChatID:             c.meta.ID,
		BotChat:            botChat,
		BotContextProvider: botContextProvider,
		ClaudePath:         r.cfg.ClaudePath,
	}
}

func (r *ChatRuntime) prompt(meta core.Chat) (string, string) {
	if core.ChatRoleOf(meta) == core.ChatRoleBot && r.cfg.BotPrompt != nil {
		return r.cfg.BotPrompt(meta)
	}
	cwd := strings.TrimSpace(r.cfg.Cwd)
	var project *core.Project
	if r.cfg.Docs != nil && strings.TrimSpace(meta.ProjectID) != "" {
		for _, p := range r.cfg.Docs.ProjectList() {
			if p.ID == meta.ProjectID {
				cp := p
				project = &cp
				break
			}
		}
	}
	localProject := project != nil && runtimeProjectLocal(*project, r.cfg.Docs.DeviceID()) && strings.TrimSpace(project.Path) != ""
	if localProject {
		cwd = core.ChatWorkspaceCwd(project, meta)
	}
	prompt := core.SupervisorPrompt + core.EnvironmentPrompt(cwd)
	if project != nil {
		p := *project
		if localProject {
			p.Path = cwd
		}
		prompt += core.ProjectPrompt(p)
	}
	if core.ChatRoleOf(meta) == core.ChatRoleBot {
		snap := r.botSnapshot(meta, cwd)
		prompt = core.BotSystemPrompt(snap, core.BotPromptScene{Instructions: snap.Bot.Instructions, MemoryCore: snap.MemoryCore})
	} else if strings.TrimSpace(meta.ID) != "" {
		prompt += core.ChatPrompt(meta) + core.ChatReplyAttentionPrompt
	}
	return prompt, cwd
}

func (r *ChatRuntime) botSnapshot(meta core.Chat, cwd string) core.BotRunSnapshot {
	snap := core.BotRunSnapshot{
		ProjectID: meta.ProjectID, Cwd: cwd, BotChat: meta,
		Model: meta.Model, Effort: meta.Effort, PermissionMode: core.NormalizePermissionMode(meta.Mode),
	}
	if r.cfg.Docs == nil {
		return snap
	}
	for _, project := range r.cfg.Docs.ProjectList() {
		if project.ID != meta.ProjectID {
			continue
		}
		snap.ProjectName = project.Name
		botID := core.NormalizeChatRef(meta.BotID)
		if botID == "" {
			botID = core.NormalizeChatRef(project.ID)
		}
		for _, bot := range core.ProjectBots(project) {
			if core.NormalizeChatRef(bot.Key()) == botID {
				snap.Bot = bot
				break
			}
		}
		break
	}
	if snap.Bot.ProjectID == "" {
		snap.Bot = core.DefaultBot(meta.ProjectID, time.Now())
	}
	return snap
}

func (r *ChatRuntime) next(c *runtimeSession) {
	if c == nil || c.busy() || r.stopped {
		return
	}
	if c.settingsPending {
		r.restartIdle(c)
		if len(c.pending) != 0 {
			r.flush(c)
		}
		return
	}
	if c.orch == nil || !c.ready || len(c.pending) == 0 {
		return
	}
	count := 1
	if core.ChatRoleOf(c.meta) != core.ChatRoleBot && c.pending[0].canBatch() {
		for count < len(c.pending) && c.pending[count].canBatch() {
			count++
		}
	}
	pending := batchRuntimeInputs(c.pending[:count])
	clear(c.pending[:count])
	c.pending = c.pending[count:]
	turn := &runtimeTurn{pending: pending, exec: pending.exec}
	c.turn = turn
	c.sending = true
	c.working = true
	if pending.userInput {
		c.rev++ // Publish the queue change even if the engine has no output yet.
		c.agentStatus.onNewUserTurn()
	}
	if pending.phone && pending.exec == nil && pending.id != "" {
		r.setPhoneExec(c, pending.id, "running", 1, "")
	}
	r.changed()
	if pending.bot != nil {
		pending.bot.sent = true
	}
	images := make([]model.Image, 0, len(pending.images))
	for _, image := range pending.images {
		images = append(images, model.Image{MediaType: image.MediaType, Data: image.Data})
	}
	if cwd, ok := r.localTurnCwd(c.meta); ok {
		r.ensureWorkspaceMonitor(cwd)
	}
	promptText, prepErr := r.promptWithAttachments(c, pending.text, pending.attachments)
	var err error
	if prepErr != nil {
		err = prepErr
	} else {
		err = c.orch.Send(r.ctx, promptText, images...)
	}
	if err != nil {
		c.turn = nil
		c.sending = false
		c.working = false
		if turn.exec != nil {
			r.exec.Settle(c.meta.ID, turn.exec, "error", err.Error())
		} else if turn.pending.phone && turn.pending.id != "" {
			r.setPhoneExec(c, turn.pending.id, "error", 1, err.Error())
		} else {
			r.markInputUndelivered(c, pending)
		}
		if turn.pending.bot != nil {
			if c.botWait == turn.pending.bot {
				c.botWait = nil
			}
			r.finishBotWait(turn.pending.bot, core.BotTurnResult{}, err)
		}
		r.chatTurnEnded(c, turn.pending.id, "error", turn.pending.sourceBotID)
		r.notice("发送失败："+err.Error(), true)
		r.changed()
		r.next(c)
		return
	}
	if turn.exec != nil {
		turn.exec.Accepted.Store(true)
	}
}

// Slash commands must reach the engine as their own prompt.
func (p runtimePending) canBatch() bool {
	return p.userInput && !strings.HasPrefix(p.text, "/")
}

// Keep the rows separate and associate the engine reply with the last one.
func batchRuntimeInputs(inputs []runtimePending) runtimePending {
	if len(inputs) == 1 {
		return inputs[0]
	}
	var batch runtimePending
	batch.userInput = true
	var prompt strings.Builder
	for i, input := range inputs {
		if i > 0 {
			prompt.WriteString("\n\n")
		}
		prompt.WriteString(input.text)
		if len(input.images) > 0 {
			if input.text != "" {
				prompt.WriteByte('\n')
			}
			first := len(batch.images) + 1
			if len(input.images) == 1 {
				fmt.Fprintf(&prompt, "[Attached image %d]", first)
			} else {
				fmt.Fprintf(&prompt, "[Attached images %d–%d]", first, first+len(input.images)-1)
			}
			batch.images = append(batch.images, input.images...)
		}
		batch.attachments = append(batch.attachments, input.attachments...)
		if i < len(inputs)-1 {
			batch.earlierItemIDs = append(batch.earlierItemIDs, input.id)
		}
	}
	batch.id = inputs[len(inputs)-1].id
	batch.text = prompt.String()
	return batch
}

func (r *ChatRuntime) readEvents(c *runtimeSession, session chatSession, gen int) {
	go func() {
		for event := range session.Events() {
			ev := event
			r.post(func() { r.onEvent(c, gen, ev) })
		}
		r.post(func() { r.onClosed(c, gen) })
	}()
}

func (r *ChatRuntime) onEvent(c *runtimeSession, gen int, ev model.TurnEvent) {
	if r == nil || r.stopped || c == nil || c.gen != gen {
		return
	}
	c.lastActivity = time.Now()
	switch ev.Kind {
	case model.Started:
		c.ready = true
		c.starting = false
		if ev.SessionID != "" {
			if ev.EngineSession {
				r.noteEngineSession(c, ev.SessionID)
			} else {
				r.noteClaudeSession(c, ev.SessionID)
			}
		}
		needLoopInit := runtimeEngine(c.meta) == model.Claude &&
			len(c.pending) == 0 && !c.busy() && c.loopInitGen != c.gen &&
			len(c.agentStatus.Loops(time.Now())) > 0
		if (c.cmdBusy && !c.cmdLoaded) || needLoopInit {
			if refresher, ok := c.orch.(core.CommandRefresher); ok {
				if needLoopInit {
					c.loopInitGen = c.gen
				}
				r.refreshSessionCommands(c, refresher)
			}
		}
		r.flush(c)
	case model.TurnStart:
		r.beginAutonomousTurn(c)
	case model.Commands:
		c.commands = append([]model.EngineCommand(nil), ev.Commands...)
		c.cmdLoaded = true
		c.cmdBusy = false
		c.cmdRefreshing = false
		c.cmdErr = ""
		c.cmdRev++
		r.recordScopeCommands(c.meta.ProjectID, runtimeEngine(c.meta), ev.Commands)
		r.changed()
	case model.Models:
		if r.runtimeCatalogEngine(c.meta) {
			c.cmdBusy = false
		}
		r.setModels(c, ev.Models)
	case model.TurnModelCurrent:
		c.modelName = ev.Model
		r.changed()
	case model.TurnPermissionRequest:
		r.addPermission(c, ev)
	case model.TurnPermissionExpired:
		r.expirePermission(c, ev.RequestID)
	case model.BotRequest:
		r.handleBotRequest(c, gen, ev)
	case model.TurnTextDelta:
		r.applyTextDelta(c, ev)
	case model.TurnTextFinal:
		r.applyText(c, ev)
	case model.TurnToolStart:
		r.applyToolStart(c, ev)
	case model.TurnToolEnd:
		r.applyToolEnd(c, ev)
	case model.TaskUpdate:
		r.applyTaskUpdate(c, ev)
	case model.Ended:
		r.finishTurn(c, ev)
	case model.Error:
		if strings.TrimSpace(ev.Error) != "" {
			switch ev.Scope {
			case "commands":
				c.cmdBusy = false
				c.cmdRefreshing = false
				c.cmdErr = strings.TrimSpace(ev.Error)
				c.cmdRev++
				r.recordScopeCommandError(c.meta.ProjectID, runtimeEngine(c.meta), c.cmdErr)
			case "models":
				c.modelsErr = strings.TrimSpace(ev.Error)
				if r.runtimeCatalogEngine(c.meta) {
					c.cmdBusy = false
				}
			default:
				r.notice(strings.TrimSpace(ev.Error), true)
			}
			r.changed()
		}
	case model.Notice:
		if strings.TrimSpace(ev.Text) != "" {
			r.notice(strings.TrimSpace(ev.Text), ev.IsError)
		}
	case model.Usage:
	}
}

func (r *ChatRuntime) onClosed(c *runtimeSession, gen int) {
	if r == nil || c == nil || c.gen != gen {
		return
	}
	if c.orch != nil {
		_ = c.orch.Close()
	}
	c.orch = nil
	c.modelName = ""
	c.modelPending = false
	c.settingsPending = false
	r.closeSSH(c)
	c.agentStatus.clear()
	if runtimeEngine(c.meta) == model.Claude && core.ChatRoleOf(c.meta) == core.ChatRoleUser && !r.stopped {
		if durable := filterExpiredLoops(durableLoopActivities(r.loopStore[c.meta.ID]), time.Now()); len(durable) > 0 {
			c.agentStatus.SeedLoops(cloneLoopActivities(durable))
		}
	}
	c.ready = false
	c.starting = false
	c.cmdRefreshing = false
	if c.cmdBusy && !c.cmdLoaded {
		c.cmdBusy = false
		if c.cmdErr == "" {
			c.cmdErr = "编排器已关闭"
		}
		c.cmdRev++
		r.recordScopeCommandError(c.meta.ProjectID, runtimeEngine(c.meta), c.cmdErr)
	}
	if c.turn != nil {
		r.flushStreamItems(c)
		if c.turn.exec != nil {
			r.exec.Settle(c.meta.ID, c.turn.exec, "error", "Claude 编排器已退出")
		} else if c.turn.pending.phone && c.turn.pending.id != "" {
			r.setPhoneExec(c, c.turn.pending.id, "error", 1, "Claude 编排器已退出")
		} else {
			r.markInputUndelivered(c, c.turn.pending)
		}
		if c.turn.pending.bot != nil {
			if c.botWait == c.turn.pending.bot {
				c.botWait = nil
			}
			r.finishBotWait(c.turn.pending.bot, core.BotTurnResult{}, errors.New("Claude 编排器已退出"))
		}
		r.chatTurnEnded(c, c.turn.pending.id, "error", c.turn.pending.sourceBotID)
		c.turn = nil
	} else {
		r.flushStreamItems(c)
	}
	r.failPendingBot(c, errors.New("Claude 编排器已退出"))
	c.streamItems = nil
	c.sending = false
	c.working = false
	c.gen++
	// The old engine is gone; stale callbacks fail the gen check above, so the
	// next engine may record its session in the chat's new workspace.
	c.sessionReset = false
	r.changed()
	if len(c.pending) > 0 {
		r.flush(c)
	}
}

func (r *ChatRuntime) beginAutonomousTurn(c *runtimeSession) {
	if c == nil || c.turn != nil || c.working || core.ChatRoleOf(c.meta) == core.ChatRoleBot {
		return
	}
	c.working = true
	c.rev++
	r.changed()
}

func (r *ChatRuntime) finishTurn(c *runtimeSession, ev model.TurnEvent) {
	if c == nil {
		return
	}
	if c.turn == nil {
		r.finishAutonomousTurn(c, ev)
		return
	}
	r.flushStreamItems(c)
	turn := c.turn
	state, errText := "done", ""
	if ev.IsError {
		state = "error"
		errText = runtimeErrorText(runtimeEngine(c.meta), ev.Subtype, "", ev.Errors)
	}
	if state == "done" && turn.replyAttention != nil && core.ChatRoleOf(c.meta) != core.ChatRoleBot {
		c.replyAttention = turn.replyAttention
	}
	if state == "error" && turn.exec != nil && turn.exec.Attempt <= 1 &&
		r.runtimeSessionID(c) != "" && core.SessionMissingText(errText) {
		r.recoverExec(c, turn.exec)
		return
	}
	if turn.exec != nil {
		r.exec.Settle(c.meta.ID, turn.exec, state, errText)
	} else if turn.pending.phone && turn.pending.id != "" {
		r.setPhoneExec(c, turn.pending.id, state, 1, errText)
	} else if state == "error" {
		r.appendNotice(c, errText, true)
	}
	r.chatTurnEnded(c, turn.pending.id, state, turn.pending.sourceBotID)
	r.noteEngineTurn(c)
	if turn.pending.bot != nil {
		if c.botWait == turn.pending.bot {
			c.botWait = nil
		}
		result := core.BotTurnResult{Reply: strings.TrimSpace(turn.pending.bot.reply.String()), SessionID: c.meta.SessionID}
		if state == "error" {
			r.finishBotWait(turn.pending.bot, result, errors.New("bot turn failed: "+errText))
		} else {
			r.finishBotWait(turn.pending.bot, result, nil)
		}
	}
	c.turn = nil
	c.sending = false
	c.working = false
	c.rev++
	r.markChatUnread(c.meta.ID)
	if state == "done" {
		r.queueAutoTitle(c)
	}
	r.changed()
	r.syncSSH(c)
	r.next(c)
	r.pump(c.meta.ID)
}

func (r *ChatRuntime) finishAutonomousTurn(c *runtimeSession, ev model.TurnEvent) {
	state, errText := "done", ""
	if ev.IsError {
		state = "error"
		errText = runtimeErrorText(runtimeEngine(c.meta), ev.Subtype, "", ev.Errors)
	}
	if state == "error" && r.runtimeSessionID(c) != "" && core.SessionMissingText(errText) {
		r.sessionGone(c)
		if c.orch != nil {
			_ = c.orch.Close()
			c.orch = nil
			c.ready = false
			c.cmdRefreshing = false
			c.gen++
		}
		c.streamItems = nil
		c.working = false
		c.sending = false
		c.rev++
		r.changed()
		return
	}
	if !c.working && len(c.streamItems) == 0 && !ev.IsError {
		return
	}
	r.flushStreamItems(c)
	if state == "error" {
		r.appendNotice(c, errText, true)
	}
	r.noteEngineTurn(c)
	c.working = false
	c.sending = false
	c.rev++
	r.markChatUnread(c.meta.ID)
	if core.ChatRoleOf(c.meta) != core.ChatRoleBot {
		c.autoTurnSeq++
		autoID := fmt.Sprintf("auto:%d:%d", c.gen, c.autoTurnSeq)
		r.turnCompleted(c, autoID, state, "")
	}
	r.changed()
	r.syncSSH(c)
	r.next(c)
	r.pump(c.meta.ID)
}

func (r *ChatRuntime) recoverExec(c *runtimeSession, turn *core.ChatExecTurn) {
	if c == nil || turn == nil || r.exec.Active[c.meta.ID] != turn {
		return
	}
	r.exec.Release(c.meta.ID, turn)
	r.sessionGone(c)
	c.turn = nil
	c.streamItems = nil
	c.sending = false
	c.working = false
	r.exec.Write(c.meta.ID, turn.ItemID, "queued", turn.Attempt+1, "")
	if c.orch != nil {
		_ = c.orch.Close()
		c.orch = nil
		c.ready = false
		c.cmdRefreshing = false
		c.gen++
	}
	c.modelName = ""
	r.closeSSH(c)
	c.rev++
	r.changed()
	r.pump(c.meta.ID)
}

func (r *ChatRuntime) activeErr(c *runtimeSession, err error, resume string) {
	if c == nil {
		return
	}
	active := r.exec.Active[c.meta.ID]
	if c.turn != nil && c.turn.exec != nil {
		active = c.turn.exec
	}
	if active != nil {
		r.dropPendingExec(c, active)
		if active.Attempt <= 1 && strings.TrimSpace(resume) != "" && core.SessionMissing(err) {
			r.recoverExec(c, active)
			return
		}
		r.exec.Settle(c.meta.ID, active, "error", err.Error())
	}
	if c.turn != nil && c.turn.pending.phone && c.turn.pending.id != "" {
		r.setPhoneExec(c, c.turn.pending.id, "error", 1, err.Error())
	}
	if c.turn != nil && c.turn.pending.bot != nil {
		if c.botWait == c.turn.pending.bot {
			c.botWait = nil
		}
		r.finishBotWait(c.turn.pending.bot, core.BotTurnResult{}, err)
	}
	if c.turn != nil {
		r.chatTurnEnded(c, c.turn.pending.id, "error", c.turn.pending.sourceBotID)
	}
	for _, pending := range c.pending {
		r.chatTurnEnded(c, pending.id, "error", pending.sourceBotID)
	}
	r.failPendingBot(c, err)
	c.turn = nil
	c.sending = false
	c.working = false
	if strings.TrimSpace(resume) != "" && core.SessionMissing(err) {
		r.sessionGone(c)
	}
}

func (r *ChatRuntime) dropPendingExec(c *runtimeSession, turn *core.ChatExecTurn) {
	if c == nil || turn == nil {
		return
	}
	kept := c.pending[:0]
	for _, pending := range c.pending {
		if pending.exec == turn {
			continue
		}
		kept = append(kept, pending)
	}
	c.pending = kept
}

func (r *ChatRuntime) stateWritten(chatID, itemID, state string, attempt int, errText string) {
	c := r.chat(chatID)
	if c == nil {
		return
	}
	for i := range c.items {
		item := &c.items[i]
		if item.DocID != itemID && item.ID != itemID {
			continue
		}
		item.ExecState = state
		item.ExecAttempt = attempt
		item.ExecError = errText
		c.rev++
		r.changed()
		return
	}
	c.dirty = true
	r.changed()
}

func (r *ChatRuntime) noteClaudeSession(c *runtimeSession, sessionID string) {
	if c.sessionReset {
		return
	}
	c.meta.SessionID = strings.TrimSpace(sessionID)
	if r.cfg.Docs != nil && c.meta.SessionID != "" {
		_ = r.cfg.Docs.UpdateChatFields(c.meta)
	}
	r.changed()
}

func (r *ChatRuntime) noteEngineSession(c *runtimeSession, sessionID string) {
	if c.sessionReset || r.cfg.Docs == nil || c.meta.ID == "" {
		return
	}
	id := c.turnEngine
	if id == "" {
		id = runtimeEngine(c.meta)
	}
	sessionID = strings.TrimSpace(sessionID)
	store := loadRuntimeEngineStore(r.settingsPath())
	record := store.record(c.meta.ID)
	ref := record.Engines[string(id)]
	if ref.ID == sessionID {
		return
	}
	ref.ID = sessionID
	ref.Through = ""
	ref.Turns = 0
	record.Engines[string(id)] = ref
	if err := saveRuntimeEngineStore(r.settingsPath(), store); err != nil {
		r.notice("保存引擎会话失败："+err.Error(), true)
	}
}

func (r *ChatRuntime) noteEngineTurn(c *runtimeSession) {
	if c == nil || c.sessionReset || r.cfg.Docs == nil {
		return
	}
	id := c.turnEngine
	if id == "" {
		id = runtimeEngine(c.meta)
	}
	if id == model.Claude {
		return
	}
	through := lastAssistantRowID(c.items)
	store := loadRuntimeEngineStore(r.settingsPath())
	record := store.record(c.meta.ID)
	ref := record.Engines[string(id)]
	if ref.ID == "" {
		return
	}
	if ref.Turns > 0 && ref.Through == through {
		return
	}
	ref.Turns++
	ref.Through = through
	record.Engines[string(id)] = ref
	if err := saveRuntimeEngineStore(r.settingsPath(), store); err != nil {
		r.notice("保存引擎会话失败："+err.Error(), true)
	}
}

// runtimeSessionID is the native session the chat is continuing right now:
// Claude's row field, or the other engines' stored reference.
func (r *ChatRuntime) runtimeSessionID(c *runtimeSession) string {
	if c == nil {
		return ""
	}
	id := runtimeEngine(c.meta)
	if id == model.Claude {
		return strings.TrimSpace(c.meta.SessionID)
	}
	return strings.TrimSpace(loadRuntimeEngineStore(r.settingsPath()).record(c.meta.ID).Engines[string(id)].ID)
}

func (r *ChatRuntime) saveChat(c *runtimeSession) {
	if c == nil || r.cfg.Docs == nil {
		return
	}
	c.meta.Updated = time.Now().UnixMilli()
	_ = r.cfg.Docs.UpdateChatFields(c.meta)
	r.changed()
}

func (r *ChatRuntime) restartIdle(c *runtimeSession) {
	if c == nil {
		return
	}
	if c.busy() {
		c.settingsPending = true
		return
	}
	loops := durableLoopActivities(c.agentStatus.Loops(time.Now()))
	c.settingsPending = false
	c.modelPending = false
	if c.orch != nil {
		_ = c.orch.Close()
		c.orch = nil
		c.ready = false
		c.cmdRefreshing = false
		c.gen++
	}
	c.modelName = ""
	c.lastActivity = time.Time{}
	c.agentStatus.clear()
	c.sessionReset = false
	r.closeSSH(c)
	// A settings/model change must not silently end the chat's scheduled
	// loop: Claude Code restores cron jobs on resume, so keep the projection
	// and warm the resumed session again.
	if len(loops) > 0 && runtimeEngine(c.meta) == model.Claude &&
		core.ChatRoleOf(c.meta) == core.ChatRoleUser && !r.stopped {
		c.agentStatus.SeedLoops(loops)
		r.start(c)
	}
	r.changed()
}

func (r *ChatRuntime) idleLoop() {
	ticker := time.NewTicker(runtimeIdleEvery)
	defer ticker.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-ticker.C:
			r.post(func() { r.sweepIdleSessions(time.Now()) })
		}
	}
}

func (r *ChatRuntime) sweepIdleSessions(now time.Time) {
	if r == nil || r.stopped {
		return
	}
	for _, c := range r.chats {
		if c.agentStatus.pruneExpired(now) {
			r.persistLoops(c)
		}
		if r.sessionIdleDue(c, now) {
			r.restartIdle(c)
		}
	}
}

func (r *ChatRuntime) sessionIdleDue(c *runtimeSession, now time.Time) bool {
	if c == nil || c.orch == nil || c.lastActivity.IsZero() {
		return false
	}
	if c.busy() || len(c.pending) != 0 {
		return false
	}
	if core.ChatRoleOf(c.meta) == core.ChatRoleBot {
		return false
	}
	if pendingPermission(c.items) || pendingQuestion(c.items) {
		return false
	}
	if c.agentStatus.hasActiveKeepAlive(now) {
		return false
	}
	return now.Sub(c.lastActivity) >= runtimeIdleHibernate
}

func (r *ChatRuntime) restart(c *runtimeSession) {
	if c == nil {
		return
	}
	if c.turn != nil && c.turn.exec != nil && c.turn.exec.Accepted.Load() {
		r.exec.Settle(c.meta.ID, c.turn.exec, "interrupted", "")
	}
	if c.orch != nil {
		_ = c.orch.Close()
		c.orch = nil
	}
	r.closeSSH(c)
	c.agentStatus.clear()
	if runtimeEngine(c.meta) == model.Claude && core.ChatRoleOf(c.meta) == core.ChatRoleUser && !r.stopped {
		if durable := filterExpiredLoops(durableLoopActivities(r.loopStore[c.meta.ID]), time.Now()); len(durable) > 0 {
			c.agentStatus.SeedLoops(cloneLoopActivities(durable))
		}
	}
	c.ready = false
	c.starting = false
	c.sending = false
	c.working = false
	c.turn = nil
	c.streamItems = nil
	c.cmdRefreshing = false
	c.gen++
	r.changed()
}

func (r *ChatRuntime) appendUser(c *runtimeSession, text string, images []core.ChatImage, attachments []core.ChatAttachment) string {
	if c == nil || r.cfg.Docs == nil {
		return ""
	}
	// Deliberately unqueued: this direct-send path executes the turn
	// itself (enqueue after append), so the document executor must
	// never also claim the row. Deposits that arrive unexecuted
	// (doc channel, cross-device sync) are stamped queued instead.
	row := core.ChatItem{Kind: core.ChatUser, Text: text, Images: images, Attachments: attachments, Time: time.Now()}
	if !c.meta.TitleLocked && core.IsDefaultChatTitle(c.meta.Title) {
		title := core.TruncateRunes(text, core.ChatTitleRunes)
		if strings.TrimSpace(title) != "" {
			c.meta.Title = strings.TrimSpace(title)
		}
	}
	if err := r.cfg.Docs.CreateChatRow(c.meta); err != nil {
		r.notice("保存会话绑定失败："+err.Error(), true)
		return ""
	}
	id, err := r.cfg.Docs.AppendChatItem(c.meta.ID, row)
	if err != nil {
		r.notice("保存聊天记录失败："+err.Error(), true)
		return ""
	}
	row.ID = id
	row.DocID = id
	c.items = append(c.items, row)
	c.docIDs[id] = id
	c.meta.Updated = time.Now().UnixMilli()
	c.rev++
	r.saveChat(c)
	r.changed()
	return id
}

func (r *ChatRuntime) adoptRow(c *runtimeSession, itemID string) {
	r.loadItems(c)
	for i := range c.items {
		if c.items[i].DocID == itemID || c.items[i].ID == itemID {
			c.items[i].ID = itemID
			c.items[i].DocID = itemID
			c.docIDs[itemID] = itemID
			return
		}
	}
}

func (c *runtimeSession) activeReplyTo() string {
	if c == nil || c.turn == nil {
		return ""
	}
	if c.turn.exec != nil && c.turn.exec.ItemID != "" {
		return c.turn.exec.ItemID
	}
	if c.turn.pending.id != "" {
		if docID := c.docIDs[c.turn.pending.id]; docID != "" {
			return docID
		}
		return c.turn.pending.id
	}
	return ""
}

func (r *ChatRuntime) appendAssistant(c *runtimeSession, id, text string, subagent bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	text = r.normalizeAssistantImages(c, text)
	if id == "" {
		id = fmt.Sprintf("as:%d", len(c.items)+1)
	}
	for i := range c.items {
		item := &c.items[i]
		if item.ID != id || item.Kind != core.ChatAssistant {
			continue
		}
		item.Text = text
		item.Subagent = item.Subagent || subagent
		if item.DocID != "" {
			_ = r.cfg.Docs.SetChatItemText(c.meta.ID, item.DocID, text)
		}
		c.rev++
		r.changed()
		return
	}
	row := core.ChatItem{ID: id, Kind: core.ChatAssistant, Text: text, Subagent: subagent, ReplyTo: c.activeReplyTo(), Time: time.Now()}
	docID, err := r.cfg.Docs.AppendChatItem(c.meta.ID, row)
	if err != nil {
		r.notice("保存聊天记录失败："+err.Error(), true)
		return
	}
	row.DocID = docID
	c.items = core.InsertTurnOrderedItem(c.items, row)
	c.docIDs[id] = docID
	c.rev++
	r.changed()
}

func (r *ChatRuntime) appendTool(c *runtimeSession, id, name string, input []byte, subagent bool) {
	if id == "" {
		id = fmt.Sprintf("tool:%d", len(c.items)+1)
	}
	itemID := "tool:" + id
	if c.toolDocIDs != nil && c.toolDocIDs[id] != "" {
		return
	}
	for i := range c.items {
		if c.items[i].ID == itemID {
			return
		}
	}
	row := core.ChatItem{
		ID: itemID, Kind: core.ChatTool, ToolName: name, ToolDetail: runtimeToolCommand(name, input),
		ToolInput: input, Subagent: subagent, ReplyTo: c.activeReplyTo(), Time: time.Now(),
	}
	docID, err := r.cfg.Docs.AppendChatItem(c.meta.ID, row)
	if err != nil {
		return
	}
	row.DocID = docID
	c.items = core.InsertTurnOrderedItem(c.items, row)
	if c.docIDs == nil {
		c.docIDs = map[string]string{}
	}
	if c.toolDocIDs == nil {
		c.toolDocIDs = map[string]string{}
	}
	c.docIDs[itemID] = docID
	c.toolDocIDs[id] = docID
	c.rev++
	r.changed()
}

func (r *ChatRuntime) finishTool(c *runtimeSession, toolUseID string, content, structured []byte, isErr bool) {
	itemID := "tool:" + toolUseID
	docID := ""
	if c.toolDocIDs != nil {
		docID = c.toolDocIDs[toolUseID]
	}
	for i := range c.items {
		if c.items[i].ID != itemID && (docID == "" || c.items[i].DocID != docID) {
			continue
		}
		c.items[i].ToolDone = true
		c.items[i].ToolOK = !isErr
		c.items[i].ToolUnknown = false
		c.items[i].ToolSummary = TruncateUTF8(runtimeContentText(content), toolSummaryLimit)
		c.items[i].ToolEnd = time.Now()
		fields := map[string]any{
			"tool_done": true, "tool_ok": !isErr, "tool_unknown": false,
			"tool_summary": c.items[i].ToolSummary, "tool_end_ms": c.items[i].ToolEnd.UnixMilli(),
		}
		if !isErr && len(c.items[i].Files) == 0 {
			if refs, staged, matched := core.ParseStructuredToolResult(c.items[i].ToolName, content, structured); matched && !staged && len(refs) > 0 {
				c.items[i].Files = refs
				fields["files"] = core.ChatFilesFieldValue(refs)
			}
		}
		if c.items[i].DocID != "" {
			r.persistFields(c, c.items[i].DocID, fields)
		}
		c.rev++
		r.changed()
		return
	}
}

func (r *ChatRuntime) addPermission(c *runtimeSession, ev model.TurnEvent) {
	if ev.RequestID <= 0 {
		return
	}
	r.beginAutonomousTurn(c)
	tool := strings.TrimSpace(ev.ToolName)
	if tool == "" {
		tool = "tool"
	}
	note := strings.TrimSpace(ev.Note)
	id := fmt.Sprintf("permission:%d:%d", c.gen, ev.RequestID)
	for i := range c.items {
		if c.items[i].ID == id {
			return
		}
	}
	var questions []core.ChatQuestion
	if strings.EqualFold(tool, "AskUserQuestion") {
		questions = core.ParseChatQuestions(ev.Data)
	}
	row := core.ChatItem{
		ID: id, Kind: core.ChatPermission, ToolName: tool,
		ToolDetail:   runtimeToolCommand(tool, ev.Data),
		PermissionID: ev.RequestID, PermissionState: core.PermissionPending,
		PermissionNote: note, ReplyTo: c.activeReplyTo(), Time: time.Now(),
		Questions: questions,
	}
	docID, err := r.cfg.Docs.AppendChatItem(c.meta.ID, row)
	if err != nil {
		return
	}
	row.DocID = docID
	c.items = core.InsertTurnOrderedItem(c.items, row)
	c.docIDs[id] = docID
	c.rev++
	r.changed()
}

func (r *ChatRuntime) expirePermission(c *runtimeSession, requestID int) {
	for i := range c.items {
		item := &c.items[i]
		if item.Kind != core.ChatPermission || item.PermissionID != requestID || item.PermissionState != core.PermissionPending {
			continue
		}
		item.PermissionState = core.PermissionExpired
		r.persistFields(c, item.DocID, map[string]any{"permission_state": core.PermissionExpired})
		c.rev++
		r.changed()
		return
	}
}

func (r *ChatRuntime) persistFields(c *runtimeSession, itemID string, fields map[string]any) {
	if c == nil || itemID == "" || r.cfg.Docs == nil {
		return
	}
	if err := r.cfg.Docs.SetChatItemFields(c.meta.ID, itemID, fields); err != nil {
		r.notice("保存聊天记录失败："+err.Error(), true)
	}
}

func (r *ChatRuntime) persistItems(c *runtimeSession) {
	c.rev++
	r.changed()
}

func (r *ChatRuntime) appendNotice(c *runtimeSession, text string, isErr bool) {
	if c == nil || strings.TrimSpace(text) == "" {
		return
	}
	row := core.ChatItem{Kind: core.ChatNotice, Text: text, IsErr: isErr, Time: time.Now()}
	if r.cfg.Docs != nil {
		docID, err := r.cfg.Docs.AppendChatItem(c.meta.ID, row)
		if err == nil {
			row.ID = docID
			row.DocID = docID
			c.docIDs[docID] = docID
		}
	}
	c.items = append(c.items, row)
	c.rev++
	r.changed()
}

func (r *ChatRuntime) markInputUndelivered(c *runtimeSession, pending runtimePending) {
	for _, id := range pending.earlierItemIDs {
		r.markUndelivered(c, id)
	}
	r.markUndelivered(c, pending.id)
}

func (r *ChatRuntime) markUndelivered(c *runtimeSession, itemID string) {
	if c == nil || itemID == "" || r.cfg.Docs == nil {
		return
	}
	r.persistFields(c, itemID, map[string]any{"undelivered": true})
	for i := range c.items {
		if c.items[i].DocID == itemID || c.items[i].ID == itemID {
			c.items[i].Undelivered = true
			c.rev++
			break
		}
	}
	r.changed()
}

func (r *ChatRuntime) fileOrigin(meta core.Chat) core.ChatFileOrigin {
	origin := core.ChatFileOrigin{ChatID: meta.ID, ProjectID: meta.ProjectID}
	if r.cfg.Docs == nil || meta.ProjectID == "" {
		return origin
	}
	for _, project := range r.cfg.Docs.ProjectList() {
		if project.ID != meta.ProjectID {
			continue
		}
		root := project.Path
		if runtimeProjectLocal(project, r.cfg.Docs.DeviceID()) {
			root = core.ChatWorkspaceCwd(&project, meta)
		} else {
			origin.Target.On = project.Host()
			origin.Err = "project_not_local"
		}
		origin.Target = core.FilesTarget{Key: project.ID, On: strings.TrimSpace(project.Machine), Root: root}
		if origin.Err != "" {
			origin.Target.On = project.Host()
		}
		break
	}
	return origin
}

func (r *ChatRuntime) settingsPath() string {
	if strings.TrimSpace(r.cfg.Settings) != "" {
		return filepath.Join(filepath.Dir(r.cfg.Settings), "chat-engines.json")
	}
	settings := core.SettingsPath()
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "chat-engines.json")
}

func (r *ChatRuntime) changed() {
	if r.cfg.Changed != nil {
		r.cfg.Changed()
	}
}

func (r *ChatRuntime) notice(text string, isErr bool) {
	if r.cfg.Notice != nil {
		r.cfg.Notice(text, isErr)
	}
}

func (r *ChatRuntime) post(fn func()) {
	if fn == nil {
		return
	}
	if r.cfg.Post != nil {
		r.cfg.Post(fn)
		return
	}
	fn()
}

type runtimeEngineStore struct {
	Version int                             `json:"version"`
	Chats   map[string]*runtimeEngineRecord `json:"chats,omitempty"`
}

type runtimeEngineRecord struct {
	Engines  map[string]runtimeEngineRef `json:"engines,omitempty"`
	CarryOff bool                        `json:"carry_off,omitempty"`
}

type runtimeEngineRef struct {
	ID      string `json:"id,omitempty"`
	Through string `json:"through,omitempty"`
	Model   string `json:"model,omitempty"`
	Turns   int    `json:"turns,omitempty"`
}

const runtimeEngineStoreVersion = 2

var runtimeEngineStoreMu sync.Mutex
var (
	runtimeEngineStoreIOOnce sync.Once
	runtimeEngineStoreIO     core.AsyncFileWriter
)

func engineStoreIO() core.AsyncFileWriter {
	runtimeEngineStoreIOOnce.Do(func() {
		runtimeEngineStoreIO = makeAsyncFileWriter(time.Millisecond)
	})
	return runtimeEngineStoreIO
}

func loadRuntimeEngineStore(path string) *runtimeEngineStore {
	store := &runtimeEngineStore{Version: runtimeEngineStoreVersion, Chats: map[string]*runtimeEngineRecord{}}
	if path == "" {
		return store
	}
	runtimeEngineStoreMu.Lock()
	defer runtimeEngineStoreMu.Unlock()
	raw, err := engineStoreIO().ReadPendingOrDisk(path)
	if err != nil {
		return store
	}
	var decoded runtimeEngineStore
	if json.Unmarshal(raw, &decoded) != nil {
		return store
	}
	if decoded.Chats == nil {
		decoded.Chats = map[string]*runtimeEngineRecord{}
	}
	if decoded.Version < runtimeEngineStoreVersion {
		for _, record := range decoded.Chats {
			if record == nil {
				continue
			}
			for name, ref := range record.Engines {
				if ref.ID != "" || ref.Through != "" {
					ref.Turns = 1
				}
				record.Engines[name] = ref
			}
		}
		decoded.Version = runtimeEngineStoreVersion
	}
	return &decoded
}

func saveRuntimeEngineStore(path string, store *runtimeEngineStore) error {
	if path == "" || store == nil {
		return nil
	}
	if store.Version == 0 {
		store.Version = runtimeEngineStoreVersion
	}
	raw, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	runtimeEngineStoreMu.Lock()
	defer runtimeEngineStoreMu.Unlock()
	return fileutil.WriteFileAtomic(path, raw, fileutil.AtomicWriteOptions{Perm: 0o600, DirPerm: 0o700, NoSync: true})
}

func (s *runtimeEngineStore) record(chatID string) *runtimeEngineRecord {
	if s.Chats == nil {
		s.Chats = map[string]*runtimeEngineRecord{}
	}
	record := s.Chats[chatID]
	if record == nil {
		record = &runtimeEngineRecord{}
		s.Chats[chatID] = record
	}
	if record.Engines == nil {
		record.Engines = map[string]runtimeEngineRef{}
	}
	return record
}

var runtimeEngineChoices = []model.EngineID{model.Claude, model.Agy, model.Codex, model.Pi}
var runtimePermissionChoices = []string{"auto", "bypassPermissions"}

func runtimeEngine(meta core.Chat) model.EngineID {
	switch model.EngineID(strings.ToLower(strings.TrimSpace(meta.Engine))) {
	case model.Agy:
		return model.Agy
	case model.Codex:
		return model.Codex
	case model.Pi:
		return model.Pi
	}
	return model.Claude
}

func (r *ChatRuntime) runtimeCatalogEngine(meta core.Chat) bool {
	if r == nil || r.cfg.Engine == nil {
		return false
	}
	return r.cfg.Engine.CapabilitiesFor(runtimeEngine(meta)).ModelCatalog
}

func runtimeProjectLocal(project core.Project, deviceID string) bool {
	machine := strings.TrimSpace(project.Machine)
	if machine != "" && machine != "local" {
		return false
	}
	host := strings.TrimSpace(project.HostID)
	return host == "" || host == strings.TrimSpace(deviceID)
}

func validRuntimePermission(value string) bool {
	for _, choice := range runtimePermissionChoices {
		if choice == value {
			return true
		}
	}
	return false
}

func runtimePermissionName(value string) string {
	if value == "bypassPermissions" {
		return "跳过权限"
	}
	return "自动"
}

func runtimePermissionDescription(value string) string {
	if value == "bypassPermissions" {
		return "跳过所有权限检查（仅在信任环境使用）"
	}
	return "自动分类判断并允许安全操作（默认）"
}

func runtimeEffortName(value string) string {
	if value == "" {
		return "继承"
	}
	return value
}

func lastAssistantRowID(items []core.ChatItem) string {
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if item.Kind != core.ChatAssistant || item.Subagent {
			continue
		}
		if item.DocID != "" {
			return item.DocID
		}
		if item.ID != "" {
			return item.ID
		}
	}
	return ""
}

func chatItemThrough(item core.ChatItem, through string) bool {
	if through == "" {
		return false
	}
	if item.ID == through || item.DocID == through {
		return true
	}
	return item.DocID != "" && core.DocRowPrefix+item.DocID == through
}

func runtimeHandoff(items []core.ChatItem, through string, carryOff bool, skip ...string) string {
	if carryOff {
		return ""
	}
	skipped := make(map[string]bool, len(skip))
	for _, id := range skip {
		if id != "" {
			skipped[id] = true
		}
	}
	var lines []string
	total := 0
	cut := -1
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if chatItemThrough(item, through) {
			break
		}
		if item.Subagent || skipped[item.ID] || skipped[item.DocID] {
			continue
		}
		var line string
		switch item.Kind {
		case core.ChatUser:
			line = "用户：" + strings.TrimSpace(item.Text)
		case core.ChatAssistant:
			line = "助手：" + strings.TrimSpace(item.Text)
		default:
			continue
		}
		if strings.TrimSpace(item.Text) == "" {
			continue
		}
		line = clipHandoffRunes(line, runtimeHandoffRunes)
		size := utf8.RuneCountInString(line)
		if total+size > runtimeHandoffRunes && len(lines) > 0 {
			cut = i
			break
		}
		lines = append(lines, line)
		total += size + 1
	}
	var head []string
	if cut >= 0 {
		head = append(head, handoffOmittedMarker)
		if summary, ok := handoffSummary(items[:cut+1]); ok {
			head = append(head, "更早的对话摘要：\n"+summary)
		}
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	head = append(head, strings.Join(lines, "\n"))
	return strings.Join(head, "\n")
}

func handoffSummary(items []core.ChatItem) (string, bool) {
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if item.Kind != core.ChatAssistant || item.Subagent {
			continue
		}
		body, ok := core.ContextSummaryBody(item.Text)
		if !ok {
			continue
		}
		return clipHandoffRunes(body, runtimeHandoffSummaryRunes), true
	}
	return "", false
}

func clipHandoffRunes(text string, limit int) string {
	runes := []rune(text)
	if limit <= 0 {
		return ""
	}
	if len(runes) <= limit {
		return text
	}
	half := (limit - 1) / 2
	return string(runes[:half]) + "…" + string(runes[len(runes)-half:])
}

// sessionGone drops the engine's native session after the engine reported it
// no longer has it, so the next turn starts a new one instead of retrying a
// dead id. Every engine keeps its id elsewhere (Claude in the chat row, the
// others in the engine store), so the reset goes through one place.
func (r *ChatRuntime) sessionGone(c *runtimeSession) {
	if c == nil {
		return
	}
	id := runtimeEngine(c.meta)
	if id == model.Claude {
		c.agentStatus.ClearLoops()
		r.clearPersistedLoops(c.meta.ID)
		if r.cfg.Docs != nil {
			_ = r.cfg.Docs.ClearChatSession(c.meta.ID)
		}
		c.meta.SessionID = ""
	} else {
		path := r.settingsPath()
		store := loadRuntimeEngineStore(path)
		record := store.record(c.meta.ID)
		ref := record.Engines[string(id)]
		if ref.ID != "" || ref.Through != "" || ref.Turns != 0 {
			ref.ID, ref.Through, ref.Turns = "", "", 0
			record.Engines[string(id)] = ref
			if err := saveRuntimeEngineStore(path, store); err != nil {
				r.notice("清除引擎会话失败："+err.Error(), true)
			}
		}
	}
	r.appendNotice(c, "上次的 "+id.Name()+" 会话已失效，已自动开始新会话", false)
}

func runtimeErrorText(id model.EngineID, subtype, result string, errs []string) string {
	label := id.ErrorLabel() + " 错误"
	var parts []string
	for _, s := range append([]string{result}, errs...) {
		if s = strings.TrimSpace(s); s != "" {
			parts = append(parts, s)
		}
	}
	body := strings.Join(parts, "\n")
	switch {
	case subtype == "" && body == "":
		return label
	case subtype == "":
		return body
	case body == "":
		return label + "：" + subtype
	default:
		return label + "：" + subtype + "\n" + body
	}
}

func runtimeToolCommand(name string, input []byte) string {
	if len(input) == 0 {
		return ""
	}
	if name == "Bash" || name == "run_command" {
		var v struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(input, &v) == nil && strings.TrimSpace(v.Command) != "" {
			return v.Command
		}
	}
	return string(input)
}

func runtimeContentText(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		var out []string
		for _, block := range blocks {
			if block.Text != "" {
				out = append(out, block.Text)
			}
		}
		return strings.Join(out, "\n")
	}
	return string(raw)
}

func pendingPermission(items []core.ChatItem) bool {
	for _, item := range items {
		if item.Kind == core.ChatPermission && len(item.Questions) == 0 && item.PermissionState == core.PermissionPending {
			return true
		}
	}
	return false
}

func pendingQuestion(items []core.ChatItem) bool {
	for _, item := range items {
		if item.Kind == core.ChatPermission && len(item.Questions) > 0 && item.PermissionState == core.PermissionPending {
			return true
		}
	}
	return false
}

func (r *ChatRuntime) applyTextDelta(c *runtimeSession, ev model.TurnEvent) {
	if c == nil || ev.Text == "" {
		return
	}
	r.beginAutonomousTurn(c)
	id := strings.TrimSpace(ev.ReplyID)
	if id == "" {
		id = "as:stream"
	}
	for i := range c.items {
		if c.items[i].ID == id && c.items[i].Kind == core.ChatAssistant {
			return
		}
	}
	for i := range c.streamItems {
		item := &c.streamItems[i]
		if item.ID != id {
			continue
		}
		item.Text += ev.Text
		item.Subagent = item.Subagent || ev.Subagent
		c.rev++
		r.changed()
		return
	}
	c.streamItems = append(c.streamItems, core.ChatItem{
		ID:       id,
		Kind:     core.ChatAssistant,
		Text:     ev.Text,
		Subagent: ev.Subagent,
		ReplyTo:  c.activeReplyTo(),
		Time:     time.Now(),
	})
	c.rev++
	r.changed()
}

func (r *ChatRuntime) dropStreamItem(c *runtimeSession, id string) {
	if c == nil || len(c.streamItems) == 0 || id == "" {
		return
	}
	kept := c.streamItems[:0]
	for _, item := range c.streamItems {
		if item.ID != id {
			kept = append(kept, item)
		}
	}
	c.streamItems = kept
}

func (r *ChatRuntime) flushStreamItems(c *runtimeSession) {
	if c == nil || len(c.streamItems) == 0 {
		return
	}
	pending := append([]core.ChatItem(nil), c.streamItems...)
	c.streamItems = nil
	for _, item := range pending {
		if strings.TrimSpace(item.Text) == "" {
			continue
		}
		r.appendAssistant(c, item.ID, item.Text, item.Subagent)
	}
}

func (r *ChatRuntime) applyText(c *runtimeSession, ev model.TurnEvent) {
	if c == nil || r.cfg.Docs == nil {
		return
	}
	r.beginAutonomousTurn(c)
	id := strings.TrimSpace(ev.ReplyID)
	dropID := id
	if dropID == "" {
		dropID = "as:stream"
	}
	r.dropStreamItem(c, dropID)
	if c.turn != nil && c.turn.pending.bot != nil && !ev.Subagent {
		if value := strings.TrimSpace(ev.Text); value != "" {
			if c.turn.pending.bot.reply.Len() > 0 {
				c.turn.pending.bot.reply.WriteString("\n\n")
			}
			c.turn.pending.bot.reply.WriteString(value)
		}
	}
	r.appendAssistant(c, id, ev.Text, ev.Subagent)
	if c.turn != nil && !ev.Subagent {
		var attention *model.ChatReplyAttention
		if intent, docID := core.ParseChatReplyAttention(ev.Text), c.docIDs[id]; intent.Kind != "" && docID != "" {
			attention = &model.ChatReplyAttention{ItemID: docID, Kind: intent.Kind, Summary: intent.Summary}
		}
		c.turn.replyAttention = attention
	}
}

func (r *ChatRuntime) applyToolStart(c *runtimeSession, ev model.TurnEvent) {
	if c == nil || r.cfg.Docs == nil {
		return
	}
	r.beginAutonomousTurn(c)
	if c.turn != nil && !ev.Subagent {
		c.turn.replyAttention = nil
	}
	r.appendTool(c, ev.ToolID, ev.ToolName, ev.Data, ev.Subagent)
	if !ev.Subagent {
		r.noteWorkspaceToolStart(c, ev)
	}
	if c.agentStatus.onEvent(string(runtimeEngine(c.meta)), ev, time.Now()) {
		r.changed()
	}
}

func (r *ChatRuntime) applyToolEnd(c *runtimeSession, ev model.TurnEvent) {
	if c == nil || r.cfg.Docs == nil {
		return
	}
	r.finishTool(c, ev.ToolID, ev.Data, ev.Structured, ev.Status == model.Failed)
	if !ev.Subagent {
		r.noteWorkspaceToolEnd(c, ev)
	}
	if c.agentStatus.onEvent(string(runtimeEngine(c.meta)), ev, time.Now()) {
		r.persistLoops(c)
		r.changed()
	}
}

// applyTaskUpdate applies the engine's own lifecycle notice for a background
// task. It is not a message, so nothing is appended to the transcript.
func (r *ChatRuntime) applyTaskUpdate(c *runtimeSession, ev model.TurnEvent) {
	if c == nil || r.cfg.Docs == nil {
		return
	}
	if c.agentStatus.onEvent(string(runtimeEngine(c.meta)), ev, time.Now()) {
		r.changed()
	}
}

func (r *ChatRuntime) sendBtw(c *runtimeSession, text string) {
	text = strings.TrimSpace(text)
	if c == nil || text == "" {
		return
	}
	if c.btw.working {
		r.notice("旁白还在回复中，请稍候或按 Esc 中断", true)
		return
	}
	for i := range c.btw.turns {
		c.btw.turns[i].working = false
	}
	c.btw.seq++
	c.btw.open = true
	c.btw.working = true
	c.btw.err = ""
	c.btw.turns = append(c.btw.turns, runtimeBtwTurn{
		id: fmt.Sprintf("btw-%d", c.btw.seq), question: text, working: true,
	})
	c.btw.version++
	if c.btw.orch == nil {
		if err := r.startBtw(c); err != nil {
			c.btw.working = false
			c.btw.err = err.Error()
			if n := len(c.btw.turns); n > 0 {
				c.btw.turns[n-1].working = false
				c.btw.turns[n-1].err = err.Error()
			}
			c.btw.version++
			r.changed()
			return
		}
	}
	session := c.btw.orch
	gen := c.btw.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), runtimeTurnTimeout)
		defer cancel()
		err := session.Send(ctx, text)
		if err == nil {
			return
		}
		r.post(func() {
			if r.stopped || c.btw.gen != gen || !c.btw.open {
				return
			}
			c.btw.working = false
			c.btw.err = err.Error()
			if n := len(c.btw.turns); n > 0 {
				c.btw.turns[n-1].working = false
				c.btw.turns[n-1].err = err.Error()
			}
			c.btw.version++
			r.changed()
		})
	}()
	r.changed()
}

func (r *ChatRuntime) startBtw(c *runtimeSession) error {
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	options := r.options(c, runtimeEngine(c.meta))
	options.ForkSession = options.Resume != ""
	options.NoSessionPersistence = true
	options.ChatID = c.meta.ID + ":btw"
	session, err := r.openRuntimeSession(r.ctx, runtimeStart{id: runtimeEngine(c.meta), opts: options})
	if err != nil {
		return err
	}
	c.btw.gen++
	gen := c.btw.gen
	c.btw.orch = session
	go func() {
		for event := range session.Events() {
			ev := event
			r.post(func() { r.onBtwMessage(c, gen, ev) })
		}
		r.post(func() { r.onBtwClosed(c, gen) })
	}()
	return nil
}

func (r *ChatRuntime) onBtwMessage(c *runtimeSession, gen int, ev model.TurnEvent) {
	if r == nil || r.stopped || c == nil || c.btw.gen != gen || !c.btw.open {
		return
	}
	n := len(c.btw.turns)
	switch ev.Kind {
	case model.TurnTextFinal:
		if n == 0 || ev.Subagent {
			return
		}
		value := ev.Text
		if strings.TrimSpace(value) == "" {
			return
		}
		turn := &c.btw.turns[n-1]
		if turn.answer != "" {
			turn.answer += "\n\n"
		}
		turn.answer += value
		c.btw.version++
		r.changed()
	case model.TurnToolStart:
		if n == 0 || ev.Subagent {
			return
		}
		runtimeBtwTool(&c.btw.turns[n-1], ev.ToolName)
		c.btw.version++
		r.changed()
	case model.Ended:
		c.btw.working = false
		if n > 0 {
			c.btw.turns[n-1].working = false
			if strings.TrimSpace(c.btw.turns[n-1].answer) == "" && strings.TrimSpace(ev.Text) != "" {
				c.btw.turns[n-1].answer = ev.Text
			}
			if ev.IsError && len(ev.Errors) > 0 {
				text := strings.Join(ev.Errors, "; ")
				c.btw.turns[n-1].err = text
				c.btw.err = text
			}
		}
		c.btw.version++
		r.armBtwTimer(c, gen)
		r.changed()
	case model.Notice:
		if strings.TrimSpace(ev.Text) != "" {
			c.btw.err = ev.Text
			if n > 0 {
				c.btw.turns[n-1].err = ev.Text
			}
			c.btw.version++
			r.changed()
		}
	case model.Error:
		if strings.TrimSpace(ev.Error) != "" {
			c.btw.err = ev.Error
			if n > 0 {
				c.btw.turns[n-1].err = ev.Error
			}
			c.btw.version++
			r.changed()
		}
	}
}

func (r *ChatRuntime) onBtwClosed(c *runtimeSession, gen int) {
	if r == nil || c == nil || c.btw.gen != gen {
		return
	}
	if c.btw.orch != nil {
		_ = c.btw.orch.Close()
	}
	c.btw.orch = nil
	if c.btw.working {
		c.btw.working = false
		if n := len(c.btw.turns); n > 0 {
			c.btw.turns[n-1].working = false
		}
		c.btw.version++
	}
	r.changed()
}

func (r *ChatRuntime) closeBtw(c *runtimeSession) {
	if c == nil {
		return
	}
	r.stopBtw(c)
	session := c.btw.orch
	c.btw.gen++
	c.btw.orch = nil
	c.btw.open = false
	c.btw.working = false
	c.btw.err = ""
	c.btw.turns = nil
	c.btw.version++
	if session != nil {
		go func() { _ = session.Close() }()
	}
	r.changed()
}

func (r *ChatRuntime) stopBtw(c *runtimeSession) {
	if c == nil || c.btw.timer == nil {
		return
	}
	c.btw.timer.Stop()
	c.btw.timer = nil
}

func (r *ChatRuntime) armBtwTimer(c *runtimeSession, gen int) {
	r.stopBtw(c)
	if runtimeBtwIdle <= 0 || c == nil {
		return
	}
	c.btw.timer = time.AfterFunc(runtimeBtwIdle, func() {
		r.post(func() {
			if r.stopped || c.btw.gen != gen || c.btw.working || c.btw.orch == nil {
				return
			}
			session := c.btw.orch
			c.btw.gen++
			c.btw.orch = nil
			go func() { _ = session.Close() }()
		})
	})
}

func runtimeBtwTool(turn *runtimeBtwTurn, name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	for _, existing := range turn.tools {
		if existing == name {
			return
		}
	}
	turn.tools = append(turn.tools, name)
}

func (r *ChatRuntime) setPhoneExec(c *runtimeSession, itemID, state string, attempt int, errText string) {
	if c == nil || itemID == "" || r.cfg.Docs == nil {
		return
	}
	if err := r.cfg.Docs.SetChatItemExec(c.meta.ID, itemID, state, r.cfg.Docs.DeviceID(), attempt, errText); err != nil {
		r.notice("保存执行状态失败："+err.Error(), true)
		return
	}
	for i := range c.items {
		item := &c.items[i]
		if item.DocID != itemID && item.ID != itemID {
			continue
		}
		item.ExecState = state
		item.ExecAttempt = attempt
		item.ExecError = errText
		break
	}
	c.rev++
	r.changed()
}

// runtimeEffectiveModel is the model the engine runs: its own report while a
// session is live, the chat's selection next, and, for a catalog engine that
// only has "default" selected, the row the catalog marks as its default. Empty
// means nobody can say yet, which is not the same as the engine's default.
// Claude's empty selection resolves to the configured model, because that is
// the value Options sends.
func (r *ChatRuntime) runtimeEffectiveModel(c *runtimeSession) string {
	if c == nil {
		return ""
	}
	if value := strings.TrimSpace(c.modelName); value != "" {
		return value
	}
	if value := strings.TrimSpace(c.meta.Model); value != "" {
		return value
	}
	if r.runtimeCatalogEngine(c.meta) {
		if model, ok := runtimeCatalogDefault(c.models); ok {
			return strings.TrimSpace(model.Value)
		}
		return ""
	}
	if r != nil {
		return strings.TrimSpace(r.cfg.Model)
	}
	return ""
}

// runtimeCatalogDefaultValue is the row the engine picks when no model is
// named, or empty for an engine whose default is not in its catalog.
func (r *ChatRuntime) runtimeCatalogDefaultValue(c *runtimeSession) string {
	if c == nil || !r.runtimeCatalogEngine(c.meta) {
		return ""
	}
	model, ok := runtimeCatalogDefault(c.models)
	if !ok {
		return ""
	}
	return strings.TrimSpace(model.Value)
}

// runtimeCatalogDefault is the row an engine marks as what it picks when no
// model is named. Only an explicit mark counts: a catalog that does not say
// leaves the answer unknown rather than guessed.
func runtimeCatalogDefault(models []model.EngineModel) (model.EngineModel, bool) {
	for _, model := range models {
		if model.Default {
			return model, true
		}
	}
	return model.EngineModel{}, false
}

func (r *ChatRuntime) runtimeModelName(c *runtimeSession) string {
	if c == nil {
		return ""
	}
	value := r.runtimeEffectiveModel(c)
	if value != "" {
		for _, model := range c.models {
			if model.DisplayName != "" && (model.Value == value || (model.ResolvedModel != "" && model.ResolvedModel == value)) {
				return model.DisplayName
			}
		}
		return value
	}
	return "默认"
}

func withRuntimeBtwCommand(commands []model.EngineCommand) []model.EngineCommand {
	for _, command := range commands {
		if strings.EqualFold(strings.TrimPrefix(command.Name, "/"), "btw") {
			return commands
		}
	}
	out := make([]model.EngineCommand, 0, len(commands)+1)
	out = append(out, model.EngineCommand{
		Name: "btw", Description: "临时旁白：基于当前上下文提问，不污染主对话",
		ArgumentHint: "<问题>", Builtin: true,
	})
	return append(out, commands...)
}

func (r *ChatRuntime) BotEventTurn(ctx context.Context, snap core.BotRunSnapshot, text string) (core.BotTurnResult, error) {
	chatID := strings.TrimSpace(snap.BotChat.ID)
	if chatID == "" {
		return core.BotTurnResult{}, errors.New("bot run has no bot chat")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if r == nil || r.stopped {
		return core.BotTurnResult{}, model.ErrNotReady
	}
	wait := &runtimeBotWait{done: make(chan runtimeBotResult, 1)}
	init := make(chan error, 1)
	r.post(func() {
		if err := ctx.Err(); err != nil {
			init <- err
			return
		}
		c := r.chat(chatID)
		if c == nil {
			init <- model.ErrRemoteUnknownChat
			return
		}
		if core.ChatRoleOf(c.meta) != core.ChatRoleBot {
			init <- model.ErrUnsupported
			return
		}
		if c.botWait != nil {
			init <- errors.New("a bot turn is already queued or running on this chat")
			return
		}
		c.botWait = wait
		c.pending = append(c.pending, runtimePending{text: text, bot: wait})
		r.flush(c)
		init <- nil
	})
	select {
	case err := <-init:
		if err != nil {
			return core.BotTurnResult{}, err
		}
	case <-ctx.Done():
		cause := ctx.Err()
		r.post(func() { r.abandonBotEventTurn(chatID, wait, cause) })
		return core.BotTurnResult{SessionID: strings.TrimSpace(snap.BotChat.SessionID)}, cause
	}
	select {
	case outcome := <-wait.done:
		return outcome.result, outcome.err
	case <-ctx.Done():
		cause := ctx.Err()
		r.post(func() { r.abandonBotEventTurn(chatID, wait, cause) })
		return core.BotTurnResult{SessionID: strings.TrimSpace(snap.BotChat.SessionID)}, cause
	}
}

func (r *ChatRuntime) RunBotTurn(ctx context.Context, snap core.BotRunSnapshot, text string) (core.BotTurnResult, error) {
	return r.BotEventTurn(ctx, snap, text)
}

func (r *ChatRuntime) abandonBotEventTurn(chatID string, wait *runtimeBotWait, cause error) {
	c := r.chat(chatID)
	if c == nil || c.botWait != wait {
		return
	}
	if !wait.sent {
		c.botWait = nil
		kept := c.pending[:0]
		for _, pending := range c.pending {
			if pending.bot == wait {
				continue
			}
			kept = append(kept, pending)
		}
		c.pending = kept
		r.finishBotWait(wait, core.BotTurnResult{SessionID: c.meta.SessionID}, cause)
		return
	}
	if !errors.Is(cause, context.DeadlineExceeded) {
		return
	}
	c.botWait = nil
	r.finishBotWait(wait, core.BotTurnResult{SessionID: c.meta.SessionID}, cause)
	r.restart(c)
}

func (r *ChatRuntime) finishBotWait(wait *runtimeBotWait, result core.BotTurnResult, err error) {
	if wait == nil {
		return
	}
	select {
	case wait.done <- runtimeBotResult{result: result, err: err}:
	default:
	}
}

func (r *ChatRuntime) SSHResourcesChanged(projectID string) {
	if r == nil || r.stopped || r.cfg.Docs == nil {
		return
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" || !r.projectLocal(projectID) {
		return
	}
	for _, c := range r.chats {
		if c == nil || c.meta.ProjectID != projectID || core.ChatRoleOf(c.meta) == core.ChatRoleBot || c.sshLogs {
			continue
		}
		if c.busy() {
			c.sshPending = true
			continue
		}
		if c.orch == nil || !r.hasSSH(projectID) {
			continue
		}
		r.restart(c)
		r.start(c)
	}
}

func (r *ChatRuntime) syncSSH(c *runtimeSession) {
	if c == nil || core.ChatRoleOf(c.meta) == core.ChatRoleBot || c.meta.ProjectID == "" || c.sshLogs {
		c.sshPending = false
		return
	}
	if c.busy() {
		c.sshPending = true
		return
	}
	c.sshPending = false
	if !r.hasSSH(c.meta.ProjectID) || c.orch == nil {
		return
	}
	r.restart(c)
	r.start(c)
}

func (r *ChatRuntime) sshBridge(projectID, chatID string, gen int) (string, func()) {
	if r == nil || r.stopped || projectID == "" || core.ChatRoleOf(r.chatMeta(chatID)) == core.ChatRoleBot || !r.projectLocal(projectID) {
		return "", nil
	}
	path := r.sshLogsPath()
	if path == "" {
		return "", nil
	}
	if r.cfg.SSHLogs == nil {
		return "", nil
	}
	config, closeBridge, err := r.cfg.SSHLogs.StartBridge(r.ctx, path, projectID, chatID, func(context.Context) bool {
		return r.sshAllowed(projectID, chatID, gen)
	})
	if err != nil {
		r.post(func() { r.notice("SSH 日志资源未加载："+err.Error(), true) })
		return "", nil
	}
	return config, closeBridge
}

func (r *ChatRuntime) sshAllowed(projectID, chatID string, gen int) bool {
	if r == nil || r.stopped {
		return false
	}
	if r.cfg.Post == nil {
		return r.sshAllowedOwner(projectID, chatID, gen)
	}
	result := make(chan bool, 1)
	r.post(func() { result <- r.sshAllowedOwner(projectID, chatID, gen) })
	select {
	case ok := <-result:
		return ok
	case <-time.After(2 * time.Second):
		return false
	}
}

func (r *ChatRuntime) sshAllowedOwner(projectID, chatID string, gen int) bool {
	if r == nil || r.stopped {
		return false
	}
	c := r.chat(chatID)
	if c == nil || c.gen != gen || c.meta.ProjectID != projectID {
		return false
	}
	return r.projectLocal(projectID)
}

func (r *ChatRuntime) chatMeta(chatID string) core.Chat {
	if r == nil || r.cfg.Docs == nil {
		return core.Chat{}
	}
	meta, _ := r.cfg.Docs.ChatMeta(chatID)
	return meta
}

func (r *ChatRuntime) hasSSH(projectID string) bool {
	path := r.sshLogsPath()
	if path == "" {
		return false
	}
	if r.cfg.SSHLogs == nil {
		return false
	}
	active, err := r.cfg.SSHLogs.ListActive(path, projectID)
	return err == nil && active
}

func (r *ChatRuntime) projectLocal(projectID string) bool {
	if r == nil || r.cfg.Docs == nil || strings.TrimSpace(projectID) == "" {
		return false
	}
	for _, project := range r.cfg.Docs.ProjectList() {
		if project.ID == projectID {
			return runtimeProjectLocal(project, r.cfg.Docs.DeviceID())
		}
	}
	return false
}

func (r *ChatRuntime) sshLogsPath() string {
	if strings.TrimSpace(r.cfg.Settings) != "" {
		return filepath.Join(filepath.Dir(r.cfg.Settings), "ssh-logs.json")
	}
	settings := core.SettingsPath()
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "ssh-logs.json")
}

func (r *ChatRuntime) closeSSH(c *runtimeSession) {
	if c == nil {
		return
	}
	if c.sshClose != nil {
		c.sshClose()
		c.sshClose = nil
	}
	c.sshLogs = false
}

type runtimeBotResultSession interface {
	BotResult(requestID int, ok bool, payload json.RawMessage, errText string) error
}

func (r *ChatRuntime) handleBotRequest(c *runtimeSession, gen int, ev model.TurnEvent) {
	if c == nil || ev.RequestID <= 0 {
		return
	}
	if _, ok := c.orch.(runtimeBotResultSession); !ok {
		return
	}
	session := c.orch
	if r.cfg.BotTool == nil {
		r.answerBot(c, gen, session, ev.RequestID, nil, errors.New("bot tools are unavailable"))
		return
	}
	chatID, requestID, op, args := c.meta.ID, ev.RequestID, ev.Op, ev.Args
	r.toolWG.Add(1)
	go func() {
		defer r.toolWG.Done()
		value, err := r.cfg.BotTool(r.toolCtx, chatID, op, args)
		if err == nil && r.toolCtx.Err() != nil {
			err = r.toolCtx.Err()
		}
		r.post(func() {
			r.answerBot(c, gen, session, requestID, value, err)
		})
	}()
}

func (r *ChatRuntime) answerBot(c *runtimeSession, gen int, session chatSession, requestID int, value any, callErr error) {
	if r == nil || r.stopped || c == nil || c.gen != gen || c.orch != session {
		return
	}
	bot, ok := session.(runtimeBotResultSession)
	if !ok {
		return
	}
	var raw json.RawMessage
	errText := ""
	if callErr != nil {
		errText = callErr.Error()
	} else if value != nil {
		encoded, err := json.Marshal(value)
		if err != nil {
			errText = err.Error()
		} else {
			raw = encoded
		}
	}
	_ = bot.BotResult(requestID, errText == "", raw, errText)
}

func (r *ChatRuntime) SendBotWork(chatID, sourceBotID, text string, images []core.ChatImage) (bool, error) {
	if r == nil || r.stopped || r.cfg.Docs == nil {
		return false, model.ErrNotReady
	}
	c := r.chat(chatID)
	if c == nil {
		return false, model.ErrRemoteUnknownChat
	}
	text = strings.TrimSpace(text)
	if text == "" && len(images) == 0 {
		return false, nil
	}
	queued := c.busy() || len(c.pending) > 0
	c.meta.ArchivedAt = 0
	r.saveChat(c)
	id := r.appendUser(c, text, images, nil)
	if id == "" {
		return false, model.ErrNotReady
	}
	hostID := strings.TrimSpace(c.meta.HostID)
	if hostID != "" && hostID != strings.TrimSpace(r.cfg.Docs.DeviceID()) {
		return queued, nil
	}
	r.enqueue(c, runtimePending{
		text: text, images: images, id: id,
		sourceBotID: core.NormalizeChatRef(sourceBotID),
	})
	return queued, nil
}

func (r *ChatRuntime) WaitBotTools(ctx context.Context) error {
	if r == nil {
		return nil
	}
	done := make(chan struct{})
	go func() {
		r.toolWG.Wait()
		close(done)
	}()
	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *ChatRuntime) CancelBotTools() {
	if r != nil && r.toolCancel != nil {
		r.toolCancel()
	}
}

func (r *ChatRuntime) chatTurnEnded(c *runtimeSession, itemID, state, sourceBotID string) {
	if r == nil || c == nil || itemID == "" || core.ChatRoleOf(c.meta) == core.ChatRoleBot {
		return
	}
	state = strings.TrimSpace(state)
	if state == "" {
		state = "error"
	}
	if r.cfg.ChatTurnEnded != nil {
		r.cfg.ChatTurnEnded(c.meta, itemID, state, core.NormalizeChatRef(sourceBotID))
	}
	r.turnCompleted(c, itemID, state, sourceBotID)
}

func (r *ChatRuntime) turnCompleted(c *runtimeSession, itemID, state, sourceBotID string) {
	if strings.TrimSpace(sourceBotID) != "" {
		return
	}
	if pendingPermission(c.items) || pendingQuestion(c.items) {
		return
	}
	idle := len(c.pending) == 0
	blocked := c.turn != nil && c.turn.replyAttention != nil && c.turn.replyAttention.Kind == core.ChatReplyBlocked
	if state == "done" && idle && !blocked {
		c.completedTurnID = itemID
	}
	if r.cfg.TurnCompleted == nil {
		return
	}
	r.completedMu.Lock()
	if r.completed == nil {
		r.completed = make(map[string]string)
	}
	if r.completed[c.meta.ID] == itemID {
		r.completedMu.Unlock()
		return
	}
	r.completed[c.meta.ID] = itemID
	r.completedMu.Unlock()
	r.cfg.TurnCompleted(c.meta, itemID, state, core.LastAssistantText(c.items), idle)
}

func (r *ChatRuntime) failPendingBot(c *runtimeSession, err error) {
	if c == nil {
		return
	}
	if c.botWait != nil {
		wait := c.botWait
		c.botWait = nil
		r.finishBotWait(wait, core.BotTurnResult{SessionID: c.meta.SessionID}, err)
	}
	kept := c.pending[:0]
	for _, pending := range c.pending {
		if pending.bot == nil {
			kept = append(kept, pending)
			continue
		}
		r.finishBotWait(pending.bot, core.BotTurnResult{SessionID: c.meta.SessionID}, err)
	}
	c.pending = kept
}
