package app

import (
	"strings"
	"unicode/utf8"

	"jijm/internal/remote"
)

// Mobile projection limits (spec 8.2, 9.5).
const (
	remoteChatItems        = 200
	remoteChatTextLimit    = 16 << 10
	remoteToolSummaryLimit = 2 << 10
	remoteTerminalLimit    = 64 << 10
	remotePreviewRunes     = 120
)

// Snapshot projects the desktop's in-memory state for the mobile client.
// It is called on the UI thread and performs no I/O.
func (a *App) Snapshot() remote.Snapshot {
	snapshot := remote.Snapshot{Version: a.state.Seq}
	snapshot.Chats = make([]remote.ChatSummary, 0, len(a.chats))
	for _, c := range a.chats {
		if c == nil {
			continue
		}
		updated := c.meta.Updated
		if updated == 0 {
			updated = c.meta.Created * 1000
		}
		status, needsApproval := remoteChatStatus(c, a.runs)
		snapshot.Chats = append(snapshot.Chats, remote.ChatSummary{
			ID:            c.meta.ID,
			Title:         c.meta.Title,
			ProjectID:     c.meta.ProjectID,
			ProjectName:   a.remoteProjectName(c.meta.ProjectID),
			UpdatedMS:     updated,
			Preview:       remoteChatPreview(c.items),
			Status:        status,
			NeedsApproval: needsApproval,
			RunIDs:        remoteChatRunIDs(c.meta.ID, a.runs),
		})
	}
	snapshot.Runs = make([]remote.RunSummary, 0, len(a.runs))
	for _, r := range a.runs {
		snapshot.Runs = append(snapshot.Runs, remote.RunSummary{
			ID:         r.ID,
			Terminal:   r.Terminal,
			Kind:       r.Kind,
			ProjectID:  r.Project,
			ChatID:     r.ChatID,
			Host:       r.Host,
			Name:       r.Name,
			Cwd:        r.Cwd,
			State:      r.State,
			Status:     r.Status,
			StatusKind: r.StatusKind,
			StatusMsg:  r.StatusMsg,
			Turn:       int(r.Turn),
			CreatedMS:  int64(r.CreatedMS),
			FinishedMS: int64(r.FinishedMS),
		})
	}
	snapshot.Projects = make([]remote.ProjectSummary, 0, len(a.projects))
	for _, p := range a.projects {
		snapshot.Projects = append(snapshot.Projects, remote.ProjectSummary{
			ID:      p.ID,
			Name:    p.Name,
			Machine: p.Host(),
			Path:    p.Path,
		})
	}
	return snapshot
}

// Chat returns the projection of one open chat, capped at 200 items and the
// protocol's per-field limits.
func (a *App) Chat(chatID string) (remote.ChatSnapshot, error) {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ChatSnapshot{}, remote.ErrUnknownChat
	}
	start := 0
	truncated := false
	if len(c.items) > remoteChatItems {
		start = len(c.items) - remoteChatItems
		truncated = true
	}
	items := make([]remote.ChatItem, 0, len(c.items)-start)
	for _, item := range c.items[start:] {
		items = append(items, remoteChatItem(item))
	}
	return remote.ChatSnapshot{
		Version:   uint64(c.itemsRev),
		Items:     items,
		Truncated: truncated,
	}, nil
}

// SubscribeChat replays a chat's transcript if this process has not tried
// yet. The replay reads the transcript in the background.
func (a *App) SubscribeChat(chatID string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	if !a.historyTried[chatID] {
		a.replayChatHistory(c)
	}
	return nil
}

// Send delivers a message from the phone. It never writes the desktop
// draft.
func (a *App) Send(chatID, text string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	return a.sendToChat(c, text)
}

// sendToChat queues one text turn for a specific chat without touching the
// composer draft.
func (a *App) sendToChat(c *chatState, text string) error {
	text = strings.TrimSpace(text)
	if c == nil || a.chatByID(c.meta.ID) != c {
		return remote.ErrUnknownChat
	}
	if text == "" {
		return nil
	}
	a.adoptLegacyOrch(c)
	if c.sending {
		return remote.ErrBusy
	}
	if c.orch == nil && a.runCtx == nil {
		return remote.ErrNotReady
	}
	c.busyNotified = false
	a.sendTurn(c, text, nil)
	return nil
}

// NewChat creates a chat in the project (or the current one when empty) and
// returns its id. The desktop switches to it, which is acceptable because
// the same person is operating both.
func (a *App) NewChat(projectID string) (string, error) {
	if a.stopping || a.runCtx == nil {
		return "", remote.ErrNotReady
	}
	a.newChatForProject(strings.TrimSpace(projectID))
	c := a.active()
	if c == nil {
		return "", remote.ErrNotReady
	}
	return c.meta.ID, nil
}

// ResolveApproval answers a pending permission card.
func (a *App) ResolveApproval(chatID string, permissionID int, allow bool) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrStale
	}
	for _, item := range c.items {
		if item.Kind != ChatPermission || item.PermissionID != permissionID ||
			item.PermissionState != permissionPending {
			continue
		}
		if _, ok := c.orch.(interface{ DecidePermission(int, bool) error }); !ok {
			return remote.ErrUnsupported
		}
		a.decidePermission(c, item, allow)
		return nil
	}
	return remote.ErrStale
}

// Interrupt validates a run on the UI thread and starts the hc interrupt in
// the background, exactly like the run card's button.
func (a *App) Interrupt(runID string) error {
	r, ok := a.runByID(strings.TrimSpace(runID))
	if !ok || r.State != "live" {
		return remote.ErrUnknownRun
	}
	if a.workerRPC() == nil {
		return remote.ErrNotReady
	}
	if a.workerBusy(r.ID) {
		return nil
	}
	a.interruptRun(r)
	return nil
}

// Terminal returns the latest cached terminal projection and whether a read
// is in flight. The returned Address is empty when hc is unavailable, which
// the server maps to not_ready.
func (a *App) Terminal(runID string) (remote.TerminalText, bool) {
	r, ok := a.runByID(runID)
	if !ok || r.Terminal == "" || (a.hc == nil && a.hcWorker == nil) {
		return remote.TerminalText{}, false
	}
	text := remote.TerminalText{Address: r.Terminal}
	if out := a.outputs[r.Terminal]; out != nil {
		text.Text = truncateUTF8(out.Text, remoteTerminalLimit)
		text.Complete = out.Complete
		if !out.At.IsZero() {
			text.AtMS = out.At.UnixMilli()
		}
	}
	return text, a.reading[r.Terminal]
}

// RequestTerminal schedules a background terminal.read for a subscribed run.
// readLater keeps at most one read in flight per address.
func (a *App) RequestTerminal(runID string) {
	r, ok := a.runByID(runID)
	if !ok || r.Terminal == "" || a.hc == nil {
		return
	}
	a.readLater(r.Terminal, historyLines)
}

// remoteProjectName resolves the display name of a chat's project.
func (a *App) remoteProjectName(projectID string) string {
	if projectID == "" {
		return ""
	}
	if p, ok := a.projectByID(projectID); ok {
		return p.Name
	}
	return ""
}

// remoteChatStatus maps a chat's runs and pending permissions onto the
// mobile status vocabulary.
func remoteChatStatus(c *chatState, runs []Run) (string, bool) {
	needsApproval := false
	for _, item := range c.items {
		if item.Kind == ChatPermission && item.PermissionState == permissionPending {
			needsApproval = true
			break
		}
	}
	anyRun, live, working, blocked := false, false, false, false
	for _, r := range runs {
		if r.ChatID != c.meta.ID {
			continue
		}
		anyRun = true
		if r.State != "live" {
			continue
		}
		live = true
		switch r.Status {
		case "working":
			working = true
		case "blocked":
			blocked = true
		}
	}
	switch {
	case needsApproval || blocked:
		return "blocked", needsApproval
	case working:
		return "running", false
	case live:
		return "idle", false
	case anyRun:
		return "done", false
	default:
		return "idle", false
	}
}

// remoteChatRunIDs lists the runs attached to one chat.
func remoteChatRunIDs(chatID string, runs []Run) []string {
	ids := make([]string, 0, 2)
	seen := make(map[string]bool)
	for _, r := range runs {
		if r.ChatID != chatID || seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		ids = append(ids, r.ID)
	}
	return ids
}

// remoteChatPreview is the last displayable text in a chat, at most
// remotePreviewRunes runes.
func remoteChatPreview(items []ChatItem) string {
	for i := len(items) - 1; i >= 0; i-- {
		text := strings.TrimSpace(items[i].Text)
		if text == "" {
			continue
		}
		if r := []rune(text); len(r) > remotePreviewRunes {
			return string(r[:remotePreviewRunes])
		}
		return text
	}
	return ""
}

// remoteChatItem maps one row, applying the mobile field limits.
func remoteChatItem(item ChatItem) remote.ChatItem {
	return remote.ChatItem{
		ID:              item.ID,
		Kind:            string(item.Kind),
		Text:            truncateUTF8(item.Text, remoteChatTextLimit),
		RunID:           item.RunID,
		ToolName:        item.ToolName,
		ToolDetail:      item.ToolDetail,
		ToolSummary:     truncateUTF8(item.ToolSummary, remoteToolSummaryLimit),
		ToolDone:        item.ToolDone,
		ToolOK:          item.ToolOK,
		ToolUnknown:     item.ToolUnknown,
		PermissionID:    item.PermissionID,
		PermissionState: item.PermissionState,
		PermissionNote:  item.PermissionNote,
		PermissionError: item.PermissionError,
		HasImages:       len(item.Images) > 0,
	}
}

// truncateUTF8 cuts s to at most limit bytes without splitting a rune.
func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
