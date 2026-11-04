package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jijm/internal/hc"
	"jijm/internal/transcript"
)

// ID prefixes for replayed rows. They are stronger than the live ids so a
// history row and a live event can never collide.
const (
	historyUserPrefix      = "hist:user:"
	historyAssistantPrefix = "hist:as:"
	historyToolPrefix      = "hist:tool:"
)

// Remote replay reads the transcript on the machine that owns the project.
// hc does not expand ~, so the config directory is asked for over the shell.
const (
	remoteConfigLine  = `printf %s "${CLAUDE_CONFIG_DIR:-$HOME/.claude}"`
	remoteHomeTimeout = 10 * time.Second
	remoteReadTimeout = 30 * time.Second
	// remoteTailBytes reads only the newest part of a session. It stays within
	// hc's 8 MB machine.exec stdout cap; the parser discards a partial first
	// line left by cutting the file mid-line.
	remoteTailBytes = 8 << 20
)

// remoteHistorySlots bounds concurrent remote transcript reads. A project
// list restored with many chats must not issue a burst of machine.exec calls;
// one slot serializes them without blocking the UI thread.
var remoteHistorySlots = make(chan struct{}, 1)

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
	chatID      string
	sessionID   string
	projectID   string
	projectDir  string // local config directory, resolved on the UI thread
	machine     string // empty means this machine
	projectPath string // remote project cwd; the transcript dir is encoded from it
	generation  int
	seq         int
	applied     bool
}

// beginChatHistory decides whether a chat should replay its transcript
// now, and marks the attempt so two selections cannot read twice. It
// returns nil when there is nothing to do: no session, visible items, an
// already attempted chat, or a project whose document has not arrived.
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

	req := &historyItem{
		chatID:     c.meta.ID,
		sessionID:  c.meta.SessionID,
		projectID:  c.meta.ProjectID,
		generation: c.generation,
		seq:        c.seq,
	}
	cwd := a.cwd
	if c.meta.ProjectID != "" {
		p, ok := a.projectByID(c.meta.ProjectID)
		if !ok {
			// The project list may still be loading; a later selection
			// retries because the chat is not marked as attempted.
			return nil
		}
		cwd = p.Path
		req.machine = strings.TrimSpace(p.Machine)
		req.projectPath = p.Path
	}
	if cwd == "" {
		return nil
	}
	if req.machine == "" {
		config := claudeConfigDir()
		if config == "" {
			return nil
		}
		req.projectDir = filepath.Join(config, "projects", encodeProjectDir(cwd))
	}

	a.historyTried[c.meta.ID] = true
	return req
}

// replayChatHistory starts the background read for one chat. Local files and
// remote machine.exec calls run off the UI thread; the result comes back
// through submit.
func (a *App) replayChatHistory(c *chatState) {
	req := a.beginChatHistory(c)
	if req == nil {
		return
	}
	ctx := a.runCtx
	if ctx == nil {
		ctx = context.Background()
	}
	var exec execCaller
	if a.hc != nil {
		exec = a.hc
	}
	go func() {
		items, err := loadHistoryItem(ctx, exec, req)
		a.submit(func() { a.applyChatHistory(req, items, err) })
	}()
}

// loadHistoryItem reads one chat's transcript from this machine or from the
// project's machine. Remote loads share one slot so a restored list cannot
// flood hc with concurrent RPCs.
func loadHistoryItem(ctx context.Context, exec execCaller, req *historyItem) ([]ChatItem, error) {
	if req.machine == "" {
		return loadChatHistory(req.projectDir, req.sessionID)
	}
	return withRemoteSlot(ctx, func() ([]ChatItem, error) {
		return loadRemoteChatHistory(ctx, exec, req.machine, req.projectPath, req.sessionID)
	})
}

// withRemoteSlot runs load while holding the single remote-history slot.
func withRemoteSlot(ctx context.Context, load func() ([]ChatItem, error)) ([]ChatItem, error) {
	select {
	case remoteHistorySlots <- struct{}{}:
		defer func() { <-remoteHistorySlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return load()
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

// loadRemoteChatHistory reads a session from the machine that owns the
// project. hc's file.read is not used: it starts at line 1, caps a read at
// 8 MB (and rejects a single line over 8 MB), and reports no truncation flag
// through this client. A long session would therefore replay only its oldest
// part. machine.exec with tail -c returns the newest bytes instead.
func loadRemoteChatHistory(ctx context.Context, exec execCaller, machine, projectPath, sessionID string) ([]ChatItem, error) {
	if exec == nil {
		return nil, errors.New("transcript: hc is not connected")
	}
	config, err := remoteClaudeConfigDir(ctx, exec, machine)
	if err != nil {
		return nil, err
	}
	path, err := remoteSessionPath(config, projectPath, sessionID)
	if err != nil {
		return nil, err
	}
	text, err := readRemoteTail(ctx, exec, machine, path)
	if err != nil {
		return nil, err
	}
	items, parseErr := transcript.Parse(strings.NewReader(text))
	if parseErr != nil && len(items) == 0 {
		return nil, parseErr
	}
	return historyItems(items), nil
}

// remoteClaudeConfigDir asks the remote shell for Claude Code's config
// directory. CLAUDE_CONFIG_DIR may be set there; otherwise $HOME/.claude is
// the CLI's default. The answer must be an absolute path; it is never
// guessed from this machine's home.
func remoteClaudeConfigDir(ctx context.Context, exec execCaller, machine string) (string, error) {
	result, err := exec.Exec(ctx, hc.ExecSpec{
		On:      machine,
		Line:    remoteConfigLine,
		Timeout: remoteHomeTimeout,
	})
	if err != nil {
		return "", fmt.Errorf("remote claude dir: %w", err)
	}
	dir, err := homeFromExec(result, nil)
	if err != nil {
		return "", fmt.Errorf("remote claude dir: %w", err)
	}
	return dir, nil
}

// remoteSessionPath mirrors transcript.FindSession without a local stat:
// <config>/projects/<path with / replaced by ->/<session>.jsonl.
func remoteSessionPath(config, projectPath, sessionID string) (string, error) {
	if sessionID == "" {
		return "", errors.New("transcript: empty session ID")
	}
	name := sessionID
	if !strings.HasSuffix(name, ".jsonl") {
		name += ".jsonl"
	}
	if filepath.Base(name) != name || name == "." || name == ".." {
		return "", fmt.Errorf("transcript: session ID %q is not a base name", sessionID)
	}
	if !filepath.IsAbs(projectPath) {
		return "", fmt.Errorf("transcript: project path %q is not absolute", projectPath)
	}
	encoded := encodeProjectDir(projectPath)
	if encoded == "" {
		return "", fmt.Errorf("transcript: project path %q has no directory name", projectPath)
	}
	return filepath.Join(config, "projects", encoded, name), nil
}

// readRemoteTail runs tail -c on the project's machine. Argv is used, not a
// shell line, so the path needs no quoting. A nonzero exit and a timeout are
// read failures; hc's first-8-MB stdout cap matches remoteTailBytes.
func readRemoteTail(ctx context.Context, exec execCaller, machine, path string) (string, error) {
	result, err := exec.Exec(ctx, hc.ExecSpec{
		On:      machine,
		Argv:    []string{"tail", "-c", strconv.Itoa(remoteTailBytes), path},
		Timeout: remoteReadTimeout,
	})
	if err != nil {
		return "", fmt.Errorf("read transcript: %w", err)
	}
	if result.TimedOut {
		return "", errors.New("read transcript: timed out")
	}
	if result.Code == nil {
		return "", errors.New("read transcript: ended without an exit code")
	}
	if *result.Code != 0 {
		if msg := strings.TrimSpace(result.Stderr); msg != "" {
			return "", fmt.Errorf("read transcript: %s", msg)
		}
		return "", fmt.Errorf("read transcript exited %d", *result.Code)
	}
	return result.Stdout, nil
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
