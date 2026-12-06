package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// The main-group surface is one project's own feed: the messages people
// wrote, the replies bots produced, and the events the host recorded. Every
// request names a stable project id; the host resolves it against its own
// projects before touching a feed, so two projects never share entries,
// members or memory barriers.
//
// The wire says nothing about delivery or read state. An entry is either in
// the host's durable record or it is not; "accepted" means the host stored the
// message, never that a bot has seen it, answered it, or that another device
// has received a copy. A client that needs those facts reads the feed again.
const (
	// MaxMainGroupTextBytes caps one main-group.send's text. A person's group
	// message is a chat message, not a file, and the cap keeps one hostile
	// request from filling the host's record with a single frame's worth of
	// text. It matches MainGroupEntryTextMax so every accepted message is
	// readable back in full from a snapshot.
	MaxMainGroupTextBytes = 4 << 10

	// MainGroupEntriesMax is the default and maximum number of entries one
	// snapshot carries. It matches ChatSnapshot's page size: enough for a
	// phone to open on a useful stretch of the feed, small enough that the
	// encoded reply stays far inside MaxFrameSize.
	MainGroupEntriesMax = 200

	// MainGroupMembersMax caps the members a snapshot carries. Members drive
	// @ completion and targeting, not history, so this is a display bound
	// rather than a page size.
	MainGroupMembersMax = 200

	// MainGroupEntryTextMax caps one entry's text inside a snapshot. It is the
	// same bound main-group.send accepts, so a person's message always reads
	// back whole. A bot reply can be longer; the snapshot keeps its beginning
	// and marks the cut, and a future entry read can carry the rest.
	MainGroupEntryTextMax = 4 << 10

	// MainGroupResultBudgetBytes is the encoded-response budget. It stays
	// well under MaxFrameSize so the response envelope and the AEAD tag always
	// fit even before the final one-frame guard.
	MainGroupResultBudgetBytes = 512 << 10
)

const (
	// mainGroupEntryIDMax bounds an entry's id. The send validator is stricter
	// (validChatItemID) because a client mints its own id; a host may mint
	// longer ids for bot and event rows.
	mainGroupEntryIDMax = 128
	// mainGroupRefMax bounds an id that names another record (a project, bot,
	// chat or item). An over-long reference is dropped rather than cut: a
	// wrong reference is worse than a missing one.
	mainGroupRefMax = 256
	// mainGroupNameMax bounds a human-readable member or bot name.
	mainGroupNameMax = 200
	// mainGroupKindMax bounds the kind and state vocabularies. Both stay
	// strings so a newer host kind reaches an older app without failing the
	// snapshot; the bound only keeps a malformed value out of the frame.
	mainGroupKindMax = 64
	// mainGroupErrorCodeMax bounds one structured rejection's code.
	mainGroupErrorCodeMax = 64
	// mainGroupErrorMessageMax bounds one structured rejection's message.
	mainGroupErrorMessageMax = 512
	// mainGroupEntryAssocMax bounds the links one entry may carry. The desktop
	// shows a row of chips, not a directory.
	mainGroupEntryAssocMax = 16
	// MainGroupProjectIDMax mirrors the core project id bound.
	MainGroupProjectIDMax = 128
)

// MainGroupAssociation links an entry to another chat or row, such as the work
// chat a Bot opened while answering. It is additive: an older client ignores
// it and still opens the source chat.
type MainGroupAssociation struct {
	ChatID string `json:"chat_id"`
	Title  string `json:"title,omitempty"`
	RowID  string `json:"row_id,omitempty"`
	Kind   string `json:"kind,omitempty"`
}

// MainGroupEntry is one row of the host-owned group record. Kind is one of
// user, bot or event; it stays a string so a newer host kind reaches the app
// without failing the whole snapshot. Text is the message body as the host
// stored it. ProjectID and BotID are absent for an unaddressed message.
// SourceChatID and SourceItemID name the chat row a bot or event entry came
// from, when it has one.
//
// The trailing fields are additive state a richer desktop replica uses. An
// older client ignores unknown keys; a host that does not track them omits
// them.
type MainGroupEntry struct {
	ID           string `json:"id"`
	CreatedMS    int64  `json:"created_ms"`
	Kind         string `json:"kind"`
	Text         string `json:"text"`
	ProjectID    string `json:"project_id,omitempty"`
	BotID        string `json:"bot_id,omitempty"`
	BotName      string `json:"bot_name,omitempty"`
	State        string `json:"state,omitempty"`
	SourceChatID string `json:"source_chat_id,omitempty"`
	SourceItemID string `json:"source_item_id,omitempty"`

	ReplyTo      string                 `json:"reply_to,omitempty"`
	ChatTitle    string                 `json:"chat_title,omitempty"`
	Attempt      int                    `json:"attempt,omitempty"`
	Error        string                 `json:"error,omitempty"`
	MemoryScope  string                 `json:"memory_scope,omitempty"`
	MemoryState  string                 `json:"memory_state,omitempty"`
	MemoryError  string                 `json:"memory_error,omitempty"`
	Associations []MainGroupAssociation `json:"associations,omitempty"`
}

// MainGroupMember is one addressable bot of the group: the project it belongs
// to, the bot id a send targets, and the name @ completion matches.
type MainGroupMember struct {
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
	BotID       string `json:"bot_id"`
	Name        string `json:"name"`
}

// MainGroupSnapshotParams is main-group.snapshot's request. ProjectID is
// required: every snapshot is one project's feed. An empty value is a request
// error, never the old workspace-wide feed. BeforeMS is an exclusive created_ms
// cursor for a later page of older entries, and Limit is the page size the
// host should honour (the wire clamps it to 1..MainGroupEntriesMax).
type MainGroupSnapshotParams struct {
	ProjectID string `json:"project_id"`
	BeforeMS  int64  `json:"before_ms,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// MainGroupSnapshotResult is main-group.snapshot's reply. Entries are ordered
// oldest first. Entries and Members are always arrays, never null.
//
// The reply carries no delivery or read state by design. Truncated says the
// host or the wire left something out; when it is true and Entries is not
// empty, OldestCreatedMS is the cursor for the next older page: a later
// client sends it back as BeforeMS and receives entries strictly older than
// that row. The current app ignores both fields, so adding them is safe.
type MainGroupSnapshotResult struct {
	WorkspaceID     string            `json:"workspace_id"`
	ProjectID       string            `json:"project_id"`
	Entries         []MainGroupEntry  `json:"entries"`
	Members         []MainGroupMember `json:"members"`
	Truncated       bool              `json:"truncated,omitempty"`
	OldestCreatedMS int64             `json:"oldest_created_ms,omitempty"`
}

// MainGroupSendParams is main-group.send's request. ProjectID is required and
// names the one feed this message belongs to, including a plain message with
// no Bot. ID is the stable id the client persisted for this message and repeats
// verbatim on every retry; the host uses it as the idempotency key inside the
// project, so the wire never rewrites it. Text is the message body. BotID is
// set only for an addressed message.
type MainGroupSendParams struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	ProjectID string `json:"project_id,omitempty"`
	BotID     string `json:"bot_id,omitempty"`
}

// MainGroupSendError is one structured rejection inside a successful
// main-group.send reply. Code is a stable token; Message is the host's
// human-readable reason. The shape matches the client's RPCErrorBody: Code is
// always present, Message may be omitted.
type MainGroupSendError struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// MainGroupSendResult is main-group.send's reply. Accepted is true only when
// the host has durably stored the message; a true value never waits for a bot,
// a model or a result. When the host refuses the message it answers with
// Accepted false and a structured Error, not a transport failure, so the app
// can show the reason beside the composer. A transport-level error is reserved
// for a host that cannot serve the request at all.
type MainGroupSendResult struct {
	Accepted bool                `json:"accepted"`
	Error    *MainGroupSendError `json:"error,omitempty"`
}

// MainGroupRememberParams attaches an explicit scoped memory write to one
// accepted feed message. The source is the message already in the host feed,
// so a retry never invents a second memory entry from a different text.
type MainGroupRememberParams struct {
	ProjectID string `json:"project_id"`
	ID        string `json:"id"`
	Scope     string `json:"scope"`
}

// MainGroupRememberResult is main-group.remember's reply. Accepted means the
// host durably queued the write; a refusal carries the same structured error
// shape as a send so the app can explain it beside the message.
type MainGroupRememberResult struct {
	Accepted bool                `json:"accepted"`
	Error    *MainGroupSendError `json:"error,omitempty"`
}

type MainGroupRememberNoteParams struct {
	ProjectID string `json:"project_id"`
	ID        string `json:"id"`
	Text      string `json:"text"`
	BotID     string `json:"bot_id"`
	Scope     string `json:"scope"`
}

type MainGroupRememberNoteBackend interface {
	MainGroupRememberNote(deviceID string, params MainGroupRememberNoteParams) (MainGroupRememberResult, error)
}

// MainGroupRememberBackend is optional. A host that serves the feed may also
// accept explicit memory writes; a host without it answers unsupported.
type MainGroupRememberBackend interface {
	MainGroupRemember(deviceID string, params MainGroupRememberParams) (MainGroupRememberResult, error)
}

// MainGroupBackend is implemented by a Backend that owns the host's
// project-scoped main-group records. It is optional: a minimal or older backend
// answers main-group.* with unsupported and the app keeps its existing
// experience without probing.
//
// MainGroupSnapshot runs on the UI thread like the bot reads and must be cheap
// and read-only. It resolves params.ProjectID to one project this host owns and
// returns only that project's entries and members, oldest first. MainGroupSend
// also runs on the UI thread: it validates the project and Bot membership,
// dedupes (projectID, deviceID, params.ID) across retries, and persists the
// message before returning Accepted true. It must not wait for a bot or a model
// result; dispatching the message is asynchronous. The deviceID comes from the
// authenticated handshake, never from request fields.
type MainGroupBackend interface {
	MainGroupSnapshot(params MainGroupSnapshotParams) (MainGroupSnapshotResult, error)
	MainGroupSend(deviceID string, params MainGroupSendParams) (MainGroupSendResult, error)
}

// handleMainGroupSnapshot serves main-group.snapshot. The host interface is
// optional, so an unimplemented host answers the same unsupported code as the
// other optional domains.
func (c *conn) handleMainGroupSnapshot(req request) {
	backend, ok := c.srv.backend.(MainGroupBackend)
	if !ok {
		c.respondError(req.ID, "unsupported", "the host does not serve the main group")
		return
	}
	var params MainGroupSnapshotParams
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed main-group.snapshot params")
		return
	}
	params.ProjectID = strings.TrimSpace(params.ProjectID)
	if !validMainGroupProjectID(params.ProjectID) {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	if params.BeforeMS < 0 || params.Limit < 0 {
		c.respondError(req.ID, "bad_request", "before_ms and limit must not be negative")
		return
	}
	if params.Limit == 0 || params.Limit > MainGroupEntriesMax {
		params.Limit = MainGroupEntriesMax
	}
	var result MainGroupSnapshotResult
	var callErr error
	if !c.srv.callUI(func() { result, callErr = backend.MainGroupSnapshot(params) }) {
		c.respondError(req.ID, "not_ready", "desktop is busy")
		return
	}
	if callErr != nil {
		c.respondError(req.ID, errorCode(callErr), callErr.Error())
		return
	}
	result = clampMainGroupSnapshot(result)
	// The budget already keeps the ordinary reply inside one frame; this
	// final guard covers a backend that returns an unbounded workspace id.
	raw, err := json.Marshal(response{ID: req.ID, OK: true, Result: result})
	if err != nil || len(raw)+aeadTagSize > MaxFrameSize {
		c.respondError(req.ID, errorCode(ErrUnsupported), "main-group snapshot exceeds one frame")
		return
	}
	c.send(raw)
}

// handleMainGroupSend serves main-group.send. The wire validates only the
// request shape and the authenticated sender; target membership and
// idempotency belong to the backend, which owns the durable record.
func (c *conn) handleMainGroupSend(req request) {
	backend, ok := c.srv.backend.(MainGroupBackend)
	if !ok {
		c.respondError(req.ID, "unsupported", "the host does not serve the main group")
		return
	}
	var params MainGroupSendParams
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed main-group.send params")
		return
	}
	// The id is the client's persisted retry key. It is validated but never
	// trimmed or otherwise rewritten, so a retry carries the exact same value
	// the first attempt did.
	if !validChatItemID(params.ID) {
		c.respondError(req.ID, "bad_request", "id must be a stable client id")
		return
	}
	if strings.TrimSpace(params.Text) == "" {
		c.respondError(req.ID, "bad_request", "text required")
		return
	}
	if len(params.Text) > MaxMainGroupTextBytes {
		c.respondError(req.ID, "bad_request",
			fmt.Sprintf("text exceeds %d KiB", MaxMainGroupTextBytes>>10))
		return
	}
	// Both target fields or neither: an unaddressed message is a plain group
	// message, while half a target would make the backend guess. The project
	// is always required: even a plain message belongs to one project's feed.
	projectID := strings.TrimSpace(params.ProjectID)
	botID := strings.TrimSpace(params.BotID)
	if !validMainGroupProjectID(projectID) {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	deviceID := c.authenticatedDeviceID()
	if deviceID == "" {
		c.respondError(req.ID, "not_ready", "connection is not authenticated")
		return
	}
	params.ProjectID, params.BotID = projectID, botID
	var result MainGroupSendResult
	var callErr error
	if !c.srv.callUI(func() { result, callErr = backend.MainGroupSend(deviceID, params) }) {
		c.respondError(req.ID, "not_ready", "desktop is busy")
		return
	}
	if callErr != nil {
		c.respondError(req.ID, errorCode(callErr), callErr.Error())
		return
	}
	c.respond(req.ID, normalizeMainGroupSendResult(result))
}

// handleMainGroupRemember serves main-group.remember. It validates only the
// request shape and the authenticated sender; scope policy and Bot membership
// belong to the backend that owns the feed and the Bot records.
func (c *conn) handleMainGroupRemember(req request) {
	backend, ok := c.srv.backend.(MainGroupRememberBackend)
	if !ok {
		c.respondError(req.ID, "unsupported", "the host does not serve main-group memory")
		return
	}
	var params MainGroupRememberParams
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed main-group.remember params")
		return
	}
	if !validChatItemID(params.ID) {
		c.respondError(req.ID, "bad_request", "id must be a stable client id")
		return
	}
	params.ProjectID = strings.TrimSpace(params.ProjectID)
	if !validMainGroupProjectID(params.ProjectID) {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	params.Scope = strings.TrimSpace(params.Scope)
	if params.Scope == "" || len(params.Scope) > 64 {
		c.respondError(req.ID, "bad_request", "scope required")
		return
	}
	deviceID := c.authenticatedDeviceID()
	if deviceID == "" {
		c.respondError(req.ID, "not_ready", "connection is not authenticated")
		return
	}
	var result MainGroupRememberResult
	var callErr error
	if !c.srv.callUI(func() { result, callErr = backend.MainGroupRemember(deviceID, params) }) {
		c.respondError(req.ID, "not_ready", "desktop is busy")
		return
	}
	if callErr != nil {
		c.respondError(req.ID, errorCode(callErr), callErr.Error())
		return
	}
	c.respond(req.ID, normalizeMainGroupSendResult(MainGroupSendResult(result)))
}

func (c *conn) handleMainGroupRememberNote(req request) {
	backend, ok := c.srv.backend.(MainGroupRememberNoteBackend)
	if !ok {
		c.respondError(req.ID, "unsupported", "the host does not serve main-group remember notes")
		return
	}
	var params MainGroupRememberNoteParams
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed main-group.remember-note params")
		return
	}
	if !validChatItemID(params.ID) {
		c.respondError(req.ID, "bad_request", "id must be a stable client id")
		return
	}
	params.ProjectID = strings.TrimSpace(params.ProjectID)
	if !validMainGroupProjectID(params.ProjectID) {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	params.BotID = strings.TrimSpace(params.BotID)
	if params.BotID == "" || len(params.BotID) > mainGroupRefMax {
		c.respondError(req.ID, "bad_request", "bot_id required")
		return
	}
	params.Text = strings.TrimSpace(params.Text)
	if params.Text == "" || len(params.Text) > MaxMainGroupTextBytes {
		c.respondError(req.ID, "bad_request", "text required")
		return
	}
	params.Scope = strings.TrimSpace(params.Scope)
	if params.Scope == "" || len(params.Scope) > 64 {
		c.respondError(req.ID, "bad_request", "scope required")
		return
	}
	deviceID := c.authenticatedDeviceID()
	if deviceID == "" {
		c.respondError(req.ID, "not_ready", "connection is not authenticated")
		return
	}
	var result MainGroupRememberResult
	var callErr error
	if !c.srv.callUI(func() { result, callErr = backend.MainGroupRememberNote(deviceID, params) }) {
		c.respondError(req.ID, "not_ready", "desktop is busy")
		return
	}
	if callErr != nil {
		c.respondError(req.ID, errorCode(callErr), callErr.Error())
		return
	}
	c.respond(req.ID, normalizeMainGroupSendResult(MainGroupSendResult(result)))
}

// validMainGroupProjectID accepts the stable project ids the workspace stores.
// It is stricter than a path and wider than a minted hex id.
func validMainGroupProjectID(id string) bool {
	if id == "" || len(id) > MainGroupProjectIDMax || strings.TrimSpace(id) != id {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == ':', r == '.':
		default:
			return false
		}
	}
	return true
}

// normalizeMainGroupSendResult keeps the reply decodable for the app. A
// refusal always carries a code, because the client's error body requires
// one; an acceptance never carries a stray error.
func normalizeMainGroupSendResult(result MainGroupSendResult) MainGroupSendResult {
	if result.Accepted {
		result.Error = nil
		return result
	}
	if result.Error == nil {
		result.Error = &MainGroupSendError{}
	}
	code := strings.TrimSpace(result.Error.Code)
	if code == "" || len(code) > mainGroupErrorCodeMax {
		code = "rejected"
	}
	result.Error.Code = code
	result.Error.Message = botClip(result.Error.Message, mainGroupErrorMessageMax)
	return result
}

// clampMainGroupSnapshot bounds one snapshot for the frame budget: it keeps
// the newest entries, clips display text, drops unusable references, and trims
// the oldest rows until the encoded reply fits MainGroupResultBudgetBytes.
// Truncated reports any loss, and OldestCreatedMS is the paging cursor for the
// next older page when rows were left out.
func clampMainGroupSnapshot(result MainGroupSnapshotResult) MainGroupSnapshotResult {
	out := MainGroupSnapshotResult{
		WorkspaceID: strings.TrimSpace(result.WorkspaceID),
		ProjectID:   mainGroupRef(result.ProjectID),
		Entries:     make([]MainGroupEntry, 0, len(result.Entries)),
		Members:     make([]MainGroupMember, 0, len(result.Members)),
		Truncated:   result.Truncated,
	}
	for _, entry := range result.Entries {
		if entry.ID == "" || len(entry.ID) > mainGroupEntryIDMax {
			out.Truncated = true
			continue
		}
		text := botClip(entry.Text, MainGroupEntryTextMax)
		kind := botClip(strings.TrimSpace(entry.Kind), mainGroupKindMax)
		botName := botClip(strings.TrimSpace(entry.BotName), mainGroupNameMax)
		state := botClip(strings.TrimSpace(entry.State), mainGroupKindMax)
		clamped := MainGroupEntry{
			ID:           entry.ID,
			CreatedMS:    entry.CreatedMS,
			Kind:         kind,
			Text:         text,
			ProjectID:    mainGroupRef(entry.ProjectID),
			BotID:        mainGroupRef(entry.BotID),
			BotName:      botName,
			State:        state,
			SourceChatID: mainGroupRef(entry.SourceChatID),
			SourceItemID: mainGroupRef(entry.SourceItemID),
		}
		if text != entry.Text ||
			kind != strings.TrimSpace(entry.Kind) ||
			botName != strings.TrimSpace(entry.BotName) ||
			state != strings.TrimSpace(entry.State) ||
			clamped.ProjectID != strings.TrimSpace(entry.ProjectID) ||
			clamped.BotID != strings.TrimSpace(entry.BotID) ||
			clamped.SourceChatID != strings.TrimSpace(entry.SourceChatID) ||
			clamped.SourceItemID != strings.TrimSpace(entry.SourceItemID) {
			out.Truncated = true
		}
		clamped.ReplyTo = mainGroupRef(entry.ReplyTo)
		clamped.ChatTitle = botClip(strings.TrimSpace(entry.ChatTitle), mainGroupNameMax)
		clamped.Attempt = entry.Attempt
		clamped.Error = botClip(strings.TrimSpace(entry.Error), mainGroupErrorMessageMax)
		clamped.MemoryScope = botClip(strings.TrimSpace(entry.MemoryScope), mainGroupKindMax)
		clamped.MemoryState = botClip(strings.TrimSpace(entry.MemoryState), mainGroupKindMax)
		clamped.MemoryError = botClip(strings.TrimSpace(entry.MemoryError), mainGroupErrorMessageMax)
		for _, assoc := range entry.Associations {
			if len(clamped.Associations) == mainGroupEntryAssocMax {
				out.Truncated = true
				break
			}
			clamped.Associations = append(clamped.Associations, MainGroupAssociation{
				ChatID: mainGroupRef(assoc.ChatID),
				Title:  botClip(strings.TrimSpace(assoc.Title), mainGroupNameMax),
				RowID:  mainGroupRef(assoc.RowID),
				Kind:   botClip(strings.TrimSpace(assoc.Kind), mainGroupKindMax),
			})
		}
		out.Entries = append(out.Entries, clamped)
	}
	for _, member := range result.Members {
		if len(out.Members) == MainGroupMembersMax {
			out.Truncated = true
			break
		}
		clamped := MainGroupMember{
			ProjectID:   mainGroupRef(member.ProjectID),
			ProjectName: botClip(strings.TrimSpace(member.ProjectName), mainGroupNameMax),
			BotID:       mainGroupRef(member.BotID),
			Name:        botClip(strings.TrimSpace(member.Name), mainGroupNameMax),
		}
		if clamped.ProjectID != strings.TrimSpace(member.ProjectID) ||
			clamped.ProjectName != strings.TrimSpace(member.ProjectName) ||
			clamped.BotID != strings.TrimSpace(member.BotID) ||
			clamped.Name != strings.TrimSpace(member.Name) {
			out.Truncated = true
		}
		out.Members = append(out.Members, clamped)
	}
	// History keeps its newest tail: the phone opens on the current end of the
	// feed, and older rows are what a later page asks for.
	if len(out.Entries) > MainGroupEntriesMax {
		out.Entries = out.Entries[len(out.Entries)-MainGroupEntriesMax:]
		out.Truncated = true
	}
	if mainGroupResultTooLarge(out) && len(out.Entries) > 0 {
		entries := out.Entries
		// f(i) keeps entries[i:], so the returned i is exactly the first page
		// that fits, including the paging cursor the final reply will carry.
		drop := sort.Search(len(entries)+1, func(i int) bool {
			trial := out
			trial.Truncated = true
			trial.Entries = entries[i:]
			if len(trial.Entries) > 0 {
				trial.OldestCreatedMS = entries[i].CreatedMS
			}
			return !mainGroupResultTooLarge(trial)
		})
		out.Entries = entries[drop:]
		out.Truncated = true
	}
	// Set the cursor before the member pass so a reply that is already
	// truncated is measured with the cursor it will actually carry.
	if out.Truncated && len(out.Entries) > 0 {
		out.OldestCreatedMS = out.Entries[0].CreatedMS
	}
	// Members are bounded by construction, so this only runs when a malformed
	// workspace id or an unexpectedly large member set is over budget.
	if mainGroupResultTooLarge(out) && len(out.Members) > 0 {
		members := out.Members
		drop := sort.Search(len(members), func(d int) bool {
			trial := out
			trial.Truncated = true
			trial.Members = members[:len(members)-d]
			if len(trial.Entries) > 0 {
				trial.OldestCreatedMS = trial.Entries[0].CreatedMS
			}
			return !mainGroupResultTooLarge(trial)
		})
		out.Members = members[:len(members)-drop]
		out.Truncated = true
	}
	if out.Truncated && len(out.Entries) > 0 {
		out.OldestCreatedMS = out.Entries[0].CreatedMS
	}
	return out
}

// mainGroupRef trims one reference id and drops it entirely when it is over
// the wire bound. A cut reference would point at the wrong record.
func mainGroupRef(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > mainGroupRefMax {
		return ""
	}
	return value
}

// mainGroupResultTooLarge reports whether one snapshot reply would encode past
// the wire budget. The boolean result pins the shape json.Marshal produces for
// the response body, with headroom for the envelope.
func mainGroupResultTooLarge(result MainGroupSnapshotResult) bool {
	raw, err := json.Marshal(result)
	if err != nil {
		return true
	}
	return len(raw) > MainGroupResultBudgetBytes
}

// MainGroupSnapshot reads one page of the host's main-group feed. A zero
// params value asks for the newest page; the client pinned to a specific
// workspace uses WorkspaceID to reject a reply from a host that was re-paired.
func (c *Client) MainGroupSnapshot(ctx context.Context, params MainGroupSnapshotParams) (MainGroupSnapshotResult, error) {
	var result MainGroupSnapshotResult
	if err := c.Call(ctx, "main-group.snapshot", params, &result); err != nil {
		return MainGroupSnapshotResult{}, err
	}
	return result, nil
}

// MainGroupSend submits one message to the host's main-group feed. Accepted
// means the host stored it durably; a refusal comes back as a result with
// Accepted false and a structured Error. The id is the caller's stable retry
// key and is sent exactly as given.
func (c *Client) MainGroupSend(ctx context.Context, params MainGroupSendParams) (MainGroupSendResult, error) {
	var result MainGroupSendResult
	if err := c.Call(ctx, "main-group.send", params, &result); err != nil {
		return MainGroupSendResult{}, err
	}
	return result, nil
}

// MainGroupRemember asks the host to attach one explicit scoped memory write
// to an accepted feed message. Accepted means durably queued, never written.
func (c *Client) MainGroupRemember(ctx context.Context, params MainGroupRememberParams) (MainGroupRememberResult, error) {
	var result MainGroupRememberResult
	if err := c.Call(ctx, "main-group.remember", params, &result); err != nil {
		return MainGroupRememberResult{}, err
	}
	return result, nil
}

func (c *Client) MainGroupRememberNote(ctx context.Context, params MainGroupRememberNoteParams) (MainGroupRememberResult, error) {
	var result MainGroupRememberResult
	if err := c.Call(ctx, "main-group.remember-note", params, &result); err != nil {
		return MainGroupRememberResult{}, err
	}
	return result, nil
}
