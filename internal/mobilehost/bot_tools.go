package mobilehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "golang.org/x/image/webp"

	"jijm/internal/core"
	"jijm/internal/core/bottools"
	"jijm/internal/localstore"
	"jijm/internal/memory"
)

const (
	botOpProjectBoard  = "project_board"
	botOpChatList      = "chat_list"
	botOpChatRead      = "chat_read"
	botOpChatNew       = "chat_new"
	botOpChatSend      = "chat_send"
	botOpChatRename    = "chat_rename"
	botOpChatArchive   = "chat_archive"
	botOpChatInterrupt = "chat_interrupt"
	botOpChatWatch     = "chat_watch"
	botOpRemember      = "remember"
	botOpHistorySearch = "history_search"
	botOpMemorySearch  = "memory_search"
	botOpGoalUpdate    = "goal_update"
	botOpTerminalRead  = "terminal_read"
	botOpWait          = "wait"
	botOpNotify        = "notify"
)

const (
	botToolMaxImages       = 8
	botToolMaxImagesBytes  = 10 << 20
	botToolChatTitleRunes  = 64
	botToolWaitMinMinutes  = 1
	botToolWaitMaxMinutes  = 24 * 60
	botToolWaitReasonRunes = 500
	botGoalCheckEvery      = 30 * time.Minute
	botGoalCheckEvent      = "goal.check"
)

var (
	ErrBotToolUnknownOp   = errors.New("mobilehost: unknown bot tool")
	ErrBotToolNotBotChat  = bottools.ErrNotBotChat
	ErrBotToolScope       = bottools.ErrScope
	ErrBotToolPolicy      = bottools.ErrPolicy
	ErrBotToolUnavailable = errors.New("mobilehost: bot tools are unavailable")
)

type BotToolChatState struct {
	Running  bool
	Waiting  bool
	WaitKind string
}

type BotToolConfig struct {
	Runs          func() []core.Run
	Terminals     func(projectID string) []core.BotBoardTerminal
	Send          func(ctx context.Context, chatID, sourceBotID, text string, images []core.ChatImage) (queued bool, err error)
	Interrupt     func(ctx context.Context, chatID string) (runs []string, err error)
	ReadTerminal  func(ctx context.Context, projectID, address string, lines int) (text string, truncated bool, err error)
	WorkChatState func(chatID string) (BotToolChatState, bool)
	Memory        func() (*memory.Store, error)
	Now           func() time.Time
	Stopping      func() bool
	// WorkChatCreated runs after a Bot opens a work chat. It is how a main
	// group delivery records the new chat as an acceptance association.
	WorkChatCreated func(botChatID, workChatID, title string)
	UpsertTimer     func(projectID, botID, chatID, timerID, eventType string, at time.Time, payload json.RawMessage) error
	CancelTimer     func(projectID, botID, timerID string) error
	Notify          func(ctx context.Context, title, body, url string) error
}

type BotTools struct {
	docs *localstore.Service
	cfg  BotToolConfig
}

func NewBotTools(docs *localstore.Service, cfg BotToolConfig) *BotTools {
	return &BotTools{docs: docs, cfg: cfg}
}

type botToolScope = bottools.Scope

func (t *BotTools) Handle(ctx context.Context, botChatID, op string, args json.RawMessage) (any, error) {
	if t == nil || t.docs == nil {
		return nil, ErrBotToolUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scope, err := t.resolveScope(botChatID)
	if err != nil {
		return nil, err
	}
	op = strings.ToLower(strings.TrimSpace(op))
	switch op {
	case botOpProjectBoard:
		return t.projectBoard(scope, args)
	case botOpChatList:
		return t.chatList(scope, args)
	case botOpChatRead:
		return t.chatRead(scope, args)
	case botOpChatNew:
		return t.chatNew(ctx, scope, args)
	case botOpChatSend:
		return t.chatSend(ctx, scope, args)
	case botOpChatRename:
		return t.chatRename(scope, args)
	case botOpChatArchive:
		return t.chatArchive(scope, args)
	case botOpChatInterrupt:
		return t.chatInterrupt(ctx, scope, args)
	case botOpChatWatch:
		return t.chatWatch(scope, args)
	case botOpRemember:
		return t.remember(scope, args)
	case botOpHistorySearch:
		return t.historySearch(ctx, scope, args)
	case botOpMemorySearch:
		return t.memorySearch(scope, args)
	case botOpGoalUpdate:
		return t.goalUpdate(scope, args)
	case botOpTerminalRead:
		return t.terminalRead(ctx, scope, args)
	case botOpWait:
		return t.wait(scope, args)
	case botOpNotify:
		return t.notify(ctx, scope, args)
	}
	return nil, fmt.Errorf("%w: %q", ErrBotToolUnknownOp, op)
}

func (t *BotTools) project(projectID string) (core.Project, bool) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return core.Project{}, false
	}
	for _, project := range t.docs.ProjectList() {
		if strings.TrimSpace(project.ID) == projectID {
			return project, true
		}
	}
	return core.Project{}, false
}

func (t *BotTools) now() time.Time {
	if t.cfg.Now != nil {
		return t.cfg.Now()
	}
	return time.Now()
}

func (t *BotTools) stopping() bool {
	return t.cfg.Stopping != nil && t.cfg.Stopping()
}

func (t *BotTools) memoryStore() (*memory.Store, error) {
	if t.cfg.Memory != nil {
		return t.cfg.Memory()
	}
	root, err := core.BotMemoryRoot()
	if err != nil {
		return nil, err
	}
	return memory.Open(root)
}

func (t *BotTools) resolveScope(botChatID string) (botToolScope, error) {
	id := core.NormalizeChatRef(botChatID)
	if id == "" {
		return botToolScope{}, fmt.Errorf("%w: bot chat id is empty", ErrBotToolNotBotChat)
	}
	meta, ok := t.docs.ChatMeta(id)
	if !ok {
		return botToolScope{}, fmt.Errorf("%w: chat %q is not loaded", ErrBotToolNotBotChat, botChatID)
	}
	if core.ChatRoleOf(meta) != core.ChatRoleBot {
		return botToolScope{}, fmt.Errorf("%w: chat %q is %s", ErrBotToolNotBotChat, id, core.ChatRoleOf(meta))
	}
	projectID := strings.TrimSpace(meta.ProjectID)
	if projectID == "" {
		return botToolScope{}, fmt.Errorf("%w: bot chat %q has no project", ErrBotToolScope, id)
	}
	project, ok := t.project(projectID)
	if !ok {
		return botToolScope{}, fmt.Errorf("%w: bot project %q is not loaded", ErrBotToolScope, projectID)
	}
	deviceID := strings.TrimSpace(t.docs.DeviceID())
	if !runtimeProjectLocal(project, deviceID) || !botToolLocalChat(meta, deviceID) {
		return botToolScope{}, fmt.Errorf("%w: bot chat %q is bound to another host", ErrBotToolScope, id)
	}
	botID := core.NormalizeChatRef(meta.BotID)
	if botID == "" {
		botID = core.NormalizeChatRef(projectID)
	}
	bot, ok := botByKeyFold(project, botID)
	if !ok {
		if botID != core.NormalizeChatRef(projectID) {
			return botToolScope{}, fmt.Errorf("%w: bot %q is not in project %q", ErrBotToolScope, botID, projectID)
		}
		bot = core.DefaultBot(projectID, t.now())
	}
	return botToolScope{
		BotChatID: id,
		BotID:     botID,
		ProjectID: projectID,
		Project:   project,
		Bot:       bot,
		Turn:      t.botTurn(id),
	}, nil
}

func (t *BotTools) botTurn(chatID string) int {
	items, err := t.docs.LoadChatItems(chatID)
	if err != nil {
		return 1
	}
	n := 0
	for _, item := range items {
		if item.Kind == core.ChatUser {
			n++
		}
	}
	if n < 1 {
		n = 1
	}
	return n
}

func (t *BotTools) chatInScope(scope botToolScope, raw string) (core.Chat, error) {
	id := core.NormalizeChatRef(raw)
	if id == "" {
		return core.Chat{}, fmt.Errorf("%w: chat_id is required", ErrBotToolScope)
	}
	meta, ok := t.docs.ChatMeta(id)
	if !ok {
		return core.Chat{}, fmt.Errorf("%w: chat %q is not loaded", ErrBotToolScope, raw)
	}
	if strings.TrimSpace(meta.ProjectID) != scope.ProjectID {
		return core.Chat{}, fmt.Errorf("%w: chat %q belongs to project %q", ErrBotToolScope, id, strings.TrimSpace(meta.ProjectID))
	}
	return meta, nil
}

func botToolLocalChat(meta core.Chat, deviceID string) bool {
	hostID := strings.TrimSpace(meta.HostID)
	return hostID == "" || hostID == deviceID
}

func (t *BotTools) boardChat(meta core.Chat) core.BoardChat {
	items, err := t.docs.LoadChatItems(meta.ID)
	if err != nil {
		items = nil
	}
	return t.applyWorkChatState(meta, boardChatFromHeadless(meta, items))
}

func (t *BotTools) applyWorkChatState(meta core.Chat, board core.BoardChat) core.BoardChat {
	if t.cfg.WorkChatState == nil || core.ChatRoleOf(meta) != core.ChatRoleWork {
		return board
	}
	live, ok := t.cfg.WorkChatState(meta.ID)
	if !ok {
		return board
	}
	board.Running = live.Running
	board.Waiting = live.Waiting
	board.WaitKind = ""
	if live.Waiting {
		board.WaitKind = strings.TrimSpace(live.WaitKind)
	}
	return board
}

func (t *BotTools) runs() []core.Run {
	if t.cfg.Runs == nil {
		return nil
	}
	return t.cfg.Runs()
}

func (t *BotTools) boardChats() []core.BoardChat {
	metas := t.docs.ChatList()
	out := make([]core.BoardChat, 0, len(metas))
	for _, meta := range metas {
		out = append(out, t.boardChat(meta))
	}
	return out
}

func (t *BotTools) liveRuns(chatID string, runs []core.Run) []string {
	var out []string
	for _, run := range runs {
		if strings.TrimSpace(run.ChatID) != chatID {
			continue
		}
		if strings.ToLower(strings.TrimSpace(run.State)) == "live" {
			out = append(out, run.ID)
		}
	}
	return out
}

func botToolTime(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339Nano)
}

func decodeBotToolArgs(raw json.RawMessage, v any) error {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%w: decode arguments: %v", ErrBotToolPolicy, err)
	}
	return nil
}

func normalizeBotToolLimit(limit, def, max int) int {
	if limit <= 0 {
		limit = def
	}
	if limit > max {
		limit = max
	}
	return limit
}

func normalizeBotToolRefs(refs []string) []string {
	seen := make(map[string]bool, len(refs))
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		if ref == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		out = append(out, ref)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cleanBotToolName(raw string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
}

func normalizeBotToolTitle(raw string) (string, error) {
	name := cleanBotToolName(raw)
	if name == "" {
		return "", fmt.Errorf("%w: title is required", ErrBotToolPolicy)
	}
	if len([]rune(name)) > botToolChatTitleRunes {
		return "", fmt.Errorf("%w: title is longer than %d characters", ErrBotToolPolicy, botToolChatTitleRunes)
	}
	return name, nil
}

func botToolMemorySource(botChatID string, turn int) string {
	if turn < 1 {
		turn = 1
	}
	return fmt.Sprintf("chat/%s turn %d", strings.TrimSpace(botChatID), turn)
}

type botToolBoardResult = bottools.BoardResult

func (t *BotTools) projectBoard(scope botToolScope, args json.RawMessage) (any, error) {
	out, err := bottools.ProjectBoard(t, scope, args)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type botToolChatListResult = bottools.ChatListResult

func (t *BotTools) chatList(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.ChatList(t, scope, raw)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type botToolChatReadResult = bottools.ChatReadResult

func (t *BotTools) chatRead(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.ChatRead(t, scope, raw)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type botToolChatNewResult struct {
	ChatID      string `json:"chat_id"`
	Title       string `json:"title"`
	Role        string `json:"role"`
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name,omitempty"`
	Placement   string `json:"placement"`
}

func (t *BotTools) chatNew(ctx context.Context, scope botToolScope, raw json.RawMessage) (any, error) {
	var args struct {
		Title   string   `json:"title"`
		Brief   string   `json:"brief"`
		Message string   `json:"message,omitempty"`
		Images  []string `json:"images"`
	}
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	if t.stopping() {
		return nil, fmt.Errorf("%w: the app is shutting down", ErrBotToolPolicy)
	}
	title, err := normalizeBotToolTitle(args.Title)
	if err != nil {
		return nil, err
	}
	brief := strings.TrimSpace(args.Brief)
	if brief == "" {
		brief = strings.TrimSpace(args.Message)
	}
	if brief == "" {
		return nil, fmt.Errorf("%w: brief is required: state goal, constraints, acceptance and the report wanted back", ErrBotToolPolicy)
	}
	images, err := t.toolImages(args.Images)
	if err != nil {
		return nil, err
	}
	if t.cfg.Send == nil {
		return nil, ErrBotToolUnavailable
	}
	id := core.NewChatID()
	for i := 0; i < 100; i++ {
		if _, exists := t.docs.ChatMeta(id); !exists {
			break
		}
		id = core.NewChatID()
	}
	hostID, hostName := t.docs.ChatHostBinding(scope.ProjectID)
	if hostID == "" {
		hostID = t.docs.DeviceID()
	}
	now := t.now()
	meta := core.Chat{
		ID:         id,
		Title:      title,
		ProjectID:  scope.ProjectID,
		Role:       core.ChatRoleWork,
		BotID:      scope.BotID,
		ParentChat: scope.BotChatID,
		HostID:     hostID,
		Host:       hostName,
		Mode:       "auto",
		Created:    now.Unix(),
		Updated:    now.UnixMilli(),
		AutoTitle:  true,
	}
	if err := t.docs.CreateChatRow(meta); err != nil {
		return nil, err
	}
	if t.cfg.WorkChatCreated != nil {
		t.cfg.WorkChatCreated(scope.BotChatID, meta.ID, meta.Title)
	}
	if _, err := t.cfg.Send(ctx, meta.ID, scope.BotID, brief, images); err != nil {
		return nil, err
	}
	return botToolChatNewResult{
		ChatID:      meta.ID,
		Title:       meta.Title,
		Role:        core.ChatRoleWork,
		ProjectID:   scope.ProjectID,
		ProjectName: scope.Project.Name,
		Placement:   "project/" + scope.ProjectID,
	}, nil
}

type botToolChatSendResult struct {
	ChatID string `json:"chat_id"`
	Sent   bool   `json:"sent"`
	Queued bool   `json:"queued"`
}

func (t *BotTools) chatSend(ctx context.Context, scope botToolScope, raw json.RawMessage) (any, error) {
	var args struct {
		ChatID  string   `json:"chat_id"`
		Text    string   `json:"text"`
		Message string   `json:"message,omitempty"`
		Images  []string `json:"images"`
	}
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	args.Text = strings.TrimSpace(args.Text)
	if args.Text == "" {
		args.Text = strings.TrimSpace(args.Message)
	}
	if args.ChatID == "" {
		return nil, fmt.Errorf("%w: chat_id is required", ErrBotToolPolicy)
	}
	if args.Text == "" {
		return nil, fmt.Errorf("%w: text is required", ErrBotToolPolicy)
	}
	images, err := t.toolImages(args.Images)
	if err != nil {
		return nil, err
	}
	meta, err := t.chatInScope(scope, args.ChatID)
	if err != nil {
		return nil, err
	}
	if core.ChatRoleOf(meta) != core.ChatRoleWork {
		return nil, fmt.Errorf("%w: chat_send only appends to a work chat, not a %s chat", ErrBotToolPolicy, core.ChatRoleOf(meta))
	}
	if owner := core.NormalizeChatRef(meta.BotID); owner != "" && owner != scope.BotID {
		return nil, fmt.Errorf("%w: chat %q belongs to another bot", ErrBotToolPolicy, meta.ID)
	}
	if t.stopping() {
		return nil, fmt.Errorf("%w: the app is shutting down", ErrBotToolPolicy)
	}
	if t.cfg.Send == nil {
		return nil, ErrBotToolUnavailable
	}
	queued, err := t.cfg.Send(ctx, meta.ID, scope.BotID, args.Text, images)
	if err != nil {
		return nil, err
	}
	return botToolChatSendResult{ChatID: meta.ID, Sent: true, Queued: queued}, nil
}

func (t *BotTools) chatRename(scope botToolScope, raw json.RawMessage) (any, error) {
	var args struct {
		ChatID string `json:"chat_id"`
		Title  string `json:"title"`
	}
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	if args.ChatID == "" {
		return nil, fmt.Errorf("%w: chat_id is required", ErrBotToolPolicy)
	}
	title, err := normalizeBotToolTitle(args.Title)
	if err != nil {
		return nil, err
	}
	meta, err := t.chatInScope(scope, args.ChatID)
	if err != nil {
		return nil, err
	}
	if core.ChatRoleOf(meta) == core.ChatRoleBot {
		return nil, fmt.Errorf("%w: the bot chat's title belongs to the project", ErrBotToolPolicy)
	}
	if meta.Title == title {
		return struct {
			ChatID string `json:"chat_id"`
			Title  string `json:"title"`
		}{ChatID: meta.ID, Title: title}, nil
	}
	meta.Title = title
	if err := t.docs.UpdateChatFields(meta); err != nil {
		return nil, err
	}
	return struct {
		ChatID string `json:"chat_id"`
		Title  string `json:"title"`
	}{ChatID: meta.ID, Title: title}, nil
}

type botToolChatArchiveArgs struct {
	ChatIDs  []string `json:"chat_ids"`
	ChatID   string   `json:"chat_id,omitempty"`
	Archived *bool    `json:"archived"`
}

type botToolChatArchiveItem struct {
	ChatID   string `json:"chat_id"`
	Title    string `json:"title,omitempty"`
	OK       bool   `json:"ok"`
	Archived bool   `json:"archived"`
	Changed  bool   `json:"changed"`
	Reason   string `json:"reason,omitempty"`
}

type botToolChatArchiveResult struct {
	Archived  bool                     `json:"archived"`
	Succeeded int                      `json:"succeeded"`
	Failed    int                      `json:"failed"`
	Results   []botToolChatArchiveItem `json:"results"`
}

func (t *BotTools) chatArchive(scope botToolScope, raw json.RawMessage) (any, error) {
	var args botToolChatArchiveArgs
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	if len(args.ChatIDs) == 0 && strings.TrimSpace(args.ChatID) != "" {
		args.ChatIDs = []string{args.ChatID}
	}
	args.ChatIDs = normalizeBotToolRefs(args.ChatIDs)
	if len(args.ChatIDs) == 0 {
		return nil, fmt.Errorf("%w: chat_ids is required", ErrBotToolPolicy)
	}
	archived := true
	if args.Archived != nil {
		archived = *args.Archived
	}
	now := t.now()
	runs := t.runs()
	out := botToolChatArchiveResult{
		Archived: archived,
		Results:  make([]botToolChatArchiveItem, 0, len(args.ChatIDs)),
	}
	for _, id := range args.ChatIDs {
		item := botToolChatArchiveItem{ChatID: id}
		meta, err := t.chatInScope(scope, id)
		if err != nil {
			item.Reason = err.Error()
			out.Failed++
			out.Results = append(out.Results, item)
			continue
		}
		item.Title = meta.Title
		changed, err := t.archiveChat(meta, archived, now, runs)
		if err != nil {
			item.Reason = err.Error()
			out.Failed++
			out.Results = append(out.Results, item)
			continue
		}
		persisted, ok := t.docs.ChatMeta(meta.ID)
		if !ok {
			item.Reason = "chat row disappeared while archiving"
			out.Failed++
			out.Results = append(out.Results, item)
			continue
		}
		item.OK = true
		item.Archived = persisted.ArchivedAt > 0
		item.Changed = changed
		out.Succeeded++
		out.Results = append(out.Results, item)
	}
	return out, nil
}

func (t *BotTools) archiveChat(meta core.Chat, archived bool, now time.Time, runs []core.Run) (bool, error) {
	if archived {
		if meta.ArchivedAt > 0 {
			return false, nil
		}
		if core.ChatRoleOf(meta) == core.ChatRoleBot {
			return false, fmt.Errorf("%w: a bot chat cannot be archived", ErrBotToolPolicy)
		}
		board := t.boardChat(meta)
		if board.Running {
			return false, fmt.Errorf("%w: the chat is running", ErrBotToolPolicy)
		}
		if board.Waiting {
			return false, fmt.Errorf("%w: the chat is waiting for the person", ErrBotToolPolicy)
		}
		if len(t.liveRuns(meta.ID, runs)) > 0 {
			return false, fmt.Errorf("%w: a worker run is live", ErrBotToolPolicy)
		}
		meta.ArchivedAt = now.UnixMilli()
		return true, t.docs.UpdateChatFields(meta)
	}
	if meta.ArchivedAt == 0 {
		return false, nil
	}
	meta.ArchivedAt = 0
	return true, t.docs.UpdateChatFields(meta)
}

type botToolChatInterruptResult struct {
	ChatID      string   `json:"chat_id"`
	Interrupted bool     `json:"interrupted"`
	Runs        []string `json:"runs"`
}

func (t *BotTools) chatInterrupt(ctx context.Context, scope botToolScope, raw json.RawMessage) (any, error) {
	var args struct {
		ChatID string `json:"chat_id"`
	}
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	if args.ChatID == "" {
		return nil, fmt.Errorf("%w: chat_id is required", ErrBotToolPolicy)
	}
	meta, err := t.chatInScope(scope, args.ChatID)
	if err != nil {
		return nil, err
	}
	runs := t.runs()
	board := t.boardChat(meta)
	running := board.Running || len(t.liveRuns(meta.ID, runs)) > 0
	if core.ChatRoleOf(meta) != core.ChatRoleWork {
		return nil, fmt.Errorf("%w: a %s chat can never be interrupted by the bot", ErrBotToolPolicy, core.ChatRoleOf(meta))
	}
	owner := core.NormalizeChatRef(meta.BotID)
	if owner == "" || owner != scope.BotID {
		return nil, fmt.Errorf("%w: chat %q was not created by this bot", ErrBotToolPolicy, meta.ID)
	}
	if strings.TrimSpace(meta.ProjectID) != scope.ProjectID {
		return nil, fmt.Errorf("%w: chat %q belongs to another project", ErrBotToolScope, meta.ID)
	}
	if !running {
		return nil, fmt.Errorf("%w: chat %q is not running", ErrBotToolPolicy, meta.ID)
	}
	if t.cfg.Interrupt == nil {
		return nil, ErrBotToolUnavailable
	}
	live, err := t.cfg.Interrupt(ctx, meta.ID)
	if err != nil {
		return nil, err
	}
	if live == nil {
		live = []string{}
	}
	return botToolChatInterruptResult{ChatID: meta.ID, Interrupted: true, Runs: live}, nil
}

func (t *BotTools) chatWatch(scope botToolScope, raw json.RawMessage) (any, error) {
	var args struct {
		ChatID string `json:"chat_id"`
	}
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	if args.ChatID == "" {
		return nil, fmt.Errorf("%w: chat_id is required", ErrBotToolPolicy)
	}
	meta, err := t.chatInScope(scope, args.ChatID)
	if err != nil {
		return nil, err
	}
	if meta.ID == scope.BotChatID {
		return nil, fmt.Errorf("%w: a bot chat cannot watch itself", ErrBotToolPolicy)
	}
	root, err := core.BotRuntimeRootFor(scope.ProjectID, scope.BotID)
	if err != nil {
		return nil, err
	}
	if core.ChatRoleOf(meta) == core.ChatRoleWork && core.NormalizeChatRef(meta.BotID) == scope.BotID &&
		core.NormalizeChatRef(meta.ParentChat) != "" {
		watches, err := core.LoadBotWatches(root)
		if err != nil {
			return nil, err
		}
		return core.BotWatchResult{ChatID: meta.ID, Watching: true, Added: false,
			Watched: len(watches), Limit: core.BotWatchLimit}, nil
	}
	result, err := core.RegisterBotWatch(root, scope.ProjectID, scope.BotID, meta.ID, t.now(), core.BotWatchLimit)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBotToolPolicy, err)
	}
	return result, nil
}

type botToolRememberResult = bottools.RememberResult

func (t *BotTools) remember(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.Remember(t, scope, raw, t.now())
	if err != nil {
		return nil, err
	}
	return out, nil
}

type botToolHistoryResult = bottools.HistoryResult

func (t *BotTools) historySearch(ctx context.Context, scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.HistorySearch(ctx, t, scope, raw)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type botToolMemoryResult = bottools.MemoryResult

func (t *BotTools) memorySearch(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.MemorySearch(t, scope, raw)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type botToolGoalStep struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

type botToolGoalArgs struct {
	GoalID      string             `json:"goal_id"`
	Title       *string            `json:"title"`
	Status      *string            `json:"status"`
	Plan        *[]botToolGoalStep `json:"plan"`
	Progress    *string            `json:"progress"`
	LinkedChats *[]string          `json:"linked_chats"`
	LinkedRuns  *[]string          `json:"linked_runs"`
}

type botToolGoalResult struct {
	GoalID      string            `json:"goal_id"`
	ProjectID   string            `json:"project_id"`
	Title       string            `json:"title"`
	Status      string            `json:"status"`
	Plan        []botToolGoalStep `json:"plan"`
	Progress    []string          `json:"progress"`
	LinkedChats []string          `json:"linked_chats,omitempty"`
	LinkedRuns  []string          `json:"linked_runs,omitempty"`
	Source      string            `json:"source"`
	Created     string            `json:"created"`
	Updated     string            `json:"updated"`
	CreatedNew  bool              `json:"created_new"`
	NextCheck   string            `json:"next_check,omitempty"`
}

func (t *BotTools) goalUpdate(scope botToolScope, raw json.RawMessage) (any, error) {
	var args botToolGoalArgs
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	args.GoalID = strings.TrimSpace(args.GoalID)
	if args.LinkedChats != nil {
		for _, id := range *args.LinkedChats {
			if _, err := t.chatInScope(scope, id); err != nil {
				return nil, err
			}
		}
	}
	runs := t.runs()
	if args.LinkedRuns != nil {
		for _, id := range *args.LinkedRuns {
			id = strings.TrimSpace(id)
			if id == "" {
				return nil, fmt.Errorf("%w: linked run id is empty", ErrBotToolPolicy)
			}
			var found *core.Run
			for i := range runs {
				if runs[i].ID == id {
					found = &runs[i]
					break
				}
			}
			if found == nil {
				return nil, fmt.Errorf("%w: run %q is not loaded", ErrBotToolScope, id)
			}
			project := strings.TrimSpace(found.Project)
			if project != "" && project != scope.ProjectID {
				return nil, fmt.Errorf("%w: run %q belongs to project %q", ErrBotToolScope, id, project)
			}
			if project == "" && strings.TrimSpace(found.ChatID) != "" {
				if _, err := t.chatInScope(scope, found.ChatID); err != nil {
					return nil, err
				}
			}
		}
	}
	store, err := t.memoryStore()
	if err != nil {
		return nil, err
	}
	now := t.now()
	goal := memory.Goal{ProjectID: scope.ProjectID, BotID: scope.BotID, Status: memory.GoalActive}
	created := true
	if args.GoalID != "" {
		existing, err := store.GetGoal(scope.ProjectID, scope.BotID, args.GoalID)
		if err != nil {
			return nil, err
		}
		goal = existing
		created = false
	}
	goal, err = botToolApplyGoal(goal, args, scope.ProjectID, botToolMemorySource(scope.BotChatID, scope.Turn), now)
	if err != nil {
		return nil, err
	}
	saved, err := store.SaveGoal(goal)
	if err != nil {
		return nil, err
	}
	nextCheck, _ := t.syncGoalCheck(scope, saved, now)
	out := botToolGoalResult{
		GoalID:      saved.ID,
		ProjectID:   saved.ProjectID,
		Title:       saved.Title,
		Status:      string(saved.Status),
		Plan:        make([]botToolGoalStep, 0, len(saved.Plan)),
		Progress:    make([]string, 0, len(saved.Progress)),
		LinkedChats: saved.Chats,
		LinkedRuns:  saved.Runs,
		Source:      saved.Source,
		Created:     botToolTime(saved.Created),
		Updated:     botToolTime(saved.Updated),
		CreatedNew:  created,
	}
	for _, step := range saved.Plan {
		out.Plan = append(out.Plan, botToolGoalStep{Text: step.Text, Done: step.Done})
	}
	for _, progress := range saved.Progress {
		out.Progress = append(out.Progress, progress.Conclusion)
	}
	if !nextCheck.IsZero() {
		out.NextCheck = botToolTime(nextCheck)
	}
	return out, nil
}

func (t *BotTools) syncGoalCheck(scope botToolScope, goal memory.Goal, now time.Time) (time.Time, error) {
	id := "goal-" + goal.ID
	if !goal.IsActive() || len(goal.OpenSteps()) == 0 {
		if t.cfg.CancelTimer != nil {
			if err := t.cfg.CancelTimer(scope.ProjectID, scope.BotID, id); err != nil {
				return time.Time{}, err
			}
		}
		return time.Time{}, nil
	}
	if t.cfg.UpsertTimer == nil {
		return time.Time{}, nil
	}
	payload, err := json.Marshal(map[string]string{
		"kind":    "goal",
		"goal_id": goal.ID,
		"title":   goal.Title,
	})
	if err != nil {
		return time.Time{}, err
	}
	at := now.Add(botGoalCheckEvery)
	if err := t.cfg.UpsertTimer(scope.ProjectID, scope.BotID, scope.BotChatID, id, botGoalCheckEvent, at, payload); err != nil {
		return time.Time{}, err
	}
	return at, nil
}

func botToolApplyGoal(goal memory.Goal, args botToolGoalArgs, projectID, source string, now time.Time) (memory.Goal, error) {
	goal.ProjectID = strings.TrimSpace(projectID)
	goal.Source = source
	if args.Title != nil {
		title := cleanBotToolName(*args.Title)
		if title == "" {
			return memory.Goal{}, fmt.Errorf("%w: title cannot be empty", ErrBotToolPolicy)
		}
		goal.Title = title
	}
	if args.Status != nil {
		status, err := memory.ParseGoalStatus(*args.Status)
		if err != nil {
			return memory.Goal{}, err
		}
		if status == memory.GoalDone {
			if args.Progress == nil || strings.TrimSpace(*args.Progress) == "" {
				return memory.Goal{}, fmt.Errorf("%w: marking a goal done needs a progress report as evidence", ErrBotToolPolicy)
			}
		}
		goal.Status = status
	}
	if goal.Status == "" {
		goal.Status = memory.GoalActive
	}
	if args.Plan != nil {
		plan := make([]memory.PlanStep, 0, len(*args.Plan))
		for _, step := range *args.Plan {
			text := cleanBotToolName(step.Text)
			if text == "" {
				return memory.Goal{}, fmt.Errorf("%w: plan steps cannot be empty", ErrBotToolPolicy)
			}
			plan = append(plan, memory.PlanStep{Text: text, Done: step.Done})
		}
		goal.Plan = plan
	}
	if args.Progress != nil {
		conclusion := strings.TrimSpace(*args.Progress)
		if conclusion == "" {
			return memory.Goal{}, fmt.Errorf("%w: progress records a conclusion, so it cannot be empty", ErrBotToolPolicy)
		}
		goal.Progress = append(goal.Progress, memory.Progress{At: now.UTC(), Conclusion: conclusion})
	}
	if args.LinkedChats != nil {
		goal.Chats = normalizeBotToolRefs(*args.LinkedChats)
	}
	if args.LinkedRuns != nil {
		goal.Runs = normalizeBotToolRefs(*args.LinkedRuns)
	}
	if strings.TrimSpace(goal.Title) == "" {
		return memory.Goal{}, fmt.Errorf("%w: a new goal needs a title", ErrBotToolPolicy)
	}
	return goal, nil
}

type botToolWaitArgs struct {
	InMinutes int    `json:"in_minutes"`
	Reason    string `json:"reason"`
	ChatID    string `json:"chat_id,omitempty"`
}

type botToolWaitResult struct {
	TimerID   string `json:"timer_id"`
	ChatID    string `json:"chat_id"`
	FireAt    string `json:"fire_at"`
	InMinutes int    `json:"in_minutes"`
}

func parseBotToolWaitArgs(raw json.RawMessage) (botToolWaitArgs, error) {
	var args botToolWaitArgs
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return botToolWaitArgs{}, err
	}
	if args.InMinutes < botToolWaitMinMinutes || args.InMinutes > botToolWaitMaxMinutes {
		return botToolWaitArgs{}, fmt.Errorf("%w: in_minutes must be between %d and %d",
			ErrBotToolPolicy, botToolWaitMinMinutes, botToolWaitMaxMinutes)
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	args.Reason = strings.TrimSpace(args.Reason)
	if args.Reason == "" {
		return botToolWaitArgs{}, fmt.Errorf("%w: reason is required", ErrBotToolPolicy)
	}
	if runes := []rune(args.Reason); len(runes) > botToolWaitReasonRunes {
		args.Reason = string(runes[:botToolWaitReasonRunes])
	}
	return args, nil
}

func (t *BotTools) wait(scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := parseBotToolWaitArgs(raw)
	if err != nil {
		return nil, err
	}
	target := scope.BotChatID
	if args.ChatID != "" {
		c, err := t.chatInScope(scope, args.ChatID)
		if err != nil {
			return nil, err
		}
		target = c.ID
	}
	if t.cfg.UpsertTimer == nil {
		return nil, ErrBotToolUnavailable
	}
	payload, err := json.Marshal(map[string]string{"kind": "wait", "reason": args.Reason})
	if err != nil {
		return nil, err
	}
	at := t.now().Add(time.Duration(args.InMinutes) * time.Minute)
	if err := t.cfg.UpsertTimer(scope.ProjectID, scope.BotID, target, "wake-"+target, "", at, payload); err != nil {
		return nil, err
	}
	return botToolWaitResult{
		TimerID:   "wake-" + target,
		ChatID:    target,
		FireAt:    botToolTime(at),
		InMinutes: args.InMinutes,
	}, nil
}

type botToolTerminalReadResult = bottools.TerminalReadResult

func (t *BotTools) terminalRead(ctx context.Context, scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.TerminalRead(ctx, t, scope, raw)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (t *BotTools) toolImages(paths []string) ([]core.ChatImage, error) {
	seen := make(map[string]bool, len(paths))
	normalized := make([]string, 0, len(paths))
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		normalized = append(normalized, path)
	}
	if len(normalized) > botToolMaxImages {
		return nil, fmt.Errorf("%w: images accepts at most %d paths, got %d", ErrBotToolPolicy, botToolMaxImages, len(normalized))
	}
	images := make([]core.ChatImage, 0, len(normalized))
	total := 0
	for i, path := range normalized {
		img, reason := botToolImageFile(path)
		if reason != "" {
			return nil, fmt.Errorf("%w: images[%d] %q %s", ErrBotToolPolicy, i, path, reason)
		}
		if total+len(img.Data) > botToolMaxImagesBytes {
			return nil, fmt.Errorf("%w: images total %d bytes, over the %d MB limit",
				ErrBotToolPolicy, total+len(img.Data), botToolMaxImagesBytes>>20)
		}
		total += len(img.Data)
		images = append(images, img)
	}
	return images, nil
}

func botToolImageFile(path string) (core.ChatImage, string) {
	if !filepath.IsAbs(path) {
		return core.ChatImage{}, "must be an absolute path"
	}
	mime, ok := core.ImageMIME(path)
	if !ok {
		return core.ChatImage{}, "not a supported image; use PNG, JPEG, GIF or WebP"
	}
	info, err := os.Stat(path)
	if err != nil {
		reason := err.Error()
		if pathErr, ok := err.(*os.PathError); ok && pathErr.Err != nil {
			reason = pathErr.Err.Error()
		}
		return core.ChatImage{}, "cannot be read: " + reason
	}
	if info.IsDir() {
		return core.ChatImage{}, "is a directory, not a file"
	}
	if info.Size() > core.MaxImageBytes {
		return core.ChatImage{}, fmt.Sprintf("larger than %d MB", core.MaxImageBytes>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return core.ChatImage{}, "could not be decoded as an image: " + err.Error()
	}
	if len(data) > core.MaxImageBytes {
		return core.ChatImage{}, fmt.Sprintf("larger than %d MB", core.MaxImageBytes>>20)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return core.ChatImage{}, "could not be decoded as an image: " + err.Error()
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > core.MaxImagePixels {
		return core.ChatImage{}, "image dimensions are too large"
	}
	name := path
	if at := strings.LastIndexAny(path, `/\`); at >= 0 {
		name = path[at+1:]
	}
	return core.ChatImage{Name: name, MediaType: mime, Data: data}, ""
}
