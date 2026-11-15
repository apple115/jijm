package app

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
	"jijm/internal/remote"
)

// permissionModeChoices is the exact set jijm offers. bypassPermissions is
// deliberately absent: it would bypass the hc boundary and needs the SDK's
// dangerous opt-in flag. Empty or unknown stored values mean dontAsk.
var permissionModeChoices = []string{"dontAsk", "default", "acceptEdits", "plan", "auto"}

// Permission card states. They are in-memory only and never persisted.
const (
	permissionPending  = "pending"
	permissionAllowed  = "allowed"
	permissionDenied   = "denied"
	permissionExpired  = "expired"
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

// permissionModeForChat resolves the mode actually sent to a sidecar. An old
// chat document without a mode, or a value this build does not know, keeps
// the original dontAsk behavior.
func permissionModeForChat(c Chat) string {
	if validPermissionMode(c.Mode) {
		return c.Mode
	}
	return "dontAsk"
}

func permissionModeName(value string) string {
	switch value {
	case "default":
		return "询问"
	case "acceptEdits":
		return "自动编辑"
	case "plan":
		return "计划"
	case "auto":
		return "自动"
	default:
		return "仅 hc"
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

// permissionModeDescription explains what a mode changes. Every description
// keeps the same pre-approved tools; only the asking policy differs.
func permissionModeDescription(value string) string {
	switch value {
	case "default":
		return "需要额外工具时在聊天里请求授权"
	case "acceptEdits":
		return "文件编辑自动允许、其他敏感操作仍请求授权"
	case "plan":
		return "只读规划、不执行修改"
	case "auto":
		return "分类器判断、无法判断时请求授权"
	default:
		return "未预授权的工具直接拒绝、不弹窗"
	}
}

// permissionModeStatus returns the selected mode's label and its full
// tooltip. The label is the selected mode, not an SDK claim: only the
// acknowledgement clears the pending marker.
func permissionModeStatus(c *chatState) (string, string) {
	mode := permissionModeForChat(c.meta)
	label := permissionModeName(mode)
	var meanings []string
	for _, choice := range permissionModeChoices {
		meanings = append(meanings, permissionModeName(choice)+" = "+permissionModeDescription(choice))
	}
	tip := "权限模式：" + label + "。" + strings.Join(meanings, "；") +
		"。所有模式都只预授权 hc 命令与内置浏览器工具；用户 MCP 工具始终被拒绝"
	if c.orch == nil && !c.orchStarting {
		tip += "；下次会话启动时使用"
	}
	if c.modePending {
		tip += "；等待 SDK 确认"
	}
	if c.modeError != "" {
		tip += "；" + c.modeError
	}
	return label, tip
}

// setChatPermissionMode persists the person's choice. A chat that executes on
// a host sends the choice over the live link; a local live sidecar receives a
// runtime command; a starting one reads the latest value when it becomes
// ready. None of these paths restarts the sidecar.
func (a *App) setChatPermissionMode(c *chatState, value string) {
	if c == nil || !validPermissionMode(value) {
		return
	}
	c.meta.Mode = value
	c.noteUsed()
	c.modeError = ""
	a.saveChats()
	if a.chatIsRemote(c) {
		a.writeRemoteChatPermissionMode(c, value)
		return
	}
	if c.orch == nil {
		return
	}
	a.writeChatPermissionMode(c)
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
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		var settings remote.ChatSettings
		err := link.Call(ctx, "chat.set_permission", map[string]any{
			"chat_id": chatID,
			"value":   mode,
		}, &settings)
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

// writeChatPermissionMode sends set_permission_mode off the UI thread. Writes
// to one session are ordered, and only a matching acknowledgement clears
// pending.
func (a *App) writeChatPermissionMode(c *chatState) {
	session, ok := c.orch.(interface{ SetPermissionMode(string, int) error })
	if !ok {
		c.modeError = "当前 sidecar 不支持运行时权限模式设置"
		return
	}
	c.modeSeq++
	seq, gen, mode := c.modeSeq, c.generation, permissionModeForChat(c.meta)
	c.modePending = true
	previous := c.modeWriteDone
	done := make(chan struct{})
	c.modeWriteDone = done
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		err := session.SetPermissionMode(mode, seq)
		if err != nil {
			a.submit(func() {
				if c.generation != gen || c.modeSeq != seq {
					return
				}
				c.modePending = false
				c.modeError = err.Error()
				a.notify("设置权限模式失败："+err.Error(), true)
			})
		}
	}()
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
	case "Bash":
		var v struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(input, &v) == nil {
			detail = v.Command
		}
	case "Read", "Write", "Edit", "NotebookEdit":
		var v struct {
			FilePath string `json:"file_path"`
		}
		if json.Unmarshal(input, &v) == nil {
			detail = v.FilePath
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
	for _, item := range c.items {
		if item.Kind == ChatPermission && item.PermissionState == permissionPending {
			return item, true
		}
	}
	return ChatItem{}, false
}

// firstPendingPermission returns the oldest approval card (never a question
// card) still waiting for a person. Questions have their own shortcut and
// submit path.
func firstPendingPermission(c *chatState) (ChatItem, bool) {
	if c == nil {
		return ChatItem{}, false
	}
	for _, item := range c.items {
		if item.Kind == ChatPermission && item.PermissionState == permissionPending &&
			len(item.Questions) == 0 {
			return item, true
		}
	}
	return ChatItem{}, false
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

// permissionNote keeps the SDK's own explanation when it adds context to the
// tool and input summary.
func permissionNote(m claude.Message) string {
	var parts []string
	if s := strings.TrimSpace(m.Prompt); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(m.DecisionReason); s != "" {
		parts = append(parts, s)
	}
	return truncate(strings.Join(parts, " · "), 400)
}

// onPermissionRequest appends one approval card per (generation, request id).
// Request ids restart with every sidecar process, so the generation is part of
// the row identity: a new sidecar may legitimately reuse id 1 while an expired
// card from the previous one is still on screen. A repeated frame for the same
// id is ignored, and a request from a replaced generation never reaches here
// (readChatOrchestrator drops it).
func (a *App) onPermissionRequest(c *chatState, m claude.Message) {
	if c == nil || m.RequestID <= 0 {
		return
	}
	id := permissionCardID(c.generation, m.RequestID)
	for i := range c.items {
		if c.items[i].ID == id {
			return
		}
	}
	name := strings.TrimSpace(m.ToolName)
	if name == "" {
		name = "tool"
	}
	a.appendChatItem(c, ChatItem{
		ID:              id,
		Kind:            ChatPermission,
		ToolName:        name,
		ToolDetail:      permissionInputDetail(name, m.Input),
		PermissionID:    m.RequestID,
		PermissionState: permissionPending,
		PermissionNote:  permissionNote(m),
	})
	// A background chat would otherwise wait unseen. The card stays in that
	// chat; the toast and the system notification only point to it.
	a.notifyChatPrompt(c, "Claude 请求权限："+name)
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

// permissionMessage is the in-chat approval card: no modal, no persistent
// rule, one decision for this call.
func (a *App) permissionMessage(c *ui.Context, item ChatItem) {
	if len(item.Questions) > 0 {
		a.questionMessage(c, item)
		return
	}
	t := c.Theme()
	state := item.PermissionState
	if state == "" {
		state = permissionPending
	}
	border := t.Warning
	switch state {
	case permissionAllowed:
		border = t.Success
	case permissionDenied, permissionExpired:
		border = t.Border
	}
	chat := a.active()
	ui.Row(c).Children(func() {
		ui.Column(c).Grow(1).MaxWidth(chatContentWidth).Padding(10, 12).Radius(10).
			Background(t.Surface).BorderWidth(0.5).BorderColor(border).Gap(6).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconLock).FontSize(12).TextColor(t.Warning)
				ui.Text(c, "Claude 请求权限").FontSize(textSize(textInterface, 0)).TextColor(t.Text).Grow(1).SingleLine()
				ui.Text(c, permissionStateName(state)).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
			})
			ui.Text(c, item.ToolName).FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.TextMuted).SingleLine()
			if item.ToolDetail != "" {
				// The whole input is what gets approved. Six lines fit a real
				// command without turning the card into a wall; the tooltip
				// and selection carry the rest.
				ui.Text(c, item.ToolDetail).FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.Text).
					MaxLines(6).Selectable().Label("permission input").Tooltip(item.ToolDetail)
			}
			if item.PermissionNote != "" {
				ui.Text(c, item.PermissionNote).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
					SingleLine().Tooltip(item.PermissionNote)
			}
			if item.PermissionError != "" {
				ui.Text(c, item.PermissionError).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).SingleLine()
			}
			if state != permissionPending {
				return
			}
			ui.Row(c).Gap(6).Children(func() {
				allow := ui.ButtonBase(c.Key("permission allow "+strconv.Itoa(item.PermissionID))).KeepFocus().Padding(5, 10).Radius(6).
					Label("permission allow").Tooltip("仅允许这一次调用，不创建持久规则")
				allow.Children(func() { ui.Text(c, "允许一次").FontSize(textSize(textInterface, 0)).TextColor(t.Accent) })
				if allow.Hovered() {
					allow.Background(t.SurfaceHover)
				}
				if allow.Clicked() {
					a.decidePermission(chat, item, true)
				}
				deny := ui.ButtonBase(c.Key("permission deny "+strconv.Itoa(item.PermissionID))).KeepFocus().Padding(5, 10).Radius(6).
					Label("permission deny").Tooltip("拒绝这次调用，Claude 会收到拒绝原因")
				deny.Children(func() { ui.Text(c, "拒绝").FontSize(textSize(textInterface, 0)).TextColor(t.Danger) })
				if deny.Hovered() {
					deny.Background(t.SurfaceHover)
				}
				if deny.Clicked() {
					a.decidePermission(chat, item, false)
				}
			})
		})
	})
}
