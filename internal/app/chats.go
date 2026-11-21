package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
)

const (
	// ChatsDoc is the hc document holding the chat list. Messages are not
	// stored there: Claude keeps the transcript and the sidecar resumes it
	// by session id (docs/architecture.md 8.4).
	ChatsDoc = "jijm.chats"
	// chatsDocLimit is hc's value limit for one document.
	chatsDocLimit = 1 << 20
	// chatTitleRunes is how much of the first message a default title
	// keeps.
	chatTitleRunes = 24
)

// Chat is one conversation in the tab row. It owns a Claude session id and
// an optional project; messages stay in the sidecar's transcript.
type Chat struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	SessionID string `json:"session_id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
	// Mode is the chat's Claude permission mode. Empty (or a value this
	// build does not know) means dontAsk, the original behavior.
	Mode string `json:"mode,omitempty"`
	// Role says whose chat this is: user, bot or work (docs/project-bot.md 7).
	// A document written before the field existed decodes as empty, which
	// reads as a user chat; no migration is needed or performed.
	Role string `json:"role,omitempty"`
	// BotID is the bot this chat belongs to, set for a bot chat and for a
	// work chat the bot opened. Empty means no bot owns the chat. In v1 one
	// bot serves one project, so the value is the Bot record's ID (its
	// project id).
	BotID string `json:"bot_id,omitempty"`
	// ParentChat is the chat this one was opened from, for a chat the bot
	// created or a side chat. Empty means it has no parent.
	ParentChat string `json:"parent_chat,omitempty"`
	// HostID is the host that executes this chat. Empty means the local
	// device for rows written before chat bindings existed.
	HostID string `json:"host_id,omitempty"`
	// Host is the display name of HostID. It is empty for the local host,
	// which is the default and is not repeated on every chat row.
	Host    string `json:"host,omitempty"`
	Created int64  `json:"created"`
	// Updated is the last time anything a chat list row shows changed,
	// in unix milliseconds. It orders the mobile chat list; documents
	// written before the field existed fall back to Created.
	Updated int64 `json:"updated"`
	// AutoTitle marks a chat created after automatic titles shipped. It is
	// written once at creation and never changes; a document row without it
	// decodes as false, so every pre-feature chat stays ineligible and no
	// migration is needed (docs/architecture.md 4.7).
	AutoTitle bool `json:"auto_title,omitempty"`
	// ArchivedAt is when the chat was archived, in unix milliseconds. Zero
	// means visible. Archiving is a reversible hide: the chat, its session
	// and every message stay, and a new turn clears the stamp. It travels in
	// the chat document, so reconnect and restart keep it.
	ArchivedAt int64 `json:"archived_at,omitempty"`
}

// chatsDoc is the value stored under ChatsDoc.
type chatsDoc struct {
	Chats []Chat `json:"chats"`
}

// chatState is one chat's runtime. All fields are plain data owned by the
// UI thread; only orch is a live sidecar handle.
type chatState struct {
	orchSSHLogs bool
	meta        Chat
	items       []ChatItem
	// itemsRev moves whenever items or anything a list row renders from
	// them changes. rowsMemo rebuilds only when it differs, so a frame that
	// changes nothing reuses the previous rows (chat_rows.go).
	itemsRev     int
	rowsMemo     chatRowsMemo
	orch         claudeSession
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
	list        ui.ListState
	// panel is this chat's inspector column while another chat is active.
	// The app-level git.open and inspector.tab mirror the active chat only.
	panel      chatPanelState
	seq        int
	generation int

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
	// botEvent is the bot chat's queued engine event run, or the one
	// currently on the sidecar. A bot chat has one owner (its own sidecar),
	// and this slot is how an event batch serializes with typed turns
	// (bot_chat.go).
	botEvent *botEventTurn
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
	// exec is set for a turn the document executor claimed. The claim
	// already wrote item.exec=running; the turn's terminal state is settled
	// from turn_end (or the write-failure path), never by the phone markers.
	exec *chatExecTurn
}

// newChatState makes a chat with a fresh 8-hex id. Every chat this build
// creates participates in automatic titles; only a chat read back from a
// document written before the field existed is ineligible.
func newChatState(title, projectID string) *chatState {
	now := time.Now()
	c := &chatState{meta: Chat{
		ID:        newChatIDFunc(),
		Title:     title,
		ProjectID: projectID,
		Role:      ChatRoleUser,
		Created:   now.Unix(),
		Updated:   now.UnixMilli(),
		AutoTitle: true,
	}}
	c.list.FollowEnd = true
	c.list.FollowAnimation = &ui.Smooth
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

// newChatID is 8 lowercase hex, short enough for the doc and labels.
func newChatID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%08x", uint32(time.Now().UnixNano()))
	}
	return hex.EncodeToString(b[:])
}

// defaultChatTitle is the title a chat has before its first message.
func defaultChatTitle(n int) string {
	return fmt.Sprintf("chat %d", n)
}

// isDefaultChatTitle reports whether a title is still "chat N" or empty.
// Either is replaced by the first message.
func isDefaultChatTitle(title string) bool {
	title = strings.TrimSpace(title)
	if title == "" {
		return true
	}
	rest, ok := strings.CutPrefix(title, "chat ")
	if !ok || rest == "" {
		return false
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// sidebarChatTitle is what a sidebar row shows. An automatic "chat N"
// reads as 新会话; a title a person or first message chose stays as saved.
func sidebarChatTitle(title string) string {
	if isDefaultChatTitle(title) {
		return "新会话"
	}
	return strings.TrimSpace(title)
}

// shortChatTitle turns a message into a tab title: one line, trimmed, at
// most chatTitleRunes runes.
func shortChatTitle(text string) string {
	text = strings.ReplaceAll(text, "\r", " ")
	text = strings.ReplaceAll(text, "\n", " ")
	text = strings.Join(strings.Fields(text), " ")
	r := []rune(text)
	if len(r) > chatTitleRunes {
		return string(r[:chatTitleRunes])
	}
	return text
}

// ChatPrompt is appended to the supervisor prompt for one chat. It scopes
// every worker the orchestrator starts to this chat's run cards.
func ChatPrompt(c Chat) string {
	if strings.TrimSpace(c.ID) == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nActive chat: ")
	b.WriteString(c.Title)
	b.WriteString("\nChat id: ")
	b.WriteString(c.ID)
	b.WriteString("\nEvery worker you start belongs to this chat:\n")
	b.WriteString("- add --label jijm.chat=")
	b.WriteString(c.ID)
	b.WriteString("\n- find them with hc ls --label jijm.chat=")
	b.WriteString(c.ID)
	b.WriteString("\n")
	b.WriteString("- use this chat's runs for follow-up; do not move them to another chat\n")
	return b.String()
}

// LoadChats reads the chat list and the version a later SaveChats must
// carry. A missing document is an empty list at version 0; a chat without
// a title keeps a stable "chat N" placeholder.
func LoadChats(ctx context.Context, docs DocStore) ([]Chat, uint64, error) {
	raw, version, err := docs.DocGet(ctx, ChatsDoc)
	if err != nil {
		if isNotFound(err) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, version, nil
	}
	if len(raw) > chatsDocLimit {
		return nil, version, fmt.Errorf("chats document is %d bytes; limit is %d",
			len(raw), chatsDocLimit)
	}

	// Keep each entry raw so a document written before Chat.Updated
	// existed can be told apart from one that explicitly stores zero.
	var doc struct {
		Chats []json.RawMessage `json:"chats"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, version, fmt.Errorf("decode chats: %w", err)
	}

	// A chat id is the jijm.chat label: exactly 8 lowercase hex. Drop an
	// unusable or duplicate entry rather than letting it collide with a
	// live chat's labels.
	seen := make(map[string]bool, len(doc.Chats))
	chats := make([]Chat, 0, len(doc.Chats))
	for _, entry := range doc.Chats {
		var c Chat
		if err := json.Unmarshal(entry, &c); err != nil {
			return nil, version, fmt.Errorf("decode chat: %w", err)
		}
		var presence struct {
			Updated *int64 `json:"updated"`
		}
		_ = json.Unmarshal(entry, &presence)
		if presence.Updated == nil && c.Updated == 0 && c.Created > 0 {
			c.Updated = c.Created * 1000
		}
		c.ID = strings.ToLower(strings.TrimSpace(c.ID))
		if !validChatID(c.ID) || seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		c.Title = strings.TrimSpace(c.Title)
		c.SessionID = strings.TrimSpace(c.SessionID)
		c.ProjectID = strings.TrimSpace(c.ProjectID)
		// A legacy row has no role and reads as a user chat through
		// ChatRoleOf; the empty value is kept, so reading a document never
		// rewrites its rows. The bot fields are references, normalized but
		// never resolved here.
		c.Role = normalizeStoredChatRole(c.Role)
		c.BotID = normalizeChatRef(c.BotID)
		c.ParentChat = normalizeChatRef(c.ParentChat)
		chats = append(chats, c)
	}
	// An old or hand-edited document may lack titles; give each one a
	// stable placeholder so the tab row and rename rule still work.
	for i := range chats {
		if chats[i].Title == "" {
			chats[i].Title = defaultChatTitle(i + 1)
		}
	}
	return chats, version, nil
}

// validChatID reports whether id is an 8-hex chat id.
func validChatID(id string) bool {
	if len(id) != 8 {
		return false
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// docSaveRetries bounds how many version conflicts a save merges and
// retries before it gives up and leaves the local list unsaved.
const docSaveRetries = 3

// docSaveResult is what a document save wrote. Items is the list that
// reached the document (the merged list when a conflict happened).
// Conflicts counts ids both sides changed, where the remote copy won.
type docSaveResult[T any] struct {
	Version   uint64
	Items     []T
	Conflicts int
}

// SaveChats writes the list with the version LoadChats returned. A
// version conflict is merged three ways against baseline, the last list
// read from or written to the document: additions from both instances
// survive, a deletion applies only to an entry the other side left alone,
// and a same-id change on both sides resolves to the remote copy. The
// merged list is written back with the version just read, up to
// docSaveRetries times.
func SaveChats(ctx context.Context, docs DocStore, chats []Chat, version uint64, baseline []Chat) (docSaveResult[Chat], error) {
	local := cloneChats(chats)
	base := cloneChats(baseline)
	conflicts := 0

	for retry := 0; ; retry++ {
		value := chatsDoc{Chats: local}
		raw, err := json.Marshal(value)
		if err != nil {
			return docSaveResult[Chat]{Items: local}, err
		}
		if len(raw) > chatsDocLimit {
			return docSaveResult[Chat]{Items: local}, fmt.Errorf(
				"chats document is %d bytes; limit is %d", len(raw), chatsDocLimit)
		}

		newVersion, err := docs.DocSet(ctx, ChatsDoc, value, version)
		if err == nil {
			return docSaveResult[Chat]{Version: newVersion, Items: local,
				Conflicts: conflicts}, nil
		}
		if !isVersionConflict(err) {
			return docSaveResult[Chat]{Items: local}, err
		}
		if retry >= docSaveRetries {
			return docSaveResult[Chat]{Items: local, Conflicts: conflicts},
				fmt.Errorf("chats document: %w after %d retries", err, docSaveRetries)
		}

		remote, remoteVersion, readErr := LoadChats(ctx, docs)
		if readErr != nil {
			return docSaveResult[Chat]{Items: local}, readErr
		}
		merged, mergedConflicts := mergeDocList(base, local, remote, chatID, sameChat)
		local = merged
		conflicts += mergedConflicts
		base = cloneChats(remote)
		version = remoteVersion
	}
}

// chatID is the identity a chats merge matches entries by.
func chatID(c Chat) string { return c.ID }

// sameChat is the chat equality the three-way merge and the "did anything
// change" check use. Every field is comparable, so a struct comparison is the
// whole rule.
func sameChat(a, b Chat) bool { return a == b }

// cloneChats copies a chat list, keeping nil as nil.
func cloneChats(chats []Chat) []Chat {
	if chats == nil {
		return nil
	}
	return append([]Chat(nil), chats...)
}

// mergeDocList merges local onto remote using base (the last list read
// from or written to the document) as the common ancestor. Entries added
// on either side survive. A same-id change on both sides resolves to the
// remote copy and counts as a conflict. Deletions apply only to entries
// the other side did not change, so a deletion never resurrects an entry
// the other instance removed.
//
// same decides whether two entries with the same id carry the same data. It is
// a parameter because a Project holds a bot list and is no longer comparable;
// a Chat passes a plain struct comparison.
func mergeDocList[T any, ID comparable](base, local, remote []T, idOf func(T) ID, same func(T, T) bool) ([]T, int) {
	baseByID := make(map[ID]T, len(base))
	for _, v := range base {
		baseByID[idOf(v)] = v
	}
	remoteByID := make(map[ID]T, len(remote))
	remoteOrder := make([]ID, 0, len(remote))
	for _, v := range remote {
		id := idOf(v)
		if _, ok := remoteByID[id]; !ok {
			remoteOrder = append(remoteOrder, id)
		}
		remoteByID[id] = v
	}

	out := make([]T, 0, len(local)+len(remote))
	seen := make(map[ID]bool, len(local)+len(remote))
	conflicts := 0

	for _, l := range local {
		id := idOf(l)
		if seen[id] {
			continue
		}
		seen[id] = true
		b, inBase := baseByID[id]
		r, inRemote := remoteByID[id]
		switch {
		case inRemote && same(l, r):
			out = append(out, l)
		case !inBase && !inRemote:
			out = append(out, l)
		case !inBase && inRemote:
			// Both instances created a different entry with this id.
			out = append(out, r)
			conflicts++
		case inBase && !inRemote:
			// The remote instance deleted it. A local edit cannot revive
			// the entry.
			if !same(l, b) {
				conflicts++
			}
		case inBase && inRemote:
			switch {
			case same(r, b):
				out = append(out, l)
			case same(l, b):
				out = append(out, r)
			default:
				// Both changed it: the remote copy wins.
				out = append(out, r)
				conflicts++
			}
		}
	}

	for _, id := range remoteOrder {
		if seen[id] {
			continue
		}
		seen[id] = true
		b, inBase := baseByID[id]
		if inBase && same(remoteByID[id], b) {
			// Local deleted an entry the remote did not change.
			continue
		}
		if inBase {
			// Local deleted it but the remote changed it: remote wins.
			conflicts++
		}
		out = append(out, remoteByID[id])
	}
	return out, conflicts
}

// sameDocList reports whether two lists hold the same entries, ignoring
// order. same is the per-entry equality, for the same reason mergeDocList
// takes one.
func sameDocList[T any, ID comparable](a, b []T, idOf func(T) ID, same func(T, T) bool) bool {
	if len(a) != len(b) {
		return false
	}
	byID := make(map[ID]T, len(a))
	for _, v := range a {
		byID[idOf(v)] = v
	}
	for _, v := range b {
		got, ok := byID[idOf(v)]
		if !ok || !same(got, v) {
			return false
		}
	}
	return true
}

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

// chatMetas copies the persisted part of every chat.
func (a *App) chatMetas() []Chat {
	out := make([]Chat, len(a.chats))
	for i, c := range a.chats {
		out[i] = c.meta
	}
	return out
}
