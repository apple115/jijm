package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"

	"jijm/internal/transcript"
)

// ID prefixes for replayed rows. They are stronger than the live ids so a
// history row and a live event can never collide. A chat that already has a
// history row owns its replay and is never replayed over.
const (
	historyRowPrefix       = "hist:"
	historyUserPrefix      = "hist:user:"
	historyAssistantPrefix = "hist:as:"
	historyToolPrefix      = "hist:tool:"
)

// historyTailBytes reads only the newest part of a session, keeping a very
// long transcript cheap in memory and time. The parser discards a partial
// first line left by cutting the file mid-line.
const historyTailBytes = 8 << 20

// historyNotice is the one row a failed replay leaves behind. It is not
// conversation content, so a retryable failure may try again later.
const historyNotice = "已恢复会话，历史未加载"

// errHistoryMissing marks a replay that cannot succeed by retrying: the
// transcript is absent, tail is unavailable, or the session path is invalid.
// Transport, timeout and truncation errors are deliberately not wrapped in
// it, so applyChatHistory can clear historyTried for a later attempt.
var errHistoryMissing = errors.New("transcript not found")

// missingHistory labels err as permanent without losing its message.
func missingHistory(err error) error {
	return fmt.Errorf("%w: %v", errHistoryMissing, err)
}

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

// projectDirMax is the longest sanitized name Claude Code uses as-is. Longer
// names are cut to this many characters and get a hash suffix.
const projectDirMax = 200

// encodeProjectDir is Claude Code's project directory name for a cwd. Every
// UTF-16 code unit outside [A-Za-z0-9] becomes "-", so
// /Users/apple115/Develop/jijm becomes -Users-apple115-Develop-jijm,
// "My Project.v1_中文" becomes My-Project-v1---, and an emoji (a surrogate
// pair in JavaScript) becomes "--". Claude Code 2.1.308 caps the name at 200
// characters and appends "-" plus a base36 hash of the full path; the same
// suffix is needed here or a long project has no transcript directory.
func encodeProjectDir(path string) string {
	path = filepath.Clean(path)
	if path == "." || path == "" {
		return ""
	}
	name := projectDirName(path)
	if len(name) <= projectDirMax {
		return name
	}
	return name[:projectDirMax] + "-" + strconv.FormatInt(projectDirHash(path), 36)
}

// projectDirName replaces every UTF-16 code unit outside [A-Za-z0-9] with
// "-". It works on code units rather than runes because JavaScript does:
// charCodeAt sees an astral character as two surrogate halves, so the 200
// character limit counts them twice and each half becomes its own dash.
func projectDirName(path string) string {
	units := utf16.Encode([]rune(path))
	name := make([]byte, len(units))
	for i, unit := range units {
		switch {
		case unit >= 'a' && unit <= 'z',
			unit >= 'A' && unit <= 'Z',
			unit >= '0' && unit <= '9':
			name[i] = byte(unit)
		default:
			name[i] = '-'
		}
	}
	return string(name)
}

// projectDirHash is the 31-hash Claude Code applies to the path for the
// suffix, over UTF-16 code units as JavaScript's charCodeAt does. Arithmetic
// wraps at 32 bits and the absolute value is formatted, matching
// Math.abs(hash).toString(36).
func projectDirHash(path string) int64 {
	var h int32
	for _, unit := range utf16.Encode([]rune(path)) {
		h = (h << 5) - h + int32(unit)
	}
	if h < 0 {
		return -int64(h)
	}
	return int64(h)
}

// localProjectDir is the projects directory Claude Code made for a local cwd.
// The CLI encodes process.cwd(), which is the physical path, so a project
// reached through a symlink (/tmp points at /private/tmp on macOS) must be
// resolved before encoding. A path that cannot be resolved keeps the form it
// was given.
func localProjectDir(config, cwd string) string {
	physical := cwd
	if resolved, err := filepath.EvalSymlinks(cwd); err == nil {
		physical = resolved
	}
	return filepath.Join(config, "projects", encodeProjectDir(physical))
}

// historyItem is one replay request resolved on the UI thread before the
// file read. The fields are plain data; the goroutine never touches App.
type historyItem struct {
	chatID     string
	sessionID  string
	projectID  string
	projectDir string // local config directory, resolved on the UI thread
	generation int
	seq        int
	// retry is set when the chat already showed the failure notice before
	// this read. A successful retry replaces that notice; a notice that
	// appeared after the request instead means the chat was resolved
	// elsewhere and the late result is dropped.
	retry   bool
	applied bool
}

// beginChatHistory decides whether a chat should replay its transcript
// now, and marks the attempt so two selections cannot read twice. It
// returns nil when there is nothing to do: no session, already replayed
// history, an already attempted chat, or a project whose document has not
// arrived (the chat is remembered so its arrival retries). A notice-only
// chat and one whose project was missing may replay even with live rows.
func (a *App) beginChatHistory(c *chatState) *historyItem {
	if c == nil || c.meta.SessionID == "" || !historyEligible(c) {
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
			// The project list may still be loading. Remember that this chat
			// still wants its replay so the arrival of the list retries it,
			// even if the person has typed meanwhile. It is not marked as
			// tried, so the retry is not blocked.
			c.historyPending = true
			return nil
		}
		project = &p
	}
	// The transcript is always local, in the directory Claude Code named
	// after the very cwd the sidecar runs in.
	cwd := chatSidecarCwd(a.cwd, project, a.localDeviceID())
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

// replayChatHistory starts the background read for one chat. An open local
// document service is authoritative for conversation content; the Claude
// transcript is only read when no local document is open (tests and the
// pre-migration path).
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

// loadHistoryItem reads one chat's transcript from this machine. The
// orchestrator sidecar always runs here, so the transcript is local no
// matter which machine owns the project.
func loadHistoryItem(req *historyItem) ([]ChatItem, error) {
	return loadChatHistory(req.projectDir, req.sessionID)
}

// loadChatHistory resolves and parses <projects>/<encoded>/<session>.jsonl.
// It reads only the file's newest part, so a very long session costs bounded
// memory and time. A file that yields a partial result keeps it: history is
// better than nothing even when a late line failed.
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

// readLocalTail returns at most limit bytes from the end of f. When the file
// is longer, the cut may run through a line; that incomplete first line is
// dropped so the result starts on a record boundary. A single line longer
// than the window has no complete record and yields nothing.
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
	// A cut exactly on a newline leaves the first line complete.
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

// applyChatHistory installs a finished replay. Nothing is written if the
// chat left the tab list, was restarted, now resumes a different session or
// project, or already has replayed rows or the failure notice.
//
// A replay whose read started before the person typed must not be lost: the
// chat has no history rows yet, so the replayed rows are merged in front of
// the live rows that appeared since the request (deduplicating a row the
// transcript and the live chat both show). That is why c.seq is not a
// guard here; the generation, session and project guards still are.
//
// A permanent failure (the transcript or tail is missing) leaves the chat
// marked as tried and shows one notice. A transport, timeout or truncation
// failure clears historyTried so a later selection or reconnect can retry;
// its notice is ignored by historyReplayable, so it does not block that try.
func (a *App) applyChatHistory(req *historyItem, items []ChatItem, err error) {
	if req == nil || req.applied {
		return
	}
	if err != nil && !errors.Is(err, errHistoryMissing) {
		// historyTried also marks the in-flight read. The read is finished
		// here, so clearing it cannot start a second concurrent load.
		delete(a.historyTried, req.chatID)
	}
	c := a.chatByID(req.chatID)
	if c == nil {
		return
	}
	if c.generation != req.generation || c.meta.SessionID != req.sessionID ||
		c.meta.ProjectID != req.projectID {
		// The read belongs to a state the chat has left. It is finished, so
		// clearing the attempt mark lets the new state replay later.
		delete(a.historyTried, req.chatID)
		return
	}
	if hasHistoryRows(c) || (hasHistoryNotice(c) && !req.retry) {
		// A replay already owns this chat; a second one would duplicate rows
		// or stack notices. A notice present before the request is the one
		// this retry replaces.
		c.historyPending = false
		return
	}
	req.applied = true

	if err != nil {
		if errors.Is(err, errHistoryMissing) {
			// A permanent failure has nothing left to retry.
			c.historyPending = false
		}
		a.appendHistoryNotice(c)
		a.mirrorActive(c)
		return
	}
	c.historyPending = false
	a.deriveHistoryTitle(c, items)
	// A successful replay supersedes the failure notice from an earlier
	// attempt; it must not survive after the rows it said were missing.
	origin := a.chatFileOriginFor(c)
	for i := range items {
		items[i].FileOrigin = origin
	}
	c.items = mergeHistoryRows(items, withoutHistoryNotice(c.items))
	c.touchItems()
	a.syncChats()
	// A replay replaces a chat's rows; drop row states it no longer owns.
	a.pruneChatRowState()
}

// mergeHistoryRows puts replayed rows in front of the live rows created
// after the request. A replayed row that a live row already shows is
// replaced by that live row in the replayed position: its id, images and
// undelivered mark stay, and the transcript copy is not drawn twice.
func mergeHistoryRows(replayed, live []ChatItem) []ChatItem {
	used := make([]bool, len(live))
	merged := make([]ChatItem, 0, len(replayed)+len(live))
	for _, it := range replayed {
		if at := matchingLiveRow(live, used, it); at >= 0 {
			used[at] = true
			merged = append(merged, live[at])
			continue
		}
		merged = append(merged, it)
	}
	for i, it := range live {
		if !used[i] {
			merged = append(merged, it)
		}
	}
	return merged
}

// matchingLiveRow finds the first unused live row that already shows want.
func matchingLiveRow(live []ChatItem, used []bool, want ChatItem) int {
	for i, it := range live {
		if !used[i] && sameHistoryRow(it, want) {
			return i
		}
	}
	return -1
}

// sameHistoryRow reports whether a live row already shows a replayed row.
// Messages compare by kind and text; a tool row also compares what it
// displays, because every tool row has an empty text and would otherwise
// match any other call.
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

// deriveHistoryTitle names a chat that is still "chat N" after its first
// user message. A title the person chose, or one already derived from a live
// message, is left alone.
func (a *App) deriveHistoryTitle(c *chatState, replayed []ChatItem) {
	if c == nil || !isDefaultChatTitle(c.meta.Title) {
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

// historyEligible reports whether a chat may start a replay. A chat with no
// conversation rows always may. A chat whose replay was skipped because its
// project had not arrived may too, even if the person typed meanwhile: the
// merge in applyChatHistory keeps those live rows after the replayed ones.
func historyEligible(c *chatState) bool {
	if historyReplayable(c) {
		return true
	}
	if hasHistoryRows(c) {
		return false
	}
	// A pending replay (its project had not arrived) and a retry after a
	// transient failure may both find live rows now; the merge keeps them.
	return c.historyPending || hasHistoryNotice(c)
}

// historyReplayable reports whether a chat still has no conversation rows.
// The notice left by a failed replay does not count, so a transient failure
// can be retried when the chat is selected again or hc reconnects. Run cards
// do not count either: syncChats adds them from the live run list, and a
// replay replaces c.items before syncChats puts them back. Any other row
// means the person or a live sidecar already owns the chat.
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

// hasHistoryRows reports whether a replay is already installed, whether it
// came from a transcript (hist:) or from a chat document (doc:). Both prefixes
// are unique to replay rows, so live rows and run cards never count.
func hasHistoryRows(c *chatState) bool {
	if c == nil {
		return false
	}
	for _, it := range c.items {
		if strings.HasPrefix(it.ID, historyRowPrefix) || strings.HasPrefix(it.ID, docRowPrefix) {
			return true
		}
	}
	return false
}

// hasHistoryNotice reports whether a previous replay already failed for this
// chat. One notice is all it leaves, and it stays until a successful replay
// replaces the rows.
func hasHistoryNotice(c *chatState) bool {
	if c == nil {
		return false
	}
	for _, it := range c.items {
		if it.Kind == ChatNotice && it.Text == historyNotice {
			return true
		}
	}
	return false
}

// withoutHistoryNotice drops the failure notice a successful replay makes
// obsolete, keeping every other live row.
func withoutHistoryNotice(items []ChatItem) []ChatItem {
	kept := items[:0]
	for _, it := range items {
		if it.Kind == ChatNotice && it.Text == historyNotice {
			continue
		}
		kept = append(kept, it)
	}
	return kept
}

// appendHistoryNotice adds the failure notice unless the same one is already
// present, so retries do not stack identical rows.
func (a *App) appendHistoryNotice(c *chatState) {
	for _, it := range c.items {
		if it.Kind == ChatNotice && it.Text == historyNotice {
			return
		}
	}
	a.appendNoticeFor(c, historyNotice, false)
}

// historyItems maps the neutral transcript rows onto the chat. Text blocks
// keep their role, tool calls become activity rows, and a tool result
// completes the call named by its tool_use id. Results without an id fall
// back to the oldest call still waiting for one.
func historyItems(items []transcript.Item) []ChatItem {
	out := make([]ChatItem, 0, len(items))
	textSeq := make(map[string]int)
	toolSeq := make(map[string]int)
	// openTools holds the out indexes of calls awaiting a result, oldest
	// first. openToolAt pairs a tool_use id with its row so parallel calls
	// whose results arrive out of order land on the right row; openToolID is
	// the reverse lookup used to forget the id once a result claims it.
	var openTools []int
	openToolAt := make(map[string]int)
	openToolID := make(map[int]string)
	// lastUser is the bubble the current message's blocks may extend. It
	// lets a message's images and text share one bubble instead of one
	// bubble per content block.
	lastUser := -1
	lastUserUUID := ""

	for _, it := range items {
		switch {
		case it.ToolName != "":
			lastUser = -1
			seq := toolSeq[it.UUID]
			toolSeq[it.UUID]++
			id := fmt.Sprintf("%s%s:%d", historyToolPrefix, it.UUID, seq)
			out = append(out, ChatItem{
				ID:          id,
				Kind:        ChatTool,
				ToolName:    it.ToolName,
				ToolDetail:  toolCommand(it.ToolName, []byte(it.ToolInput)),
				Files:       chatToolFiles(it.ToolName, []byte(it.ToolInput)),
				ToolUnknown: true, // until a result says otherwise
				Time:        it.Time,
			})
			row := len(out) - 1
			openTools = append(openTools, row)
			if it.ToolID != "" {
				openToolAt[it.ToolID] = row
				openToolID[row] = it.ToolID
			}
		case it.Images > 0 && it.Role == "user":
			// The transcript keeps only that a picture existed; draw the
			// placeholder instead of loading its base64 into memory.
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
		case it.Text != "" && it.Role == "user":
			// Text arriving after its message's images fills the image
			// bubble rather than opening a second one.
			if lastUser >= 0 && lastUserUUID == it.UUID && out[lastUser].Text == "" {
				textSeq[it.UUID]++ // keep a later block's id distinct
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
		case it.ToolResult != "" || (it.Text == "" && it.ToolName == "" && it.Images == 0 && it.Role != "system"):
			lastUser = -1
			row := -1
			if it.ToolID != "" {
				// Pair by id so parallel calls do not steal each other's
				// results. An unknown id stays unmatched rather than
				// completing some unrelated open call.
				if at, ok := openToolAt[it.ToolID]; ok {
					row = at
				}
			} else if len(openTools) > 0 {
				row = openTools[0]
			}
			if row < 0 {
				continue
			}
			openTools = dropOpenTool(openTools, row)
			if id, ok := openToolID[row]; ok {
				delete(openToolID, row)
				delete(openToolAt, id)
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

// dropOpenTool removes row from the queue of calls awaiting a result,
// keeping the remaining order.
func dropOpenTool(queue []int, row int) []int {
	for i, q := range queue {
		if q == row {
			return append(queue[:i], queue[i+1:]...)
		}
	}
	return queue
}
