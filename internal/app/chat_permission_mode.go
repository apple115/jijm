package app

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"jijm/internal/claude"
	"jijm/internal/core"
)

// permissionModeChoices is the two modes ClaudeModel offers: auto (default)
// and bypassPermissions (for trusted environments). Any legacy stored value
// falls back to auto.
var permissionModeChoices = []string{"auto", "bypassPermissions"}

// Permission card states. They are in-memory only and never persisted.
const (
	permissionAllowed  = "allowed"
	permissionDenied   = "denied"
	permissionAnswered = "answered"
)

func validPermissionMode(value string) bool {
	for _, choice := range permissionModeChoices {
		if value == choice {
			return true
		}
	}
	return false
}

// permissionModeForChat resolves the mode actually passed to claude CLI.
// Empty or legacy stored values fall back to auto.
func permissionModeForChat(c Chat) string {
	return claude.NormalizePermissionMode(c.Mode)
}

func permissionModeName(value string) string {
	switch value {
	case "bypassPermissions":
		return "Bypass permissions"
	default:
		return "Auto"
	}
}

// permissionModeLabels is the permission palette's options, kept in
// permissionModeChoices order.
func permissionModeLabels() []string {
	labels := make([]string, 0, len(permissionModeChoices))
	for _, choice := range permissionModeChoices {
		labels = append(labels, permissionModeName(choice))
	}
	return labels
}

// permissionModeValue maps a selector label back to the stored choice.
// Labels this build does not know are rejected.
func permissionModeValue(label string) (string, bool) {
	for _, choice := range permissionModeChoices {
		if permissionModeName(choice) == label {
			return choice, true
		}
	}
	return "", false
}

// permissionModeDescription explains what a mode changes.
func permissionModeDescription(value string) string {
	switch value {
	case "bypassPermissions":
		return "skip every permission check (trusted environments only)"
	default:
		return "classify and allow safe operations automatically (default)"
	}
}

// permissionModeStatus returns the selected mode's label and tooltip.
func permissionModeStatus(c *chatState) (string, string) {
	mode := permissionModeForChat(c.meta)
	label := permissionModeName(mode)
	var meanings []string
	for _, choice := range permissionModeChoices {
		meanings = append(meanings, permissionModeName(choice)+" = "+permissionModeDescription(choice))
	}
	tip := "Permission mode: " + label + ". " + strings.Join(meanings, "; ")
	if c.orch == nil && !c.orchStarting {
		tip += "; used when the next session starts"
	} else if c.orchMode != "" && c.orchMode != mode {
		tip += "; applied after the current turn"
	}
	if c.modeError != "" {
		tip += "；" + c.modeError
	}
	return label, tip
}

// setChatPermissionMode persists the person's choice, then lets the chat's
// session apply it. A remote chat sends the choice over the live link; a local
// live sidecar receives a runtime command; a starting one reads the latest
// value when it becomes ready. None of these paths restarts the sidecar.
func (a *App) setChatPermissionMode(c *chatState, value string) {
	if c == nil || !validPermissionMode(value) {
		return
	}
	c.meta.Mode = value
	c.noteUsed()
	c.modeError = ""
	a.saveChats()
	a.chatSessionFor(c).SetPermission(value)
}

// writeRemoteChatPermissionMode marks the choice pending and sends it to the
// host that owns the chat when the live link can carry it now. The host
// applies it to its sidecar through set_permission_mode. The mode is already
// persisted in the chat document, so an offline link must not make the chip
// look applied: the pending marker stays until the host acknowledges this
// exact mode, and a later online link or reconcile retries it.
func (a *App) writeRemoteChatPermissionMode(c *chatState, value string) {
	if c == nil || !validPermissionMode(value) {
		return
	}
	c.modeTarget = value
	c.modePending = true
	c.modeError = ""
	a.mirrorActive(c)
	a.sendRemoteChatPermissionMode(c)
}

// sendRemoteChatPermissionMode attempts one pending delivery over the chat's
// current live link. It is called by the chip write, when a link comes
// online and by the reconcile pass. Only an acknowledgement naming the exact
// mode clears pending, and a mode already acknowledged is never resent.
func (a *App) sendRemoteChatPermissionMode(c *chatState) {
	if c == nil || !c.modePending || !a.chatIsRemote(c) {
		return
	}
	mode := c.modeTarget
	if !validPermissionMode(mode) {
		mode = permissionModeForChat(c.meta)
	}
	if c.modeAck == mode {
		c.modePending = false
		a.mirrorActive(c)
		return
	}
	if c.modeRemoteInFlight {
		return
	}
	link := a.remoteChatLinkForHost(c.meta.HostID)
	if link == nil || link.ChatID() != c.meta.ID || link.State() != remoteChatOnline {
		return
	}
	c.modeRemoteSeq++
	seq := c.modeRemoteSeq
	c.modeRemoteInFlight = true
	chatID, gen := c.meta.ID, c.generation
	projectID, title := c.meta.ProjectID, c.meta.Title
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		settings, settledID, err := a.callChatSetting(ctx, link, "chat.set_permission", chatID, projectID, title, mode)
		chatID = settledID
		a.submit(func() {
			if seq != c.modeRemoteSeq {
				// A newer send owns the in-flight marker.
				return
			}
			c.modeRemoteInFlight = false
			if c.meta.ID != chatID || c.generation != gen || c.modeTarget != mode {
				// The chat, its sidecar or the person's choice was replaced
				// while this request was on the wire. A newer pending choice
				// still needs its own delivery.
				if c.modePending {
					a.sendRemoteChatPermissionMode(c)
				}
				return
			}
			if err != nil {
				c.modeError = err.Error()
				a.notify("设置权限模式失败："+err.Error(), true)
				a.mirrorActive(c)
				return
			}
			if settings.Mode != mode || settings.ModeError != "" {
				// The host did not acknowledge this exact mode as applied.
				// Keep pending so the online/reconcile retry runs, but do
				// not spin on a matching response.
				c.modeError = settings.ModeError
				if c.modeError != "" {
					a.notify("设置权限模式失败："+c.modeError, true)
				}
				a.mirrorActive(c)
				return
			}
			c.modeAck = mode
			c.modePending = false
			a.mirrorActive(c)
		})
	}()
}

// flushRemoteChatPermissionModes retries every pending remote choice whose
// link is now watching that chat and online. A matching acknowledged mode is
// settled without a request, so reconcile cannot resend it forever.
func (a *App) flushRemoteChatPermissionModes() {
	for _, c := range a.chats {
		if c == nil || !c.modePending || !a.chatIsRemote(c) {
			continue
		}
		a.sendRemoteChatPermissionMode(c)
	}
}

// writeChatPermissionMode applies the selected permission mode by rebuilding an
// idle ClaudeModel with --resume; a busy chat applies it automatically on turn_end.
func (a *App) writeChatPermissionMode(c *chatState) {
	if c == nil {
		return
	}
	c.modePending = false
	c.modeError = ""
	a.syncChatModel(c)
}

func (a *App) onPermissionMode(c *chatState, m claude.Message) {
	if m.RequestID != 0 && m.RequestID != c.modeSeq {
		return
	}
	if m.RequestID == 0 && c.modePending {
		return
	}
	if m.RequestID != 0 {
		c.modePending = false
		c.modeError = ""
	}
}

// onPermissionRequest appends one interactive approval card for a tool call
// waiting on the current sidecar generation.
func (a *App) onPermissionRequest(c *chatState, m claude.Message) {
	if c == nil || m.RequestID <= 0 {
		return
	}
	var payload struct {
		ToolName    string          `json:"tool_name"`
		Input       json.RawMessage `json:"input"`
		Note        string          `json:"note"`
		Reason      string          `json:"reason"`
		BlockedPath string          `json:"blocked_path"`
	}
	if len(m.Payload) > 0 {
		_ = json.Unmarshal(m.Payload, &payload)
	}
	toolName := strings.TrimSpace(payload.ToolName)
	if toolName == "" {
		if m.Type == "question_request" {
			toolName = "AskUserQuestion"
		} else {
			toolName = "tool"
		}
	}
	note := strings.TrimSpace(payload.Note)
	if note == "" {
		note = strings.TrimSpace(payload.Reason)
	}
	detail := permissionInputDetail(toolName, payload.Input)
	id := permissionCardID(c.generation, m.RequestID)
	for i := range c.items {
		if c.items[i].ID == id {
			return
		}
	}
	var questions []ChatQuestion
	if strings.EqualFold(toolName, "AskUserQuestion") {
		questions = core.ParseChatQuestions(payload.Input)
	}
	a.appendChatItem(c, ChatItem{
		ID:              id,
		Kind:            ChatPermission,
		ToolName:        toolName,
		ToolDetail:      detail,
		PermissionID:    m.RequestID,
		PermissionState: permissionPending,
		PermissionNote:  note,
		Questions:       questions,
		QuestionDraft:   newChatQuestionDraft(questions),
	})
	a.notifyPromptCard(c, c.items[len(c.items)-1], notificationApprovalCommand(toolName, payload.Input, payload.BlockedPath))
}

// permissionInputDetail is what a card shows of a tool call: the command for
// Bash, the path for file tools, pattern/path for search, url for WebFetch,
// and otherwise compact JSON. Line breaks are kept so a multi-line command
// stays readable; the card bounds the block it draws and its tooltip carries
// the whole value, because a decision must be possible on the full input. It
// is never logged.
func permissionInputDetail(tool string, input json.RawMessage) string {
	if len(input) == 0 {
		return ""
	}
	detail := ""
	switch tool {
	case "Bash", "run_command":
		var v struct {
			Command     string `json:"command"`
			CommandLine string `json:"CommandLine"`
		}
		if json.Unmarshal(input, &v) == nil {
			detail = v.Command
			if detail == "" {
				detail = v.CommandLine
			}
		}
	case "Read", "Write", "Edit", "NotebookEdit", "read_file", "write_file", "edit_file":
		var v struct {
			FilePath string `json:"file_path"`
			Path     string `json:"Path"`
			PathLow  string `json:"path"`
		}
		if json.Unmarshal(input, &v) == nil {
			detail = v.FilePath
			if detail == "" {
				detail = v.Path
			}
			if detail == "" {
				detail = v.PathLow
			}
		}
	case "Glob", "Grep":
		var v struct {
			Pattern string `json:"pattern"`
			Path    string `json:"path"`
		}
		if json.Unmarshal(input, &v) == nil {
			switch {
			case v.Pattern != "" && v.Path != "":
				detail = v.Pattern + " · " + v.Path
			case v.Pattern != "":
				detail = v.Pattern
			default:
				detail = v.Path
			}
		}
	case "WebFetch":
		var v struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(input, &v) == nil {
			detail = v.URL
		}
	}
	if strings.TrimSpace(detail) == "" {
		var buf bytes.Buffer
		if json.Compact(&buf, input) == nil {
			detail = buf.String()
		}
	}
	detail = strings.ReplaceAll(detail, "\r\n", "\n")
	detail = strings.ReplaceAll(detail, "\r", "\n")
	return strings.TrimSpace(detail)
}

// permissionInputSummary collapses a permission input to one line for the
// composer strip, where there is room for a pointer, not the block.
func permissionInputSummary(detail string) string {
	return truncate(strings.Join(strings.Fields(detail), " "), 120)
}

// firstPendingPrompt returns the oldest approval or question card in c that
// still waits for a person. The header state, the composer strip and the
// shortcuts read this one list, so they agree on which prompt is first.
func firstPendingPrompt(c *chatState) (ChatItem, bool) {
	if c == nil {
		return ChatItem{}, false
	}
	f := c.itemFacts()
	return f.pending, f.hasPending
}

// firstPendingPermission returns the oldest approval card (never a question
// card) still waiting for a person. Questions have their own shortcut and
// submit path.
func firstPendingPermission(c *chatState) (ChatItem, bool) {
	if c == nil {
		return ChatItem{}, false
	}
	f := c.itemFacts()
	return f.pendingPermission, f.hasPendingPermission
}

// answerPendingPermission answers exactly one card, the oldest approval in
// the active chat. A key repeat therefore walks the cards one press at a
// time instead of settling every waiting request at once.
func (a *App) answerPendingPermission(allow bool) {
	c := a.active()
	if c == nil || c.composer.questionComposing {
		return
	}
	item, ok := firstPendingPermission(c)
	if !ok {
		return
	}
	a.decidePermission(c, item, allow)
}

func permissionCardID(generation, requestID int) string {
	return "permission:" + strconv.Itoa(generation) + ":" + strconv.Itoa(requestID)
}

// setPermissionCardState updates the card of the current sidecar generation in
// place, so the message list can settle without appending another row.
func (a *App) setPermissionCardState(c *chatState, requestID int, state, errText string) {
	if c == nil || requestID <= 0 {
		return
	}
	a.setPermissionCardStateByID(c, permissionCardID(c.generation, requestID), state, errText)
}

func (a *App) setPermissionCardStateByID(c *chatState, id, state, errText string) {
	a.setPermissionCardStateInPlace(c, id, state, errText, true)
}

// setPermissionCardStateByIDLocal changes a card without writing the chat
// document. A remote chat's document is the host's copy: the desktop mirrors
// what the live event says and never overwrites the host's own fields.
func (a *App) setPermissionCardStateByIDLocal(c *chatState, id, state, errText string) {
	a.setPermissionCardStateInPlace(c, id, state, errText, false)
}

func (a *App) setPermissionCardStateInPlace(c *chatState, id, state, errText string, persist bool) {
	for i := range c.items {
		if c.items[i].ID != id || c.items[i].Kind != ChatPermission {
			continue
		}
		c.items[i].PermissionState = state
		c.items[i].PermissionError = errText
		if state != permissionPending {
			a.dismissNotificationPrompt(c, c.items[i])
		}
		if persist {
			a.persistChatFields(c, c.items[i], map[string]any{
				"permission_state": state,
				"permission_error": errText,
			})
		}
		c.touchItems()
		a.mirrorActive(c)
		return
	}
}

// permissionCardState reads one card's state without changing it.
func (a *App) permissionCardState(c *chatState, id string) (string, bool) {
	for i := range c.items {
		if c.items[i].ID == id && c.items[i].Kind == ChatPermission {
			return c.items[i].PermissionState, true
		}
	}
	return "", false
}

// expirePermissionCardsFor retires every pending card of a chat. It runs when
// a sidecar starts, exits, fails to start, or is replaced, because that
// generation is the only one that could accept the answer.
func (a *App) expirePermissionCardsFor(c *chatState) {
	if c == nil {
		return
	}
	changed := false
	for i := range c.items {
		if c.items[i].Kind == ChatPermission && c.items[i].PermissionState == permissionPending {
			c.items[i].PermissionState = permissionExpired
			a.dismissNotificationPrompt(c, c.items[i])
			a.persistChatFields(c, c.items[i], map[string]any{
				"permission_state": permissionExpired,
			})
			changed = true
		}
	}
	if changed {
		c.touchItems()
		a.mirrorActive(c)
	}
}

// decidePermission answers one card. The card changes state immediately; a
// failed write puts it back to pending and leaves a notice, so the person can
// never believe a decision reached a sidecar that never got it.
func (a *App) decidePermission(c *chatState, item ChatItem, allow bool) {
	if c == nil || item.Kind != ChatPermission || item.PermissionState != permissionPending {
		return
	}
	a.clearChatUnread(c.meta.ID)
	if a.chatIsRemote(c) {
		a.decideRemotePermission(c, item, allow)
		return
	}
	session, ok := c.orch.(interface{ DecidePermission(int, bool) error })
	if !ok {
		a.appendNoticeFor(c, "当前 sidecar 不支持权限决定", true)
		return
	}
	state := permissionDenied
	if allow {
		state = permissionAllowed
	}
	a.setPermissionCardStateByID(c, item.ID, state, "")
	// The keyboard belongs to the composer as soon as the prompt settles;
	// the answer was a detour, not a move to another input.
	c.composer.restoreFocus = true
	gen := c.generation
	go func() {
		err := session.DecidePermission(item.PermissionID, allow)
		if err == nil {
			return
		}
		a.submit(func() {
			if c.generation != gen {
				return
			}
			// An expiry may have settled the card while the write was in
			// flight. Only a card still showing our optimistic answer is
			// answerable again.
			if current, ok := a.permissionCardState(c, item.ID); !ok || current != state {
				return
			}
			a.setPermissionCardStateByID(c, item.ID, permissionPending, err.Error())
			a.appendNoticeFor(c, "发送权限决定失败："+err.Error(), true)
		})
	}()
}

// decideRemotePermission sends one decision over the chat's live link. The
// card settles immediately; a failed write puts it back to pending and
// leaves a notice, so an unreachable host never hides a decision it never
// received.
func (a *App) decideRemotePermission(c *chatState, item ChatItem, allow bool) {
	link := a.remoteChatLink()
	if link == nil || link.ChatID() != c.meta.ID || link.State() != remoteChatOnline {
		a.appendRemoteNotice(c, "host 未连接，无法发送权限决定", true)
		return
	}
	state := permissionDenied
	if allow {
		state = permissionAllowed
	}
	a.setPermissionCardStateByIDLocal(c, item.ID, state, "")
	c.composer.restoreFocus = true
	gen := c.generation
	params := map[string]any{
		"chat_id":       c.meta.ID,
		"permission_id": item.PermissionID,
		"allow":         allow,
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		err := link.Call(ctx, "approval.resolve", params, nil)
		if err == nil {
			return
		}
		a.submit(func() {
			if c.generation != gen {
				return
			}
			if current, ok := a.permissionCardState(c, item.ID); !ok || current != state {
				return
			}
			a.setPermissionCardStateByIDLocal(c, item.ID, permissionPending, err.Error())
			a.appendRemoteNotice(c, "发送权限决定失败："+err.Error(), true)
		})
	}()
}

func permissionStateName(state string) string {
	switch state {
	case permissionAllowed:
		return "已允许"
	case permissionDenied:
		return "已拒绝"
	case permissionExpired:
		return "已失效"
	case permissionAnswered:
		return "已回答"
	default:
		return "等待回答"
	}
}
