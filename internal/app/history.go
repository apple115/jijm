package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"jijm/internal/transcript"
)

// ID prefixes for replayed rows. They are stronger than the live ids so a
// history row and a live event can never collide.
const (
	historyUserPrefix      = "hist:user:"
	historyAssistantPrefix = "hist:as:"
	historyToolPrefix      = "hist:tool:"
)

// claudeConfigDir is where Claude Code keeps its projects and session
// files. CLAUDE_CONFIG_DIR wins, matching the CLI.
func claudeConfigDir() string {
	if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// encodeProjectDir is Claude Code's project directory name for a local
// cwd: the path with every "/" replaced by "-", so
// /Users/apple115/Develop/jijm becomes -Users-apple115-Develop-jijm.
func encodeProjectDir(path string) string {
	path = filepath.Clean(path)
	if path == "." || path == "" {
		return ""
	}
	return strings.ReplaceAll(path, "/", "-")
}

// historyItem is one replay request resolved on the UI thread before the
// file read. The fields are plain data; the goroutine never touches App.
type historyItem struct {
	chatID     string
	sessionID  string
	projectID  string
	projectDir string
	generation int
	seq        int
	applied    bool
}

// beginChatHistory decides whether a chat should replay its transcript
// now, and marks the attempt so two selections cannot read twice. It
// returns nil when there is nothing to do: no session, visible items, an
// already attempted chat, a remote project (not supported yet), or a
// project whose document has not arrived.
func (a *App) beginChatHistory(c *chatState) *historyItem {
	if c == nil || c.meta.SessionID == "" || len(c.items) != 0 {
		return nil
	}
	if a.historyTried == nil {
		a.historyTried = make(map[string]bool)
	}
	if a.historyTried[c.meta.ID] {
		return nil
	}

	cwd := a.cwd
	if c.meta.ProjectID != "" {
		p, ok := a.projectByID(c.meta.ProjectID)
		if !ok {
			// The project list may still be loading; a later selection
			// retries because the chat is not marked as attempted.
			return nil
		}
		if p.Machine != "" {
			// Remote transcripts are not reachable from this machine yet.
			return nil
		}
		cwd = p.Path
	}
	if cwd == "" {
		return nil
	}
	config := claudeConfigDir()
	if config == "" {
		return nil
	}

	a.historyTried[c.meta.ID] = true
	return &historyItem{
		chatID:     c.meta.ID,
		sessionID:  c.meta.SessionID,
		projectID:  c.meta.ProjectID,
		projectDir: filepath.Join(config, "projects", encodeProjectDir(cwd)),
		generation: c.generation,
		seq:        c.seq,
	}
}

// replayChatHistory starts the background read for one chat. The file is
// parsed off the UI thread; the result comes back through submit.
func (a *App) replayChatHistory(c *chatState) {
	req := a.beginChatHistory(c)
	if req == nil {
		return
	}
	go func() {
		items, err := loadChatHistory(req.projectDir, req.sessionID)
		a.submit(func() { a.applyChatHistory(req, items, err) })
	}()
}

// loadChatHistory resolves and parses <projects>/<encoded>/<session>.jsonl.
// A file that yields a partial result keeps it: history is better than
// nothing even when a late line failed.
func loadChatHistory(projectDir, sessionID string) ([]ChatItem, error) {
	path, err := transcript.FindSession(projectDir, sessionID)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	items, parseErr := transcript.Parse(f)
	if parseErr != nil && len(items) == 0 {
		return nil, parseErr
	}
	return historyItems(items), nil
}

// applyChatHistory installs a finished replay. Nothing is written if the
// chat left the tab list, was restarted, started a new turn, already has
// visible rows, or now resumes a different session. A missing transcript
// becomes one notice per chat.
func (a *App) applyChatHistory(req *historyItem, items []ChatItem, err error) {
	if req == nil || req.applied {
		return
	}
	c := a.chatByID(req.chatID)
	if c == nil {
		return
	}
	if c.generation != req.generation || c.meta.SessionID != req.sessionID ||
		c.meta.ProjectID != req.projectID || c.seq != req.seq {
		return
	}
	if len(c.items) != 0 || c.sending || c.orchWorking {
		return
	}
	req.applied = true

	if err != nil {
		a.appendNoticeFor(c, "已恢复会话，历史未加载", false)
		a.mirrorActive(c)
		return
	}
	c.items = items
	a.syncChats()
}

// historyItems maps the neutral transcript rows onto the chat. Text blocks
// keep their role, tool calls become activity rows, and a tool result
// completes the oldest call still waiting for one (the transcript item
// does not carry the tool_use id).
func historyItems(items []transcript.Item) []ChatItem {
	out := make([]ChatItem, 0, len(items))
	textSeq := make(map[string]int)
	toolSeq := make(map[string]int)
	var openTools []string

	for _, it := range items {
		switch {
		case it.ToolName != "":
			seq := toolSeq[it.UUID]
			toolSeq[it.UUID]++
			id := fmt.Sprintf("%s%s:%d", historyToolPrefix, it.UUID, seq)
			out = append(out, ChatItem{
				ID:         id,
				Kind:       ChatTool,
				ToolName:   it.ToolName,
				ToolDetail: toolCommand(it.ToolName, []byte(it.ToolInput)),
			})
			openTools = append(openTools, id)
		case it.Text != "" && it.Role == "user":
			seq := textSeq[it.UUID]
			textSeq[it.UUID]++
			out = append(out, ChatItem{
				ID:   fmt.Sprintf("%s%s:%d", historyUserPrefix, it.UUID, seq),
				Kind: ChatUser,
				Text: it.Text,
			})
		case it.Text != "" && it.Role == "assistant":
			seq := textSeq[it.UUID]
			textSeq[it.UUID]++
			out = append(out, ChatItem{
				ID:   fmt.Sprintf("%s%s:%d", historyAssistantPrefix, it.UUID, seq),
				Kind: ChatAssistant,
				Text: it.Text,
			})
		case it.ToolResult != "" || (it.Text == "" && it.ToolName == "" && it.Role != "system"):
			if len(openTools) == 0 {
				continue
			}
			id := openTools[0]
			openTools = openTools[1:]
			for i := range out {
				if out[i].ID != id {
					continue
				}
				out[i].ToolDone = true
				out[i].ToolOK = it.ToolOK
				out[i].ToolSummary = truncate(stripANSI(it.ToolResult), 2000)
				break
			}
		}
	}
	return out
}
