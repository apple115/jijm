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

const maxLineBytes = 16 << 20

// line share UUID and Time.
type Item struct {
	UUID string

	Role string

	Text string

	ToolName  string
	ToolInput string
	ToolID    string

	ToolResult string
	ToolOK     bool

	Images         int
	CompactSummary bool
	Time           time.Time
}

type rawLine struct {
	Type      string          `json:"type"`
	UUID      string          `json:"uuid"`
	Timestamp string          `json:"timestamp"`
	Message   *rawMessage     `json:"message"`
	Content   json.RawMessage `json:"content"`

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

	ID        string `json:"id"`
	ToolUseID string `json:"tool_use_id"`
}

func Parse(r io.Reader) ([]Item, error) {
	items := []Item{}
	br := bufio.NewReaderSize(r, 64*1024)
	skipped := 0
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

			return items, err
		}
	}
	return items, nil
}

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

// line as tooLong. An I/O error during the discard is still returned so Parse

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

func (l rawLine) items() []Item {
	if l.IsSidechain {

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

		text := extractText(l.Content)
		if text == "" {
			return nil
		}
		return []Item{{UUID: strings.Clone(l.UUID), Role: "system", Text: text, Time: l.time()}}
	default:

		return nil
	}
}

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

			items = append(items, Item{UUID: id, Role: role, Images: 1, Time: at})
		}
	}
	return items
}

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

func jsonText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	return string(raw)
}

func (it Item) IsToolResult() bool {
	return it.ToolResult != "" || (it.Text == "" && it.ToolName == "" && it.Images == 0 && it.Role != "system")
}

type ToolPairer[K comparable] struct {
	FIFO   bool
	queue  []K
	byID   map[string]K
	idByAt map[K]string
}

func NewToolPairer[K comparable](fifo bool) *ToolPairer[K] {
	return &ToolPairer[K]{
		FIFO:   fifo,
		byID:   make(map[string]K),
		idByAt: make(map[K]string),
	}
}

func (p *ToolPairer[K]) Open(toolID string, key K) {
	if p.FIFO {
		p.queue = append(p.queue, key)
	}
	if toolID != "" {
		p.byID[toolID] = key
		p.idByAt[key] = toolID
	}
}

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
		case '[':
			j++
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				j++
			}
		case ']':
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
		default:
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
