package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"jijm/internal/chatengine"
	"jijm/internal/core"
	"jijm/internal/transcript"
)

const (
	historyRowPrefix       = "hist:"
	historyUserPrefix      = "hist:user:"
	historyAssistantPrefix = "hist:as:"
	historyToolPrefix      = "hist:tool:"
)

const historyTailBytes = 8 << 20

const historyNotice = "已恢复会话，历史未加载"

const notSyncedNotice = "尚未同步到本机：连接绑定的 host 后将自动同步"

var errChatNotSyncedLocally = errors.New("chat document not synced to this machine")

var errHistoryMissing = errors.New("transcript not found")

func missingHistory(err error) error {
	return fmt.Errorf("%w: %v", errHistoryMissing, err)
}

var (
	claudeConfigDir  = transcript.ClaudeConfigDir
	encodeProjectDir = transcript.EncodeProjectDir
	localProjectDir  = transcript.ClaudeProjectDir
)

type historyItem struct {
	chatID     string
	sessionID  string
	projectID  string
	projectDir string
	generation int
	seq        int

	retry   bool
	applied bool
}

func (a *App) beginChatHistory(c *chatState) *historyItem {
	if c == nil || c.meta.SessionID == "" || !historyEligible(c) {
		return nil
	}

	if chatEngineID(c.meta) != chatengine.Claude {
		return nil
	}
	if a.historyTried == nil {
		a.historyTried = make(map[string]bool)
	}
	if a.historyTried[c.meta.ID] {
		return nil
	}

	req := &historyItem{
		chatID:     c.meta.ID,
		sessionID:  c.meta.SessionID,
		projectID:  c.meta.ProjectID,
		generation: c.generation,
		seq:        c.seq,
		retry:      hasHistoryNotice(c),
	}
	var project *Project
	if c.meta.ProjectID != "" {
		p, ok := a.projectByID(c.meta.ProjectID)
		if !ok {

			c.historyPending = true
			return nil
		}
		project = &p
	}

	cwd := chatSidecarCwd(a.cwd, project, a.localDeviceID())
	if project != nil && cwd == project.Path {
		if ws := chatWorkspaceCwdFor(*project, c.meta); ws != "" {
			cwd = ws
		}
	}
	if cwd == "" {
		return nil
	}
	config := claudeConfigDir()
	if config == "" {
		return nil
	}
	req.projectDir = localProjectDir(config, cwd)

	a.historyTried[c.meta.ID] = true
	return req
}

func (a *App) replayChatHistory(c *chatState) {
	if a.localDocs != nil {
		a.replayChatDocHistory(c)
		return
	}
	req := a.beginChatHistory(c)
	if req == nil {
		return
	}
	go func() {
		items, err := loadHistoryItem(req)
		a.submit(func() { a.applyChatHistory(req, items, err) })
	}()
}

func loadHistoryItem(req *historyItem) ([]ChatItem, error) {
	return loadChatHistory(req.projectDir, req.sessionID)
}

func loadChatHistory(projectDir, sessionID string) ([]ChatItem, error) {
	path, err := transcript.FindSession(projectDir, sessionID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, missingHistory(err)
		}
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, missingHistory(err)
		}
		return nil, err
	}
	defer f.Close()

	tail, err := readLocalTail(f, historyTailBytes)
	if err != nil {
		return nil, err
	}
	items, parseErr := transcript.Parse(bytes.NewReader(tail))
	if parseErr != nil && len(items) == 0 {
		return nil, parseErr
	}
	return historyItems(items), nil
}

func readLocalTail(f *os.File, limit int64) ([]byte, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	start := size - limit
	if start < 0 {
		start = 0
	}
	buf := make([]byte, size-start)
	n, err := f.ReadAt(buf, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	buf = buf[:n]
	if start == 0 {
		return buf, nil
	}

	var prev [1]byte
	n, err = f.ReadAt(prev[:], start-1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if n == 1 && prev[0] == '\n' {
		return buf, nil
	}
	if i := bytes.IndexByte(buf, '\n'); i >= 0 {
		return buf[i+1:], nil
	}
	return nil, nil
}

func (a *App) applyChatHistory(req *historyItem, items []ChatItem, err error) {
	if req == nil || req.applied {
		return
	}
	if err != nil && !errors.Is(err, errHistoryMissing) {

		delete(a.historyTried, req.chatID)
	}
	c := a.chatByID(req.chatID)
	if c == nil {
		return
	}
	if c.generation != req.generation || c.meta.SessionID != req.sessionID ||
		c.meta.ProjectID != req.projectID {

		delete(a.historyTried, req.chatID)
		return
	}
	if hasHistoryRows(c) || (hasHistoryNotice(c) && !req.retry) {

		c.historyPending = false
		return
	}
	req.applied = true

	if err != nil {
		if errors.Is(err, errHistoryMissing) {

			c.historyPending = false
		}
		if errors.Is(err, errChatNotSyncedLocally) {
			a.appendNotSyncedNotice(c)
		} else {
			a.appendHistoryNotice(c)
		}
		a.mirrorActive(c)
		return
	}
	c.historyPending = false
	a.deriveHistoryTitle(c, items)

	origin := a.chatFileOriginFor(c)
	for i := range items {
		items[i].FileOrigin = origin
	}
	prevLen := len(c.items)
	c.items = mergeHistoryRows(items, withoutHistoryNotice(c.items))
	if len(c.items) < prevLen {
		first, last := chatItemBounds(c.items)
		logChatDiagWarn("chat.history_merge_shrink", map[string]any{
			"chat_id":      req.chatID,
			"prev_len":     prevLen,
			"replay_len":   len(items),
			"next_len":     len(c.items),
			"loaded_start": c.docLoadedStart,
			"doc_total":    c.docTotal,
			"next_first":   first,
			"next_last":    last,
		})
	}
	c.touchItems()
	a.syncChats()

	a.pruneChatRowState()
	if c.meta.ID != a.activeChatID {
		a.evictInactiveChatItems()
	}
}

func mergeHistoryRows(replayed, live []ChatItem) []ChatItem {
	used := make([]bool, len(live))
	merged := make([]ChatItem, 0, len(replayed)+len(live))
	for _, it := range replayed {
		if at := matchingLiveRow(live, used, it); at >= 0 {
			used[at] = true
			merged = append(merged, mergeLiveRow(it, live[at]))
			continue
		}
		merged = append(merged, it)
	}
	for i, it := range live {
		if !used[i] {
			merged = core.InsertTurnOrderedItem(merged, it)
		}
	}
	return merged
}

func matchingLiveRow(live []ChatItem, used []bool, want ChatItem) int {
	if want.DocID != "" {
		for i, it := range live {
			if !used[i] && it.DocID == want.DocID {
				return i
			}
		}
	}
	for i, it := range live {
		if !used[i] && sameHistoryRow(it, want) {
			return i
		}
	}
	return -1
}

func sameHistoryRow(a, b ChatItem) bool {
	if a.Kind != b.Kind || a.Text != b.Text {
		return false
	}
	switch a.Kind {
	case ChatTool:
		return a.ToolName == b.ToolName && a.ToolDetail == b.ToolDetail
	case ChatUser:
		return len(a.Images) == len(b.Images)
	}
	return true
}

func (a *App) deriveHistoryTitle(c *chatState, replayed []ChatItem) {
	if c == nil || c.meta.TitleLocked || !isDefaultChatTitle(c.meta.Title) {
		return
	}
	for _, it := range replayed {
		if it.Kind != ChatUser || strings.TrimSpace(it.Text) == "" {
			continue
		}
		title := shortChatTitle(it.Text)
		if title == "" {
			return
		}
		c.meta.Title = title
		a.saveChats()
		return
	}
}

func historyEligible(c *chatState) bool {
	if historyReplayable(c) {
		return true
	}
	if hasHistoryRows(c) {
		return false
	}

	return c.historyPending || hasHistoryNotice(c)
}

func historyReplayable(c *chatState) bool {
	if c == nil {
		return false
	}
	for _, it := range c.items {
		if it.Kind == ChatRun {
			continue
		}
		if it.Kind != ChatNotice || it.Text != historyNotice {
			return false
		}
	}
	return true
}

func hasHistoryRows(c *chatState) bool {
	if c == nil {
		return false
	}
	for _, it := range c.items {
		if strings.HasPrefix(it.ID, historyRowPrefix) || strings.HasPrefix(it.ID, docRowPrefix) || strings.HasPrefix(it.ID, remoteRowPrefix) {
			return true
		}
	}
	return false
}

func isHistoryNoticeText(text string) bool {
	return text == historyNotice || text == notSyncedNotice
}

func hasHistoryNotice(c *chatState) bool {
	if c == nil {
		return false
	}
	for _, it := range c.items {
		if it.Kind == ChatNotice && isHistoryNoticeText(it.Text) {
			return true
		}
	}
	return false
}

func withoutHistoryNotice(items []ChatItem) []ChatItem {
	kept := items[:0]
	for _, it := range items {
		if it.Kind == ChatNotice && isHistoryNoticeText(it.Text) {
			continue
		}
		kept = append(kept, it)
	}
	return kept
}

func (a *App) appendHistoryNotice(c *chatState) {
	for _, it := range c.items {
		if it.Kind == ChatNotice && it.Text == historyNotice {
			return
		}
	}
	a.appendNoticeFor(c, historyNotice, false)
}

func (a *App) appendNotSyncedNotice(c *chatState) {
	for _, it := range c.items {
		if it.Kind == ChatNotice && it.Text == notSyncedNotice {
			return
		}
	}
	a.appendNoticeFor(c, notSyncedNotice, false)
}

func historyItems(items []transcript.Item) []ChatItem {
	out := make([]ChatItem, 0, len(items))
	textSeq := make(map[string]int)
	toolSeq := make(map[string]int)
	openTools := transcript.NewToolPairer[int](true)

	lastUser := -1
	lastUserUUID := ""

	for _, it := range items {
		switch {
		case it.ToolName != "":
			lastUser = -1
			seq := toolSeq[it.UUID]
			toolSeq[it.UUID]++
			id := fmt.Sprintf("%s%s:%d", historyToolPrefix, it.UUID, seq)
			var input json.RawMessage
			if raw := strings.TrimSpace(it.ToolInput); raw != "" && raw != "null" && json.Valid([]byte(raw)) {
				input = json.RawMessage(raw)
			}
			out = append(out, ChatItem{
				ID:          id,
				Kind:        ChatTool,
				ToolName:    it.ToolName,
				ToolDetail:  toolCommand(it.ToolName, []byte(it.ToolInput)),
				ToolInput:   input,
				Files:       chatToolFiles(it.ToolName, []byte(it.ToolInput)),
				ToolUnknown: true,
				Time:        it.Time,
			})
			openTools.Open(it.ToolID, len(out)-1)
		case it.Images > 0 && it.Role == "user":

			images := make([]ChatImage, it.Images)
			for i := range images {
				images[i] = ChatImage{Name: "image", Placeholder: true}
			}
			if lastUser >= 0 && lastUserUUID == it.UUID {
				out[lastUser].Images = append(out[lastUser].Images, images...)
				continue
			}
			seq := textSeq[it.UUID]
			textSeq[it.UUID]++
			out = append(out, ChatItem{
				ID:     fmt.Sprintf("%s%s:%d", historyUserPrefix, it.UUID, seq),
				Kind:   ChatUser,
				Images: images,
				Time:   it.Time,
			})
			lastUser, lastUserUUID = len(out)-1, it.UUID
		case it.Text != "" && it.CompactSummary:
			lastUser = -1
			seq := textSeq[it.UUID]
			textSeq[it.UUID]++
			out = append(out, ChatItem{
				ID:   fmt.Sprintf("%s%s:%d", historyAssistantPrefix, it.UUID, seq),
				Kind: ChatAssistant,
				Text: it.Text,
				Time: it.Time,
			})
		case it.Text != "" && it.Role == "user":

			if lastUser >= 0 && lastUserUUID == it.UUID && out[lastUser].Text == "" {
				textSeq[it.UUID]++
				out[lastUser].Text = it.Text
				continue
			}
			seq := textSeq[it.UUID]
			textSeq[it.UUID]++
			out = append(out, ChatItem{
				ID:   fmt.Sprintf("%s%s:%d", historyUserPrefix, it.UUID, seq),
				Kind: ChatUser,
				Text: it.Text,
				Time: it.Time,
			})
			lastUser, lastUserUUID = len(out)-1, it.UUID
		case it.Text != "" && it.Role == "assistant":
			lastUser = -1
			seq := textSeq[it.UUID]
			textSeq[it.UUID]++
			out = append(out, ChatItem{
				ID:    fmt.Sprintf("%s%s:%d", historyAssistantPrefix, it.UUID, seq),
				Kind:  ChatAssistant,
				Text:  it.Text,
				Files: chatTextFiles(it.Text),
				Time:  it.Time,
			})
		case it.IsToolResult():
			lastUser = -1
			row, ok := openTools.Resolve(it.ToolID)
			if !ok {
				continue
			}
			out[row].ToolDone = true
			out[row].ToolOK = it.ToolOK
			out[row].ToolUnknown = false
			out[row].ToolEnd = it.Time
			out[row].ToolSummary = truncate(stripANSI(it.ToolResult), 2000)
			content, _ := json.Marshal(it.ToolResult)
			updateChatToolFiles(&out[row], content, nil)
		}
	}
	return out
}
