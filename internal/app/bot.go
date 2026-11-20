package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"jijm/internal/bot"
	"jijm/internal/claude"
	"jijm/internal/memory"
)

// The bot runtime is the lifecycle layer between one project's Bot record and
// the internal/bot primitives: it opens the durable engine, supplies the
// Runner that executes one run as a turn on the bot chat's own sidecar, and
// exposes the one entry point the rest of the app drives
// (docs/project-bot.md 3, 7).
//
// A run is short-lived and serial. Every run does the same five things:
//
//  1. the engine claims a batch of deduped events from the inbox;
//  2. the batch is rendered as the run's turn text;
//  3. the bot chat's executor queues that turn on its one sidecar, which the
//     chat started under the bot prompt;
//  4. the turn runs there, answering bot tool calls through handleBotTool and
//     writing its rows to the chat document as it goes;
//  5. the inbox cursor advances only when the run reported success, and the
//     reply is left on the chat, where the turn already showed it.
//
// The runtime owns no goroutine and no ticker. The caller drives it with
// Enqueue and Tick, so the v1 boundary stays explicit: events survive a
// restart, but nothing runs while the app is closed.

const (
	// botRunTimeout bounds one run. A turn that never ends must not wedge the
	// serial worker forever; the failure leaves the batch retryable.
	botRunTimeout = 10 * time.Minute
	// botRunSummaryRunes bounds the summary stored in the run record.
	botRunSummaryRunes = 200
)

// botChatTurnFunc runs one turn on the bot chat's own sidecar. The app
// supplies it from the chat executor path; the runtime never starts a sidecar
// of its own, so a bot chat has one owner and one session (bot_chat.go).
type botChatTurnFunc func(ctx context.Context, snap BotRunSnapshot, text string) (BotTurnResult, error)

// BotRuntimeConfig is the app's side of one bot's runtime. Every hook is
// optional; OpenBotRuntime fills in the production default so a test can
// replace only the part it exercises.
type BotRuntimeConfig struct {
	// ProjectID is the project the bot belongs to and the boundary every
	// event, tool and chat is scoped to.
	ProjectID string
	// BotID is the bot's own identity, the value its chats carry in
	// Chat.BotID. Defaults to ProjectID, which is the primary bot's id.
	BotID string
	// Root is the bot's runtime directory (inbox, timers, runs, outbox).
	Root string
	// Clock replaces the engine's time source in tests.
	Clock bot.Clock
	// ProactiveLevel selects the engine's notification policy.
	ProactiveLevel bot.ProactiveLevel
	// MaxEventsPerRun bounds how many inbox events one run may consume.
	MaxEventsPerRun int
	// Turn runs one turn on the bot chat's own sidecar. It is the only way a
	// run reaches a model: the app passes botChatEventTurn so the event batch
	// serializes with typed turns on the same session. A runtime without it
	// cannot run.
	Turn botChatTurnFunc
	// Tool runs one bot tool call. Defaults to a no-tool runtime, which
	// answers every request with an error instead of hanging the sidecar.
	Tool func(ctx context.Context, chatID, op string, args json.RawMessage) (any, error)
	// OnSession records a new session id on the bot chat. It runs after the
	// turn, before ingest, so a failed ingest still leaves a resumable run.
	OnSession func(chatID, sessionID string)
}

// BotRunSnapshot is the UI-thread capture of everything one run may read. It
// is plain data so the run itself never touches App state: the app captures
// the bot chat, the project, the board, the active chats, the goals and the
// memory core before a run starts.
type BotRunSnapshot struct {
	ProjectID   string
	ProjectName string
	Bot         Bot
	BotChat     Chat
	// Cwd is the local working directory the sidecar runs in and the
	// directory Claude Code names its transcript project after.
	Cwd            string
	Model          string
	Effort         string
	PermissionMode string
	Now            time.Time
	Board          ProjectBoard
	Chats          []BoardChat
	Goals          []memory.Goal
	MemoryCore     string
}

// BotRuntime binds one project's bot to an internal/bot engine.
type BotRuntime struct {
	projectID string
	botID     string
	root      string

	turn      botChatTurnFunc
	tool      func(ctx context.Context, chatID, op string, args json.RawMessage) (any, error)
	onSession func(chatID, sessionID string)

	engine *bot.Engine
}

// OpenBotRuntime opens (or creates) the runtime state under cfg.Root. Opening
// performs the engine's crash recovery: a run that the previous process left
// running is marked interrupted, and its events stay pending because the
// inbox cursor never advanced.
func OpenBotRuntime(cfg BotRuntimeConfig) (*BotRuntime, error) {
	projectID := strings.TrimSpace(cfg.ProjectID)
	if err := validateBotProjectID(projectID); err != nil {
		return nil, err
	}
	root := strings.TrimSpace(cfg.Root)
	if root == "" {
		return nil, errors.New("app: bot runtime root is empty")
	}
	botID := strings.TrimSpace(cfg.BotID)
	if botID == "" {
		botID = projectID
	}
	rt := &BotRuntime{
		projectID: projectID,
		botID:     botID,
		root:      root,
		turn:      cfg.Turn,
		tool:      cfg.Tool,
		onSession: cfg.OnSession,
	}
	opts := make([]bot.Option, 0, 4)
	if cfg.Clock != nil {
		opts = append(opts, bot.WithClock(cfg.Clock))
	}
	if cfg.ProactiveLevel != "" {
		opts = append(opts, bot.WithProactiveLevel(cfg.ProactiveLevel))
	}
	if cfg.MaxEventsPerRun > 0 {
		opts = append(opts, bot.WithMaxEventsPerRun(cfg.MaxEventsPerRun))
	}
	engine, err := bot.Open(root, bot.RunnerFunc(rt.run), opts...)
	if err != nil {
		return nil, err
	}
	rt.engine = engine
	return rt, nil
}

// ProjectID is the project this runtime serves.
func (rt *BotRuntime) ProjectID() string { return rt.projectID }

// BotID is the bot identity work chats carry.
func (rt *BotRuntime) BotID() string { return rt.botID }

// Root is the runtime's state directory.
func (rt *BotRuntime) Root() string { return rt.root }

// Engine exposes the durable primitives for callers that enqueue events,
// schedule follow-ups or inspect the run journal.
func (rt *BotRuntime) Engine() *bot.Engine { return rt.engine }

// Enqueue appends one event before any run may consume it.
func (rt *BotRuntime) Enqueue(event bot.Event) (bot.Event, bool, error) {
	return rt.engine.Enqueue(event)
}

// Tick runs at most one batch using snap as the run's scene. The snapshot is
// carried in the context, so two concurrent calls cannot hand each other's
// snapshot to a run; the engine's own single-flight guard rejects the second.
func (rt *BotRuntime) Tick(ctx context.Context, snap BotRunSnapshot) (bot.TickResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return rt.engine.Tick(context.WithValue(ctx, botSnapshotContextKey{}, snap))
}

type botSnapshotContextKey struct{}

// run is the engine's Runner: one batch, one turn on the bot chat's own
// session, one result. It never starts a sidecar: Turn is the chat executor
// path, so a typed turn and an event run share one owner and serialize.
func (rt *BotRuntime) run(ctx context.Context, req bot.RunRequest) (bot.RunResult, error) {
	snap, ok := ctx.Value(botSnapshotContextKey{}).(BotRunSnapshot)
	if !ok {
		return bot.RunResult{}, errors.New("app: bot run has no snapshot")
	}
	if strings.TrimSpace(snap.BotChat.ID) == "" {
		return bot.RunResult{}, errors.New("app: bot run has no bot chat")
	}
	if rt.turn == nil {
		return bot.RunResult{}, errors.New("app: bot runtime has no bot chat turn driver")
	}
	if snap.ProjectID == "" {
		snap.ProjectID = rt.projectID
	}
	if timeout := botRunTimeout; timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	rt.applyProactiveLevel(snap.Bot)

	// The batch travels as the turn text, never in the system prompt: the
	// sidecar was started under the bot prompt and a resumed session must not
	// carry an older batch (claude.BotEventsTurn).
	turnText := claude.BotEventsTurn(botEventsText(snap, req))
	result, turnErr := rt.turn(ctx, snap, turnText)
	sessionID := strings.TrimSpace(result.SessionID)
	if sessionID == "" {
		sessionID = strings.TrimSpace(snap.BotChat.SessionID)
	}
	if sessionID != "" && rt.onSession != nil {
		rt.onSession(snap.BotChat.ID, sessionID)
	}
	if turnErr != nil {
		return bot.RunResult{SessionID: sessionID}, turnErr
	}
	// The reply already reached the bot chat as this turn's assistant text,
	// so enqueueing it in the outbox would show it twice (docs/project-bot.md
	// 7: the chat is the delivery surface for a run's answer).
	reply := strings.TrimSpace(result.Reply)
	return bot.RunResult{SessionID: sessionID, Summary: botCapRunes(firstLine(reply), botRunSummaryRunes)}, nil
}

// applyProactiveLevel carries the Bot record's policy into the engine. The
// engine reads it when it dispatches the outbox after the run.
func (rt *BotRuntime) applyProactiveLevel(b Bot) {
	level := botProactiveLevel(b)
	if level != "" {
		rt.engine.SetProactiveLevel(level)
	}
}

// botProactiveLevel maps the app's Bot record value onto the engine's policy.
func botProactiveLevel(b Bot) bot.ProactiveLevel {
	switch strings.ToLower(strings.TrimSpace(b.ProactiveLevel)) {
	case BotProactiveNormal:
		return bot.ProactiveNormal
	case BotProactiveActive:
		return bot.ProactiveActive
	case BotProactiveQuiet:
		return bot.ProactiveQuiet
	}
	return bot.ProactiveQuiet
}

// firstLine is the first non-empty line of text, for a run summary.
func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// --- app wiring ------------------------------------------------------------

// botRuntimeStore lazily caches one BotRuntime per bot. Opening a runtime
// performs crash recovery, so it happens once per bot and never as part of a
// launch-time scan. It also owns the small amounts of per-chat bookkeeping the
// event sources need: which chat turn a bot itself started (so its own
// delegation does not wake it) and which bot already has a tick in flight.
//
// The runtime is keyed by the bot id (the value Chat.BotID holds), so two bots
// of one project have two engines, two inboxes and two roots. The primary
// bot's id is its project id, which keeps the legacy single-bot key.
type botRuntimeStore struct {
	mu    sync.Mutex
	byBot map[string]*BotRuntime
	// triggers coalesces event-driven ticks: a bot whose run is busy keeps at
	// most one pending request instead of a queue of them.
	triggers map[string]*botTriggerState
	// turnSource maps a chat id to the bot that started its live turn. The
	// turn_end event consumes it; an event whose source bot equals the chat
	// owner is dropped instead of waking that bot, unless the chat is one the
	// bot created through chat_new: that turn carries the delegated work, so
	// its completion is delivered.
	turnSource map[string]string
}

func (s *botRuntimeStore) get(botID string) (*BotRuntime, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rt, ok := s.byBot[botID]
	return rt, ok
}

func (s *botRuntimeStore) put(botID string, rt *BotRuntime) (*BotRuntime, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.byBot[botID]; ok {
		return existing, false
	}
	if s.byBot == nil {
		s.byBot = make(map[string]*BotRuntime)
	}
	s.byBot[botID] = rt
	return rt, true
}

// drop forgets a bot's runtime and its coalescing slot. Deleting a bot calls
// it first, so a later event cannot open the deleted bot again; a run already
// in flight is left alone and its reply still lands on the chat.
func (s *botRuntimeStore) drop(botID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byBot, botID)
	delete(s.triggers, botID)
}

// EnsureBotChat returns one bot's bot chat, creating it when the bot has
// none. The chat has role=bot, bot_id set to the bot's Key, no parent, the
// bot's name as its title and the fixed auto permission mode. It goes through
// the ordinary chat creation and persistence path (freshChatState + syncChats
// + saveChats), so it is written to jijm.chats like any other chat.
//
// A bot chat never exists without its record: the primary bot is created with
// the v1 default through ensureProjectBotRecord when the project has none,
// while any other bot id must already exist (a new one is made by CreateBot).
// An unknown non-primary id is a deleted bot, so it is refused instead of
// inventing a chat for it.
//
// Both halves are idempotent: a second call returns the same chat with
// created=false. An older bot chat stored as empty or dontAsk migrates to auto
// on the way out; an auto chat is left untouched.
func (a *App) EnsureBotChat(projectID, botID string) (Chat, bool, error) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if err := validateBotProjectID(projectID); err != nil {
		return Chat{}, false, err
	}
	project, ok := a.projectByID(projectID)
	if !ok {
		return Chat{}, false, fmt.Errorf("%w: %q", ErrBotProjectMissing, projectID)
	}
	bot, err := a.ensureBotRecord(project, projectID, botID)
	if err != nil {
		return Chat{}, false, err
	}
	key := bot.Key()
	c := a.botChatForBot(projectID, key)
	if c == nil && normalizeChatRef(key) == normalizeChatRef(projectID) {
		// A bot chat written before Chat.BotID existed belongs to the
		// primary; adopt it instead of creating a duplicate.
		c = a.legacyBotChat(projectID)
	}
	if c != nil {
		changed := false
		if normalizeChatRef(c.meta.BotID) != normalizeChatRef(key) {
			c.meta.BotID = key
			changed = true
		}
		// The bot has no permission setting: it always runs with the auto
		// mode, where the classifier asks only when a call is unclear. An
		// older bot chat stored as empty or dontAsk migrates here, so the
		// sidecar never keeps a stricter mode the page cannot change.
		if permissionModeForChat(c.meta) != "auto" {
			c.meta.Mode = "auto"
			changed = true
		}
		if changed {
			a.saveChats()
		}
		return c.meta, false, nil
	}
	title := strings.TrimSpace(bot.Name)
	if title == "" {
		title = BotDefaultName
	}
	c = a.freshChatState(title, projectID)
	c.meta.Role = ChatRoleBot
	c.meta.BotID = key
	c.meta.ParentChat = ""
	// The bot chat always runs the auto permission mode.
	c.meta.Mode = "auto"
	// The bot chat's title is the bot's name. The sidecar must not replace it
	// with a summary of the first turn.
	c.meta.AutoTitle = false
	a.bindNewChatHost(c, projectID, "")
	a.chats = append(a.chats, c)
	a.syncChats()
	a.saveChats()
	return c.meta, true, nil
}

// EnsureProjectBotChat is the primary bot's chat: the compatibility entry
// point for callers that predate per-bot chats.
func (a *App) EnsureProjectBotChat(projectID string) (Chat, bool, error) {
	return a.EnsureBotChat(projectID, projectID)
}

// ensureProjectBotRecord returns the project's primary bot record, creating
// the v1 default when the loaded project row has none. The create goes through
// EnsureProjectBot, the documented create path, so the record is written with
// its project row through the ordinary projects document and a concurrent
// project save merges instead of dropping it. Either way the record is adopted
// into the loaded list, so a repeated call reads it back without another
// document round trip. A store that is unavailable or fails still leaves the
// bot usable with the defaults; the next project save then carries the record
// it was given, because the doc layer only writes a record it is handed and
// never erases a stored one.
func (a *App) ensureProjectBotRecord(project Project, projectID string) Bot {
	if bot, ok := project.ProjectBot(); ok {
		return bot
	}
	bot := DefaultBot(projectID, time.Now())
	if store := a.docStore(); store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		stored, _, err := EnsureProjectBot(ctx, store, projectID, time.Now())
		cancel()
		if err == nil {
			bot = stored
		}
	}
	a.adoptProjectBot(projectID, bot)
	return bot
}

// ensureBotRecord returns one bot's record. An empty botID or the project id
// names the primary, which is created on demand; any other id must already
// exist in the project's list (or in the document, when the loaded row is
// older than a concurrent create). A missing non-primary id is a deleted bot
// and is refused.
func (a *App) ensureBotRecord(project Project, projectID, botID string) (Bot, error) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if botID == "" || botID == normalizeChatRef(projectID) {
		return a.ensureProjectBotRecord(project, projectID), nil
	}
	if bot, ok := botByKeyFold(project, botID); ok {
		return bot, nil
	}
	if store := a.docStore(); store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		bots, err := ListBots(ctx, store, projectID)
		cancel()
		if err == nil {
			for _, bot := range bots {
				if normalizeChatRef(bot.Key()) != botID {
					continue
				}
				a.adoptProjectBot(projectID, bot)
				return bot, nil
			}
		}
	}
	return Bot{}, fmt.Errorf("%w: %q", ErrProjectBotMissing, botID)
}

// botByKeyFold resolves one record of a loaded project by its Key, ignoring
// case. It is the lookup behind a chat's BotID, so a hand-edited upper-case id
// still finds its record.
func botByKeyFold(project Project, key string) (Bot, bool) {
	key = normalizeChatRef(key)
	if key == "" {
		return Bot{}, false
	}
	for _, bot := range ProjectBots(project) {
		if normalizeChatRef(bot.Key()) == key {
			return bot, true
		}
	}
	return Bot{}, false
}

// cloneBotList detaches a bot list from its backing array.
func cloneBotList(bots []Bot) []Bot {
	if bots == nil {
		return nil
	}
	out := make([]Bot, len(bots))
	for i, bot := range bots {
		out[i] = bot.Clone()
	}
	return out
}

// adoptProjectBots installs a whole bot list on the loaded project row, and on
// the save baseline when that already holds the row, so a later project save
// does not read the list as a local-only change. The legacy Bot alias is
// refreshed to the list's primary record. It writes no document: the caller
// already did.
func (a *App) adoptProjectBots(projectID string, bots []Bot) {
	a.mutateProjectBots(projectID, func([]Bot) []Bot { return bots })
}

// adoptProjectBot replaces the entry with the same Key in the loaded bot list
// (appending when the list does not hold it yet) and refreshes the legacy
// alias. It writes no document: the create path already did.
func (a *App) adoptProjectBot(projectID string, bot Bot) {
	key := normalizeChatRef(bot.Key())
	a.mutateProjectBots(projectID, func(current []Bot) []Bot {
		out := cloneBotList(current)
		for j := range out {
			if normalizeChatRef(out[j].Key()) == key {
				out[j] = bot.Clone()
				return out
			}
		}
		return append(out, bot.Clone())
	})
}

// mutateProjectBots applies one list edit to both the loaded projects and the
// save baseline, keeping the legacy alias equal to the primary record.
func (a *App) mutateProjectBots(projectID string, mutate func([]Bot) []Bot) {
	for _, list := range [][]Project{a.projects, a.projectsBaseline} {
		for i := range list {
			if strings.TrimSpace(list[i].ID) != projectID {
				continue
			}
			next := mutate(list[i].Bots)
			list[i].Bots = next
			var alias *Bot
			for _, bot := range next {
				if normalizeChatRef(bot.Key()) == normalizeChatRef(projectID) {
					stored := bot.Clone()
					alias = &stored
					break
				}
			}
			list[i].Bot = alias
		}
	}
}

// botChatForBot finds one bot's bot chat in the loaded chat list. The match is
// exact on the project and the bot id: a chat of another bot, a work chat and
// the person's chats are not candidates.
func (a *App) botChatForBot(projectID, botID string) *chatState {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if projectID == "" || botID == "" {
		return nil
	}
	for _, c := range a.chats {
		if c == nil || ChatRoleOf(c.meta) != ChatRoleBot {
			continue
		}
		if strings.TrimSpace(c.meta.ProjectID) != projectID {
			continue
		}
		if normalizeChatRef(c.meta.BotID) == botID {
			return c
		}
	}
	return nil
}

// legacyBotChat finds a role=bot chat written before Chat.BotID existed. Only
// the primary may adopt one.
func (a *App) legacyBotChat(projectID string) *chatState {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil
	}
	for _, c := range a.chats {
		if c == nil || ChatRoleOf(c.meta) != ChatRoleBot {
			continue
		}
		if strings.TrimSpace(c.meta.ProjectID) != projectID {
			continue
		}
		if normalizeChatRef(c.meta.BotID) == "" {
			return c
		}
	}
	return nil
}

// botChatForProject finds the project's primary bot chat in the loaded chat
// list. It is the compatibility entry point for callers that predate per-bot
// chats: the primary's exact chat first, a legacy chat with no bot id second,
// and the first bot chat of the project as the last resort.
func (a *App) botChatForProject(projectID string) *chatState {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil
	}
	if c := a.botChatForBot(projectID, projectID); c != nil {
		return c
	}
	if c := a.legacyBotChat(projectID); c != nil {
		return c
	}
	for _, c := range a.chats {
		if c == nil || ChatRoleOf(c.meta) != ChatRoleBot {
			continue
		}
		if strings.TrimSpace(c.meta.ProjectID) == projectID {
			return c
		}
	}
	return nil
}

// botChatsReady reports whether the loaded chat list is the document's list:
// a document has been applied and no chat read is in flight that could replace
// it. The projects and chats documents load independently, so the project
// apply asks this before creating bot chats; while it is false the chat apply
// creates them instead, once the document that may already hold them is in
// hand.
func (a *App) botChatsReady() bool { return a.chatsLoaded && !a.chatsLoading }

// ensureProjectBotChatsIfPending runs the bot-chat pass a project apply
// deferred because the chat list was still being read. It runs once: the
// marker is cleared first so a follow-up read does not repeat it.
func (a *App) ensureProjectBotChatsIfPending() {
	if !a.botChatsPending {
		return
	}
	a.botChatsPending = false
	a.ensureProjectBotChats()
}

// botRuntimeRef names one bot's runtime by its project and its own id. The
// pair is what runtime recovery, the trigger coalescer and the timer pass
// carry, because a bot id alone is only unique inside its project.
type botRuntimeRef struct {
	ProjectID string
	BotID     string
}

// ensureProjectBotChats makes sure every loaded bot has its bot chat and
// starts the crash recovery for its runtime. It is the "as projects load" hook
// and is cheap: it reads no transcript, rebuilds no index and starts no run.
func (a *App) ensureProjectBotChats() {
	if a.stopping || !a.botsLive || len(a.projects) == 0 {
		return
	}
	refs := make([]botRuntimeRef, 0, len(a.projects))
	for _, project := range a.projects {
		projectID := strings.TrimSpace(project.ID)
		if projectID == "" {
			continue
		}
		bots := ProjectBots(project)
		if len(bots) == 0 {
			// A project with no record yet gets its primary through the
			// ensure path below.
			bots = []Bot{{ID: projectID, ProjectID: projectID}}
		}
		for _, record := range bots {
			botID := record.Key()
			if botID == "" {
				continue
			}
			if _, _, err := a.EnsureBotChat(projectID, botID); err != nil {
				continue
			}
			refs = append(refs, botRuntimeRef{ProjectID: projectID, BotID: botID})
		}
	}
	if len(refs) == 0 {
		return
	}
	go a.recoverProjectBotRuntimes(refs)
}

// recoverProjectBotRuntimes opens each bot's runtime once. Opening runs the
// engine's crash recovery, which marks a run the previous process left running
// as interrupted and leaves its events pending for the next tick.
func (a *App) recoverProjectBotRuntimes(refs []botRuntimeRef) {
	for _, ref := range refs {
		_, _ = a.botRuntimeFor(ref.ProjectID, ref.BotID)
	}
}

// botRuntimeFor returns one bot's runtime, opening it on first use. The app's
// document, chat and memory state are not read here, so the lazy open can
// happen off the UI thread; the caller has already resolved the bot against
// the project.
//
// The store is keyed by the bot id, so each bot owns an independent engine and
// its own directory. An empty botID names the primary, which keeps the legacy
// project directory.
func (a *App) botRuntimeFor(projectID, botID string) (*BotRuntime, error) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if err := validateBotProjectID(projectID); err != nil {
		return nil, err
	}
	if botID == "" || botID == normalizeChatRef(projectID) {
		botID = projectID
	} else if err := validateBotID(botID); err != nil {
		return nil, err
	}
	if rt, ok := a.bots.get(botID); ok {
		if rt.ProjectID() != projectID {
			// Two projects may never share a runtime slot; a collision is a
			// configuration error, not a reason to run one bot under another
			// project's state.
			return nil, fmt.Errorf("app: bot runtime id %q is already used by project %q",
				botID, rt.ProjectID())
		}
		return rt, nil
	}
	root, err := BotRuntimeRootFor(projectID, botID)
	if err != nil {
		return nil, err
	}
	rt, err := OpenBotRuntime(BotRuntimeConfig{
		ProjectID:      projectID,
		BotID:          botID,
		Root:           root,
		ProactiveLevel: bot.ProactiveQuiet,
		// Event runs borrow the bot chat's own sidecar through its executor;
		// no second sidecar is ever started for the same chat.
		Turn:      a.botChatEventTurn,
		Tool:      a.botToolOnUI,
		OnSession: a.noteBotChatSession,
	})
	if err != nil {
		return nil, err
	}
	if existing, fresh := a.bots.put(botID, rt); !fresh {
		// Another goroutine opened it first; its engine owns the state files.
		return existing, nil
	}
	// Outbound messages go back into the bot chat, and only the classes the
	// engine's quiet policy admits reach the system notifier. The engine owns
	// coalescing and rate limiting; these are just the delivery ends.
	delivery := a.botOutboxDelivery()
	rt.Engine().SetSender(delivery.sender())
	rt.Engine().SetBoardSink(delivery.boardSink())
	return rt, nil
}

// runBotTick is one engine tick for one bot. It captures the snapshot on the
// UI thread and then runs the engine off that thread. The trigger coalescer
// calls it; callers use TickBot instead.
func (a *App) runBotTick(ctx context.Context, projectID, botID string) {
	started := false
	defer func() {
		if !started {
			a.finishBotTrigger(botID)
		}
	}()
	if a.stopping {
		return
	}
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if botID == "" {
		botID = projectID
	}
	if _, _, err := a.EnsureBotChat(projectID, botID); err != nil {
		return
	}
	rt, err := a.botRuntimeFor(projectID, botID)
	if err != nil {
		a.notify("Bot 启动失败："+err.Error(), true)
		return
	}
	snap, err := a.botRunSnapshot(projectID, botID, time.Now())
	if err != nil {
		return
	}
	started = true
	go func() {
		if _, err := rt.Tick(ctx, snap); err != nil && !errors.Is(err, bot.ErrRunInProgress) {
			a.submit(func() { a.notify("Bot 运行失败："+err.Error(), true) })
		}
		// The next queued event may have arrived while this run was busy;
		// the coalescer decides whether one more tick is needed.
		a.submit(func() { a.finishBotTrigger(botID) })
	}()
}

// botRunSnapshot captures everything one bot's run may read. It is called on
// the UI thread; the result is plain data, so the run never reads App fields.
func (a *App) botRunSnapshot(projectID, botID string, now time.Time) (BotRunSnapshot, error) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if botID == "" {
		botID = projectID
	}
	project, ok := a.projectByID(projectID)
	if !ok {
		return BotRunSnapshot{}, fmt.Errorf("%w: %q", ErrBotProjectMissing, projectID)
	}
	botChat := a.botChatForBot(projectID, botID)
	if botChat == nil {
		return BotRunSnapshot{}, fmt.Errorf("app: project %q has no bot chat for bot %q",
			projectID, botID)
	}
	bot, ok := botByKeyFold(project, botID)
	if !ok {
		if normalizeChatRef(botID) != normalizeChatRef(projectID) {
			return BotRunSnapshot{}, fmt.Errorf("%w: %q", ErrProjectBotMissing, botID)
		}
		bot = DefaultBot(projectID, now)
	}
	chats := make([]BoardChat, 0, len(a.chats))
	for _, c := range a.chats {
		if c == nil {
			continue
		}
		chats = append(chats, botToolBoardChat(c))
	}
	core, goals := botMemorySnapshot(projectID, botID)
	model := strings.TrimSpace(bot.Model)
	if model == "" {
		model = strings.TrimSpace(botChat.meta.Model)
	}
	cwd := chatSidecarCwd(a.cwd, &project, a.localDeviceID())
	return BotRunSnapshot{
		ProjectID:      projectID,
		ProjectName:    project.Name,
		Bot:            bot,
		BotChat:        botChat.meta,
		Cwd:            cwd,
		Model:          model,
		Effort:         bot.Effort,
		PermissionMode: permissionModeForChat(botChat.meta),
		Now:            now,
		Board:          BuildBoard(projectID, botID, chats, botToolBoardRuns(a.runs)),
		Chats:          chats,
		Goals:          goals,
		MemoryCore:     core,
	}, nil
}

// botMemorySnapshot reads one bot's core and active goals. A memory store that
// cannot be opened yields an empty core rather than failing the run: memory is
// an aid, and the bot can still act on the events.
func botMemorySnapshot(projectID, botID string) (string, []memory.Goal) {
	root, err := BotMemoryRoot()
	if err != nil {
		return "", nil
	}
	store, err := memory.Open(root)
	if err != nil {
		return "", nil
	}
	core, err := store.Core(memory.ScopeProject, projectID, botID)
	if err != nil {
		core = ""
	}
	goals, err := store.ActiveGoals(projectID, botID)
	if err != nil {
		goals = nil
	}
	return core, goals
}

// noteBotChatSession stores the session a bot run used on its chat, so the next
// run resumes it. It runs on the UI thread through submit.
func (a *App) noteBotChatSession(chatID, sessionID string) {
	chatID = strings.TrimSpace(chatID)
	sessionID = strings.TrimSpace(sessionID)
	if chatID == "" || sessionID == "" {
		return
	}
	a.submit(func() {
		c := a.chatByID(chatID)
		if c == nil || c.meta.SessionID == sessionID {
			return
		}
		a.noteChatSession(c, sessionID)
	})
}

// botToolOnUI runs one bot tool call on the UI thread and waits for its
// answer. handleBotTool reads and mutates chat and project state, which belongs
// to the UI thread; the request frame itself arrives on a run goroutine.
func (a *App) botToolOnUI(ctx context.Context, chatID, op string, args json.RawMessage) (any, error) {
	// This runs on the bot's own goroutine, so the pictures an image-carrying
	// call names are read here rather than on the UI thread.
	images, err := preloadBotToolImages(op, args)
	if err != nil {
		return nil, err
	}
	type result struct {
		value any
		err   error
	}
	done := make(chan result, 1)
	a.submit(func() {
		if a.stopping {
			done <- result{err: errors.New("app: shutting down")}
			return
		}
		value, err := a.handleBotToolImages(chatID, op, args, images)
		done <- result{value: value, err: err}
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case got := <-done:
		return got.value, got.err
	}
}
