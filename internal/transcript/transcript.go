// Package transcript reads Claude Code session JSONL files and turns them into
// neutral items that any chat UI can replay.
//
// The parser is deliberately tolerant: unknown line and block types are
// ignored, malformed JSON lines are skipped, and only an I/O failure aborts a
// parse. It has no dependency on the UI or on package hc.
package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	moegojson "github.com/MoeForge/moego/json"
)

// maxLineBytes is the largest JSONL line the parser accepts, excluding the
// trailing newline. Tool results can be large (file contents, command
// output), so a small fixed limit would drop real entries; lines beyond this
// are skipped and parsing continues with the next line.
const maxLineBytes = 16 << 20

// Item is one replayable transcript entry. A single JSONL line may produce
// several items, one per content block, in file order. Items from the same
// line share UUID and Time.
type Item struct {
	UUID string
	// Role is "user", "assistant", or "system".
	Role string
	// Text is plain message text.
	Text string
	// ToolName and ToolInput describe one tool call; ToolInput is the raw JSON
	// object as recorded in the session file. ToolID is the call's tool_use id
	// for calls and the matching tool_use_id for results, so a replayer can
	// pair parallel calls with out-of-order results. It is empty when the
	// session line omitted the id.
	ToolName  string
	ToolInput string
	ToolID    string
	// ToolResult is the text output of a tool call. ToolOK is meaningful only
	// for tool results: it is false when the tool reported an error.
	ToolResult string
	ToolOK     bool
	// Images counts image blocks. The base64 data is never loaded; a replayer
	// draws a placeholder instead.
	Images         int
	CompactSummary bool
	Time           time.Time
}

// rawLine is the subset of a session line this package understands.
type rawLine struct {
	Type      string          `json:"type"`
	UUID      string          `json:"uuid"`
	Timestamp string          `json:"timestamp"`
	Message   *rawMessage     `json:"message"`
	Content   json.RawMessage `json:"content"`
	// IsSidechain marks messages a subagent produced. They belong to the
	// subagent's own conversation, so replaying them would splice unrelated
	// turns into the main chat.
	IsSidechain      bool `json:"isSidechain"`
	IsCompactSummary bool `json:"isCompactSummary"`
}

type rawMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type rawBlock struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input"`
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"is_error"`
	// ID identifies a tool_use block; ToolUseID on a tool_result block names
	// the call it answers.
	ID        string `json:"id"`
	ToolUseID string `json:"tool_use_id"`
}

// Parse reads a Claude Code session in JSONL form and returns its items in
// file order. Lines that are not valid JSON, lines or blocks of unknown
// types, and lines longer than maxLineBytes are skipped. An overlong line is
// discarded through its terminating newline without affecting later lines.
// A nil error with an empty slice means the input held no replayable entries;
// only an I/O error is returned as err.
func Parse(r io.Reader) ([]Item, error) {
	items := []Item{}
	br := bufio.NewReaderSize(r, 64*1024)
	skipped := 0 // overlong lines discarded; kept for diagnostics
	for {
		line, tooLong, err := readLine(br)
		if tooLong {
			skipped++
		} else if len(line) > 0 {
			items = append(items, ParseLine(line)...)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			// Return what was parsed so far together with the failure.
			return items, err
		}
	}
	return items, nil
}

// ParseLine parses one JSONL line, with or without its trailing newline, and
// returns the replayable items it holds. Blank lines, malformed JSON and
// lines of unknown types return nil. Parse uses it for every line, so a
// caller that streams a file itself sees exactly the rows Parse would.
func ParseLine(line []byte) []Item {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return nil
	}
	var l rawLine
	if moegojson.UnmarshalNoCopy(line, &l) != nil {
		return nil
	}
	return l.items()
}

// readLine reads one newline-terminated line, accumulating fragments because
// bufio.Reader.ReadSlice cannot return lines larger than its buffer. A line
// whose content exceeds maxLineBytes is reported as tooLong after the rest of
// it has been consumed, so the caller can continue with the next line. The
// returned line includes the trailing newline when one was present, and the
// final unterminated line is returned without error before the next call
// reports io.EOF.
func readLine(br *bufio.Reader) (line []byte, tooLong bool, err error) {
	var buf []byte
	for {
		frag, rerr := br.ReadSlice('\n')
		if buf != nil || rerr == bufio.ErrBufferFull {
			buf = append(buf, frag...)
		} else {
			buf = frag
		}
		switch rerr {
		case nil:
			if len(buf)-1 > maxLineBytes {
				return nil, true, nil
			}
			return buf, false, nil
		case bufio.ErrBufferFull:
			// No newline in the buffer yet. Once the limit is exceeded the
			// remainder of this line is discarded.
			if len(buf) > maxLineBytes {
				return discardLine(br)
			}
		case io.EOF:
			if len(buf) == 0 {
				return nil, false, io.EOF
			}
			if len(buf) > maxLineBytes {
				return nil, true, nil
			}
			return buf, false, nil
		default:
			return nil, false, rerr
		}
	}
}

// discardLine consumes input through the next newline or EOF, reporting the
// line as tooLong. An I/O error during the discard is still returned so Parse
// can distinguish a truncated stream from a merely oversized line.
func discardLine(br *bufio.Reader) (line []byte, tooLong bool, err error) {
	for {
		_, rerr := br.ReadSlice('\n')
		switch rerr {
		case nil, io.EOF:
			return nil, true, nil
		case bufio.ErrBufferFull:
			continue
		default:
			return nil, false, rerr
		}
	}
}

// FindSession returns the path of the session file <projectDir>/<sessionID>.jsonl.
// A sessionID that already ends in ".jsonl" is accepted as-is. The ID must be
// a single base name so it cannot escape projectDir.
func FindSession(projectDir, sessionID string) (string, error) {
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
	path := filepath.Join(projectDir, name)
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("transcript: find session %q: %w", sessionID, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("transcript: session %q is a directory", sessionID)
	}
	return path, nil
}

// items converts one session line into zero or more replayable entries.
func (l rawLine) items() []Item {
	if l.IsSidechain {
		// Subagent turns are not part of the main conversation.
		return nil
	}
	switch l.Type {
	case "user", "assistant":
		if l.Message == nil {
			return nil
		}
		role := l.Message.Role
		if role == "" {
			role = l.Type
		}
		return l.messageItems(role)
	case "system":
		// System lines carry their text in a top-level "content" field; lines
		// such as turn_duration have no content and are not replayable.
		text := extractText(l.Content)
		if text == "" {
			return nil
		}
		return []Item{{UUID: strings.Clone(l.UUID), Role: "system", Text: text, Time: l.time()}}
	default:
		// Unknown lines (api-request, attachment, mode, ...) are not messages.
		return nil
	}
}

// messageItems handles message.content being either a string or a block array.
func (l rawLine) messageItems(role string) []Item {
	raw := bytes.TrimSpace(l.Message.Content)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	at := l.time()
	id, role := strings.Clone(l.UUID), strings.Clone(role)
	if raw[0] == '"' {
		var text string
		if moegojson.UnmarshalNoCopy(raw, &text) != nil || text == "" {
			return nil
		}
		return []Item{{UUID: id, Role: role, Text: strings.Clone(text), CompactSummary: l.IsCompactSummary, Time: at}}
	}

	var blocks []rawBlock
	if moegojson.UnmarshalNoCopy(raw, &blocks) != nil {
		return nil
	}
	items := make([]Item, 0, len(blocks))
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if b.Text == "" {
				continue
			}
			items = append(items, Item{UUID: id, Role: role, Text: strings.Clone(b.Text), CompactSummary: l.IsCompactSummary, Time: at})
		case "tool_use":
			items = append(items, Item{
				UUID:      id,
				Role:      role,
				ToolName:  strings.Clone(b.Name),
				ToolInput: jsonText(b.Input),
				ToolID:    strings.Clone(b.ID),
				Time:      at,
			})
		case "tool_result":
			items = append(items, Item{
				UUID:       id,
				Role:       role,
				ToolResult: extractText(b.Content),
				ToolOK:     !b.IsError,
				ToolID:     strings.Clone(b.ToolUseID),
				Time:       at,
			})
		case "image":
			// Keep only the fact of the picture: its base64 payload can be
			// megabytes and the chat shows a placeholder anyway.
			items = append(items, Item{UUID: id, Role: role, Images: 1, Time: at})
		}
	}
	return items
}

// extractText flattens a content field that is either a string or an array of
// blocks. Only text blocks contribute; images and other block types are
// ignored.
func extractText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if moegojson.UnmarshalNoCopy(raw, &s) != nil {
			return ""
		}
		return strings.Clone(s)
	}
	if raw[0] != '[' {
		return ""
	}
	var blocks []rawBlock
	if moegojson.UnmarshalNoCopy(raw, &blocks) != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	if len(parts) == 1 {
		return strings.Clone(parts[0])
	}
	return strings.Join(parts, "\n")
}

// jsonText returns raw JSON as a string, treating absent and null values as
// empty.
func jsonText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	return string(raw)
}

// IsToolResult reports whether it is a tool_result item.
func (it Item) IsToolResult() bool {
	return it.ToolResult != "" || (it.Text == "" && it.ToolName == "" && it.Images == 0 && it.Role != "system")
}

// ToolPairer tracks in-flight tool_use calls across transcript items and pairs
// each tool_result with its matching call. Named tool_use_ids pair directly so
// parallel calls whose results arrive out of order land on the right call; when
// FIFO is true, results without a tool_use_id fall back to the oldest open call.
type ToolPairer[K comparable] struct {
	FIFO   bool
	queue  []K
	byID   map[string]K
	idByAt map[K]string
}

// NewToolPairer returns a ToolPairer.
func NewToolPairer[K comparable](fifo bool) *ToolPairer[K] {
	return &ToolPairer[K]{
		FIFO:   fifo,
		byID:   make(map[string]K),
		idByAt: make(map[K]string),
	}
}

// Open records a tool_use call identified by key and optional toolID.
func (p *ToolPairer[K]) Open(toolID string, key K) {
	if p.FIFO {
		p.queue = append(p.queue, key)
	}
	if toolID != "" {
		p.byID[toolID] = key
		p.idByAt[key] = toolID
	}
}

// Resolve pairs a tool_result's optional toolID with its open call and removes
// the call from the open set.
func (p *ToolPairer[K]) Resolve(toolID string) (K, bool) {
	var zero K
	var key K
	found := false
	if toolID != "" {
		key, found = p.byID[toolID]
	} else if p.FIFO && len(p.queue) > 0 {
		key, found = p.queue[0], true
	}
	if !found {
		return zero, false
	}
	if p.FIFO {
		for i, q := range p.queue {
			if q == key {
				p.queue = append(p.queue[:i], p.queue[i+1:]...)
				break
			}
		}
	}
	if id, ok := p.idByAt[key]; ok {
		delete(p.idByAt, key)
		delete(p.byID, id)
	}
	return key, true
}

// StripANSI removes terminal CSI/OSC/two-byte escape sequences and carriage
// returns so terminal output displays cleanly as plain text.
func StripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			if s[i] != '\r' {
				b.WriteByte(s[i])
			}
			i++
			continue
		}
		j := i + 1
		if j >= len(s) {
			break
		}
		switch s[j] {
		case '[': // CSI: ESC [ ... final byte @..~
			j++
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				j++
			}
		case ']': // OSC: ESC ] ... BEL or ESC \
			j++
			for j < len(s) {
				if s[j] == 0x07 {
					j++
					break
				}
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					j += 2
					break
				}
				j++
			}
		default: // two-byte escape
			j++
		}
		i = j
	}
	return b.String()
}

func (l rawLine) time() time.Time {
	if l.Timestamp == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, l.Timestamp)
	if err != nil {
		return time.Time{}
	}
	return t
}
