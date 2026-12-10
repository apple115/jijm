package app

import (
	"fmt"
	"strings"
	"time"

	"jijm/internal/claude"
	"jijm/internal/remote"
)

// chatState is one chat's runtime. All fields are plain data owned by the
// UI thread; only orch is a live sidecar handle.
type chatUsageSummary struct {
	Turns               int
	InputTokens         int
	OutputTokens        int
	CacheReadTokens     int
	CacheCreationTokens int
	TotalCostUSD        float64
}

type chatState struct {
	contextUsage   chatContextState
	usageSummary   chatUsageSummary
	orchSSHLogs    bool
	meta           Chat
	layerFSCwd     string
	layerFSSaving  bool
	items          []ChatItem
	replyAttention *remote.ChatReplyAttention
	// itemsRev moves whenever items or anything a list row renders from
	// them changes. rowsMemo rebuilds only when it differs, so a frame that
	// changes nothing reuses the previous rows (chat_rows.go).
	itemsRev     int
	rowsMemo     chatRowsMemo
	facts        chatFacts
	textParts    map[string]*chatTextParts
	orch         engineSession
	orchErr      string
	orchStarting bool
	orchWorking  bool
	orchActing   bool
	// orchClosed says the current sidecar's close was already applied. The
	// closed frame can arrive while the process lingers, and the reader
	// loop's final callback must not run the close path a second time.
	orchClosed bool
	sending    bool
	// sendingGen is the generation whose turn owns sending. A callback
	// from a replaced sidecar must not clear a flag a newer turn set.
	sendingGen int
	// flushing marks a flush of pending in flight for flushingGen. It is
	// separate from sending because a direct turn can own sending while the
	// flush still writes turns to the same session; a second flush must
	// wait for the first instead of calling Turn concurrently.
	flushing    bool
	flushingGen int
	draft       string
	images      []ChatImage // attached to this chat's composer
	btw         chatBtwState
	agentStatus chatAgentStatusState
	list        chatViewState
	// panel is this chat's inspector column while another chat is active.
	// The app-level git.open and inspector.tab mirror the active chat only.
	panel        chatPanelState
	seq          int
	generation   int
	lastActivity time.Time

	// orchProjectID is the project whose prompt the live sidecar carries.
	orchProjectID string
	// orchModel is the resolved wire model carried by the live sidecar.
	// currentModel is the SDK's reported model; both change only after a
	// matching acknowledgement, never on an optimistic click.
	orchModel      string
	orchEffort     string
	orchMode       string
	currentModel   string
	commands       []claude.SlashCommand
	models         []claude.ModelInfo
	commandsLoaded bool
	modelsLoaded   bool
	remoteEfforts  []string
	composer       composerState
	modelWriteDone <-chan struct{}
	// modelSeq is the id of the latest set_model request; modelPending says
	// its acknowledgement has not arrived. modelError is the last matching
	// failure. modelRestarts bounds idle sidecar rebuilds for one selection.
	modelSeq        int
	modelPending    bool
	modelError      string
	modelRestarts   int
	effortSeq       int
	effortPending   bool
	effortKnown     bool
	effortEffective *string
	effortError     string
	effortWriteDone <-chan struct{}
	// engineSeq is the latest remote chat.set_engine request; enginePending
	// says its acknowledgement has not arrived. engineTarget is the engine the
	// host was asked for, so a settings push for another engine cannot clear a
	// newer request.
	engineSeq       int
	enginePending   bool
	engineError     string
	engineTarget    string
	engineWriteDone <-chan struct{}
	// modeSeq is the latest set_permission_mode request; modePending says its
	// acknowledgement has not arrived. Only a matching ack clears pending.
	modeSeq       int
	modePending   bool
	modeError     string
	modeWriteDone <-chan struct{}
	// modeTarget is the exact mode a remote chip write is waiting to have
	// acknowledged. It survives a document reconcile that still carries the
	// host's older value.
	modeTarget string
	// modeAck is the last permission mode the host acknowledged for a remote
	// chat. It keeps a pending choice from being resent after an unrelated
	// document reconcile, while a different choice still gets one send.
	modeAck string
	// modeRemoteSeq identifies the current remote mode write so an older
	// response cannot clear the in-flight marker of a newer one.
	modeRemoteSeq      int
	modeRemoteInFlight bool
	// pending holds turns typed before the lazily started sidecar was
	// ready. They are flushed in order.
	pending []pendingTurn
	// orchQueued is the sidecar's own input queue depth, reported by its
	// "queued" frames. A positive value means turns are already waiting
	// there; the sidecar must not be restarted and lose them.
	orchQueued int
	// resultErrorShown marks that the SDK result frame already put an error
	// row on screen, so the turn_end frame for the same turn does not
	// repeat it.
	resultErrorShown bool
	// stream is the live turn's partial-message state: the rows streaming
	// already showed, so the complete assistant message corrects them in
	// place. It is nil between turns (applyStreamEventFor).
	stream *chatStream
	// turnWatchdog is the local silence notice for one written turn. It
	// fires only when the sidecar produced no frame at all; any frame
	// disarms it. It never cancels the turn or replaces the sidecar.
	turnWatchdog    *time.Timer
	turnWatchdogGen int
	turnWatchdogID  string

	// historyPending marks a replay that was skipped because the chat's
	// project had not loaded yet. syncOrchestratorProject retries it when
	// the project list arrives, even if the chat gained live rows meanwhile.
	historyPending bool
	// placeholder marks the untouched chat New made before any document
	// arrived. A loaded document with chats of its own drops it; any other
	// in-memory chat is merged into the list and kept.
	placeholder bool
	// migrationHold marks the untouched startup chat while the legacy
	// migration has not run. It stays out of the workspace document until
	// the person uses the chat or the migration finishes, so a phantom chat
	// cannot appear beside the imported ones.
	migrationHold bool
	// busyNotified dedupes the toast shown when a turn is already sending.
	busyNotified bool
}

// noteUsed marks the chat as no longer the untouched startup chat. A
// message, a rename, a model/effort/mode change, a project choice or a
// pasted draft all make it real, so the legacy migration must let it into
// the workspace document and a loaded document must keep it.
func (c *chatState) noteUsed() {
	c.placeholder = false
	c.migrationHold = false
}

// isPlaceholderChat reports whether c is the untouched chat New made
// before jijm.chats answered. Such a chat is redundant once the document
// has chats of its own; a chat that was used is never a placeholder.
func (c *chatState) isPlaceholderChat() bool {
	if c == nil || !c.placeholder {
		return false
	}
	// A sidecar that has merely started is not evidence of use: production
	// starts the startup chat's sidecar before the migration runs. Only a
	// row, a queued turn, a send, a draft or a worker proves the person used
	// this chat.
	return len(c.items) == 0 && len(c.pending) == 0 &&
		c.seq == 0 && !c.sending && !c.orchWorking &&
		strings.TrimSpace(c.draft) == ""
}

// pendingTurn is one message queued before a chat's sidecar was ready. It
// keeps the attachments so an image-only turn is not lost while starting.
type pendingTurn struct {
	text   string
	images []ChatImage
	// id is the user row this turn came from, so a failed delivery can be
	// marked in the conversation and cleared when it finally goes through.
	id string
	// phone marks a row the phone queued under its document id (id is then
	// the document item id). Only these rows carry item.exec state.
	phone bool
}

// newChatEngine is the engine a chat created now starts on. Tests that
// exercise the Claude Code path replace it with "" (see TestMain); production
// uses the product default.
var newChatEngine = defaultChatEngine

// newChatState makes a chat with a fresh 8-hex id. Every chat this build
// creates participates in automatic titles; only a chat read back from a
// document written before the field existed is ineligible.
func newChatState(title, projectID string) *chatState {
	now := time.Now()
	// A new chat starts on the product default engine and reasoning effort;
	// Inherit stays an effort choice, so the sidecar only leaves thinking
	// unset when someone picks it.
	c := &chatState{meta: Chat{
		ID:        newChatIDFunc(),
		Title:     title,
		ProjectID: projectID,
		Role:      ChatRoleUser,
		Engine:    newChatEngine,
		Effort:    defaultEffort,
		Created:   now.Unix(),
		Updated:   now.UnixMilli(),
	}}
	c.list.FollowEnd = true
	c.list.initChatViewState()
	return c
}

// freshChatState makes a chat whose id no chat in a.chats already uses. A
// random id can collide with a restored one, and the document filter drops
// duplicate ids, so retry until the label is free.
func (a *App) freshChatState(title, projectID string) *chatState {
	for i := 0; i < 100; i++ {
		c := newChatState(title, projectID)
		if a.chatByID(c.meta.ID) == nil {
			return c
		}
	}
	// A broken id source (or a test hook that always repeats itself) must
	// not spin forever. Fall back to the first free numeric id.
	for n := 0; ; n++ {
		id := fmt.Sprintf("%08x", n)
		if a.chatByID(id) != nil {
			continue
		}
		c := newChatState(title, projectID)
		c.meta.ID = id
		return c
	}
}

// newChatIDFunc is newChatID. A test replaces it to force a collision.
var newChatIDFunc = newChatID

// runBelongsToChat routes a run to a chat by its jijm.chat label. In the
// pre-load compatibility mode an unlabelled run belongs to the single
// active chat, which keeps the original single-conversation view working
// until jijm.chats answers.
func runBelongsToChat(r Run, chatID string, includeUnlabelled bool) bool {
	if r.ChatID != "" {
		return r.ChatID == chatID
	}
	return includeUnlabelled
}

// syncChatItems keeps one run card per run routed to chatID and leaves
// messages in place. A run that stops matching, or a duplicate card, is
// dropped. changed reports whether the slice's contents differ, so a
// reconcile that only saw new run data does not invalidate the chat's row
// memo: run cards render from the live run list, not from their item.
func syncChatItems(items []ChatItem, runs []Run, chatID string, includeUnlabelled bool) (out []ChatItem, changed bool) {
	live := make(map[string]Run)
	for _, r := range runs {
		if runBelongsToChat(r, chatID, includeUnlabelled) {
			live[r.ID] = r
		}
	}

	kept := items[:0]
	seen := make(map[string]bool, len(live))
	for _, item := range items {
		if item.Kind != ChatRun {
			kept = append(kept, item)
			continue
		}
		if _, ok := live[item.RunID]; !ok || seen[item.RunID] {
			changed = true
			continue
		}
		seen[item.RunID] = true
		kept = append(kept, item)
	}
	for _, r := range runs {
		if !runBelongsToChat(r, chatID, includeUnlabelled) || seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		changed = true
		kept = append(kept, ChatItem{ID: "run:" + r.ID, Kind: ChatRun, RunID: r.ID})
	}
	return kept, changed
}

// chatByID finds a chat by id.
func (a *App) chatByID(id string) *chatState {
	for _, c := range a.chats {
		if c.meta.ID == id {
			return c
		}
	}
	return nil
}

// active is the chat the window is showing. A saved active_chat id that
// the document did not return falls back to the first chat.
func (a *App) active() *chatState {
	if c := a.chatByID(a.activeChatID); c != nil {
		return c
	}
	if len(a.chats) == 0 {
		return nil
	}
	// The fallback stays visible: an archived row must not become the
	// window's chat just because it is first in the document, and with no
	// visible chat left there is nothing to show.
	for _, c := range a.chats {
		if !chatArchived(c) {
			a.activeChatID = c.meta.ID
			return c
		}
	}
	return nil
}

// chatUpdatedMS is when a chat row last changed, in unix milliseconds. A
// document written before Chat.Updated existed falls back to Created.
func chatUpdatedMS(c *chatState) int64 {
	if c.meta.Updated != 0 {
		return c.meta.Updated
	}
	return c.meta.Created * 1000
}

// newerChat orders two chats for a recent-first list. The id breaks ties so
// the order never depends on the document's own order.
func newerChat(left, right *chatState) bool {
	if l, r := chatUpdatedMS(left), chatUpdatedMS(right); l != r {
		return l > r
	}
	return left.meta.ID < right.meta.ID
}

// selectProjectChat selects the project's most recent chat, or creates an
// empty one. A project switch never rebinds the source chat or its sidecar.
func (a *App) selectProjectChat(id string) {
	if a.stopping {
		return
	}
	if _, ok := a.projectByID(id); !ok {
		return
	}
	if c := a.active(); c != nil {
		if c.meta.ProjectID == id {
			return
		}
		// An explicit project choice keeps the source even if the initial
		// chat document has not arrived yet.
		c.noteUsed()
	}
	var newest *chatState
	for _, c := range a.chats {
		// A project switch shows work, not the archive. Only an archived
		// project's chats make the switch create a fresh chat.
		if chatArchived(c) {
			continue
		}
		if c.meta.ProjectID == id && (newest == nil || newerChat(c, newest)) {
			newest = c
		}
	}
	if newest != nil {
		a.selectChat(newest.meta.ID)
		return
	}
	c := a.freshChatState(defaultChatTitle(len(a.chats)+1), id)
	a.bindNewChatHost(c, id, "")
	a.chats = append(a.chats, c)
	a.selectChat(c.meta.ID)
	a.syncChats()
	a.saveChats()
}

// ChatMetas copies the persisted part of every chat.
func (a *App) ChatMetas() []Chat {
	out := make([]Chat, len(a.chats))
	for i, c := range a.chats {
		out[i] = c.meta
	}
	return out
}
