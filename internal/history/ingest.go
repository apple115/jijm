package history

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"jijm/internal/transcript"
)

// maxToolOutputBytes is how much of a tool result enters the index. The full
// output stays in the transcript; a hit can drill back into it. Two KiB keeps
// file dumps and command logs from crowding out the conversation.
const maxToolOutputBytes = 2 << 10

// ErrEmptyChatID is returned by ingest when the caller gives no chat id.
var ErrEmptyChatID = errors.New("history: empty chat id")

// Source is one chat transcript to index: the chat it belongs to and the
// JSONL file that holds it. Path is usually transcript.FindSession's result.
type Source struct {
	ChatID string
	Path   string
}

// IngestStats describes what one chat ingest changed. Unchanged counts entries
// that were already indexed identically, which is what makes re-ingest
// idempotent.
type IngestStats struct {
	ChatID    string
	Entries   int
	Added     int
	Updated   int
	Unchanged int
	Removed   int
}

// RebuildStats summarizes a full rebuild. Missing counts sources whose
// transcript no longer exists; Failed counts chats that could not be read or
// stored despite existing.
type RebuildStats struct {
	Chats   int
	Missing int
	Failed  int
	Added   int
	Updated int
	Removed int
}

// IngestChat indexes one chat from its transcript file. It is incremental:
// new entries are added, changed entries are replaced, unchanged entries are
// left alone, and entries no longer present in the transcript are removed.
// The transcript is never modified.
//
// Re-ingesting an unchanged chat therefore writes nothing. A truncated tail
// line is dropped by the transcript parser, and malformed lines are skipped;
// the rest of the chat is still indexed.
func (ix *Index) IngestChat(ctx context.Context, chatID, path string) (IngestStats, error) {
	var stats IngestStats
	if chatID == "" {
		return stats, ErrEmptyChatID
	}
	if err := ix.checkClosed(); err != nil {
		return stats, err
	}
	f, err := os.Open(path)
	if err != nil {
		return stats, fmt.Errorf("history: open transcript %q: %w", path, err)
	}
	defer f.Close()
	return ix.Ingest(ctx, chatID, f)
}

// Ingest indexes one chat from a JSONL stream in the format package transcript
// reads. It is the streaming form of IngestChat, useful when the transcript is
// already open or comes from somewhere else.
//
// A parse error does not discard the entries parsed before it: they are stored
// first, then the error is returned so the caller knows the chat is partially
// indexed.
func (ix *Index) Ingest(ctx context.Context, chatID string, r io.Reader) (IngestStats, error) {
	var stats IngestStats
	if chatID == "" {
		return stats, ErrEmptyChatID
	}
	if err := ix.checkClosed(); err != nil {
		return stats, err
	}
	items, parseErr := transcript.Parse(r)
	stats, err := ix.store(ctx, chatID, buildEntries(items))
	if err != nil {
		return stats, err
	}
	if parseErr != nil {
		return stats, fmt.Errorf("history: read transcript: %w", parseErr)
	}
	return stats, nil
}

// Rebuild drops every indexed entry and re-ingests all sources. The index is
// derived data, so this is the recovery path after deleting the database file
// or after a schema change. Sources without a transcript are skipped, since a
// chat with no transcript has no history; other failures are collected and
// returned after every source has been tried.
func (ix *Index) Rebuild(ctx context.Context, sources []Source) (RebuildStats, error) {
	stats := RebuildStats{Chats: len(sources)}
	if err := ix.checkClosed(); err != nil {
		return stats, err
	}
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return stats, fmt.Errorf("history: begin rebuild: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM entries_fts`); err != nil {
		return stats, fmt.Errorf("history: clear full-text index: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM entries`); err != nil {
		return stats, fmt.Errorf("history: clear entries: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return stats, fmt.Errorf("history: commit rebuild: %w", err)
	}

	var errs []error
	for _, src := range sources {
		one, err := ix.IngestChat(ctx, src.ChatID, src.Path)
		stats.Added += one.Added
		stats.Updated += one.Updated
		stats.Removed += one.Removed
		if err == nil {
			continue
		}
		if errors.Is(err, os.ErrNotExist) {
			stats.Missing++
			continue
		}
		stats.Failed++
		errs = append(errs, err)
	}
	return stats, errors.Join(errs...)
}

// entry is one message or turn as it will be indexed. A transcript line can
// hold several items (text, a tool call, its result), which are folded into a
// single entry so a turn is one row with one identity.
type entry struct {
	id   string
	role string
	ts   int64
	// text, tools and output keep the projection parts explicit; body is the
	// text the tokenizer sees and snippets are cut from.
	text   string
	tools  string
	output string
	body   string
	hash   string
}

// buildEntries folds transcript items into entries in file order. Items that
// share a non-empty UUID came from the same line and are one entry. Items
// without a UUID get a position-based identity, which is stable for the
// append-only transcript files Claude Code writes.
func buildEntries(items []transcript.Item) []entry {
	entries := make([]entry, 0, len(items))
	byID := make(map[string]int, len(items))
	for i, item := range items {
		id := item.UUID
		if id == "" {
			id = fmt.Sprintf("pos:%d", i)
		}
		at, ok := byID[id]
		if !ok {
			entries = append(entries, entry{id: id})
			at = len(entries) - 1
			byID[id] = at
		}
		e := &entries[at]
		if e.role == "" {
			e.role = item.Role
		}
		if e.ts == 0 && !item.Time.IsZero() {
			e.ts = item.Time.UTC().UnixMilli()
		}
		if item.Text != "" {
			e.text = joinPart(e.text, item.Text, "\n")
		}
		if item.ToolName != "" || item.ToolInput != "" {
			call := item.ToolName
			if item.ToolInput != "" {
				call = joinPart(call, item.ToolInput, " ")
			}
			e.tools = joinPart(e.tools, call, "\n")
		}
		if item.ToolResult != "" {
			// ToolOK is not part of the projection: the text is the same
			// whether the tool succeeded, and the transcript keeps the flag.
			e.output = joinPart(e.output, truncate(item.ToolResult, maxToolOutputBytes), "\n")
		}
	}
	for i := range entries {
		e := &entries[i]
		// A line can carry several tool results; the limit is per entry so a
		// single turn never indexes more than about 2 KiB of tool output.
		e.output = truncate(e.output, maxToolOutputBytes)
		e.body = projection(e)
		e.hash = entryHash(*e)
	}
	return entries
}

// projection is the searchable text of an entry: message text, tool calls
// with their inputs, and truncated tool output. One label per part keeps a
// snippet legible when the match is in a tool call or its result without
// repeating the label on every line of a multi-line output.
func projection(e *entry) string {
	var parts []string
	if e.text != "" {
		parts = append(parts, e.text)
	}
	if e.tools != "" {
		parts = append(parts, "tool "+e.tools)
	}
	if e.output != "" {
		parts = append(parts, "tool result: "+e.output)
	}
	return strings.Join(parts, "\n")
}

// entryHash covers every stored field except the position, so an unchanged
// entry is recognized even when the transcript is re-read in full.
func entryHash(e entry) string {
	h := sha256.New()
	for _, part := range []string{e.role, fmt.Sprint(e.ts), e.text, e.tools, e.output, e.body} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// joinPart appends part to current with sep, skipping an empty current so
// parts never start with a separator.
func joinPart(current, part, sep string) string {
	if current == "" {
		return part
	}
	return current + sep + part
}

// truncate cuts s to at most max bytes without splitting a rune and marks the
// cut, so a reader can tell the index holds only a prefix.
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	if cut == 0 {
		return ""
	}
	return s[:cut] + "…"
}

// utf8Start reports whether b starts a UTF-8 rune.
func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// store writes entries for one chat, updating only what changed. Everything
// happens in one transaction so a failure leaves the previous index intact.
func (ix *Index) store(ctx context.Context, chatID string, entries []entry) (IngestStats, error) {
	stats := IngestStats{ChatID: chatID, Entries: len(entries)}
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return stats, fmt.Errorf("history: begin ingest: %w", err)
	}
	defer tx.Rollback()

	type old struct {
		id   int64
		seq  int64
		hash string
	}
	seen := make(map[string]old, len(entries))
	rows, err := tx.QueryContext(ctx, `SELECT id, entry_id, seq, hash FROM entries WHERE chat_id = ?`, chatID)
	if err != nil {
		return stats, fmt.Errorf("history: list indexed entries: %w", err)
	}
	for rows.Next() {
		var (
			id      int64
			entryID string
			o       old
		)
		if err := rows.Scan(&id, &entryID, &o.seq, &o.hash); err != nil {
			rows.Close()
			return stats, fmt.Errorf("history: read indexed entry: %w", err)
		}
		o.id = id
		seen[entryID] = o
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return stats, fmt.Errorf("history: list indexed entries: %w", err)
	}
	rows.Close()

	for i, e := range entries {
		seq := int64(i)
		prev, exists := seen[e.id]
		if !exists {
			id, err := insertEntry(ctx, tx, chatID, e, seq)
			if err != nil {
				return stats, err
			}
			if err := insertTokens(ctx, tx, id, e.body); err != nil {
				return stats, err
			}
			stats.Added++
			continue
		}
		delete(seen, e.id)
		if prev.hash != e.hash {
			if _, err := tx.ExecContext(ctx,
				`UPDATE entries SET seq = ?, role = ?, ts = ?, text = ?, tools = ?, output = ?, body = ?, hash = ? WHERE id = ?`,
				seq, e.role, e.ts, e.text, e.tools, e.output, e.body, e.hash, prev.id); err != nil {
				return stats, fmt.Errorf("history: update entry: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM entries_fts WHERE rowid = ?`, prev.id); err != nil {
				return stats, fmt.Errorf("history: update full-text index: %w", err)
			}
			if err := insertTokens(ctx, tx, prev.id, e.body); err != nil {
				return stats, err
			}
			stats.Updated++
			continue
		}
		if prev.seq != seq {
			if _, err := tx.ExecContext(ctx, `UPDATE entries SET seq = ? WHERE id = ?`, seq, prev.id); err != nil {
				return stats, fmt.Errorf("history: update entry position: %w", err)
			}
		}
		stats.Unchanged++
	}

	// Whatever remains was in the index but is no longer in the transcript,
	// for example because the transcript was shortened.
	for entryID, o := range seen {
		if _, err := tx.ExecContext(ctx, `DELETE FROM entries_fts WHERE rowid = ?`, o.id); err != nil {
			return stats, fmt.Errorf("history: remove %q from full-text index: %w", entryID, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM entries WHERE id = ?`, o.id); err != nil {
			return stats, fmt.Errorf("history: remove entry %q: %w", entryID, err)
		}
		stats.Removed++
	}

	if err := tx.Commit(); err != nil {
		return stats, fmt.Errorf("history: commit ingest: %w", err)
	}
	return stats, nil
}

// insertEntry stores one entry and returns its rowid.
func insertEntry(ctx context.Context, tx *sql.Tx, chatID string, e entry, seq int64) (int64, error) {
	res, err := tx.ExecContext(ctx,
		`INSERT INTO entries (chat_id, entry_id, seq, role, ts, text, tools, output, body, hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		chatID, e.id, seq, e.role, e.ts, e.text, e.tools, e.output, e.body, e.hash)
	if err != nil {
		return 0, fmt.Errorf("history: insert entry: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("history: read inserted entry id: %w", err)
	}
	return id, nil
}

// insertTokens indexes one entry under the given rowid. The indexed text is
// the token stream from analyze, not the projection itself.
func insertTokens(ctx context.Context, tx *sql.Tx, id int64, body string) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO entries_fts (rowid, tokens) VALUES (?, ?)`, id, analyze(body)); err != nil {
		return fmt.Errorf("history: index entry: %w", err)
	}
	return nil
}

// timeFromMillis converts a stored timestamp to a time, preserving SQLite's
// zero for entries whose transcript line had no timestamp.
func timeFromMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
