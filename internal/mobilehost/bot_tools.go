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
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	_ "golang.org/x/image/webp"

	"jijm/internal/core"
	"jijm/internal/host"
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
)

const (
	botToolChatListDefaultLimit = 50
	botToolChatListMaxLimit     = 200
	botToolChatReadDefaultLimit = 20
	botToolChatReadMaxLimit     = 200
	botToolMemoryDefaultLimit   = 20
	botToolMemoryMaxLimit       = 100
	botToolMessageMaxRunes      = 4000
	botToolQueryTimeout         = 15 * time.Second
	botToolMaxImages            = 8
	botToolMaxImagesBytes       = 10 << 20
	botToolChatTitleRunes       = 64
	botToolWaitMinMinutes       = 1
	botToolWaitMaxMinutes       = 24 * 60
	botToolWaitReasonRunes      = 500
	botGoalCheckEvery           = 30 * time.Minute
	botGoalCheckEvent           = "goal.check"
)

var (
	ErrBotToolUnknownOp   = errors.New("mobilehost: unknown bot tool")
	ErrBotToolNotBotChat  = errors.New("mobilehost: bot tool called from a chat that is not a bot chat")
	ErrBotToolScope       = errors.New("mobilehost: bot tool target is outside this bot's project")
	ErrBotToolPolicy      = errors.New("mobilehost: bot tool policy refused the call")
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
	UpsertTimer   func(projectID, botID, chatID, timerID, eventType string, at time.Time, payload json.RawMessage) error
	CancelTimer   func(projectID, botID, timerID string) error
}

type BotTools struct {
	docs *localstore.Service
	cfg  BotToolConfig
}

func NewBotTools(docs *localstore.Service, cfg BotToolConfig) *BotTools {
	return &BotTools{docs: docs, cfg: cfg}
}

type botToolScope struct {
	BotChatID string
	BotID     string
	ProjectID string
	Project   core.Project
	Bot       core.Bot
	Turn      int
}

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

func (t *BotTools) boardRuns(runs []core.Run) []core.BoardRun {
	out := make([]core.BoardRun, 0, len(runs))
	for _, run := range runs {
		out = append(out, core.BoardRun{
			ChatID: run.ChatID, State: run.State, Status: run.Status,
			StatusKind: run.StatusKind, Message: run.StatusMsg,
			CreatedMS: run.CreatedMS, FinishedMS: run.FinishedMS,
		})
	}
	return out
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

func botToolMillis(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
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

type botToolBoardRow struct {
	ChatID         string `json:"chat_id"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	LastActivityMS int64  `json:"last_activity_ms"`
	LastActivity   string `json:"last_activity,omitempty"`
}

type botToolBoardGroup struct {
	Key   string            `json:"key"`
	Title string            `json:"title"`
	Rows  []botToolBoardRow `json:"rows"`
}

type botToolBoardResult struct {
	ProjectID   string                  `json:"project_id"`
	ProjectName string                  `json:"project_name,omitempty"`
	Groups      []botToolBoardGroup     `json:"groups"`
	Rows        int                     `json:"rows"`
	Terminals   []core.BotBoardTerminal `json:"terminals,omitempty"`
}

func (t *BotTools) projectBoard(scope botToolScope, args json.RawMessage) (any, error) {
	var empty map[string]json.RawMessage
	if err := decodeBotToolArgs(args, &empty); err != nil {
		return nil, err
	}
	board := core.BuildBoard(scope.ProjectID, scope.BotID, t.boardChats(), t.boardRuns(t.runs()))
	out := botToolBoardResult{
		ProjectID:   board.ProjectID,
		ProjectName: scope.Project.Name,
		Groups:      make([]botToolBoardGroup, 0, len(board.Groups)),
	}
	for _, group := range board.Groups {
		wire := botToolBoardGroup{
			Key:   group.Key,
			Title: group.Title,
			Rows:  make([]botToolBoardRow, 0, len(group.Rows)),
		}
		for _, row := range group.Rows {
			wire.Rows = append(wire.Rows, botToolBoardRow{
				ChatID:         row.ChatID,
				Title:          row.Title,
				Status:         row.Status,
				LastActivityMS: row.LastActivity,
				LastActivity:   botToolMillis(row.LastActivity),
			})
		}
		out.Rows += len(wire.Rows)
		out.Groups = append(out.Groups, wire)
	}
	if t.cfg.Terminals != nil {
		out.Terminals = t.cfg.Terminals(scope.ProjectID)
	}
	return out, nil
}

type botToolChatListItem struct {
	ChatID     string `json:"chat_id"`
	Title      string `json:"title"`
	Role       string `json:"role"`
	BotID      string `json:"bot_id,omitempty"`
	Archived   bool   `json:"archived,omitempty"`
	Running    bool   `json:"running"`
	Waiting    bool   `json:"waiting"`
	WaitKind   string `json:"wait_kind,omitempty"`
	Status     string `json:"status"`
	Turns      int    `json:"turns"`
	LastActive string `json:"last_active,omitempty"`
}

type botToolChatListResult struct {
	ProjectID   string                `json:"project_id"`
	ProjectName string                `json:"project_name,omitempty"`
	Total       int                   `json:"total"`
	Offset      int                   `json:"offset"`
	Limit       int                   `json:"limit"`
	HasMore     bool                  `json:"has_more"`
	Chats       []botToolChatListItem `json:"chats"`
}

func (t *BotTools) chatList(scope botToolScope, raw json.RawMessage) (any, error) {
	var args struct {
		IncludeArchived bool `json:"include_archived"`
		Limit           int  `json:"limit"`
		Offset          int  `json:"offset"`
	}
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.Offset < 0 {
		args.Offset = 0
	}
	args.Limit = normalizeBotToolLimit(args.Limit, botToolChatListDefaultLimit, botToolChatListMaxLimit)

	metas := t.docs.ChatList()
	boardRuns := t.boardRuns(t.runs())
	type rankedChat struct {
		item      botToolChatListItem
		updatedMS int64
	}
	matched := make([]rankedChat, 0, len(metas))
	for _, meta := range metas {
		if strings.TrimSpace(meta.ProjectID) != scope.ProjectID {
			continue
		}
		archived := meta.ArchivedAt > 0
		if archived && !args.IncludeArchived {
			continue
		}
		board := t.boardChat(meta)
		activity := meta.Updated
		if activity == 0 {
			activity = meta.Created * 1000
		}
		matched = append(matched, rankedChat{
			item: botToolChatListItem{
				ChatID:     meta.ID,
				Title:      meta.Title,
				Role:       core.ChatRoleOf(meta),
				BotID:      strings.TrimSpace(meta.BotID),
				Archived:   archived,
				Running:    board.Running,
				Waiting:    board.Waiting,
				WaitKind:   board.WaitKind,
				Status:     core.ChatStatusSubtitle(board, boardRuns),
				Turns:      board.Turns,
				LastActive: botToolMillis(activity),
			},
			updatedMS: activity,
		})
	}
	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].updatedMS != matched[j].updatedMS {
			return matched[i].updatedMS > matched[j].updatedMS
		}
		return matched[i].item.ChatID < matched[j].item.ChatID
	})
	total := len(matched)
	start := min(args.Offset, total)
	end := min(start+args.Limit, total)
	chats := make([]botToolChatListItem, 0, end-start)
	for _, entry := range matched[start:end] {
		chats = append(chats, entry.item)
	}
	return botToolChatListResult{
		ProjectID:   scope.ProjectID,
		ProjectName: scope.Project.Name,
		Total:       total,
		Offset:      start,
		Limit:       args.Limit,
		HasMore:     end < total,
		Chats:       chats,
	}, nil
}

type botToolChatMessage struct {
	ID              string `json:"id,omitempty"`
	Kind            string `json:"kind"`
	Text            string `json:"text,omitempty"`
	Time            string `json:"time,omitempty"`
	Tool            string `json:"tool,omitempty"`
	ToolDetail      string `json:"tool_detail,omitempty"`
	ToolDone        bool   `json:"tool_done,omitempty"`
	ToolOK          bool   `json:"tool_ok,omitempty"`
	IsError         bool   `json:"is_error,omitempty"`
	PermissionState string `json:"permission_state,omitempty"`
}

type botToolRunState struct {
	ID         string `json:"id"`
	Terminal   string `json:"terminal,omitempty"`
	State      string `json:"state"`
	Status     string `json:"status,omitempty"`
	StatusKind string `json:"status_kind,omitempty"`
	Message    string `json:"message,omitempty"`
	CreatedMS  uint64 `json:"created_ms,omitempty"`
	FinishedMS uint64 `json:"finished_ms,omitempty"`
}

type botToolChatSummary struct {
	ChatID     string `json:"chat_id"`
	Title      string `json:"title"`
	Role       string `json:"role"`
	ProjectID  string `json:"project_id"`
	Running    bool   `json:"running"`
	Waiting    bool   `json:"waiting"`
	WaitKind   string `json:"wait_kind,omitempty"`
	Status     string `json:"status"`
	LastActive string `json:"last_active,omitempty"`
}

type botToolChatReadResult struct {
	Chat     botToolChatSummary   `json:"chat"`
	Messages []botToolChatMessage `json:"messages"`
	Runs     []botToolRunState    `json:"runs"`
}

func (t *BotTools) chatRead(scope botToolScope, raw json.RawMessage) (any, error) {
	var args struct {
		ChatID string `json:"chat_id"`
		Limit  int    `json:"limit"`
	}
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	if args.ChatID == "" {
		return nil, fmt.Errorf("%w: chat_id is required", ErrBotToolPolicy)
	}
	args.Limit = normalizeBotToolLimit(args.Limit, botToolChatReadDefaultLimit, botToolChatReadMaxLimit)
	meta, err := t.chatInScope(scope, args.ChatID)
	if err != nil {
		return nil, err
	}
	items, err := t.docs.LoadChatItems(meta.ID)
	if err != nil {
		return nil, err
	}
	board := t.applyWorkChatState(meta, boardChatFromHeadless(meta, items))
	runs := t.runs()
	boardRuns := t.boardRuns(runs)
	activity := meta.Updated
	if activity == 0 {
		activity = meta.Created * 1000
	}
	summary := botToolChatSummary{
		ChatID:     meta.ID,
		Title:      meta.Title,
		Role:       core.ChatRoleOf(meta),
		ProjectID:  strings.TrimSpace(meta.ProjectID),
		Running:    board.Running,
		Waiting:    board.Waiting,
		WaitKind:   board.WaitKind,
		Status:     core.ChatStatusSubtitle(board, boardRuns),
		LastActive: botToolMillis(activity),
	}
	out := botToolChatReadResult{
		Chat:     summary,
		Messages: make([]botToolChatMessage, 0, args.Limit),
		Runs:     t.chatRunStates(runs, meta.ID),
	}
	for i := len(items) - 1; i >= 0 && len(out.Messages) < args.Limit; i-- {
		item := items[i]
		if item.Kind == core.ChatRun {
			continue
		}
		out.Messages = append(out.Messages, botToolChatMessage{
			ID:              item.ID,
			Kind:            string(item.Kind),
			Text:            core.TruncateRunes(item.Text, botToolMessageMaxRunes),
			Time:            botToolTime(item.Time),
			Tool:            item.ToolName,
			ToolDetail:      core.TruncateRunes(item.ToolDetail, botToolMessageMaxRunes),
			ToolDone:        item.ToolDone,
			ToolOK:          item.ToolOK,
			IsError:         item.IsErr || (item.Kind == core.ChatTool && item.ToolDone && !item.ToolOK),
			PermissionState: item.PermissionState,
		})
	}
	for i, j := 0, len(out.Messages)-1; i < j; i, j = i+1, j-1 {
		out.Messages[i], out.Messages[j] = out.Messages[j], out.Messages[i]
	}
	return out, nil
}

func (t *BotTools) chatRunStates(runs []core.Run, chatID string) []botToolRunState {
	out := make([]botToolRunState, 0, 2)
	for i := len(runs) - 1; i >= 0; i-- {
		run := runs[i]
		if strings.TrimSpace(run.ChatID) != chatID {
			continue
		}
		out = append(out, botToolRunState{
			ID:         run.ID,
			Terminal:   run.Terminal,
			State:      run.State,
			Status:     run.Status,
			StatusKind: run.StatusKind,
			Message:    core.TruncateRunes(run.StatusMsg, botToolMessageMaxRunes),
			CreatedMS:  run.CreatedMS,
			FinishedMS: run.FinishedMS,
		})
	}
	return out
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

type botToolRememberArgs struct {
	Scope   string   `json:"scope"`
	Kind    string   `json:"kind"`
	Text    string   `json:"text"`
	Content string   `json:"content,omitempty"`
	Tags    []string `json:"tags"`
}

type botToolRememberResult struct {
	ID         string   `json:"id"`
	Scope      string   `json:"scope"`
	ProjectID  string   `json:"project_id,omitempty"`
	Kind       string   `json:"kind"`
	Body       string   `json:"text"`
	Tags       []string `json:"tags,omitempty"`
	Source     string   `json:"source"`
	Confidence string   `json:"confidence"`
	Created    string   `json:"created"`
	Updated    string   `json:"updated"`
	CreatedNew bool     `json:"created_new"`
}

func (t *BotTools) remember(scope botToolScope, raw json.RawMessage) (any, error) {
	var args botToolRememberArgs
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	args.Scope = strings.TrimSpace(args.Scope)
	args.Kind = strings.TrimSpace(args.Kind)
	args.Text = strings.TrimSpace(args.Text)
	if args.Text == "" {
		args.Text = strings.TrimSpace(args.Content)
	}
	if args.Text == "" {
		return nil, fmt.Errorf("%w: text is required", ErrBotToolPolicy)
	}
	if args.Kind == "" {
		return nil, fmt.Errorf("%w: kind is required", ErrBotToolPolicy)
	}
	entry, err := botToolRememberEntry(scope, args, t.now())
	if err != nil {
		return nil, err
	}
	store, err := t.memoryStore()
	if err != nil {
		return nil, err
	}
	result, err := store.Remember(entry)
	if err != nil {
		return nil, err
	}
	written := result.Entry
	return botToolRememberResult{
		ID:         written.ID,
		Scope:      string(written.Scope),
		ProjectID:  written.ProjectID,
		Kind:       string(written.Kind),
		Body:       written.Body,
		Tags:       written.Tags,
		Source:     written.Source,
		Confidence: string(written.Confidence),
		Created:    botToolTime(written.Created),
		Updated:    botToolTime(written.Updated),
		CreatedNew: result.Created,
	}, nil
}

func botDefaultMemoryScope(memoryScope string) memory.Scope {
	if core.NormalizeBotMemoryScope(memoryScope) == core.BotMemoryScopeGlobal {
		return memory.ScopeGlobal
	}
	return memory.ScopeProject
}

func botMayWriteMemoryScope(memoryScope string, scope memory.Scope) bool {
	switch scope {
	case memory.ScopeProject:
		return true
	case memory.ScopeGlobal:
		return core.NormalizeBotMemoryScope(memoryScope) == core.BotMemoryScopeGlobal
	}
	return false
}

func botRememberStoresState(text string) bool {
	lower := strings.ToLower(strings.Join(strings.Fields(text), " "))
	if lower == "" {
		return false
	}
	if strings.Contains(lower, "jijm.chat=") || strings.Contains(lower, "jijm.run=") {
		return true
	}
	statusWord := false
	for _, word := range []string{"状态", "status", "进行中", "等你", "已完成", "running", "blocked", "waiting", "done", "error", "异常"} {
		if strings.Contains(lower, word) {
			statusWord = true
			break
		}
	}
	if !statusWord {
		return false
	}
	for _, prefix := range []string{"chat", "会话", "run", "worker", "chat/", "聊天"} {
		at := strings.Index(lower, prefix)
		for at >= 0 {
			rest := strings.TrimLeft(lower[at+len(prefix):], " :：/-")
			if len(rest) >= 8 && isHexPrefix(rest[:8]) {
				return true
			}
			next := strings.Index(lower[at+len(prefix):], prefix)
			if next < 0 {
				break
			}
			at += len(prefix) + next
		}
	}
	return false
}

func isHexPrefix(s string) bool {
	if len(s) != 8 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func botToolRememberEntry(scope botToolScope, args botToolRememberArgs, now time.Time) (memory.Entry, error) {
	entryScope := botDefaultMemoryScope(scope.Bot.MemoryScope)
	if args.Scope != "" {
		parsed, err := memory.ParseScope(args.Scope)
		if err != nil {
			return memory.Entry{}, err
		}
		entryScope = parsed
	}
	if !botMayWriteMemoryScope(scope.Bot.MemoryScope, entryScope) {
		return memory.Entry{}, fmt.Errorf("%w: this bot may not write %s memory", ErrBotToolPolicy, entryScope)
	}
	kind, err := memory.ParseKind(args.Kind)
	if err != nil {
		return memory.Entry{}, err
	}
	if botRememberStoresState(args.Text) {
		return memory.Entry{}, fmt.Errorf("%w: remember keeps conclusions, not queryable state; use project_board or chat_read", ErrBotToolPolicy)
	}
	entry := memory.Entry{
		Scope:      entryScope,
		Kind:       kind,
		Body:       args.Text,
		Tags:       args.Tags,
		Source:     botToolMemorySource(scope.BotChatID, scope.Turn),
		Confidence: memory.ConfidenceExplicit,
		Created:    now.UTC(),
		Updated:    now.UTC(),
	}
	if entryScope == memory.ScopeProject {
		entry.ProjectID = scope.ProjectID
		entry.BotID = scope.BotID
	}
	if err := entry.Validate(); err != nil {
		return memory.Entry{}, err
	}
	return entry, nil
}

type botToolHistoryHit struct {
	ChatID   string  `json:"chat_id"`
	EntryID  string  `json:"entry_id"`
	Time     string  `json:"time"`
	Role     string  `json:"role,omitempty"`
	Seq      int     `json:"seq"`
	Score    float64 `json:"score"`
	Snippet  string  `json:"snippet"`
	Citation string  `json:"citation"`
}

type botToolHistoryResult struct {
	Terms  string              `json:"terms"`
	Count  int                 `json:"count"`
	Hits   []botToolHistoryHit `json:"hits"`
	ChatID string              `json:"chat_id,omitempty"`
	From   string              `json:"from,omitempty"`
	To     string              `json:"to,omitempty"`
}

func (t *BotTools) historySearch(ctx context.Context, scope botToolScope, raw json.RawMessage) (any, error) {
	var args struct {
		Terms  string `json:"terms"`
		Query  string `json:"query,omitempty"`
		From   string `json:"from"`
		To     string `json:"to"`
		ChatID string `json:"chat_id"`
		Limit  int    `json:"limit"`
	}
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	args.Terms = strings.TrimSpace(args.Terms)
	if args.Terms == "" {
		args.Terms = strings.TrimSpace(args.Query)
	}
	args.From = strings.TrimSpace(args.From)
	args.To = strings.TrimSpace(args.To)
	args.ChatID = core.NormalizeChatRef(args.ChatID)
	if args.Terms == "" {
		return nil, fmt.Errorf("%w: terms is required", ErrBotToolPolicy)
	}
	query := core.BotHistoryQuery{
		Terms:  args.Terms,
		ChatID: args.ChatID,
		Limit:  normalizeBotToolLimit(args.Limit, core.BotHistoryDefaultLimit, core.BotHistoryMaxLimit),
	}
	if args.From != "" {
		at, err := time.Parse(time.RFC3339, args.From)
		if err != nil {
			return nil, fmt.Errorf("%w: from must be RFC3339: %v", ErrBotToolPolicy, err)
		}
		query.From = at
	}
	if args.To != "" {
		at, err := time.Parse(time.RFC3339, args.To)
		if err != nil {
			return nil, fmt.Errorf("%w: to must be RFC3339: %v", ErrBotToolPolicy, err)
		}
		query.To = at
	}
	if !query.From.IsZero() && !query.To.IsZero() && query.From.After(query.To) {
		return nil, fmt.Errorf("%w: from is after to", ErrBotToolPolicy)
	}
	if query.ChatID != "" {
		if _, err := t.chatInScope(scope, query.ChatID); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, botToolQueryTimeout)
	defer cancel()
	rows, err := t.docs.BotHistoryRows(scope.ProjectID, scope.BotID)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hits, err := core.SearchBotHistory(rows, query)
	if err != nil {
		if errors.Is(err, core.ErrBotHistoryEmptyQuery) {
			return nil, fmt.Errorf("%w: terms has no searchable characters", ErrBotToolPolicy)
		}
		return nil, err
	}
	out := botToolHistoryResult{
		Terms:  args.Terms,
		Count:  len(hits),
		ChatID: args.ChatID,
		From:   args.From,
		To:     args.To,
		Hits:   make([]botToolHistoryHit, 0, len(hits)),
	}
	for _, hit := range hits {
		out.Hits = append(out.Hits, botToolHistoryHit{
			ChatID:   hit.ChatID,
			EntryID:  hit.ItemID,
			Time:     botToolTime(hit.Time),
			Role:     hit.Role,
			Seq:      hit.Seq,
			Score:    hit.Score,
			Snippet:  hit.Snippet,
			Citation: botHistoryCitation(hit),
		})
	}
	return out, nil
}

func botHistoryCitation(hit core.BotHistoryHit) string {
	return "jijm://chat/" + url.PathEscape(hit.ChatID) + "/message/" + url.PathEscape(hit.ItemID)
}

type botToolMemoryHit struct {
	ID           string   `json:"id"`
	Scope        string   `json:"scope"`
	ProjectID    string   `json:"project_id,omitempty"`
	Kind         string   `json:"kind"`
	Body         string   `json:"text"`
	Summary      string   `json:"summary"`
	Tags         []string `json:"tags,omitempty"`
	Source       string   `json:"source"`
	Confidence   string   `json:"confidence"`
	Created      string   `json:"created"`
	Updated      string   `json:"updated"`
	Active       bool     `json:"active"`
	ValidTo      string   `json:"valid_to,omitempty"`
	SupersededBy string   `json:"superseded_by,omitempty"`
}

type botToolMemoryResult struct {
	Scope   string             `json:"scope"`
	Query   string             `json:"query"`
	Count   int                `json:"count"`
	Entries []botToolMemoryHit `json:"entries"`
}

func (t *BotTools) memorySearch(scope botToolScope, raw json.RawMessage) (any, error) {
	var args struct {
		Scope string `json:"scope"`
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	args.Scope = strings.TrimSpace(args.Scope)
	args.Query = strings.TrimSpace(args.Query)
	searchScope := botDefaultMemoryScope(scope.Bot.MemoryScope)
	if args.Scope != "" {
		parsed, err := memory.ParseScope(args.Scope)
		if err != nil {
			return nil, err
		}
		searchScope = parsed
	}
	opts := memory.SearchOptions{
		Scope: searchScope,
		Query: args.Query,
		Limit: normalizeBotToolLimit(args.Limit, botToolMemoryDefaultLimit, botToolMemoryMaxLimit),
	}
	if opts.Query == "" {
		return nil, fmt.Errorf("%w: query is required", ErrBotToolPolicy)
	}
	if searchScope == memory.ScopeProject {
		opts.ProjectID = scope.ProjectID
		opts.BotID = scope.BotID
	}
	store, err := t.memoryStore()
	if err != nil {
		return nil, err
	}
	entries, err := store.Search(opts)
	if err != nil {
		return nil, err
	}
	out := botToolMemoryResult{
		Scope:   string(opts.Scope),
		Query:   opts.Query,
		Count:   len(entries),
		Entries: make([]botToolMemoryHit, 0, len(entries)),
	}
	for _, entry := range entries {
		out.Entries = append(out.Entries, botToolMemoryHit{
			ID:           entry.ID,
			Scope:        string(entry.Scope),
			ProjectID:    entry.ProjectID,
			Kind:         string(entry.Kind),
			Body:         entry.Body,
			Summary:      entry.Summary(160),
			Tags:         entry.Tags,
			Source:       entry.Source,
			Confidence:   string(entry.Confidence),
			Created:      botToolTime(entry.Created),
			Updated:      botToolTime(entry.Updated),
			Active:       entry.Active(),
			ValidTo:      botToolTimePtr(entry.ValidTo),
			SupersededBy: entry.SupersededBy,
		})
	}
	return out, nil
}

func botToolTimePtr(at *time.Time) string {
	if at == nil {
		return ""
	}
	return botToolTime(*at)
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

type botToolTerminalReadResult struct {
	Terminal  string `json:"terminal"`
	Name      string `json:"name,omitempty"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

func (t *BotTools) terminalRead(ctx context.Context, scope botToolScope, raw json.RawMessage) (any, error) {
	var args struct {
		Terminal string `json:"terminal"`
		Lines    int    `json:"lines"`
	}
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	addr := strings.TrimSpace(args.Terminal)
	if addr == "" {
		return nil, fmt.Errorf("%w: terminal address is required", ErrBotToolPolicy)
	}
	if args.Lines < 0 {
		return nil, fmt.Errorf("%w: lines must be non-negative", ErrBotToolPolicy)
	}
	lines := normalizeBotToolLimit(args.Lines, host.ProjectTerminalReadDefaultLines, host.ProjectTerminalReadMaxLines)
	var matched *core.BotBoardTerminal
	if t.cfg.Terminals != nil {
		for _, terminal := range t.cfg.Terminals(scope.ProjectID) {
			if terminal.Address == addr {
				copy := terminal
				matched = &copy
				break
			}
		}
	}
	if matched == nil {
		return nil, fmt.Errorf("%w: terminal %q is not in project %q", ErrBotToolScope, addr, scope.ProjectID)
	}
	if t.cfg.ReadTerminal == nil {
		return nil, ErrBotToolUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, botToolQueryTimeout)
	defer cancel()
	text, truncated, err := t.cfg.ReadTerminal(ctx, scope.ProjectID, addr, lines)
	if err != nil {
		return nil, err
	}
	if len(text) > host.ProjectTerminalReadMaxBytes {
		text = truncateBotToolTail(text, host.ProjectTerminalReadMaxBytes)
		truncated = true
	}
	return botToolTerminalReadResult{
		Terminal:  addr,
		Name:      matched.Name,
		Text:      text,
		Truncated: truncated,
	}, nil
}

func truncateBotToolTail(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	start := len(s) - limit
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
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
