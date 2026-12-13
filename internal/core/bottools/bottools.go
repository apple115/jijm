// Package bottools holds the host-independent half of the project bot's tool
// calls: the operation names, argument parsing, shared output shapes, the
// policy every host must apply and the tools that only read state.
//
// The GUI shell (internal/app) and the headless host (internal/hostcore)
// differ in where they read and write runtime state, not in what a tool means.
// Each implements Reader over its own data source; the tools here are written
// against that interface so the two hosts cannot drift apart. Tools that start
// a turn, register a watcher or interrupt a process stay on the host, but they
// reuse the parsing, policy and output types defined here.
package bottools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"jijm/internal/core"
	"jijm/internal/memory"
)

// The project bot's tool entry points.
const (
	OpProjectBoard  = "project_board"
	OpChatList      = "chat_list"
	OpChatRead      = "chat_read"
	OpChatNew       = "chat_new"
	OpChatSend      = "chat_send"
	OpChatRename    = "chat_rename"
	OpChatArchive   = "chat_archive"
	OpChatInterrupt = "chat_interrupt"
	OpChatWatch     = "chat_watch"
	OpRemember      = "remember"
	OpHistorySearch = "history_search"
	OpMemorySearch  = "memory_search"
	OpGoalUpdate    = "goal_update"
	OpTerminalRead  = "terminal_read"
	OpWait          = "wait"
	OpCron          = "cron"
	OpNotify        = "notify"
)

// Tool limits. They mirror the sidecar schemas and are enforced again here:
// the sidecar is a client and a model can send anything.
const (
	ChatListDefaultLimit = 50
	ChatListMaxLimit     = 200
	ChatReadDefaultLimit = 20
	ChatReadMaxLimit     = 200
	MemoryDefaultLimit   = 20
	MemoryMaxLimit       = 100
	MessageMaxRunes      = 4000
	QueryTimeout         = 15 * time.Second
	WaitMinMinutes       = 1
	WaitMaxMinutes       = 24 * 60
	WaitReasonRunes      = 500
	GoalCheckEvery       = 30 * time.Minute
	GoalCheckEvent       = "goal.check"
	ChatTitleRunes       = 64
	MaxImages            = 8

	// The terminal reader's bounds mirror internal/host's project-terminal
	// API. They live here too because this layer cannot import an infra
	// package; the numbers are part of the tool's wire contract.
	TerminalReadDefaultLines = 120
	TerminalReadMaxLines     = 500
	TerminalReadMaxBytes     = 32 << 10

	WaitTimerPrefix = "wake-"
	GoalTimerPrefix = "goal-"
)

// Errors a bot tool call can name. They are sentinels so the frame handler can
// map a refusal to a tool error without parsing strings, and both hosts share
// these exact values so a call refuses the same way wherever it runs.
var (
	// ErrUnknownOp means the op is not supported.
	ErrUnknownOp = errors.New("bot tool: unknown op")
	// ErrNotBotChat means the caller's chat is not a bot chat, so it has no
	// project scope to act in.
	ErrNotBotChat = errors.New("bot tool: the chat is not a bot chat")
	// ErrScope means the target belongs to another project (or does not
	// exist in this one).
	ErrScope = errors.New("bot tool: target is outside this bot's project")
	// ErrPolicy means the call is in scope but the tool's own rule refuses
	// it (a user chat may not be interrupted, the watch cap is full).
	ErrPolicy = errors.New("bot tool: policy refused the call")
	// ErrUnavailable means the host has no backing store or callback for the
	// call.
	ErrUnavailable = errors.New("bot tool: tools are unavailable")
)

// Scope is everything a tool call may rely on after the seam resolved the bot
// chat. BotID is the value work chats carry in Chat.BotID. HomeID is the
// project the bot chat lives in: its runtime state (timers, watches, bot
// preferences) belongs there. ProjectID and Project name the work project the
// current call acts on; ResolveScope starts them at the home and Retarget
// moves them to the project a call selects. Work lists every project the bot
// may act in, and no tool may touch another.
type Scope struct {
	BotChatID string
	BotID     string
	HomeID    string
	// BotHome is true when the home is a storage namespace with no work
	// directory of its own.
	BotHome   bool
	ProjectID string
	Project   core.Project
	Work      []core.Project
	Bot       core.Bot
	// requireLocal and deviceID carry ScopeOptions.RequireLocalProject to
	// Retarget, which must refuse a work project bound to another host.
	requireLocal bool
	deviceID     string
	// Turn is the bot chat's current turn, used to stamp a memory source.
	Turn int
}

// Reader is the host-side data source a shared tool reads. Every method
// returns core or memory types, so no host type can leak into this layer.
type Reader interface {
	// DeviceID names the local device; an empty value means the host has no
	// document store and every unbound row counts as local.
	DeviceID() string
	Projects() []core.Project
	Chats() []core.Chat
	ChatItems(chatID string) ([]core.ChatItem, error)
	BoardChat(chatID string) (core.BoardChat, bool)
	BoardChats() []core.BoardChat
	Runs() []core.Run
	MemoryStore() (*memory.Store, error)
	HistoryRows(projectID, botID string) ([]core.BotHistoryRow, error)
	Terminals(projectID string) []core.BotBoardTerminal
	TerminalTail(ctx context.Context, projectID, address string, lines int) (string, bool, error)
}

type HistoryChatSearcher interface {
	SearchHistoryChatIDs(projectID, botID, terms string) ([]string, bool, error)
	HistoryRowsForChats(chatIDs []string) ([]core.BotHistoryRow, error)
}

// ScopeOptions tunes scope resolution for one host.
type ScopeOptions struct {
	// Now stamps the default bot record of a project that has none.
	Now time.Time
	// RequireLocalProject refuses a project bound to another host. The
	// headless host always sets it: it cannot act for another device. The
	// GUI shell leaves it off because its bot chat stays local even when the
	// project's work chats live on a remote host.
	RequireLocalProject bool
}

// ResolveScope applies the project boundary shared by both hosts. The bot
// chat must be loaded, must have the bot role, must name a loaded project and
// must be bound to this device. A project without a stored bot record still
// gets the v1 defaults, so a bot chat read from an older document keeps the
// project scope rather than gaining global memory rights.
func ResolveScope(r Reader, botChatID string, opts ScopeOptions) (Scope, error) {
	id := core.NormalizeChatRef(botChatID)
	if id == "" {
		return Scope{}, fmt.Errorf("%w: bot chat id is empty", ErrNotBotChat)
	}
	meta, ok := findChat(r.Chats(), id)
	if !ok {
		return Scope{}, fmt.Errorf("%w: chat %q is not loaded", ErrNotBotChat, botChatID)
	}
	if core.ChatRoleOf(meta) != core.ChatRoleBot {
		return Scope{}, fmt.Errorf("%w: chat %q is %s", ErrNotBotChat, id, core.ChatRoleOf(meta))
	}
	projectID := strings.TrimSpace(meta.ProjectID)
	if projectID == "" {
		return Scope{}, fmt.Errorf("%w: bot chat %q has no project", ErrScope, id)
	}
	project, ok := findProject(r.Projects(), projectID)
	if !ok {
		return Scope{}, fmt.Errorf("%w: bot project %q is not loaded", ErrScope, projectID)
	}
	deviceID := strings.TrimSpace(r.DeviceID())
	if (opts.RequireLocalProject && !ProjectLocal(project, deviceID)) || !LocalChat(meta, deviceID) {
		return Scope{}, fmt.Errorf("%w: bot chat %q is bound to another host", ErrScope, id)
	}
	// The record is the one this chat names, not the project's primary one:
	// each bot has its own instructions, model and memory scope. A legacy bot
	// chat with no BotID is the primary's; an id with no record is a deleted
	// bot, whose archived chat must not act again.
	botID := core.NormalizeChatRef(meta.BotID)
	if botID == "" {
		botID = core.NormalizeChatRef(projectID)
	}
	bot, ok := core.FindBot(project, botID)
	if !ok {
		if botID != core.NormalizeChatRef(projectID) {
			return Scope{}, fmt.Errorf("%w: bot %q is not in project %q", ErrScope, botID, projectID)
		}
		now := opts.Now
		if now.IsZero() {
			now = time.Now()
		}
		bot = core.DefaultBot(projectID, now)
	}
	items, err := r.ChatItems(id)
	if err != nil {
		items = nil
	}
	return Scope{
		BotChatID:    id,
		BotID:        botID,
		HomeID:       projectID,
		BotHome:      project.BotHome,
		ProjectID:    projectID,
		Project:      project,
		Work:         core.BotProjects(r.Projects(), projectID, botID),
		Bot:          bot,
		Turn:         Turn(items),
		requireLocal: opts.RequireLocalProject,
		deviceID:     deviceID,
	}, nil
}

// ChatInScope resolves a chat id inside the bot's project. It is the single
// chat-scope gate for every chat-taking tool.
func ChatInScope(r Reader, scope Scope, raw string) (core.Chat, error) {
	id := core.NormalizeChatRef(raw)
	if id == "" {
		return core.Chat{}, fmt.Errorf("%w: chat_id is required", ErrScope)
	}
	meta, ok := findChat(r.Chats(), id)
	if !ok {
		return core.Chat{}, fmt.Errorf("%w: chat %q is not loaded", ErrScope, raw)
	}
	if strings.TrimSpace(meta.ProjectID) != scope.ProjectID {
		return core.Chat{}, fmt.Errorf("%w: chat %q belongs to project %q", ErrScope, id,
			strings.TrimSpace(meta.ProjectID))
	}
	// A standalone bot's home is storage, not a project: only the bot's own
	// conversations live there.
	if scope.BotHome && scope.ProjectID == scope.HomeID && core.ChatRoleOf(meta) != core.ChatRoleBot {
		return core.Chat{}, fmt.Errorf("%w: chat %q is not one of this bot's conversations", ErrScope, id)
	}
	if scope.requireLocal && !LocalChat(meta, scope.deviceID) {
		return core.Chat{}, fmt.Errorf("%w: chat %q is bound to another host", ErrScope, id)
	}
	return meta, nil
}

// ProjectLocal reports whether project runs on this device. An empty machine
// and host are the local defaults, exactly as core.ChatSidecarCwd reads them.
func ProjectLocal(project core.Project, deviceID string) bool {
	machine := strings.TrimSpace(project.Machine)
	if machine != "" && machine != "local" {
		return false
	}
	host := strings.TrimSpace(project.HostID)
	return host == "" || host == strings.TrimSpace(deviceID)
}

// LocalChat reports whether chat executes on this device. An empty binding is
// a row written before chat bindings existed and counts as local.
func LocalChat(chat core.Chat, deviceID string) bool {
	hostID := strings.TrimSpace(chat.HostID)
	return hostID == "" || hostID == strings.TrimSpace(deviceID)
}

// Turn is the bot chat's current turn number. A turn is one person message on
// the bot chat; an untouched chat is turn 1 so a source pointer is still well
// formed.
func Turn(items []core.ChatItem) int {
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

// MemorySource is the required source pointer of a curated memory or goal:
// the bot chat and the turn that produced it (docs/project-bot.md 5.2).
func MemorySource(botChatID string, turn int) string {
	if turn < 1 {
		turn = 1
	}
	return fmt.Sprintf("chat/%s turn %d", strings.TrimSpace(botChatID), turn)
}

// NormalizeLimit applies one tool's default and hard cap. A negative limit is
// a client bug, not a request for "all"; it is refused by the caller's min
// check (the sidecar enforces the same bound).
func NormalizeLimit(limit, def, max int) int {
	if limit <= 0 {
		limit = def
	}
	if limit > max {
		limit = max
	}
	return limit
}

// NormalizeRefs trims a reference list and removes repeats, keeping the
// caller's order.
func NormalizeRefs(refs []string) []string {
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

// CleanName trims a typed name and collapses runs of whitespace.
func CleanName(raw string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
}

// NormalizeTitle applies the rename and create rule: non-empty, whitespace
// collapsed, at most ChatTitleRunes.
func NormalizeTitle(raw string) (string, error) {
	name := CleanName(raw)
	if name == "" {
		return "", fmt.Errorf("%w: title is required", ErrPolicy)
	}
	if len([]rune(name)) > ChatTitleRunes {
		return "", fmt.Errorf("%w: title is longer than %d characters", ErrPolicy, ChatTitleRunes)
	}
	return name, nil
}

// Time renders a time for a tool result. Zero stays empty rather than
// claiming 1970.
func Time(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// Millis renders unix milliseconds the same way.
func Millis(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
}

// TimePtr renders an optional time.
func TimePtr(at *time.Time) string {
	if at == nil {
		return ""
	}
	return Time(*at)
}

// TruncateTail keeps the last limit bytes of s without splitting a rune.
func TruncateTail(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	start := len(s) - limit
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// BoardRuns projects host runs into the board's plain-data input.
func BoardRuns(runs []core.Run) []core.BoardRun {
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

// BoardChatMeta is the board projection of a chat record with no live state.
// It is the fallback for a Reader that cannot supply one.
func BoardChatMeta(meta core.Chat) core.BoardChat {
	updatedMS := meta.Updated
	if updatedMS == 0 {
		updatedMS = meta.Created * 1000
	}
	return core.BoardChat{
		ID:        meta.ID,
		Title:     meta.Title,
		Role:      core.ChatRoleOf(meta),
		ProjectID: strings.TrimSpace(meta.ProjectID),
		BotID:     core.NormalizeChatRef(meta.BotID),
		UpdatedMS: updatedMS,
	}
}

func findChat(chats []core.Chat, id string) (core.Chat, bool) {
	id = core.NormalizeChatRef(id)
	if id == "" {
		return core.Chat{}, false
	}
	for _, chat := range chats {
		if core.NormalizeChatRef(chat.ID) == id {
			return chat, true
		}
	}
	return core.Chat{}, false
}

func findProject(projects []core.Project, id string) (core.Project, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return core.Project{}, false
	}
	for _, project := range projects {
		if strings.TrimSpace(project.ID) == id {
			return project, true
		}
	}
	return core.Project{}, false
}
