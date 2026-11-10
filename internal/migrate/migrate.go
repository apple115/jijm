// Package migrate turns the legacy hc project/chat documents and Claude Code
// transcript files into deterministic workspace and chat document ops.
//
// It is pure: it reads transcript files and returns ops. It never touches the
// app, hc, the UI or a document store, so the same input always produces the
// same ops and applying one build twice is a no-op at the document layer.
package migrate

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"jijm/internal/doc"
	"jijm/internal/transcript"
)

// DefaultCapBytes is how much of one transcript is imported by default. A
// longer file keeps its newest 256 MiB; the rest is replaced by a notice row.
const DefaultCapBytes int64 = 256 << 20

// TruncatedNotice is the leading row a capped transcript gets.
const TruncatedNotice = "历史过长，已截断"

// imagePlaceholder is the name of a migrated image. The bytes are never read,
// so the row only records that a picture existed.
const imagePlaceholder = "image"

// remoteHostKind marks a host that is not this machine. It matches the local
// service's host kind for an hc machine named by a project.
const remoteHostKind = "remote"

// Project is one row of the legacy jijm.projects document.
type Project struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Machine string `json:"machine,omitempty"`
	Path    string `json:"path"`
	Created int64  `json:"created"`
}

// Chat is one row of the legacy jijm.chats document. Created is in seconds
// and Updated is in milliseconds, matching the app model.
type Chat struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	SessionID string `json:"session_id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Created   int64  `json:"created"`
	Updated   int64  `json:"updated"`
}

// Input is one migration pass: the legacy lists, the local transcript paths
// resolved by the caller, and the ids the new documents use.
type Input struct {
	WorkspaceID    string
	DeviceID       string
	LegacyDeviceID string
	NowMS          int64
	Projects       []Project
	Chats          []Chat
	// TranscriptPath maps a chat id to its session JSONL file. A chat with no
	// entry, or a path that does not exist, produces no chat ops.
	TranscriptPath map[string]string
	// CapBytes is how much of the newest transcript to import. Zero means
	// DefaultCapBytes.
	CapBytes int64
}

// Result holds the ops to import, one workspace list and one list per chat.
type Result struct {
	WorkspaceOps []doc.Op
	ChatOps      map[string][]doc.Op
	Stats        Stats
}

// Stats counts what one build imported.
type Stats struct {
	Projects  int
	Chats     int
	Items     int
	Truncated int
	// Skipped counts chats whose transcript existed but could not be read.
	// One bad file must not block every other chat's history.
	Skipped int
}

// Build converts the legacy documents into ops. Ops are authored by
// LegacyDeviceID with per-document sequences starting at 1, so a second build
// of the same input has no effect once the first one applied.
func Build(in Input) (Result, error) {
	if in.LegacyDeviceID == "" {
		return Result{}, errors.New("migrate: empty legacy device id")
	}
	if in.DeviceID == "" {
		return Result{}, errors.New("migrate: empty device id")
	}

	res := Result{ChatOps: make(map[string][]doc.Op)}
	res.Stats.Projects = len(in.Projects)
	res.Stats.Chats = len(in.Chats)

	seq := uint64(0)
	add := func(typ string, hlc doc.HLC, payload any) error {
		seq++
		op, err := doc.NewOp("workspace", in.LegacyDeviceID, seq, hlc, typ, payload)
		if err != nil {
			return err
		}
		res.WorkspaceOps = append(res.WorkspaceOps, op)
		return nil
	}

	hostByProject := make(map[string]string, len(in.Projects))
	seenHosts := make(map[string]bool)
	for _, p := range in.Projects {
		host := hostFor(p.Machine, in.DeviceID)
		hostByProject[p.ID] = host
		created := secondsToMS(p.Created, in.NowMS)
		// Record a named machine once so the projection can map its host id
		// back to the machine name. The local host row belongs to the local
		// service, which writes it when the workspace is created.
		if machine := strings.TrimSpace(p.Machine); machine != "" && !seenHosts[host] {
			seenHosts[host] = true
			if err := add("host.upsert", doc.HLC{MS: created}, hostPayload{
				ID: host, Name: machine, Kind: remoteHostKind, LastSeenMS: created,
			}); err != nil {
				return Result{}, err
			}
		}
		if err := add("project.upsert", doc.HLC{MS: created}, projectPayload{
			ID: p.ID, HostID: host, Name: p.Name, Path: p.Path, CreatedAt: created,
		}); err != nil {
			return Result{}, err
		}
	}

	hostByChat := make(map[string]string, len(in.Chats))
	for _, c := range in.Chats {
		created := secondsToMS(c.Created, in.NowMS)
		updated := c.Updated
		if updated <= 0 {
			updated = created
		}
		// A chat lives on its project's host; a chat without a known project
		// belongs to this machine.
		host := in.DeviceID
		if c.ProjectID != "" {
			if h, ok := hostByProject[c.ProjectID]; ok {
				host = h
			}
		}
		hostByChat[c.ID] = host
		if err := add("chat.upsert", doc.HLC{MS: created}, chatPayload{
			ID: c.ID, HostID: host, Title: c.Title, ProjectID: c.ProjectID,
			Model: c.Model, Effort: c.Effort, Mode: c.Mode,
			CreatedAt: created, UpdatedAt: updated,
		}); err != nil {
			return Result{}, err
		}
		if c.SessionID != "" {
			if err := add("chat.session", doc.HLC{MS: updated}, chatSessionPayload{
				ID: c.ID, SessionID: c.SessionID,
			}); err != nil {
				return Result{}, err
			}
		}
	}

	capBytes := in.CapBytes
	if capBytes <= 0 {
		capBytes = DefaultCapBytes
	}
	for _, c := range in.Chats {
		path := strings.TrimSpace(in.TranscriptPath[c.ID])
		if path == "" {
			continue
		}
		ops, items, truncated, found, err := buildChat(c, path, capBytes, in.LegacyDeviceID, hostByChat[c.ID])
		if err != nil {
			// A single unreadable transcript (permission, I/O error, a path
			// that is a directory) must not block every other chat's history.
			// Record it and let the caller report the partial import.
			res.Stats.Skipped++
			continue
		}
		if !found {
			continue
		}
		res.ChatOps[c.ID] = ops
		res.Stats.Items += items
		if truncated {
			res.Stats.Truncated++
		}
	}
	return res, nil
}

type hostPayload struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	LastSeenMS int64  `json:"last_seen_ms"`
}

type projectPayload struct {
	ID        string `json:"id"`
	HostID    string `json:"host_id"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	CreatedAt int64  `json:"created_at"`
}

type chatPayload struct {
	ID        string `json:"id"`
	HostID    string `json:"host_id"`
	Title     string `json:"title"`
	ProjectID string `json:"project_id"`
	Model     string `json:"model"`
	Effort    string `json:"effort"`
	Mode      string `json:"mode"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

type chatSessionPayload struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
}

type itemAddPayload struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Author    string `json:"author"`
	CreatedMS int64  `json:"created_ms"`
}

type itemTextPayload struct {
	ID     string `json:"id"`
	Device string `json:"device,omitempty"`
	Seq    uint64 `json:"seq,omitempty"`
	Text   string `json:"text"`
}

type itemFieldPayload struct {
	ID    string `json:"id"`
	Field string `json:"field"`
	Value any    `json:"value"`
}

type itemBlobPayload struct {
	ID     string `json:"id"`
	BlobID string `json:"blob_id"`
	Name   string `json:"name"`
}

// hostFor maps a legacy machine name to a host id. An empty machine is this
// machine's device id; a named machine gets a deterministic 16-hex id so the
// same name always maps to the same host.
//
// The seed matches localHostID in internal/app/localdocs.go; the two packages
// must derive the same id or a migrated project and a later edit would name
// two hosts for one machine.
func hostFor(machine, deviceID string) string {
	machine = strings.TrimSpace(machine)
	if machine == "" {
		return deviceID
	}
	sum := sha256.Sum256([]byte("jijm.host\x00" + machine))
	return hex.EncodeToString(sum[:8])
}

func secondsToMS(sec, nowMS int64) int64 {
	if sec > 0 {
		return sec * 1000
	}
	return nowMS
}

// chatBuilder accumulates one chat document's ops.
type chatBuilder struct {
	chatID    string
	sessionID string
	device    string // migration author, used for user rows and text chunks
	host      string // the chat's bound host, used for assistant/tool/notice rows
	ops       []doc.Op
	seq       uint64
	items     int
	clock     itemClock
}

func (b *chatBuilder) add(typ string, hlc doc.HLC, payload any) error {
	b.seq++
	op, err := doc.NewOp("chat-"+b.chatID, b.device, b.seq, hlc, typ, payload)
	if err != nil {
		return err
	}
	b.ops = append(b.ops, op)
	return nil
}

func (b *chatBuilder) addItem(id, kind, author string, createdMS int64, hlc doc.HLC) error {
	if err := b.add("item.add", hlc, itemAddPayload{
		ID: id, Kind: kind, Author: author, CreatedMS: createdMS,
	}); err != nil {
		return err
	}
	b.items++
	return nil
}

// addText appends one item's text. The chunk carries an explicit, stable
// (device, seq) key: a retried migration may renumber its op envelopes when
// the transcript tail window moved, but the same item's text must stay one
// chunk instead of being appended again.
func (b *chatBuilder) addText(id, text string, hlc doc.HLC) error {
	return b.add("item.text", hlc, itemTextPayload{
		ID: id, Device: b.device, Seq: 1, Text: text,
	})
}

// buildChat streams one transcript and returns its ops. A missing file is
// reported as not found rather than an error. found is true once the file was
// opened, even when it held no replayable lines.
func buildChat(c Chat, path string, capBytes int64, device, host string) (ops []doc.Op, items int, truncated, found bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, false, false, nil
		}
		return nil, 0, false, false, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, 0, false, true, err
	}
	if info.IsDir() {
		return nil, 0, false, true, fmt.Errorf("transcript path %q is a directory", path)
	}

	b := &chatBuilder{chatID: c.ID, sessionID: c.SessionID, device: device, host: host}

	start := int64(0)
	onBoundary := true
	if size := info.Size(); size > capBytes {
		truncated = true
		start = size - capBytes
		if start > 0 {
			var prev [1]byte
			if _, rerr := f.ReadAt(prev[:], start-1); rerr != nil && !errors.Is(rerr, io.EOF) {
				return nil, 0, true, true, rerr
			}
			onBoundary = prev[0] == '\n'
		}
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, 0, truncated, true, err
	}
	br := bufio.NewReaderSize(f, 64*1024)
	offset := start
	if truncated && !onBoundary {
		// The cap cut through a line; discard its fragment so the import
		// starts on a record boundary.
		frag, rerr := br.ReadBytes('\n')
		offset += int64(len(frag))
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return nil, 0, true, true, rerr
		}
	}

	if truncated {
		hlc := b.clock.next(time.Time{})
		id := stableID("truncated", c.ID, c.SessionID)
		if err := b.addItem(id, "notice", b.host, 0, hlc); err != nil {
			return nil, 0, true, true, err
		}
		if err := b.addText(id, TruncatedNotice, hlc); err != nil {
			return nil, 0, true, true, err
		}
		if err := b.add("item.field", hlc, itemFieldPayload{ID: id, Field: "is_err", Value: false}); err != nil {
			return nil, 0, true, true, err
		}
	}

	openTools := make(map[string]string) // tool_use id -> call row id
	for {
		line, rerr := br.ReadBytes('\n')
		if len(line) > 0 {
			lineOffset := offset
			offset += int64(len(line))
			if err := b.line(line, lineOffset, openTools); err != nil {
				return nil, 0, truncated, true, err
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return nil, 0, truncated, true, rerr
		}
	}
	return b.ops, b.items, truncated, true, nil
}

// line converts one transcript line into item ops. The line's absolute byte
// offset and trimmed hash are part of the fallback id for lines without a
// UUID, so ids stay stable across runs.
func (b *chatBuilder) line(line []byte, offset int64, openTools map[string]string) error {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return nil
	}
	hash := lineHash(trimmed)
	for i, it := range transcript.ParseLine(trimmed) {
		var id string
		if it.UUID != "" {
			id = stableID("uuid", it.UUID, strconv.Itoa(i))
		} else {
			id = stableID(b.sessionID, strconv.FormatInt(offset, 10), hash, strconv.Itoa(i))
		}
		hlc := b.clock.next(it.Time)

		switch {
		case it.ToolName != "":
			if err := b.addItem(id, "tool", b.host, unixMS(it.Time), hlc); err != nil {
				return err
			}
			if err := b.add("item.field", hlc, itemFieldPayload{ID: id, Field: "tool_name", Value: it.ToolName}); err != nil {
				return err
			}
			if it.ToolInput != "" {
				if err := b.add("item.field", hlc, itemFieldPayload{ID: id, Field: "tool_input", Value: it.ToolInput}); err != nil {
					return err
				}
			}
			if err := b.add("item.field", hlc, itemFieldPayload{ID: id, Field: "tool_unknown", Value: true}); err != nil {
				return err
			}
			if it.ToolID != "" {
				openTools[it.ToolID] = id
			}

		case it.ToolID != "" && it.ToolName == "" && it.Images == 0 && it.Text == "":
			// A tool result completes the call named by its tool_use id.
			// Results with no matching call are not rows of their own.
			callID, ok := openTools[it.ToolID]
			if !ok {
				continue
			}
			delete(openTools, it.ToolID)
			for _, f := range []struct {
				name  string
				value any
			}{
				{"tool_done", true},
				{"tool_ok", it.ToolOK},
				{"tool_unknown", false},
				{"tool_summary", summarize(it.ToolResult)},
			} {
				if err := b.add("item.field", hlc, itemFieldPayload{ID: callID, Field: f.name, Value: f.value}); err != nil {
					return err
				}
			}

		case it.Images > 0 && it.Role == "user":
			if err := b.addItem(id, "user", b.device, unixMS(it.Time), hlc); err != nil {
				return err
			}
			for k := range it.Images {
				if err := b.add("item.blob", hlc, itemBlobPayload{
					ID: id, BlobID: sha256Hex("blob", id, strconv.Itoa(k)), Name: imagePlaceholder,
				}); err != nil {
					return err
				}
			}

		case it.Text != "" && it.Role == "system":
			if err := b.addItem(id, "notice", b.host, unixMS(it.Time), hlc); err != nil {
				return err
			}
			if err := b.addText(id, it.Text, hlc); err != nil {
				return err
			}
			if err := b.add("item.field", hlc, itemFieldPayload{ID: id, Field: "is_err", Value: false}); err != nil {
				return err
			}

		case it.Text != "":
			kind := "assistant"
			author := b.host
			if it.Role == "user" {
				kind = "user"
				author = b.device
			}
			if err := b.addItem(id, kind, author, unixMS(it.Time), hlc); err != nil {
				return err
			}
			if err := b.addText(id, it.Text, hlc); err != nil {
				return err
			}
		}
	}
	return nil
}

// itemClock gives each item a monotonically increasing HLC derived from its
// transcript timestamp. Items sharing a millisecond, and items without a
// timestamp, advance the counter instead.
type itemClock struct {
	last doc.HLC
	set  bool
}

func (c *itemClock) next(t time.Time) doc.HLC {
	if !t.IsZero() {
		h := doc.HLC{MS: t.UnixMilli()}
		if !c.set || h.Compare(c.last) > 0 {
			c.last = h
			c.set = true
			return h
		}
	}
	if !c.set {
		c.last = doc.HLC{}
	}
	c.last.Counter++
	c.set = true
	return c.last
}

func unixMS(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// stableID is sha256 over NUL-separated parts, cut to 16 lowercase hex.
func stableID(parts ...string) string {
	return sha256Hex(parts...)[:16]
}

func sha256Hex(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func lineHash(line []byte) string {
	sum := sha256.Sum256(line)
	return hex.EncodeToString(sum[:])
}

// summarize mirrors the replay path's tool summary: terminal escapes removed,
// trimmed, and cut at 2000 runes.
func summarize(s string) string {
	s = strings.TrimSpace(stripANSI(s))
	r := []rune(s)
	if len(r) <= 2000 {
		return s
	}
	return string(r[:2000]) + "…"
}

// stripANSI drops escape sequences so terminal text shows as text.
func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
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
