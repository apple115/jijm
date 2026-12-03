package mobilehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/fsutil"
	"jijm/internal/layerfs"
	"jijm/internal/localstore"
	"jijm/internal/model"
	"jijm/internal/remote"
	"jijm/internal/sshlogs"
)

type SessionConfig struct {
	Docs          *localstore.Service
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
	// ExecStateWritten reports every durable executor state change for a
	// person's row, including rows in Bot chats. The main group host uses it
	// to mirror queued/running/done/error onto the feed and to project one
	// reply when the delivered turn settles.
	ExecStateWritten func(chatID, itemID, state string, attempt int, errText string)
}

type chatSession interface {
	Turn(ctx context.Context, text string, images ...claude.Image) error
	Interrupt(ctx context.Context) error
	SetModel(model string, requestID int) error
	Close() error
	Events() <-chan claude.Message
}

type runtimeSession struct {
	layerFSCwd      string
	meta            core.Chat
	items           []core.ChatItem
	rev             uint64
	docIDs          map[string]string
	commands        []claude.SlashCommand
	models          []claude.ModelInfo
	loaded          bool
	cmdLoaded       bool
	modelsOK        bool
	cmdRev          uint64
	cmdErr          string
	cmdStart        time.Time
	cmdBusy         bool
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
	gen             int
	orch            chatSession
	turn            *runtimeTurn
	pending         []runtimePending
	btw             runtimeBtw
	sshLogs         bool
	sshClose        func()
	sshPending      bool
	botWait         *runtimeBotWait
	replyAttention  *remote.ChatReplyAttention
	lastActivity    time.Time
}

type runtimePending struct {
	text        string
	images      []core.ChatImage
	id          string
	exec        *core.ChatExecTurn
	phone       bool
	bot         *runtimeBotWait
	sourceBotID string
}

type runtimeTurn struct {
	pending        runtimePending
	exec           *core.ChatExecTurn
	replyAttention *remote.ChatReplyAttention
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

type ChatRuntime struct {
	cfg          SessionConfig
	ctx          context.Context
	cancel       context.CancelFunc
	exec         core.ChatExecState
	chats        map[string]*runtimeSession
	unread       map[string]bool
	engineModels map[chatengine.ID][]claude.ModelInfo
	started      bool
	stopped      bool
	execIDs      map[string]bool
	toolCtx      context.Context
	toolCancel   context.CancelFunc
	toolWG       sync.WaitGroup
	completed    map[string]string
	completedMu  sync.Mutex
}

type runtimeStart struct {
	id      chatengine.ID
	opts    claude.Options
	resume  string
	handoff string
}

var startRuntimeSession = func(ctx context.Context, start runtimeStart) (chatSession, error) {
	if start.id == chatengine.Claude || start.id == "" {
		if start.opts.BotChat {
			session, err := claude.StartBot(ctx, start.opts)
			if session == nil {
				return nil, err
			}
			return session, err
		}
		session, err := claude.Start(ctx, start.opts)
		if session == nil {
			return nil, err
		}
		return session, err
	}
	session, err := chatengine.OpenNativeSession(ctx, start.id, start.opts, start.resume, start.handoff)
	if session == nil {
		return nil, err
	}
	return session, err
}

var (
	runtimeTurnTimeout   = 10 * time.Second
	runtimeBtwIdle       = 15 * time.Minute
	runtimeIdleHibernate = time.Hour
	runtimeIdleEvery     = 30 * time.Second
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
	for chatID := range r.execIDs {
		r.pump(chatID)
	}
}

func (r *ChatRuntime) Stop() {
	if r == nil || r.stopped {
		return
	}
	r.stopped = true
	if r.cancel != nil {
		r.cancel()
	}
	if r.toolCancel != nil {
		r.toolCancel()
	}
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
	if docID == "" || docID == core.ChatsDoc || docID == "workspace" {
		metas := r.cfg.Docs.ChatList()
		for _, meta := range metas {
			c := r.chat(meta.ID)
			if c.meta.Updated != meta.Updated || c.meta.Title != meta.Title ||
				c.meta.SessionID != meta.SessionID || c.meta.Model != meta.Model {
				modelChanged := c.meta.Model != meta.Model
				c.meta = meta
				if modelChanged {
					r.restartIdle(c)
				}
			}
			c.dirty = true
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
	if strings.HasPrefix(docID, "chat-") {
		chatID := strings.TrimPrefix(docID, "chat-")
		if c := r.chat(chatID); c != nil {
			c.dirty = true
		}
		r.execIDs[chatID] = true
		r.pump(chatID)
		r.changed()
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

func (r *ChatRuntime) ListState() []ChatListState {
	if r == nil || r.cfg.Docs == nil {
		return nil
	}
	out := make([]ChatListState, 0, len(r.chats))
	for _, meta := range r.cfg.Docs.ChatList() {
		c := r.chat(meta.ID)
		if c == nil {
			continue
		}
		c.meta = meta
		r.loadItems(c)
		out = append(out, ChatListState{
			Meta:            c.meta,
			Items:           append([]core.ChatItem(nil), c.items...),
			Working:         c.working || c.sending || c.starting,
			PendingApproval: pendingPermission(c.items),
			PendingQuestion: pendingQuestion(c.items),
			Unread:          r.unread[c.meta.ID],
			ReplyAttention:  c.replyAttention,
		})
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
		Running: c.sending || c.starting || c.working || len(c.pending) > 0,
		Waiting: pendingPerm || pendingQues,
	}
	if pendingQues {
		state.WaitKind = "question"
	} else if pendingPerm {
		state.WaitKind = "permission"
	}
	return state, true
}

func (r *ChatRuntime) Chat(chatID string) (remote.ChatSnapshot, error) {
	snapshot, resolve, err := r.CaptureChat(chatID)
	if resolve != nil {
		resolve(snapshot.Items)
	}
	return snapshot, err
}

func (r *ChatRuntime) CaptureChat(chatID string) (remote.ChatSnapshot, func([]remote.ChatItem), error) {
	c := r.chat(chatID)
	if c == nil {
		return remote.ChatSnapshot{}, nil, remote.ErrUnknownChat
	}
	r.loadItems(c)
	origin := func() core.ChatFileOrigin { return r.fileOrigin(c.meta) }
	snapshot, resolve := CaptureChat(c.rev, c.items, origin)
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

func (r *ChatRuntime) ChatImage(chatID, itemID string, index int) (remote.ChatImageResult, error) {
	if r == nil || r.cfg.Docs == nil {
		return remote.ChatImageResult{}, remote.ErrNotReady
	}
	if _, ok := r.cfg.Docs.ChatMeta(chatID); !ok {
		return remote.ChatImageResult{}, remote.ErrUnknownChat
	}
	items, err := r.cfg.Docs.LoadChatItems(chatID)
	if err != nil {
		return remote.ChatImageResult{}, remote.ErrNotReady
	}
	meta, _ := r.cfg.Docs.ChatMeta(chatID)
	request, err := CaptureImage(items, itemID, index, func(core.ChatItem) core.ChatFileOrigin {
		return r.fileOrigin(meta)
	})
	if err != nil {
		return remote.ChatImageResult{}, err
	}
	return request.Load(r.cfg.Docs.Blob)
}

func (r *ChatRuntime) ChatFile(chatID, refPath string) (remote.ChatFileResult, error) {
	if r == nil || r.cfg.Docs == nil {
		return remote.ChatFileResult{}, remote.ErrNotReady
	}
	meta, ok := r.cfg.Docs.ChatMeta(chatID)
	if !ok {
		return remote.ChatFileResult{}, remote.ErrUnknownChat
	}
	return LoadChatFile(r.fileOrigin(meta), refPath)
}

func (r *ChatRuntime) SubscribeChat(chatID string) error {
	c := r.chat(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	c.dirty = true
	r.loadItems(c)
	return nil
}

func (r *ChatRuntime) Send(chatID, text, itemID string, uploads []remote.ChatImageUpload) error {
	c := r.chat(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	text = strings.TrimSpace(text)
	if text == "" && len(uploads) == 0 {
		return nil
	}
	images := make([]core.ChatImage, 0, len(uploads))
	for _, upload := range uploads {
		images = append(images, core.ChatImage{Name: upload.Name, MediaType: upload.MediaType, Data: upload.Data})
	}
	itemID = strings.TrimSpace(itemID)
	if itemID != "" && r.cfg.Docs != nil {
		state, exists, err := r.cfg.Docs.ChatItemExec(chatID, itemID)
		if err != nil {
			return err
		}
		if !exists {
			return remote.ErrNotReady
		}
		if len(images) > 0 {
			if err := r.cfg.Docs.PutChatBlobs(chatID, images); err != nil {
				return err
			}
		}
		if state != "" {
			return nil
		}
		r.loadItems(c)
		r.adoptRow(c, itemID)
		if c.sending {
			return remote.ErrBusy
		}
		r.setPhoneExec(c, itemID, "queued", 0, "")
		r.clearChatUnread(chatID)
		r.enqueue(c, runtimePending{text: text, images: images, id: itemID, phone: true})
		return nil
	}
	if c.sending {
		return remote.ErrBusy
	}
	id := r.appendUser(c, text, images)
	if id == "" {
		return remote.ErrNotReady
	}
	r.clearChatUnread(chatID)
	r.enqueue(c, runtimePending{text: text, images: images, id: id})
	return nil
}

func (r *ChatRuntime) NewChat(projectID string) (string, error) {
	return r.newChat(projectID, "", "")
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
	return r.Send(id, message, "", nil)
}

func (r *ChatRuntime) newChat(projectID, title, mode string) (string, error) {
	if r == nil || r.stopped || r.cfg.Docs == nil {
		return "", remote.ErrNotReady
	}
	projectID = strings.TrimSpace(projectID)
	now := time.Now()
	autoTitle := title == ""
	if autoTitle {
		title = core.DefaultChatTitle(len(r.cfg.Docs.ChatList()) + 1)
	}
	meta := core.Chat{
		ID:        core.NewChatID(),
		Title:     title,
		Mode:      mode,
		ProjectID: projectID,
		Created:   now.Unix(),
		Updated:   now.UnixMilli(),
		Role:      core.ChatRoleUser,
		AutoTitle: autoTitle,
	}
	if err := r.cfg.Docs.CreateChatRow(meta); err != nil {
		return "", err
	}
	c := &runtimeSession{meta: meta, docIDs: map[string]string{}, loaded: true, rev: 1}
	r.chats[meta.ID] = c
	r.changed()
	return meta.ID, nil
}

func (r *ChatRuntime) ChatSettings(chatID string) (remote.ChatSettings, error) {
	c := r.chat(chatID)
	if c == nil {
		return remote.ChatSettings{}, remote.ErrUnknownChat
	}
	engineID := runtimeEngine(c.meta)
	mode := claude.NormalizePermissionMode(c.meta.Mode)
	efforts := runtimeEffortChoices(c)
	settings := remote.ChatSettings{
		Engine:       string(engineID),
		EngineName:   engineID.Name(),
		Model:        c.meta.Model,
		ModelName:    r.runtimeModelName(c),
		ModelsLoaded: c.modelsOK,
		Models:       []remote.ChatSettingsChoice{{Name: "默认"}},
		Effort:       c.meta.Effort,
		EffortName:   runtimeEffortName(c.meta.Effort),
		Efforts:      make([]remote.ChatSettingsChoice, 0, len(efforts)),
		Mode:         mode,
		ModeName:     runtimePermissionName(mode),
		Modes:        make([]remote.ChatSettingsMode, 0, len(runtimePermissionChoices)),
		ModelError:   c.modelsErr,
		ModelPending: c.starting || (c.orch == nil && c.sending) || c.modelPending,
	}
	if core.ChatRoleOf(c.meta) == core.ChatRoleUser {
		settings.Engines = make([]remote.ChatSettingsChoice, 0, len(runtimeEngineChoices))
		for _, choice := range runtimeEngineChoices {
			settings.Engines = append(settings.Engines, remote.ChatSettingsChoice{Value: string(choice), Name: choice.Name()})
		}
	}
	for _, model := range c.models {
		name := model.DisplayName
		if name == "" {
			name = model.Value
		}
		settings.Models = append(settings.Models, remote.ChatSettingsChoice{Value: model.Value, Name: name})
	}
	for _, choice := range efforts {
		settings.Efforts = append(settings.Efforts, remote.ChatSettingsChoice{Value: choice, Name: runtimeEffortName(choice)})
	}
	for _, choice := range runtimePermissionChoices {
		settings.Modes = append(settings.Modes, remote.ChatSettingsMode{
			Value: choice, Name: runtimePermissionName(choice), Description: runtimePermissionDescription(choice),
		})
	}
	return settings, nil
}

func (r *ChatRuntime) SetChatModel(chatID, value string) error {
	c := r.chat(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	value = strings.TrimSpace(value)
	if runtimeCatalogEngine(c.meta) {
		if choices := chatengine.CatalogEffortChoices(c.models, value); choices != nil && !slices.Contains(choices, c.meta.Effort) {
			c.meta.Effort = ""
		}
	}
	c.meta.Model = value
	if c.sending || c.working || c.starting {
		c.modelPending = true
	}
	r.saveChat(c)
	r.restartIdle(c)
	return nil
}

func (r *ChatRuntime) SetChatEffort(chatID, value string) error {
	c := r.chat(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	if !slices.Contains(runtimeEffortChoices(c), value) {
		return remote.ErrUnsupported
	}
	c.meta.Effort = strings.TrimSpace(value)
	r.saveChat(c)
	r.restartIdle(c)
	return nil
}

func runtimeEffortChoices(c *runtimeSession) []string {
	if !runtimeCatalogEngine(c.meta) {
		return core.EffortChoices
	}
	model := c.meta.Model
	if model == "" {
		model = c.modelName
	}
	if choices := chatengine.CatalogEffortChoices(c.models, model); choices != nil {
		return choices
	}
	return []string{""}
}

func (r *ChatRuntime) SetChatPermission(chatID, value string) error {
	c := r.chat(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	if !validRuntimePermission(value) {
		return remote.ErrUnsupported
	}
	c.meta.Mode = value
	r.saveChat(c)
	r.restartIdle(c)
	return nil
}

func (r *ChatRuntime) SetChatEngine(chatID, value string) error {
	c := r.chat(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	id := chatengine.ID(strings.ToLower(strings.TrimSpace(value)))
	switch id {
	case "", chatengine.Claude, chatengine.Agy, chatengine.Codex, chatengine.Pi:
	default:
		return remote.ErrUnsupported
	}
	if id == "" {
		id = chatengine.Claude
	}
	if core.ChatRoleOf(c.meta) != core.ChatRoleUser {
		return remote.ErrUnsupported
	}
	current := runtimeEngine(c.meta)
	if current == id {
		return nil
	}
	store := loadRuntimeEngineStore(r.settingsPath())
	record := store.record(chatID)
	ref := record.Engines[string(current)]
	if current == chatengine.Claude {
		ref.ID = c.meta.SessionID
	}
	ref.Through = lastAssistantID(c.items)
	ref.Model = c.meta.Model
	record.Engines[string(current)] = ref
	record.CarryOff = false
	if err := saveRuntimeEngineStore(r.settingsPath(), store); err != nil {
		return err
	}
	if id == chatengine.Claude {
		c.meta.Engine = ""
	} else {
		c.meta.Engine = string(id)
	}
	next := record.Engines[string(id)]
	c.meta.Model = next.Model
	c.modelName = ""
	c.modelPending = false
	c.models = nil
	c.modelsOK = false
	c.modelsErr = ""
	c.commands = nil
	c.cmdLoaded = false
	c.cmdBusy = false
	c.cmdErr = ""
	r.seedEngineModels(c)
	r.saveChat(c)
	r.restartIdle(c)
	if !c.modelsOK && !c.sending && !c.working && !c.starting {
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
	c.models = append([]claude.ModelInfo(nil), cached...)
	c.modelsOK = true
	c.modelsErr = ""
}

func (r *ChatRuntime) ResolveApproval(chatID string, permissionID int, allow bool) error {
	c := r.chat(chatID)
	if c == nil {
		return remote.ErrStale
	}
	for i := range c.items {
		item := &c.items[i]
		if item.Kind != core.ChatPermission || item.PermissionID != permissionID || item.PermissionState != core.PermissionPending {
			continue
		}
		if len(item.Questions) > 0 {
			return remote.ErrUnsupported
		}
		session, ok := c.orch.(interface{ DecidePermission(int, bool) error })
		if !ok {
			return remote.ErrUnsupported
		}
		state := "denied"
		if allow {
			state = "allowed"
		}
		item.PermissionState = state
		r.persistFields(c, item.DocID, map[string]any{"permission_state": state})
		r.persistItems(c)
		if err := session.DecidePermission(permissionID, allow); err != nil {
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
	return remote.ErrStale
}

func (r *ChatRuntime) AnswerQuestion(chatID string, permissionID int, answers map[string]string) error {
	c := r.chat(chatID)
	if c == nil {
		return remote.ErrStale
	}
	for i := range c.items {
		item := &c.items[i]
		if item.Kind != core.ChatPermission || item.PermissionID != permissionID {
			continue
		}
		if len(item.Questions) == 0 {
			return remote.ErrUnsupported
		}
		if item.PermissionState != core.PermissionPending {
			return remote.ErrStale
		}
		valid, ok := runtimeAnswers(item.Questions, answers)
		if !ok {
			return remote.ErrStale
		}
		session, ok := c.orch.(interface {
			AnswerQuestion(int, map[string]string) error
		})
		if !ok {
			return remote.ErrUnsupported
		}
		item.PermissionState = "answered"
		item.QuestionAnswers = valid
		r.persistFields(c, item.DocID, map[string]any{
			"permission_state": "answered", "question_answers": valid,
		})
		r.persistItems(c)
		if err := session.AnswerQuestion(permissionID, valid); err != nil {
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
	return remote.ErrStale
}

func (r *ChatRuntime) InterruptChat(chatID string) error {
	c := r.chat(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	if c.orch == nil || (!c.sending && !c.working) {
		return remote.ErrNotReady
	}
	ctx, cancel := context.WithTimeout(context.Background(), runtimeTurnTimeout)
	defer cancel()
	if err := c.orch.Interrupt(ctx); err != nil {
		return err
	}
	return nil
}

func (r *ChatRuntime) RestartChat(chatID string) error {
	c := r.chat(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	r.restart(c)
	r.flush(c)
	return nil
}

func (r *ChatRuntime) ChatCommandsSnapshot(chatID string) (remote.ChatCommandsResult, error) {
	c := r.chat(chatID)
	if c == nil {
		return remote.ChatCommandsResult{}, remote.ErrUnknownChat
	}
	commands := withRuntimeBtwCommand(c.commands)
	result := remote.ChatCommandsResult{
		Commands: make([]remote.ChatCommand, 0, len(commands)),
		Loaded:   c.cmdLoaded,
		Error:    c.cmdErr,
		Revision: c.cmdRev,
	}
	for _, command := range commands {
		result.Commands = append(result.Commands, remote.ChatCommand{
			Name: command.Name, Description: command.Description, ArgumentHint: command.ArgumentHint,
			Aliases: append([]string(nil), command.Aliases...), Builtin: command.Builtin,
		})
	}
	if c.cmdErr == "" && !c.cmdLoaded && c.modelsErr != "" {
		result.Error = c.modelsErr
	}
	return result, nil
}

func (r *ChatRuntime) RefreshChatCommands(chatID string) error {
	c := r.chat(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	if (c.cmdLoaded && c.modelsOK) || c.cmdBusy {
		return nil
	}
	c.cmdBusy = true
	c.cmdErr = ""
	c.modelsErr = ""
	c.cmdRev++
	c.cmdStart = time.Now()
	if c.orch == nil {
		r.flush(c)
	} else if session, ok := c.orch.(*chatengine.MessageSession); ok && runtimeCatalogEngine(c.meta) {
		go session.RefreshModels()
	}
	return nil
}

func (r *ChatRuntime) ChatBtwSnapshot(chatID string) (remote.ChatBtwState, error) {
	c := r.chat(chatID)
	if c == nil {
		return remote.ChatBtwState{}, remote.ErrUnknownChat
	}
	turns := make([]remote.ChatBtwTurn, 0, len(c.btw.turns))
	for _, turn := range c.btw.turns {
		turns = append(turns, remote.ChatBtwTurn{
			ID: turn.id, Question: turn.question, Answer: turn.answer,
			Tools: append([]string(nil), turn.tools...), Working: turn.working, Error: turn.err,
		})
	}
	return remote.ChatBtwState{
		ChatID: chatID, Version: c.btw.version, Open: c.btw.open,
		Working: c.btw.working, Error: c.btw.err, Turns: turns,
	}, nil
}

func (r *ChatRuntime) SendChatBtw(chatID, text string) error {
	c := r.chat(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	r.sendBtw(c, text)
	return nil
}

func (r *ChatRuntime) InterruptChatBtw(chatID string) error {
	c := r.chat(chatID)
	if c == nil {
		return remote.ErrUnknownChat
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
		return remote.ErrUnknownChat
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
	c := &runtimeSession{meta: meta, docIDs: map[string]string{}, rev: 1, dirty: true}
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
	images, err := r.loadImages(item.Blobs)
	if err != nil {
		r.exec.Settle(chatID, turn, "error", err.Error())
		return
	}
	r.loadItems(c)
	r.ensureRow(c, item, turn.Attempt)
	r.enqueue(c, runtimePending{text: item.Text, images: images, id: item.ItemID, exec: turn, phone: true})
}

func (r *ChatRuntime) loadImages(blobs []doc.BlobRef) ([]core.ChatImage, error) {
	if len(blobs) == 0 {
		return nil, nil
	}
	out := make([]core.ChatImage, 0, len(blobs))
	for _, blob := range blobs {
		data, err := r.cfg.Docs.Blob(blob.BlobID)
		if err != nil {
			return nil, fmt.Errorf("读取附件失败：%w", err)
		}
		out = append(out, core.ChatImage{Name: blob.Name, MediaType: blob.MediaType, Data: data, BlobID: blob.BlobID})
	}
	return out, nil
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
		row.Images = append(row.Images, core.ChatImage{
			Name: blob.Name, MediaType: blob.MediaType, Placeholder: true, BlobID: blob.BlobID,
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
	engine := runtimeEngine(c.meta)
	if core.ChatRoleOf(c.meta) == core.ChatRoleBot {
		engine = chatengine.Claude
	}
	options, resume, handoff := r.options(c, engine)
	c.gen++
	gen := c.gen
	sshProject, sshChat := c.meta.ProjectID, c.meta.ID
	layerFSProject := c.meta.LayerFSProject
	c.starting = true
	c.modelsErr = ""
	c.lastActivity = time.Now()
	r.changed()
	go func() {
		var session chatSession
		var err error
		if layerFSProject != "" {
			path, openErr := layerfs.Open(r.ctx, layerFSProject, sshChat)
			if openErr != nil {
				err = fmt.Errorf("LayerFS 工作区不可用: %w", openErr)
			} else {
				setRuntimeWorkspace(&options, path)
			}
		}
		var sshConfig string
		var sshClose func()
		if err == nil {
			sshConfig, sshClose = r.sshBridge(sshProject, sshChat, gen)
			options.SSHLogsMCPConfig = sshConfig
			session, err = startRuntimeSession(r.ctx, runtimeStart{id: engine, opts: options, resume: resume, handoff: handoff})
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
				r.activeErr(c, err, resume)
				c.modelsErr = err.Error()
				r.notice("Claude 编排器启动失败，可重试："+err.Error(), true)
				r.changed()
				return
			}
			c.orch = session
			if layerFSProject != "" {
				c.layerFSCwd = options.Cwd
			}
			c.ready = false
			c.sshClose = sshClose
			c.sshLogs = sshConfig != ""
			r.readEvents(c, session, gen)
			r.changed()
		})
	}()
}

func setRuntimeWorkspace(options *claude.Options, path string) {
	base := options.Cwd
	prompt := strings.Replace(options.SystemPrompt, claude.EnvironmentPrompt(base), claude.EnvironmentPrompt(path), 1)
	prompt = strings.Replace(prompt, "\nProject cwd: "+base+"\n", "\nProject cwd: "+path+"\n", 1)
	options.SystemPrompt = strings.Replace(prompt, "\n- pass --cwd "+base+"\n", "\n- pass --cwd "+path+"\n", 1)
	options.Cwd = path
}

func (r *ChatRuntime) options(c *runtimeSession, engine chatengine.ID) (claude.Options, string, string) {
	prompt, cwd := r.prompt(c.meta)
	model := strings.TrimSpace(c.meta.Model)
	effort := strings.TrimSpace(c.meta.Effort)
	if core.ChatRoleOf(c.meta) == core.ChatRoleBot {
		snap := r.botSnapshot(c.meta, cwd)
		if model == "" {
			model = strings.TrimSpace(snap.Bot.Model)
		}
		if effort == "" {
			effort = strings.TrimSpace(snap.Bot.Effort)
		}
	}
	if model == "" && engine == chatengine.Claude {
		model = strings.TrimSpace(r.cfg.Model)
	}
	resume, handoff := "", ""
	if engine == chatengine.Claude {
		if core.ChatRoleOf(c.meta) != core.ChatRoleBot {
			resume = strings.TrimSpace(c.meta.SessionID)
		}
	} else {
		store := loadRuntimeEngineStore(r.settingsPath())
		record := store.record(c.meta.ID)
		ref := record.Engines[string(engine)]
		resume = ref.ID
		if ref.ID == "" || ref.Through != "" {
			handoff = runtimeHandoff(c.items, ref.Through, record.CarryOff)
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
	return claude.Options{
		Cwd:                cwd,
		Resume:             resume,
		SystemPrompt:       prompt,
		Model:              model,
		Effort:             effort,
		PermissionMode:     claude.NormalizePermissionMode(c.meta.Mode),
		AutoTitle:          c.meta.AutoTitle,
		ChatID:             c.meta.ID,
		BotChat:            botChat,
		BotContextProvider: botContextProvider,
		ClaudePath:         r.cfg.ClaudePath,
	}, resume, handoff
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
	if project != nil && runtimeProjectLocal(*project, r.cfg.Docs.DeviceID()) && strings.TrimSpace(project.Path) != "" {
		cwd = project.Path
	}
	prompt := claude.SupervisorPrompt + claude.EnvironmentPrompt(cwd)
	if project != nil {
		prompt += core.ProjectPrompt(*project)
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
		Model: meta.Model, Effort: meta.Effort, PermissionMode: claude.NormalizePermissionMode(meta.Mode),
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
	if c == nil || c.sending || c.working || c.starting || r.stopped {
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
	pending := c.pending[0]
	c.pending = c.pending[1:]
	turn := &runtimeTurn{pending: pending, exec: pending.exec}
	c.turn = turn
	c.sending = true
	c.working = true
	if pending.phone && pending.exec == nil && pending.id != "" {
		r.setPhoneExec(c, pending.id, "running", 1, "")
	}
	r.changed()
	if pending.bot != nil {
		pending.bot.sent = true
	}
	images := make([]claude.Image, 0, len(pending.images))
	for _, image := range pending.images {
		images = append(images, claude.Image{MediaType: image.MediaType, Data: image.Data})
	}
	err := c.orch.Turn(r.ctx, pending.text, images...)
	if err != nil {
		c.turn = nil
		c.sending = false
		c.working = false
		if turn.exec != nil {
			r.exec.Settle(c.meta.ID, turn.exec, "error", err.Error())
		} else if turn.pending.phone && turn.pending.id != "" {
			r.setPhoneExec(c, turn.pending.id, "error", 1, err.Error())
		} else if turn.pending.id != "" {
			r.markUndelivered(c, turn.pending.id)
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

func (r *ChatRuntime) readEvents(c *runtimeSession, session chatSession, gen int) {
	go func() {
		for msg := range session.Events() {
			m := msg
			r.post(func() { r.onMessage(c, gen, m) })
		}
		r.post(func() { r.onClosed(c, gen) })
	}()
}

func (r *ChatRuntime) onMessage(c *runtimeSession, gen int, m claude.Message) {
	if r == nil || r.stopped || c == nil || c.gen != gen {
		return
	}
	c.lastActivity = time.Now()
	switch m.Type {
	case "ready":
		c.ready = true
		c.starting = false
		if m.SessionID != "" {
			r.noteClaudeSession(c, m.SessionID)
		}
		r.flush(c)
	case "engine_session":
		if m.SessionID != "" {
			r.noteEngineSession(c, m.SessionID)
		}
	case "commands":
		c.commands = append([]claude.SlashCommand(nil), m.Commands...)
		c.cmdLoaded = true
		c.cmdBusy = false
		c.cmdErr = ""
		c.cmdRev++
		r.changed()
	case "models":
		c.models = append([]claude.ModelInfo(nil), m.Models...)
		c.modelsOK = true
		c.modelsErr = ""
		if len(m.Models) > 0 {
			if r.engineModels == nil {
				r.engineModels = make(map[chatengine.ID][]claude.ModelInfo)
			}
			r.engineModels[runtimeEngine(c.meta)] = append([]claude.ModelInfo(nil), m.Models...)
		}
		if runtimeCatalogEngine(c.meta) {
			c.cmdBusy = false
		}
		r.changed()
	case "model":
		c.modelName = m.Model
		r.changed()
	case "title":
		if strings.TrimSpace(m.Title) != "" && c.meta.AutoTitle {
			c.meta.Title = strings.TrimSpace(m.Title)
			r.saveChat(c)
		}
	case "permission_request":
		r.addPermission(c, m)
	case "permission_expired":
		r.expirePermission(c, m.RequestID)
	case "bot_request":
		r.handleBotRequest(c, gen, m)
	case "event":
		r.applyEvent(c, m.Event)
	case "engine_event":
		r.applyEngineEvent(c, m.EngineEvent)
	case "turn_end":
		r.finishTurn(c, m)
	case "error":
		if strings.TrimSpace(m.Error) != "" {
			if m.Scope == "commands" {
				c.cmdBusy = false
				c.cmdErr = strings.TrimSpace(m.Error)
				c.cmdRev++
			} else if m.Scope == "models" {
				c.modelsErr = strings.TrimSpace(m.Error)
				if runtimeCatalogEngine(c.meta) {
					c.cmdBusy = false
				}
			} else {
				r.notice(strings.TrimSpace(m.Error), true)
			}
			r.changed()
		}
	case "closed":
		r.onClosed(c, gen)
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
	c.ready = false
	c.starting = false
	if c.turn != nil {
		if c.turn.exec != nil {
			r.exec.Settle(c.meta.ID, c.turn.exec, "error", "Claude 编排器已退出")
		} else if c.turn.pending.phone && c.turn.pending.id != "" {
			r.setPhoneExec(c, c.turn.pending.id, "error", 1, "Claude 编排器已退出")
		} else if c.turn.pending.id != "" {
			r.markUndelivered(c, c.turn.pending.id)
		}
		if c.turn.pending.bot != nil {
			if c.botWait == c.turn.pending.bot {
				c.botWait = nil
			}
			r.finishBotWait(c.turn.pending.bot, core.BotTurnResult{}, errors.New("Claude 编排器已退出"))
		}
		r.chatTurnEnded(c, c.turn.pending.id, "error", c.turn.pending.sourceBotID)
		c.turn = nil
	}
	r.failPendingBot(c, errors.New("Claude 编排器已退出"))
	c.sending = false
	c.working = false
	c.gen++
	r.changed()
}

func (r *ChatRuntime) finishTurn(c *runtimeSession, m claude.Message) {
	if c == nil || c.turn == nil {
		return
	}
	turn := c.turn
	state, errText := "done", ""
	if m.IsError {
		state = "error"
		errText = runtimeErrorText(runtimeEngine(c.meta), m.Subtype, "", m.Errors)
	}
	if state == "done" && turn.replyAttention != nil && core.ChatRoleOf(c.meta) != core.ChatRoleBot {
		c.replyAttention = turn.replyAttention
	}
	if state == "error" && turn.exec != nil && turn.exec.Attempt <= 1 && runtimeResumeFailure(c.meta.SessionID, errText) {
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
	if r.cfg.Docs != nil {
		_ = r.cfg.Docs.ClearChatSession(c.meta.ID)
	}
	c.meta.SessionID = ""
	c.turn = nil
	c.sending = false
	c.working = false
	r.exec.Write(c.meta.ID, turn.ItemID, "queued", turn.Attempt+1, "")
	if c.orch != nil {
		_ = c.orch.Close()
		c.orch = nil
		c.ready = false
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
		if active.Attempt <= 1 && runtimeResumeFailure(resume, err.Error()) {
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
	if runtimeResumeFailure(resume, err.Error()) {
		if r.cfg.Docs != nil {
			_ = r.cfg.Docs.ClearChatSession(c.meta.ID)
		}
		c.meta.SessionID = ""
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
	if r.cfg.ExecStateWritten != nil {
		r.cfg.ExecStateWritten(chatID, itemID, state, attempt, errText)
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
	c.meta.SessionID = strings.TrimSpace(sessionID)
	if r.cfg.Docs != nil && c.meta.SessionID != "" {
		_ = r.cfg.Docs.UpdateChatFields(c.meta)
	}
	r.changed()
}

func (r *ChatRuntime) noteEngineSession(c *runtimeSession, sessionID string) {
	if r.cfg.Docs == nil || c.meta.ID == "" {
		return
	}
	store := loadRuntimeEngineStore(r.settingsPath())
	record := store.record(c.meta.ID)
	ref := record.Engines[string(runtimeEngine(c.meta))]
	ref.ID = strings.TrimSpace(sessionID)
	record.Engines[string(runtimeEngine(c.meta))] = ref
	if err := saveRuntimeEngineStore(r.settingsPath(), store); err != nil {
		r.notice("保存引擎会话失败："+err.Error(), true)
	}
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
	if c.sending || c.working || c.starting {
		c.settingsPending = true
		return
	}
	c.settingsPending = false
	c.modelPending = false
	if c.orch != nil {
		_ = c.orch.Close()
		c.orch = nil
		c.ready = false
		c.gen++
	}
	c.modelName = ""
	c.lastActivity = time.Time{}
	r.closeSSH(c)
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
		if r.sessionIdleDue(c, now) {
			r.restartIdle(c)
		}
	}
}

func (r *ChatRuntime) sessionIdleDue(c *runtimeSession, now time.Time) bool {
	if c == nil || c.orch == nil || c.lastActivity.IsZero() {
		return false
	}
	if c.starting || c.sending || c.working || len(c.pending) != 0 {
		return false
	}
	if core.ChatRoleOf(c.meta) == core.ChatRoleBot || runtimeEngine(c.meta) != chatengine.Claude {
		return false
	}
	if pendingPermission(c.items) || pendingQuestion(c.items) {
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
	c.ready = false
	c.starting = false
	c.sending = false
	c.working = false
	c.turn = nil
	c.gen++
	r.changed()
}

func (r *ChatRuntime) appendUser(c *runtimeSession, text string, images []core.ChatImage) string {
	if c == nil || r.cfg.Docs == nil {
		return ""
	}
	row := core.ChatItem{Kind: core.ChatUser, Text: text, Images: images, Time: time.Now()}
	if core.IsDefaultChatTitle(c.meta.Title) {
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
	c.docIDs[itemID] = docID
	c.rev++
	r.changed()
}

func (r *ChatRuntime) finishTool(c *runtimeSession, toolUseID string, content []byte, isErr bool) {
	itemID := "tool:" + toolUseID
	for i := range c.items {
		if c.items[i].ID != itemID {
			continue
		}
		c.items[i].ToolDone = true
		c.items[i].ToolOK = !isErr
		c.items[i].ToolUnknown = false
		c.items[i].ToolSummary = TruncateUTF8(runtimeContentText(content), toolSummaryLimit)
		c.items[i].ToolEnd = time.Now()
		if c.items[i].DocID != "" {
			r.persistFields(c, c.items[i].DocID, map[string]any{
				"tool_done": true, "tool_ok": !isErr, "tool_unknown": false,
				"tool_summary": c.items[i].ToolSummary, "tool_end_ms": c.items[i].ToolEnd.UnixMilli(),
			})
		}
		c.rev++
		r.changed()
		return
	}
}

func (r *ChatRuntime) addPermission(c *runtimeSession, m claude.Message) {
	if m.RequestID <= 0 {
		return
	}
	var payload struct {
		ToolName string          `json:"tool_name"`
		Input    json.RawMessage `json:"input"`
		Note     string          `json:"note"`
		Reason   string          `json:"reason"`
	}
	if len(m.Payload) > 0 {
		_ = json.Unmarshal(m.Payload, &payload)
	}
	tool := strings.TrimSpace(payload.ToolName)
	if tool == "" {
		tool = "tool"
	}
	note := strings.TrimSpace(payload.Note)
	if note == "" {
		note = strings.TrimSpace(payload.Reason)
	}
	id := fmt.Sprintf("permission:%d:%d", c.gen, m.RequestID)
	for i := range c.items {
		if c.items[i].ID == id {
			return
		}
	}
	row := core.ChatItem{
		ID: id, Kind: core.ChatPermission, ToolName: tool,
		ToolDetail:   runtimeToolCommand(tool, payload.Input),
		PermissionID: m.RequestID, PermissionState: core.PermissionPending,
		PermissionNote: note, ReplyTo: c.activeReplyTo(), Time: time.Now(),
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
		origin.Target = core.FilesTarget{Key: project.ID, On: strings.TrimSpace(project.Machine), Root: project.Path}
		if !runtimeProjectLocal(project, r.cfg.Docs.DeviceID()) {
			origin.Target.On = project.Host()
			origin.Err = "project_not_local"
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
}

var runtimeEngineStoreMu sync.Mutex
var runtimeEngineStoreIO = localstore.NewAsyncFileWriter(time.Millisecond)

func loadRuntimeEngineStore(path string) *runtimeEngineStore {
	store := &runtimeEngineStore{Version: 1, Chats: map[string]*runtimeEngineRecord{}}
	if path == "" {
		return store
	}
	runtimeEngineStoreMu.Lock()
	defer runtimeEngineStoreMu.Unlock()
	raw, err := runtimeEngineStoreIO.ReadPendingOrDisk(path)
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
	if decoded.Version == 0 {
		decoded.Version = 1
	}
	return &decoded
}

func saveRuntimeEngineStore(path string, store *runtimeEngineStore) error {
	if path == "" || store == nil {
		return nil
	}
	if store.Version == 0 {
		store.Version = 1
	}
	raw, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	runtimeEngineStoreMu.Lock()
	defer runtimeEngineStoreMu.Unlock()
	return fsutil.WriteFileAtomic(path, raw, fsutil.AtomicWriteOptions{Perm: 0o600, DirPerm: 0o700, NoSync: true})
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

var runtimeEngineChoices = []chatengine.ID{chatengine.Claude, chatengine.Agy, chatengine.Codex, chatengine.Pi}
var runtimePermissionChoices = []string{"auto", "bypassPermissions"}

func runtimeEngine(meta core.Chat) chatengine.ID {
	switch chatengine.ID(strings.ToLower(strings.TrimSpace(meta.Engine))) {
	case chatengine.Agy:
		return chatengine.Agy
	case chatengine.Codex:
		return chatengine.Codex
	case chatengine.Pi:
		return chatengine.Pi
	}
	return chatengine.Claude
}

func runtimeCatalogEngine(meta core.Chat) bool {
	id := runtimeEngine(meta)
	return id == chatengine.Codex || id == chatengine.Pi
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

func lastAssistantID(items []core.ChatItem) string {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == core.ChatAssistant && !items[i].Subagent && items[i].ID != "" {
			return items[i].ID
		}
	}
	return ""
}

func runtimeHandoff(items []core.ChatItem, through string, carryOff bool) string {
	if carryOff {
		return ""
	}
	var lines []string
	total := 0
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if through != "" && item.ID == through {
			break
		}
		if item.Subagent {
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
		if total+len(line) > 8000 && len(lines) > 0 {
			break
		}
		lines = append(lines, line)
		total += len(line) + 1
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return strings.Join(lines, "\n")
}

func runtimeResumeFailure(resume, text string) bool {
	if strings.TrimSpace(resume) == "" {
		return false
	}
	text = strings.ToLower(text)
	return strings.Contains(text, "no conversation found") ||
		strings.Contains(text, "session not found") ||
		strings.Contains(text, "could not resume") ||
		strings.Contains(text, "unable to resume")
}

func runtimeErrorText(engine chatengine.ID, subtype, result string, errs []string) string {
	label := engine.ErrorLabel() + " 错误"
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

func runtimeAnswers(questions []core.ChatQuestion, answers map[string]string) (map[string]string, bool) {
	if len(questions) == 0 || len(answers) == 0 {
		return nil, false
	}
	out := make(map[string]string, len(questions))
	for _, question := range questions {
		answer := strings.TrimSpace(answers[question.Question])
		if answer == "" {
			return nil, false
		}
		out[question.Question] = answer
	}
	if len(out) != len(answers) {
		return nil, false
	}
	return out, true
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

func (r *ChatRuntime) applyEvent(c *runtimeSession, raw []byte) {
	if c == nil || len(raw) == 0 || r.cfg.Docs == nil {
		return
	}
	var msg runtimeSDKMessage
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	switch msg.Type {
	case "assistant":
		if msg.Message == nil {
			return
		}
		subagent := msg.IsSidechain || strings.TrimSpace(msg.ParentToolUseID) != ""
		var blocks []runtimeSDKBlock
		if json.Unmarshal(msg.Message.Content, &blocks) != nil {
			return
		}
		var attention *remote.ChatReplyAttention
		deliverable := c.turn != nil && !subagent
		for i, block := range blocks {
			switch block.Type {
			case "text":
				messageID := strings.TrimSpace(msg.Message.ID)
				if messageID == "" {
					messageID = strings.TrimSpace(msg.UUID)
				}
				id := fmt.Sprintf("as:%s:%d", messageID, i)
				if c.turn != nil && c.turn.pending.bot != nil && !subagent {
					value := strings.TrimSpace(block.Text)
					if value != "" {
						if c.turn.pending.bot.reply.Len() > 0 {
							c.turn.pending.bot.reply.WriteString("\n\n")
						}
						c.turn.pending.bot.reply.WriteString(value)
					}
				}
				r.appendAssistant(c, id, block.Text, subagent)
				if deliverable && attention == nil {
					if intent, docID := core.ParseChatReplyAttention(block.Text), c.docIDs[id]; intent.Kind != "" && docID != "" {
						attention = &remote.ChatReplyAttention{ItemID: docID, Kind: intent.Kind, Summary: intent.Summary}
					}
				}
			case "tool_use":
				deliverable, attention = false, nil
				r.appendTool(c, block.ID, block.Name, block.Input, subagent)
			}
		}
		if c.turn != nil && !subagent {
			c.turn.replyAttention = attention
		}
	case "user":
		if msg.Message == nil {
			return
		}
		if msg.IsCompactSummary {
			id := ""
			if msg.UUID != "" {
				id = "compact:" + msg.UUID
			}
			r.appendAssistant(c, id, runtimeSDKText(msg.Message.Content), false)
			return
		}
		var blocks []runtimeSDKBlock
		if json.Unmarshal(msg.Message.Content, &blocks) != nil {
			return
		}
		for _, block := range blocks {
			if block.Type == "tool_result" {
				r.finishTool(c, block.ToolUseID, block.Content, block.IsError)
			}
		}
	case "result":
		if msg.IsError && strings.TrimSpace(msg.Result) != "" {
			c.modelsErr = strings.TrimSpace(msg.Result)
		}
	}
}

func (r *ChatRuntime) applyEngineEvent(c *runtimeSession, ev *model.ChatEvent) {
	if c == nil || ev == nil || r.cfg.Docs == nil {
		return
	}
	switch ev.Kind {
	case model.TextFinal:
		id := fmt.Sprintf("as:%s:0", strings.TrimSpace(ev.ReplyID))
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
			var attention *remote.ChatReplyAttention
			if intent, docID := core.ParseChatReplyAttention(ev.Text), c.docIDs[id]; intent.Kind != "" && docID != "" {
				attention = &remote.ChatReplyAttention{ItemID: docID, Kind: intent.Kind, Summary: intent.Summary}
			}
			c.turn.replyAttention = attention
		}
	case model.ToolStart:
		if c.turn != nil && !ev.Subagent {
			c.turn.replyAttention = nil
		}
		r.appendTool(c, ev.ToolID, ev.ToolName, ev.Data, ev.Subagent)
	case model.ToolEnd:
		r.finishTool(c, ev.ToolID, ev.Data, ev.Status == model.Failed)
	}
}

type runtimeSDKMessage struct {
	Type             string          `json:"type"`
	UUID             string          `json:"uuid"`
	Message          *runtimeSDKBody `json:"message"`
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	ParentToolUseID  string          `json:"parent_tool_use_id"`
	IsSidechain      bool            `json:"isSidechain"`
	IsCompactSummary bool            `json:"isCompactSummary"`
}

func runtimeSDKText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []runtimeSDKBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.Type == "text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

type runtimeSDKBody struct {
	ID      string          `json:"id"`
	Content json.RawMessage `json:"content"`
}

type runtimeSDKBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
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
		err := session.Turn(ctx, text)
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
		return remote.ErrUnknownChat
	}
	options, _, _ := r.options(c, runtimeEngine(c.meta))
	if c.meta.LayerFSProject != "" {
		if c.layerFSCwd == "" {
			return errors.New("LayerFS 工作区尚未打开")
		}
		setRuntimeWorkspace(&options, c.layerFSCwd)
	}
	options.ForkSession = options.Resume != ""
	options.NoSessionPersistence = true
	options.ChatID = c.meta.ID + ":btw"
	session, err := startRuntimeSession(r.ctx, runtimeStart{id: runtimeEngine(c.meta), opts: options})
	if err != nil {
		return err
	}
	c.btw.gen++
	gen := c.btw.gen
	c.btw.orch = session
	go func() {
		for msg := range session.Events() {
			m := msg
			r.post(func() { r.onBtwMessage(c, gen, m) })
		}
		r.post(func() { r.onBtwClosed(c, gen) })
	}()
	return nil
}

func (r *ChatRuntime) onBtwMessage(c *runtimeSession, gen int, m claude.Message) {
	if r == nil || r.stopped || c == nil || c.btw.gen != gen || !c.btw.open {
		return
	}
	n := len(c.btw.turns)
	switch m.Type {
	case "event":
		if n == 0 || len(m.Event) == 0 {
			return
		}
		var msg runtimeSDKMessage
		if json.Unmarshal(m.Event, &msg) != nil || msg.IsSidechain || strings.TrimSpace(msg.ParentToolUseID) != "" {
			return
		}
		turn := &c.btw.turns[n-1]
		changed := false
		switch msg.Type {
		case "assistant":
			if msg.Message != nil {
				var blocks []runtimeSDKBlock
				if json.Unmarshal(msg.Message.Content, &blocks) == nil {
					var text strings.Builder
					for _, block := range blocks {
						switch block.Type {
						case "text":
							text.WriteString(block.Text)
						case "tool_use":
							runtimeBtwTool(turn, block.Name)
							changed = true
						}
					}
					if value := text.String(); value != "" {
						if turn.answer != "" {
							turn.answer += "\n\n"
						}
						turn.answer += value
						changed = true
					}
				}
			}
		case "result":
			if msg.IsError && msg.Result != "" {
				turn.err = msg.Result
				c.btw.err = msg.Result
				changed = true
			} else if msg.Result != "" && strings.TrimSpace(turn.answer) == "" {
				turn.answer = msg.Result
				changed = true
			}
		}
		if changed {
			c.btw.version++
			r.changed()
		}
	case "turn_end":
		c.btw.working = false
		if n > 0 {
			c.btw.turns[n-1].working = false
			if m.IsError && len(m.Errors) > 0 {
				text := strings.Join(m.Errors, "; ")
				c.btw.turns[n-1].err = text
				c.btw.err = text
			}
		}
		c.btw.version++
		r.armBtwTimer(c, gen)
		r.changed()
	case "error":
		if strings.TrimSpace(m.Error) != "" {
			c.btw.err = m.Error
			if n > 0 {
				c.btw.turns[n-1].err = m.Error
			}
			c.btw.version++
			r.changed()
		}
	case "closed":
		r.onBtwClosed(c, gen)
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

func (r *ChatRuntime) runtimeModelName(c *runtimeSession) string {
	if c == nil {
		return ""
	}
	value := strings.TrimSpace(c.modelName)
	if value == "" {
		value = strings.TrimSpace(c.meta.Model)
	}
	if value == "" && r != nil && runtimeEngine(c.meta) == chatengine.Claude {
		value = strings.TrimSpace(r.cfg.Model)
	}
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

func withRuntimeBtwCommand(commands []claude.SlashCommand) []claude.SlashCommand {
	for _, command := range commands {
		if strings.EqualFold(strings.TrimPrefix(command.Name, "/"), "btw") {
			return commands
		}
	}
	out := make([]claude.SlashCommand, 0, len(commands)+1)
	out = append(out, claude.SlashCommand{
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
		return core.BotTurnResult{}, remote.ErrNotReady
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
			init <- remote.ErrUnknownChat
			return
		}
		if core.ChatRoleOf(c.meta) != core.ChatRoleBot {
			init <- remote.ErrUnsupported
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
		if c.sending || c.working || c.starting {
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
	if c.sending || c.working || c.starting {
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
	config, closeBridge, err := sshlogs.StartBridge(r.ctx, path, projectID, chatID, func(context.Context) bool {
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
	resources, err := sshlogs.List(path, projectID)
	if err != nil {
		return false
	}
	for _, resource := range resources {
		if resource.Active() {
			return true
		}
	}
	return false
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

func (r *ChatRuntime) handleBotRequest(c *runtimeSession, gen int, m claude.Message) {
	if c == nil || m.RequestID <= 0 {
		return
	}
	if _, ok := c.orch.(runtimeBotResultSession); !ok {
		return
	}
	session := c.orch
	if r.cfg.BotTool == nil {
		r.answerBot(c, gen, session, m.RequestID, nil, errors.New("bot tools are unavailable"))
		return
	}
	chatID, requestID, op, args := c.meta.ID, m.RequestID, m.Op, m.Args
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
		return false, remote.ErrNotReady
	}
	c := r.chat(chatID)
	if c == nil {
		return false, remote.ErrUnknownChat
	}
	text = strings.TrimSpace(text)
	if text == "" && len(images) == 0 {
		return false, nil
	}
	queued := c.sending || c.starting || c.working || len(c.pending) > 0
	c.meta.ArchivedAt = 0
	r.saveChat(c)
	id := r.appendUser(c, text, images)
	if id == "" {
		return false, remote.ErrNotReady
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
	if r.cfg.TurnCompleted == nil || strings.TrimSpace(sourceBotID) != "" {
		return
	}
	if pendingPermission(c.items) || pendingQuestion(c.items) {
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
	r.cfg.TurnCompleted(c.meta, itemID, state, core.LastAssistantText(c.items), len(c.pending) == 0)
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
