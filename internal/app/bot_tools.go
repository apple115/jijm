package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"jijm/internal/bot"
	"jijm/internal/core/bottools"
	"jijm/internal/memory"
)

// The project bot's sixteen tool entry points. Every one of them is a
// cross-scope action, so the only exported seam is handleBotTool: it resolves
// the bot chat, derives the project from that chat and refuses anything
// outside it. The sidecar never sends a project id, and no tool takes one
// (docs/project-bot.md 6, 7).
const (
	BotOpProjectBoard  = "project_board"
	BotOpChatList      = "chat_list"
	BotOpChatRead      = "chat_read"
	BotOpChatNew       = "chat_new"
	BotOpChatSend      = "chat_send"
	BotOpChatRename    = "chat_rename"
	BotOpChatArchive   = "chat_archive"
	BotOpChatInterrupt = "chat_interrupt"
	BotOpChatWatch     = "chat_watch"
	BotOpRemember      = "remember"
	BotOpHistorySearch = "history_search"
	BotOpMemorySearch  = "memory_search"
	BotOpGoalUpdate    = "goal_update"
	BotOpTerminalRead  = "terminal_read"
	BotOpWait          = "wait"
	BotOpNotify        = "notify"
)

// Tool limits. They mirror the sidecar schemas and are enforced again here:
// the sidecar is a client and a model can send anything.
const (
	botToolWaitMinMinutes  = 1
	botToolWaitMaxMinutes  = 24 * 60
	botToolWaitReasonRunes = 500
	botGoalCheckEvery      = 30 * time.Minute
	botGoalCheckEvent      = "goal.check"
)

// Errors a bot tool call can name. They are sentinels so the frame handler can
// map a refusal to a tool error without parsing strings.
var (
	// ErrBotToolUnknownOp means the op is not one of the sixteen tools.
	ErrBotToolUnknownOp = errors.New("app: unknown bot tool")
	// ErrBotToolNotBotChat means the caller's chat is not a bot chat, so it
	// has no project scope to act in.
	ErrBotToolNotBotChat = errors.New("app: bot tool called from a chat that is not a bot chat")
	// ErrBotToolScope means the target belongs to another project (or does
	// not exist in this one).
	ErrBotToolScope = errors.New("app: bot tool target is outside this bot's project")
	// ErrBotToolPolicy means the call is in scope but the tool's own rule
	// refuses it (a user chat may not be interrupted, the watch cap is full).
	ErrBotToolPolicy = errors.New("app: bot tool policy refused the call")
)

// botToolScope is everything a tool call may rely on after the seam resolved
// the bot chat. BotID is the value work chats carry in Chat.BotID; Project is
// the bot's one project and is the only project any tool may touch.
type botToolScope = bottools.Scope

// handleBotTool is the one entry point every project-bot tool call goes
// through. It resolves botChatID to a bot chat and that chat's project, then
// dispatches one of the sixteen ops. Every op is scoped to that project; a
// caller cannot pass a different one. args is always a JSON object (nil is an
// empty object).
func (a *App) handleBotTool(botChatID, op string, args json.RawMessage) (any, error) {
	// Image-carrying calls read and decode files, so the production
	// dispatch preloads them off the UI thread and calls handleBotToolImages
	// directly. This entry keeps the synchronous contract for tests and for
	// callers that already run off the UI thread.
	images, err := preloadBotToolImages(op, args)
	if err != nil {
		return nil, err
	}
	return a.handleBotToolImages(botChatID, op, args, images)
}

// handleBotToolImages dispatches one tool call whose image arguments, when
// the op carries any, were already validated and read by preloadBotToolImages.
func (a *App) handleBotToolImages(botChatID, op string, args json.RawMessage, images []ChatImage) (any, error) {
	scope, err := a.resolveBotToolScope(botChatID)
	if err != nil {
		return nil, err
	}
	op = strings.ToLower(strings.TrimSpace(op))
	switch op {
	case BotOpProjectBoard:
		return a.botToolProjectBoard(scope, args)
	case BotOpChatList:
		return a.botToolChatList(scope, args)
	case BotOpChatRead:
		return a.botToolChatRead(scope, args)
	case BotOpChatNew:
		return a.botToolChatNewImages(scope, args, images)
	case BotOpChatSend:
		return a.botToolChatSendImages(scope, args, images)
	case BotOpChatRename:
		return a.botToolChatRename(scope, args)
	case BotOpChatArchive:
		return a.botToolChatArchive(scope, args)
	case BotOpChatInterrupt:
		return a.botToolChatInterrupt(scope, args)
	case BotOpChatWatch:
		return a.botToolChatWatch(scope, args)
	case BotOpRemember:
		return a.botToolRemember(scope, args)
	case BotOpHistorySearch:
		return a.botToolHistorySearch(scope, args)
	case BotOpMemorySearch:
		return a.botToolMemorySearch(scope, args)
	case BotOpGoalUpdate:
		return a.botToolGoalUpdate(scope, args)
	case BotOpTerminalRead:
		return a.botToolTerminalRead(scope, args)
	case BotOpWait:
		return a.botToolWait(scope, args)
	case BotOpNotify:
		return a.botToolNotifySync(scope.BotChatID, args)
	}
	return nil, fmt.Errorf("%w: %q", ErrBotToolUnknownOp, op)
}

// resolveBotToolScope applies the project boundary. The bot chat must be
// loaded, must have the bot role, and must name a loaded project. A project
// without a stored bot record still gets the v1 defaults, so a bot chat read
// from an older document keeps the project scope rather than gaining global
// memory rights.
func (a *App) resolveBotToolScope(botChatID string) (botToolScope, error) {
	id := normalizeChatRef(botChatID)
	if id == "" {
		return botToolScope{}, fmt.Errorf("%w: bot chat id is empty", ErrBotToolNotBotChat)
	}
	c := a.chatByID(id)
	if c == nil {
		return botToolScope{}, fmt.Errorf("%w: chat %q is not loaded", ErrBotToolNotBotChat, botChatID)
	}
	if ChatRoleOf(c.meta) != ChatRoleBot {
		return botToolScope{}, fmt.Errorf("%w: chat %q is %s", ErrBotToolNotBotChat, id, ChatRoleOf(c.meta))
	}
	projectID := strings.TrimSpace(c.meta.ProjectID)
	if projectID == "" {
		return botToolScope{}, fmt.Errorf("%w: bot chat %q has no project", ErrBotToolScope, id)
	}
	project, ok := a.projectByID(projectID)
	if !ok {
		return botToolScope{}, fmt.Errorf("%w: bot project %q is not loaded", ErrBotToolScope, projectID)
	}
	// The record is the one this chat names, not the project's primary one:
	// each bot has its own instructions, model and memory scope. A legacy bot
	// chat with no BotID is the primary's; an id with no record is a deleted
	// bot, whose archived chat must not act again.
	botID := normalizeChatRef(c.meta.BotID)
	if botID == "" {
		botID = normalizeChatRef(projectID)
	}
	bot, ok := botByKeyFold(project, botID)
	if !ok {
		if botID != normalizeChatRef(projectID) {
			return botToolScope{}, fmt.Errorf("%w: bot %q is not in project %q",
				ErrBotToolScope, botID, projectID)
		}
		bot = DefaultBot(projectID, time.Now())
	}
	return botToolScope{
		BotChatID: id,
		BotID:     botID,
		ProjectID: projectID,
		Project:   project,
		Bot:       bot,
		Turn:      botToolTurn(c),
	}, nil
}

// botToolChat resolves a chat id inside the bot's project. It is the single
// chat-scope gate for chat_read, chat_send, chat_rename, chat_interrupt and
// chat_watch, and history_search reuses it for its chat filter.
func (a *App) botToolChat(scope botToolScope, raw string) (*chatState, error) {
	id := normalizeChatRef(raw)
	if id == "" {
		return nil, fmt.Errorf("%w: chat_id is required", ErrBotToolScope)
	}
	c := a.chatByID(id)
	if c == nil {
		return nil, fmt.Errorf("%w: chat %q is not loaded", ErrBotToolScope, raw)
	}
	if strings.TrimSpace(c.meta.ProjectID) != scope.ProjectID {
		return nil, fmt.Errorf("%w: chat %q belongs to project %q", ErrBotToolScope, id,
			strings.TrimSpace(c.meta.ProjectID))
	}
	return c, nil
}

// botToolTurn is the bot chat's current turn number. A turn is one person
// message on the bot chat; an untouched chat is turn 1 so a source pointer is
// still well formed.
func botToolTurn(c *chatState) int {
	if c == nil {
		return 1
	}
	n := 0
	for _, item := range c.items {
		if item.Kind == ChatUser {
			n++
		}
	}
	if n < 1 {
		n = 1
	}
	return n
}

// botMemorySource is the required source pointer of a curated memory or goal:
// the bot chat and the turn that produced it (docs/project-bot.md 5.2).
func botMemorySource(botChatID string, turn int) string {
	if turn < 1 {
		turn = 1
	}
	return fmt.Sprintf("chat/%s turn %d", strings.TrimSpace(botChatID), turn)
}

// decodeBotToolArgs decodes an argument object. A missing body is an empty
// object; a body that is not an object is refused.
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

// normalizeBotToolLimit applies one tool's default and hard cap. A negative
// limit is a client bug, not a request for "all"; it is refused by the
// caller's min check (the sidecar enforces the same bound).
func normalizeBotToolLimit(limit, def, max int) int {
	if limit <= 0 {
		limit = def
	}
	if limit > max {
		limit = max
	}
	return limit
}

// botToolTime renders a time for a tool result. Zero stays empty rather than
// claiming 1970.
func botToolTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// --- project_board ---------------------------------------------------------

type botToolBoardResult = bottools.BoardResult

func (a *App) botToolProjectBoard(scope botToolScope, args json.RawMessage) (any, error) {
	out, err := bottools.ProjectBoard(a, scope, args)
	if err != nil {
		return nil, botToolError(err)
	}
	return out, nil
}

// botProjectTerminals lists every terminal bound to project (UI-thread safe).
func (a *App) botProjectTerminals(project Project) []BotBoardTerminal {
	pid := strings.TrimSpace(project.ID)
	if pid == "" {
		return nil
	}
	seen := make(map[string]bool)
	var out []BotBoardTerminal
	for _, it := range a.projectTerminalsFor(pid) {
		addr := it.address
		if it.jijmHost != "" {
			addr = it.remoteAddress
		}
		if addr == "" || seen[addr] {
			continue
		}
		seen[addr] = true
		status := "running"
		switch it.phase {
		case shellExited:
			status = "exited"
		case shellStarting:
			status = "starting"
		case shellFailed:
			status = "failed"
		}
		if it.jijmHost == "" {
			if t, ok := a.state.Terminals[addr]; ok && strings.TrimSpace(t.State) != "" {
				status = strings.ToLower(strings.TrimSpace(t.State))
			}
		}
		preset := it.presetID
		if preset != "" {
			if pr, ok := a.terminalPresetByID(preset); ok && pr.Name != "" {
				preset = pr.Name
			}
		}
		out = append(out, BotBoardTerminal{
			Address: addr,
			Name:    it.name,
			Preset:  preset,
			Status:  status,
			Host:    it.machineLabel(),
		})
	}
	for _, t := range a.orderedTerminals() {
		if strings.TrimSpace(t.Labels[terminalProjectLabel]) != pid || seen[t.Address] {
			continue
		}
		seen[t.Address] = true
		label := strings.TrimSpace(t.Labels[terminalNameLabel])
		if label == "" {
			label = t.Address
		}
		preset := strings.TrimSpace(t.Labels[terminalPresetLabel])
		if preset != "" {
			if pr, ok := a.terminalPresetByID(preset); ok && pr.Name != "" {
				preset = pr.Name
			}
		}
		status := strings.ToLower(strings.TrimSpace(t.State))
		if status == "" {
			status = "running"
		}
		out = append(out, BotBoardTerminal{
			Address: t.Address,
			Name:    a.savedTerminalName(t.Address, label),
			Preset:  preset,
			Status:  status,
			Host:    terminalHostLabel(terminalAddressHost(t.Address)),
		})
	}
	return out
}

type botToolTerminalReadResult = bottools.TerminalReadResult

func (a *App) botToolTerminalRead(scope botToolScope, args json.RawMessage) (any, error) {
	out, err := bottools.TerminalRead(context.Background(), a, scope, args)
	if err != nil {
		return nil, botToolError(err)
	}
	return out, nil
}

// botToolBoardChat projects one live chat into the board's plain-data input.
// Running is the chat's own turn; waiting names the card a person owes, and
// error is the last settled failure the chat itself recorded.
func botToolBoardChat(c *chatState) BoardChat {
	if c == nil {
		return BoardChat{}
	}
	f := c.itemFacts()
	waitKind := ""
	if f.hasPending {
		if f.pendingIsQuestion {
			waitKind = "question"
		} else {
			waitKind = "permission"
		}
	}
	return BoardChat{
		ID:        c.meta.ID,
		Title:     c.meta.Title,
		Role:      ChatRoleOf(c.meta),
		ProjectID: strings.TrimSpace(c.meta.ProjectID),
		BotID:     strings.TrimSpace(c.meta.BotID),
		UpdatedMS: chatUpdatedMS(c),
		Running:   c.orchWorking || c.sending,
		Waiting:   f.hasPending,
		WaitKind:  waitKind,
		Error:     f.boardError,
		Turns:     f.turns,
	}
}

// botToolTurnCount counts the person's turns in a chat. It is the board's
// deterministic "work has started" evidence; no model writes it.
func botToolTurnCount(items []ChatItem) int {
	n := 0
	for _, item := range items {
		if item.Kind == ChatUser {
			n++
		}
	}
	return n
}

// botToolBoardError is the chat's last settled failure: the sidecar error
// first, then the most recent error notice. A chat that recovered keeps an
// older notice; only the newest row is considered, so a stale error does not
// haunt every later turn.
func botToolBoardError(c *chatState) string {
	if c == nil {
		return ""
	}
	return c.itemFacts().boardError
}

// botToolBoardRuns projects the app's runs into the board's run input.
func botToolBoardRuns(runs []Run) []BoardRun {
	out := make([]BoardRun, 0, len(runs))
	for _, r := range runs {
		out = append(out, botToolBoardRun(r))
	}
	return out
}

// botToolBoardRun projects one app run into the board's run input.
func botToolBoardRun(r Run) BoardRun {
	return BoardRun{
		ChatID:     r.ChatID,
		State:      r.State,
		Status:     r.Status,
		StatusKind: r.StatusKind,
		Message:    r.StatusMsg,
		CreatedMS:  r.CreatedMS,
		FinishedMS: r.FinishedMS,
	}
}

// --- chat_list -------------------------------------------------------------

type botToolChatListResult = bottools.ChatListResult

func (a *App) botToolChatList(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.ChatList(a, scope, raw)
	if err != nil {
		return nil, botToolError(err)
	}
	return out, nil
}

// --- chat_read -------------------------------------------------------------

type botToolChatReadResult = bottools.ChatReadResult

type botToolChatReadArgs = bottools.ChatReadArgs

func parseBotToolChatReadArgs(raw json.RawMessage) (botToolChatReadArgs, error) {
	args, err := bottools.ParseChatReadArgs(raw)
	if err != nil {
		return botToolChatReadArgs{}, botToolError(err)
	}
	return args, nil
}

func (a *App) botToolChatRead(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.ChatRead(a, scope, raw)
	if err != nil {
		return nil, botToolError(err)
	}
	return out, nil
}

// --- chat_new --------------------------------------------------------------

// botToolChatNewArgs is the decoded chat_new argument object. Images are the
// already-normalized absolute paths; the bytes are read by preflight.
type botToolChatNewArgs struct {
	Title   string   `json:"title"`
	Brief   string   `json:"brief"`
	Message string   `json:"message,omitempty"`
	Images  []string `json:"images"`
}

// botToolChatNewResult says where the new chat went, so the bot can tell the
// person which chat it opened instead of delegating silently.
type botToolChatNewResult struct {
	ChatID      string `json:"chat_id"`
	Title       string `json:"title"`
	Role        string `json:"role"`
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name,omitempty"`
	Placement   string `json:"placement"`
}

// parseBotToolChatNewArgs decodes chat_new. A work chat without a brief is
// not work, so both fields are required and the title is normalized the same
// way a rename is.
func parseBotToolChatNewArgs(raw json.RawMessage) (botToolChatNewArgs, error) {
	var args botToolChatNewArgs
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return botToolChatNewArgs{}, err
	}
	title, err := normalizeBotToolChatTitle(args.Title)
	if err != nil {
		return botToolChatNewArgs{}, err
	}
	brief := strings.TrimSpace(args.Brief)
	if brief == "" {
		brief = strings.TrimSpace(args.Message)
	}
	if brief == "" {
		return botToolChatNewArgs{}, fmt.Errorf("%w: brief is required: state goal, constraints, acceptance and the report wanted back", ErrBotToolPolicy)
	}
	images, err := botToolImagePaths(BotOpChatNew, raw)
	if err != nil {
		return botToolChatNewArgs{}, err
	}
	return botToolChatNewArgs{Title: title, Brief: brief, Images: images}, nil
}

// normalizeBotToolChatTitle applies the rename rule: non-empty, whitespace
// collapsed, at most maxChatTitleRunes.
func normalizeBotToolChatTitle(raw string) (string, error) {
	title := truncateRunes(cleanName(raw), maxChatTitleRunes)
	if title == "" {
		return "", fmt.Errorf("%w: title is required", ErrBotToolPolicy)
	}
	if len([]rune(cleanName(raw))) > maxChatTitleRunes {
		return "", fmt.Errorf("%w: title is longer than %d characters", ErrBotToolPolicy, maxChatTitleRunes)
	}
	return title, nil
}

// botToolChatNew creates a work chat in the background and writes the brief
// as its first message. It does not select or focus the new chat; the result
// carries the project it was placed in.
func (a *App) botToolChatNew(scope botToolScope, raw json.RawMessage) (any, error) {
	images, err := preloadBotToolImages(BotOpChatNew, raw)
	if err != nil {
		return nil, err
	}
	return a.botToolChatNewImages(scope, raw, images)
}

// botToolChatNewImages is botToolChatNew with its pictures already read.
func (a *App) botToolChatNewImages(scope botToolScope, raw json.RawMessage, images []ChatImage) (any, error) {
	args, err := parseBotToolChatNewArgs(raw)
	if err != nil {
		return nil, err
	}
	if a.stopping {
		return nil, fmt.Errorf("%w: the app is shutting down", ErrBotToolPolicy)
	}
	c := a.freshChatState(args.Title, scope.ProjectID)
	c.meta.Role = ChatRoleWork
	c.meta.BotID = scope.BotID
	c.meta.ParentChat = scope.BotChatID
	// A new work chat starts in the auto mode, the same default the bot chat
	// carries: a simple, serial task can then be done in that chat instead of
	// always paying a second hop through an hc worker. Only the create path
	// sets this; existing chats keep whatever mode they were given.
	c.meta.Mode = "auto"
	a.bindNewChatHost(c, scope.ProjectID, "")
	if a.localDocs != nil {
		if err := a.localDocs.CreateChatRow(c.meta); err != nil {
			a.notify("创建会话失败："+err.Error(), true)
		}
	}
	a.chats = append(a.chats, c)
	a.syncChats()
	a.saveChats()
	// The brief's turn is the bot's own action; its completion must not wake
	// the bot again (bot_events.go attributes the turn's source).
	a.markBotTurnSource(c.meta.ID, scope.BotID)
	// The brief is the chat's first turn, with the pictures in the same
	// message. A chat bound to another host is written as a document row for
	// that host; a local one takes the usual send path, including a lazily
	// started sidecar in the background.
	if a.chatIsRemote(c) {
		a.sendRemoteTurn(c, args.Brief, images)
	} else {
		a.sendTurnFor(c, args.Brief, images, "")
	}
	a.noteMainGroupWorkChat(scope.BotChatID, c.meta.ID, c.meta.Title)
	return botToolChatNewResult{
		ChatID:      c.meta.ID,
		Title:       c.meta.Title,
		Role:        ChatRoleWork,
		ProjectID:   scope.ProjectID,
		ProjectName: scope.Project.Name,
		Placement:   "project/" + scope.ProjectID,
	}, nil
}

// --- chat_send -------------------------------------------------------------

// botToolChatSendArgs is the decoded chat_send argument object. Images are
// the already-normalized absolute paths; the bytes are read by preflight.
type botToolChatSendArgs struct {
	ChatID  string   `json:"chat_id"`
	Text    string   `json:"text"`
	Message string   `json:"message,omitempty"`
	Images  []string `json:"images"`
}

// botToolChatSendResult reports the appended instruction.
type botToolChatSendResult struct {
	ChatID string `json:"chat_id"`
	Sent   bool   `json:"sent"`
	Queued bool   `json:"queued"`
}

// parseBotToolChatSendArgs decodes chat_send's required fields.
func parseBotToolChatSendArgs(raw json.RawMessage) (botToolChatSendArgs, error) {
	var args botToolChatSendArgs
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return botToolChatSendArgs{}, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	args.Text = strings.TrimSpace(args.Text)
	if args.Text == "" {
		args.Text = strings.TrimSpace(args.Message)
	}
	if args.ChatID == "" {
		return botToolChatSendArgs{}, fmt.Errorf("%w: chat_id is required", ErrBotToolPolicy)
	}
	if args.Text == "" {
		return botToolChatSendArgs{}, fmt.Errorf("%w: text is required", ErrBotToolPolicy)
	}
	images, err := botToolImagePaths(BotOpChatSend, raw)
	if err != nil {
		return botToolChatSendArgs{}, err
	}
	args.Images = images
	return args, nil
}

// botToolMaySend is the chat_send policy: an existing work chat in this
// project, never the bot's own chat and never another bot's work chat. It
// says nothing about permissions: chat_send appends text and never calls an
// approval or a permission-mode path.
func botToolMaySend(scope botToolScope, c Chat) error {
	role := ChatRoleOf(c)
	if role != ChatRoleWork {
		return fmt.Errorf("%w: chat_send only appends to a work chat, not a %s chat", ErrBotToolPolicy, role)
	}
	if strings.TrimSpace(c.ProjectID) != scope.ProjectID {
		return fmt.Errorf("%w: chat %q belongs to another project", ErrBotToolScope, c.ID)
	}
	if owner := normalizeChatRef(c.BotID); owner != "" && owner != scope.BotID {
		return fmt.Errorf("%w: chat %q belongs to another bot", ErrBotToolPolicy, c.ID)
	}
	return nil
}

// botToolChatSend appends one instruction to a work chat. It uses the same
// send path as a person typing (or the remote document path for a chat bound
// to another host), so a queued turn is not lost.
func (a *App) botToolChatSend(scope botToolScope, raw json.RawMessage) (any, error) {
	images, err := preloadBotToolImages(BotOpChatSend, raw)
	if err != nil {
		return nil, err
	}
	return a.botToolChatSendImages(scope, raw, images)
}

// botToolChatSendImages is botToolChatSend with its pictures already read.
func (a *App) botToolChatSendImages(scope botToolScope, raw json.RawMessage, images []ChatImage) (any, error) {
	args, err := parseBotToolChatSendArgs(raw)
	if err != nil {
		return nil, err
	}
	c, err := a.botToolChat(scope, args.ChatID)
	if err != nil {
		return nil, err
	}
	if err := botToolMaySend(scope, c.meta); err != nil {
		return nil, err
	}
	if a.chatIsRemote(c) {
		// A remote turn is a document row the bound host claims when it
		// syncs; the composer's draft rule describes the person's input, not
		// a programmatic append, so only a shutting-down app refuses.
		if a.stopping {
			return nil, fmt.Errorf("%w: the app is shutting down", ErrBotToolPolicy)
		}
	} else {
		ready, why := a.composerSendReady(c)
		if !ready {
			return nil, fmt.Errorf("%w: chat %q is not ready: %s", ErrBotToolPolicy, c.meta.ID, why)
		}
	}
	queued := c.sending || len(c.pending) > 0
	// This turn was started by the bot; its turn_end must not wake the bot.
	a.markBotTurnSource(c.meta.ID, scope.BotID)
	if a.chatIsRemote(c) {
		a.sendRemoteTurn(c, args.Text, images)
	} else {
		a.sendTurnFor(c, args.Text, images, "")
	}
	return botToolChatSendResult{ChatID: c.meta.ID, Sent: true, Queued: queued}, nil
}

// --- chat_rename -----------------------------------------------------------

// botToolChatRenameArgs is the decoded chat_rename argument object.
type botToolChatRenameArgs struct {
	ChatID string `json:"chat_id"`
	Title  string `json:"title"`
}

// botToolChatRenameResult reports the new title.
type botToolChatRenameResult struct {
	ChatID string `json:"chat_id"`
	Title  string `json:"title"`
}

// parseBotToolChatRenameArgs decodes chat_rename and normalizes the title.
func parseBotToolChatRenameArgs(raw json.RawMessage) (botToolChatRenameArgs, error) {
	var args botToolChatRenameArgs
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return botToolChatRenameArgs{}, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	if args.ChatID == "" {
		return botToolChatRenameArgs{}, fmt.Errorf("%w: chat_id is required", ErrBotToolPolicy)
	}
	title, err := normalizeBotToolChatTitle(args.Title)
	if err != nil {
		return botToolChatRenameArgs{}, err
	}
	args.Title = title
	return args, nil
}

// botToolMayRename is the chat_rename policy: any chat in this project except
// the bot's own conversation, whose title names the project's bot. Only the
// title changes; content and ownership are never touched.
func botToolMayRename(scope botToolScope, c Chat) error {
	if strings.TrimSpace(c.ProjectID) != scope.ProjectID {
		return fmt.Errorf("%w: chat %q belongs to another project", ErrBotToolScope, c.ID)
	}
	if ChatRoleOf(c) == ChatRoleBot {
		return fmt.Errorf("%w: the bot chat's title belongs to the project", ErrBotToolPolicy)
	}
	return nil
}

// botToolChatRename renames one chat in this project.
func (a *App) botToolChatRename(scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := parseBotToolChatRenameArgs(raw)
	if err != nil {
		return nil, err
	}
	c, err := a.botToolChat(scope, args.ChatID)
	if err != nil {
		return nil, err
	}
	if err := botToolMayRename(scope, c.meta); err != nil {
		return nil, err
	}
	if !a.renameChat(c.meta.ID, args.Title) {
		return nil, fmt.Errorf("%w: chat %q could not be renamed", ErrBotToolPolicy, c.meta.ID)
	}
	return botToolChatRenameResult{ChatID: c.meta.ID, Title: c.meta.Title}, nil
}

// --- chat_archive ----------------------------------------------------------

// botToolChatArchiveArgs is the decoded chat_archive argument object. archived
// defaults to true, so a bare chat_ids list archives.
type botToolChatArchiveArgs struct {
	ChatIDs  []string `json:"chat_ids"`
	ChatID   string   `json:"chat_id,omitempty"`
	Archived *bool    `json:"archived"`
}

// botToolChatArchiveItem is one id's outcome. A refusal is reported here, not
// as a call failure, so a batch can mix successes and refusals.
type botToolChatArchiveItem struct {
	ChatID   string `json:"chat_id"`
	Title    string `json:"title,omitempty"`
	OK       bool   `json:"ok"`
	Archived bool   `json:"archived"`
	Changed  bool   `json:"changed"`
	Reason   string `json:"reason,omitempty"`
}

// botToolChatArchiveResult is the chat_archive payload. Archived is the
// requested state; each row carries the state it reached. The tool is
// idempotent, so a repeated call reports OK with changed=false.
type botToolChatArchiveResult struct {
	Archived  bool                     `json:"archived"`
	Succeeded int                      `json:"succeeded"`
	Failed    int                      `json:"failed"`
	Results   []botToolChatArchiveItem `json:"results"`
}

// parseBotToolChatArchiveArgs decodes chat_archive. At least one chat id is
// required; refs are trimmed and de-duplicated so a repeated id is one row.
func parseBotToolChatArchiveArgs(raw json.RawMessage) (botToolChatArchiveArgs, error) {
	var args botToolChatArchiveArgs
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return botToolChatArchiveArgs{}, err
	}
	if len(args.ChatIDs) == 0 && strings.TrimSpace(args.ChatID) != "" {
		args.ChatIDs = []string{args.ChatID}
	}
	args.ChatIDs = normalizeBotToolRefs(args.ChatIDs)
	if len(args.ChatIDs) == 0 {
		return botToolChatArchiveArgs{}, fmt.Errorf("%w: chat_ids is required", ErrBotToolPolicy)
	}
	return args, nil
}

// botToolChatArchive archives or restores one or more chats in this project.
// Each id is resolved and checked on its own: another project's chat, a bot
// chat and a running or waiting chat are refused in that row while the rest
// of the batch proceeds. It never deletes and never touches messages.
func (a *App) botToolChatArchive(scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := parseBotToolChatArchiveArgs(raw)
	if err != nil {
		return nil, err
	}
	archived := true
	if args.Archived != nil {
		archived = *args.Archived
	}
	now := time.Now()
	out := botToolChatArchiveResult{Archived: archived,
		Results: make([]botToolChatArchiveItem, 0, len(args.ChatIDs))}
	changedAny := false
	for _, id := range args.ChatIDs {
		item := botToolChatArchiveItem{ChatID: id}
		c, err := a.botToolChat(scope, id)
		if err != nil {
			item.Reason = err.Error()
			out.Failed++
			out.Results = append(out.Results, item)
			continue
		}
		item.Title = c.meta.Title
		changed, err := a.applyChatArchive(c, archived, now)
		if err != nil {
			item.Reason = err.Error()
			out.Failed++
			out.Results = append(out.Results, item)
			continue
		}
		item.OK = true
		item.Archived = chatArchived(c)
		item.Changed = changed
		changedAny = changedAny || changed
		out.Succeeded++
		out.Results = append(out.Results, item)
	}
	// One write for the batch: per-id checks stay independent, but a batch
	// must not queue one document save per chat.
	if changedAny {
		a.saveChats()
	}
	return out, nil
}

// --- chat_interrupt --------------------------------------------------------

// botToolChatInterruptArgs is the decoded chat_interrupt argument object.
type botToolChatInterruptArgs struct {
	ChatID string `json:"chat_id"`
}

// botToolChatInterruptResult reports what was interrupted.
type botToolChatInterruptResult struct {
	ChatID      string   `json:"chat_id"`
	Interrupted bool     `json:"interrupted"`
	Runs        []string `json:"runs"`
}

// parseBotToolChatInterruptArgs decodes chat_interrupt.
func parseBotToolChatInterruptArgs(raw json.RawMessage) (botToolChatInterruptArgs, error) {
	var args botToolChatInterruptArgs
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return botToolChatInterruptArgs{}, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	if args.ChatID == "" {
		return botToolChatInterruptArgs{}, fmt.Errorf("%w: chat_id is required", ErrBotToolPolicy)
	}
	return args, nil
}

func (a *App) botToolChatRunning(c *chatState, runs []Run) bool {
	if c == nil {
		return false
	}
	if c.orchWorking || c.sending || c.orch != nil || a.remoteChatWorking(c) {
		return true
	}
	for _, r := range runs {
		if strings.TrimSpace(r.ChatID) == c.meta.ID && strings.ToLower(strings.TrimSpace(r.State)) == "live" {
			return true
		}
	}
	return false
}

// botToolLiveRuns returns the ids of live worker runs for one chat.
func botToolLiveRuns(runs []Run, chatID string) []string {
	var out []string
	for _, r := range runs {
		if strings.TrimSpace(r.ChatID) != chatID {
			continue
		}
		if strings.ToLower(strings.TrimSpace(r.State)) != "live" {
			continue
		}
		out = append(out, r.ID)
	}
	return out
}

// botToolMayInterrupt is the chat_interrupt policy: only a work chat this bot
// created, and only while it is still running. A person's chat can never be
// interrupted, even if it is running.
func botToolMayInterrupt(scope botToolScope, c Chat, running bool) error {
	if ChatRoleOf(c) != ChatRoleWork {
		return fmt.Errorf("%w: a %s chat can never be interrupted by the bot", ErrBotToolPolicy, ChatRoleOf(c))
	}
	owner := normalizeChatRef(c.BotID)
	if owner == "" || owner != scope.BotID {
		return fmt.Errorf("%w: chat %q was not created by this bot", ErrBotToolPolicy, c.ID)
	}
	if strings.TrimSpace(c.ProjectID) != scope.ProjectID {
		return fmt.Errorf("%w: chat %q belongs to another project", ErrBotToolScope, c.ID)
	}
	if !running {
		return fmt.Errorf("%w: chat %q is not running", ErrBotToolPolicy, c.ID)
	}
	return nil
}

// botToolChatInterrupt interrupts a bot-created running chat: its current
// sidecar turn and any live worker runs it owns.
func (a *App) botToolChatInterrupt(scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := parseBotToolChatInterruptArgs(raw)
	if err != nil {
		return nil, err
	}
	c, err := a.botToolChat(scope, args.ChatID)
	if err != nil {
		return nil, err
	}
	running := a.botToolChatRunning(c, a.runs)
	if err := botToolMayInterrupt(scope, c.meta, running); err != nil {
		return nil, err
	}
	if a.chatIsRemote(c) {
		return a.botToolChatInterruptRemote(c)
	}
	if c.orchActing {
		return nil, fmt.Errorf("%w: chat %q is already being interrupted", ErrBotToolPolicy, c.meta.ID)
	}
	live := botToolLiveRuns(a.runs, c.meta.ID)
	if c.orch == nil && len(live) == 0 {
		return nil, fmt.Errorf("%w: chat %q is starting; there is no live turn to interrupt yet", ErrBotToolPolicy, c.meta.ID)
	}
	if c.orch != nil {
		a.interruptChatTurn(c)
	}
	for _, id := range live {
		if r, ok := a.runByID(id); ok {
			a.interruptRun(r)
		}
	}
	if live == nil {
		live = []string{}
	}
	return botToolChatInterruptResult{ChatID: c.meta.ID, Interrupted: true, Runs: live}, nil
}

func (a *App) botToolChatInterruptRemote(c *chatState) (any, error) {
	link := a.remoteChatLinkForHost(c.meta.HostID)
	if link == nil || link.ChatID() != c.meta.ID || link.State() != remoteChatOnline || !link.projected() {
		return nil, fmt.Errorf("%w: chat %q 的 host 未连接，无法中断", ErrBotToolPolicy, c.meta.ID)
	}
	a.interruptRemoteChatTurn(c)
	live := botToolLiveRuns(a.runs, c.meta.ID)
	if live == nil {
		live = []string{}
	}
	return botToolChatInterruptResult{ChatID: c.meta.ID, Interrupted: true, Runs: live}, nil
}

// --- chat_watch ------------------------------------------------------------

// botToolChatWatchArgs is the decoded chat_watch argument object.
type botToolChatWatchArgs struct {
	ChatID string `json:"chat_id"`
}

// parseBotToolChatWatchArgs decodes chat_watch.
func parseBotToolChatWatchArgs(raw json.RawMessage) (botToolChatWatchArgs, error) {
	var args botToolChatWatchArgs
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return botToolChatWatchArgs{}, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	if args.ChatID == "" {
		return botToolChatWatchArgs{}, fmt.Errorf("%w: chat_id is required", ErrBotToolPolicy)
	}
	return args, nil
}

// botToolChatWatch registers one chat for event flow. It is idempotent per
// chat and refuses past the concurrency cap instead of queueing. The bot chat
// itself cannot be watched: watching yourself is an event loop. A child the
// bot created through chat_new is already owned through Chat.BotID, so it is
// reported as watched without taking a slot or failing at the cap.
func (a *App) botToolChatWatch(scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := parseBotToolChatWatchArgs(raw)
	if err != nil {
		return nil, err
	}
	c, err := a.botToolChat(scope, args.ChatID)
	if err != nil {
		return nil, err
	}
	if c.meta.ID == scope.BotChatID {
		return nil, fmt.Errorf("%w: a bot chat cannot watch itself", ErrBotToolPolicy)
	}
	root, err := BotRuntimeRoot(scope.ProjectID)
	if err != nil {
		return nil, err
	}
	if botChatChildOf(c, scope.BotID) {
		watches, err := loadBotWatches(root)
		if err != nil {
			return nil, err
		}
		limit := botWatchLimit
		if limit <= 0 {
			limit = BotWatchLimit
		}
		return botWatchResult{ChatID: c.meta.ID, Watching: true, Added: false,
			Watched: len(watches), Limit: limit}, nil
	}
	result, err := registerBotWatch(root, scope.ProjectID, scope.BotID, c.meta.ID, time.Now(), botWatchLimit)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBotToolPolicy, err)
	}
	return result, nil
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

func (a *App) botToolWait(scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := parseBotToolWaitArgs(raw)
	if err != nil {
		return nil, err
	}
	target := scope.BotChatID
	if args.ChatID != "" {
		c, err := a.botToolChat(scope, args.ChatID)
		if err != nil {
			return nil, err
		}
		target = c.meta.ID
	}
	rt, err := a.botRuntimeFor(scope.ProjectID, scope.BotID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]string{"kind": "wait", "reason": args.Reason})
	if err != nil {
		return nil, err
	}
	at := time.Now().Add(time.Duration(args.InMinutes) * time.Minute)
	timer, err := rt.Engine().Timers().Upsert(bot.Timer{
		ID:      "wake-" + target,
		ChatID:  target,
		FireAt:  at,
		Payload: payload,
	})
	if err != nil {
		return nil, err
	}
	return botToolWaitResult{
		TimerID:   timer.ID,
		ChatID:    timer.ChatID,
		FireAt:    botToolTime(timer.FireAt),
		InMinutes: args.InMinutes,
	}, nil
}

// --- remember --------------------------------------------------------------

type botToolRememberArgs = bottools.RememberArgs

type botToolRememberResult = bottools.RememberResult

func parseBotToolRememberArgs(raw json.RawMessage) (botToolRememberArgs, error) {
	args, err := bottools.ParseRememberArgs(raw)
	if err != nil {
		return botToolRememberArgs{}, botToolError(err)
	}
	return args, nil
}

func botDefaultMemoryScope(memoryScope string) memory.Scope {
	return bottools.DefaultMemoryScope(memoryScope)
}

func botMayWriteMemoryScope(memoryScope string, scope memory.Scope) bool {
	return bottools.MayWriteMemoryScope(memoryScope, scope)
}

func botRememberStoresState(text string) bool {
	return bottools.RememberStoresState(text)
}

func (a *App) botToolRemember(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.Remember(a, scope, raw, time.Now())
	if err != nil {
		return nil, botToolError(err)
	}
	return out, nil
}

// --- history_search --------------------------------------------------------

type botToolHistoryArgs = bottools.HistoryArgs

type botToolHistoryResult = bottools.HistoryResult

func parseBotToolHistoryArgs(raw json.RawMessage) (botHistoryQuery, botToolHistoryArgs, error) {
	query, args, err := bottools.ParseHistoryArgs(raw)
	if err != nil {
		return botHistoryQuery{}, botToolHistoryArgs{}, botToolError(err)
	}
	return query, args, nil
}

func (a *App) botToolHistorySearch(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.HistorySearch(context.Background(), a, scope, raw)
	if err != nil {
		return nil, botToolError(err)
	}
	return out, nil
}

func botHistoryCitation(hit botHistoryHit) string {
	return bottools.HistoryCitation(hit)
}

// --- memory_search ---------------------------------------------------------

type botToolMemoryResult = bottools.MemoryResult

func (a *App) botToolMemorySearch(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.MemorySearch(a, scope, raw)
	if err != nil {
		return nil, botToolError(err)
	}
	return out, nil
}

// --- goal_update -----------------------------------------------------------

// botToolGoalStep is one plan step in a goal_update call.
type botToolGoalStep struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// botToolGoalArgs is the decoded goal_update argument object. The optional
// fields are pointers so "not mentioned" is different from "set to empty":
// an update only changes what the call names.
type botToolGoalArgs struct {
	GoalID      string             `json:"goal_id"`
	Title       *string            `json:"title"`
	Status      *string            `json:"status"`
	Plan        *[]botToolGoalStep `json:"plan"`
	Progress    *string            `json:"progress"`
	LinkedChats *[]string          `json:"linked_chats"`
	LinkedRuns  *[]string          `json:"linked_runs"`
}

// botToolGoalResult is the goal_update payload.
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

// parseBotToolGoalArgs decodes goal_update.
func parseBotToolGoalArgs(raw json.RawMessage) (botToolGoalArgs, error) {
	var args botToolGoalArgs
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return botToolGoalArgs{}, err
	}
	args.GoalID = strings.TrimSpace(args.GoalID)
	return args, nil
}

// botToolApplyGoal is the goal_update policy and merge in one pure step. A
// new goal needs a title; an update changes only the fields the call names.
// Marking a goal done needs a new progress conclusion in the same call: that
// conclusion is the report the completion rests on (docs/project-bot.md 6).
func botToolApplyGoal(goal memory.Goal, args botToolGoalArgs, projectID, source string, now time.Time) (memory.Goal, error) {
	goal.ProjectID = strings.TrimSpace(projectID)
	// A goal's source points at the transcript that created or last changed
	// it, so an update moves it to this call's bot-chat turn.
	goal.Source = source
	if args.Title != nil {
		title := cleanName(*args.Title)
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
			text := cleanName(step.Text)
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

// normalizeBotToolRefs trims a reference list and removes repeats, keeping the
// caller's order.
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

// botToolGoalLinkError checks that linked chats and runs belong to this
// project. A goal may only point at work this project owns.
func (a *App) botToolGoalLinkError(scope botToolScope, args botToolGoalArgs) error {
	if args.LinkedChats != nil {
		for _, id := range *args.LinkedChats {
			if _, err := a.botToolChat(scope, id); err != nil {
				return err
			}
		}
	}
	if args.LinkedRuns != nil {
		for _, id := range *args.LinkedRuns {
			id = strings.TrimSpace(id)
			if id == "" {
				return fmt.Errorf("%w: linked run id is empty", ErrBotToolPolicy)
			}
			run, ok := a.runByID(id)
			if !ok {
				return fmt.Errorf("%w: run %q is not loaded", ErrBotToolScope, id)
			}
			if project := strings.TrimSpace(run.Project); project != "" && project != scope.ProjectID {
				return fmt.Errorf("%w: run %q belongs to project %q", ErrBotToolScope, id, project)
			}
			if strings.TrimSpace(run.Project) == "" && strings.TrimSpace(run.ChatID) != "" {
				if _, err := a.botToolChat(scope, run.ChatID); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// botToolGoalUpdate creates or updates one project goal.
func (a *App) botToolGoalUpdate(scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := parseBotToolGoalArgs(raw)
	if err != nil {
		return nil, err
	}
	if err := a.botToolGoalLinkError(scope, args); err != nil {
		return nil, err
	}
	root, err := BotMemoryRoot()
	if err != nil {
		return nil, err
	}
	store, err := memory.Open(root)
	if err != nil {
		return nil, err
	}
	now := time.Now()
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
	goal, err = botToolApplyGoal(goal, args, scope.ProjectID,
		botMemorySource(scope.BotChatID, scope.Turn), now)
	if err != nil {
		return nil, err
	}
	saved, err := store.SaveGoal(goal)
	if err != nil {
		return nil, err
	}
	nextCheck, _ := a.syncBotGoalCheck(scope, saved, now)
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

func (a *App) syncBotGoalCheck(scope botToolScope, goal memory.Goal, now time.Time) (time.Time, error) {
	id := "goal-" + goal.ID
	rt, err := a.botRuntimeFor(scope.ProjectID, scope.BotID)
	if err != nil {
		return time.Time{}, err
	}
	if !goal.IsActive() || len(goal.OpenSteps()) == 0 {
		if _, err := rt.Engine().Timers().Cancel(id); err != nil {
			return time.Time{}, err
		}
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
	timer, err := rt.Engine().Timers().Upsert(bot.Timer{
		ID:        id,
		ChatID:    scope.BotChatID,
		EventType: botGoalCheckEvent,
		FireAt:    now.Add(botGoalCheckEvery),
		Payload:   payload,
	})
	if err != nil {
		return time.Time{}, err
	}
	return timer.FireAt, nil
}
