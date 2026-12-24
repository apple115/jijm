package bottools

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"jijm/internal/core"
	"jijm/internal/memory"
)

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
	OpWait          = "wait"
	OpCron          = "cron"
	OpNotify        = "notify"
)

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

	WaitTimerPrefix = "wake-"
	GoalTimerPrefix = "goal-"
)

var (
	ErrUnknownOp = errors.New("bot tool: unknown op")

	ErrNotBotChat = errors.New("bot tool: the chat is not a bot chat")

	ErrScope = errors.New("bot tool: target is outside this bot's project")

	ErrPolicy = errors.New("bot tool: policy refused the call")

	ErrUnavailable = errors.New("bot tool: tools are unavailable")
)

type Scope struct {
	BotChatID string
	BotID     string
	HomeID    string

	BotHome   bool
	ProjectID string
	Project   core.Project
	Work      []core.Project
	Bot       core.Bot

	requireLocal bool
	deviceID     string

	Turn int
}

type Reader interface {
	DeviceID() string
	Projects() []core.Project
	Chats() []core.Chat
	ChatItems(chatID string) ([]core.ChatItem, error)
	BoardChat(chatID string) (core.BoardChat, bool)
	BoardChats() []core.BoardChat
	Runs() []core.Run
	MemoryStore() (*memory.Store, error)
	HistoryRows(projectID, botID string) ([]core.BotHistoryRow, error)
}

type HistoryChatSearcher interface {
	SearchHistoryChatIDs(projectID, botID, terms string) ([]string, bool, error)
	HistoryRowsForChats(chatIDs []string) ([]core.BotHistoryRow, error)
}

type ScopeOptions struct {
	Now time.Time

	RequireLocalProject bool
}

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

	if scope.BotHome && scope.ProjectID == scope.HomeID && core.ChatRoleOf(meta) != core.ChatRoleBot {
		return core.Chat{}, fmt.Errorf("%w: chat %q is not one of this bot's conversations", ErrScope, id)
	}
	if scope.requireLocal && !LocalChat(meta, scope.deviceID) {
		return core.Chat{}, fmt.Errorf("%w: chat %q is bound to another host", ErrScope, id)
	}
	return meta, nil
}

func ProjectLocal(project core.Project, deviceID string) bool {
	machine := strings.TrimSpace(project.Machine)
	if machine != "" && machine != "local" {
		return false
	}
	host := strings.TrimSpace(project.HostID)
	return host == "" || host == strings.TrimSpace(deviceID)
}

func LocalChat(chat core.Chat, deviceID string) bool {
	hostID := strings.TrimSpace(chat.HostID)
	return hostID == "" || hostID == strings.TrimSpace(deviceID)
}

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

func MemorySource(botChatID string, turn int) string {
	if turn < 1 {
		turn = 1
	}
	return fmt.Sprintf("chat/%s turn %d", strings.TrimSpace(botChatID), turn)
}

func NormalizeLimit(limit, def, max int) int {
	if limit <= 0 {
		limit = def
	}
	if limit > max {
		limit = max
	}
	return limit
}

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

func CleanName(raw string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
}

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

func Time(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func Millis(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
}

func TimePtr(at *time.Time) string {
	if at == nil {
		return ""
	}
	return Time(*at)
}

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
