package bot

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

const sqliteSchema = `
CREATE TABLE IF NOT EXISTS bot_events (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	id TEXT NOT NULL,
	at_ms INTEGER NOT NULL,
	kind TEXT NOT NULL,
	"key" TEXT NOT NULL DEFAULT '',
	payload BLOB
);
CREATE TABLE IF NOT EXISTS bot_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	cursor INTEGER NOT NULL DEFAULT 0,
	attempts TEXT NOT NULL DEFAULT '{}',
	outbox_rate TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS bot_timers (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	id TEXT NOT NULL UNIQUE,
	chat_id TEXT NOT NULL DEFAULT '',
	event_type TEXT NOT NULL DEFAULT '',
	fire_at_ms INTEGER NOT NULL,
	payload BLOB,
	created_at_ms INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS bot_outbox (
	position INTEGER PRIMARY KEY,
	id TEXT NOT NULL UNIQUE,
	chat_id TEXT NOT NULL DEFAULT '',
	class TEXT NOT NULL,
	text TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	payload BLOB,
	created_at_ms INTEGER NOT NULL,
	merged INTEGER NOT NULL DEFAULT 0,
	revision INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS bot_runs (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	id TEXT NOT NULL,
	status TEXT NOT NULL,
	event_ids TEXT NOT NULL DEFAULT '[]',
	chat_ids TEXT NOT NULL DEFAULT '[]',
	started_at_ms INTEGER NOT NULL,
	finished_at_ms INTEGER,
	session_id TEXT NOT NULL DEFAULT '',
	summary TEXT NOT NULL DEFAULT '',
	err TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS bot_runs_name ON bot_runs (id);
INSERT OR IGNORE INTO bot_state (id) VALUES (1);
`

type sqliteStore struct {
	db *sql.DB
}

func openSQLiteStore(dbPath string) (*sqliteStore, error) {
	dir := filepath.Dir(dbPath)
	if err := ensureRoot(dir); err != nil {
		return nil, err
	}
	if f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, filePerm); err == nil {
		_ = f.Close()
	} else if !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	if err := os.Chmod(dbPath, filePerm); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA busy_timeout=5000",
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=FULL",
	} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	s := &sqliteStore{db: db}
	if _, err := db.Exec(sqliteSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.importLegacy(dir); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *sqliteStore) close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func (s *sqliteStore) withTx(fn func(tx *sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func insertEvent(x sqlExecer, e Event) error {
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = x.Exec(`INSERT INTO bot_events (id, at_ms, kind, "key", payload) VALUES (?, ?, ?, ?, ?)`,
		e.ID, e.At.UnixMilli(), e.Type, e.DedupeKey, payload)
	return err
}

func upsertInboxState(x sqlExecer, state inboxState) error {
	attempts := state.Attempts
	if attempts == nil {
		attempts = make(map[string]int)
	}
	raw, err := json.Marshal(attempts)
	if err != nil {
		return err
	}
	_, err = x.Exec(`INSERT INTO bot_state (id, cursor, attempts) VALUES (1, ?, ?)
ON CONFLICT(id) DO UPDATE SET cursor = excluded.cursor, attempts = excluded.attempts`,
		state.Cursor, string(raw))
	return err
}

func (s *sqliteStore) loadInbox() ([]Event, inboxState, error) {
	rows, err := s.db.Query(`SELECT id, at_ms, kind, "key", payload FROM bot_events ORDER BY seq`)
	if err != nil {
		return nil, inboxState{}, err
	}
	defer rows.Close()
	var events []Event
	for rows.Next() {
		var (
			id, kind, key string
			atMS          int64
			payload       []byte
		)
		if err := rows.Scan(&id, &atMS, &kind, &key, &payload); err != nil {
			return nil, inboxState{}, err
		}
		var e Event
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &e); err != nil {
				continue
			}
		}
		if e.ID == "" {
			e.ID = id
		}
		if e.Type == "" {
			e.Type = kind
		}
		if e.DedupeKey == "" {
			e.DedupeKey = key
		}
		if e.At.IsZero() {
			e.At = time.UnixMilli(atMS)
		}
		e.Payload = append(json.RawMessage(nil), e.Payload...)
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, inboxState{}, err
	}
	var state inboxState
	var attemptsRaw string
	err = s.db.QueryRow(`SELECT cursor, attempts FROM bot_state WHERE id = 1`).Scan(&state.Cursor, &attemptsRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, inboxState{}, err
	}
	if attemptsRaw != "" {
		_ = json.Unmarshal([]byte(attemptsRaw), &state.Attempts)
	}
	return events, state, nil
}

func (s *sqliteStore) appendEvent(e Event) error {
	return insertEvent(s.db, e)
}

func (s *sqliteStore) saveInboxState(state inboxState) error {
	return upsertInboxState(s.db, state)
}

func insertTimer(x sqlExecer, t Timer) error {
	_, err := x.Exec(`INSERT INTO bot_timers (id, chat_id, event_type, fire_at_ms, payload, created_at_ms)
VALUES (?, ?, ?, ?, ?, ?)`,
		t.ID, t.ChatID, t.EventType, t.FireAt.UnixMilli(), []byte(t.Payload), t.CreatedAt.UnixMilli())
	return err
}

func (s *sqliteStore) loadTimers() ([]Timer, error) {
	rows, err := s.db.Query(`SELECT id, chat_id, event_type, fire_at_ms, payload, created_at_ms
FROM bot_timers ORDER BY seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var timers []Timer
	for rows.Next() {
		var (
			timer   Timer
			fireMS  int64
			created int64
			payload []byte
		)
		if err := rows.Scan(&timer.ID, &timer.ChatID, &timer.EventType, &fireMS, &payload, &created); err != nil {
			return nil, err
		}
		timer.FireAt = time.UnixMilli(fireMS)
		timer.CreatedAt = time.UnixMilli(created)
		timer.Payload = append(json.RawMessage(nil), payload...)
		timers = append(timers, timer)
	}
	return timers, rows.Err()
}

func (s *sqliteStore) saveTimers(timers []Timer) error {
	if timers == nil {
		timers = []Timer{}
	}
	return s.withTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM bot_timers`); err != nil {
			return err
		}
		for _, timer := range timers {
			if err := insertTimer(tx, timer); err != nil {
				return err
			}
		}
		return nil
	})
}

func insertOutbound(x sqlExecer, position int, msg Outbound) error {
	_, err := x.Exec(`INSERT INTO bot_outbox
(position, id, chat_id, class, text, reason, payload, created_at_ms, merged, revision)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		position, msg.ID, msg.ChatID, string(msg.Class), msg.Text, msg.Reason, []byte(msg.Payload),
		msg.CreatedAt.UnixMilli(), msg.Merged, msg.Revision)
	return err
}

func upsertOutboxRate(x sqlExecer, rate RateState) error {
	raw, err := json.Marshal(rate)
	if err != nil {
		return err
	}
	_, err = x.Exec(`INSERT INTO bot_state (id, outbox_rate) VALUES (1, ?)
ON CONFLICT(id) DO UPDATE SET outbox_rate = excluded.outbox_rate`, string(raw))
	return err
}

func (s *sqliteStore) loadOutbox() (outboxFile, error) {
	file := outboxFile{Version: 1}
	rows, err := s.db.Query(`SELECT id, chat_id, class, text, reason, payload, created_at_ms, merged, revision
FROM bot_outbox ORDER BY position`)
	if err != nil {
		return outboxFile{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			msg      Outbound
			class    string
			payload  []byte
			created  int64
			merged   int
			revision int
		)
		if err := rows.Scan(&msg.ID, &msg.ChatID, &class, &msg.Text, &msg.Reason, &payload, &created, &merged, &revision); err != nil {
			return outboxFile{}, err
		}
		msg.Class = MessageClass(class)
		msg.Payload = append(json.RawMessage(nil), payload...)
		msg.CreatedAt = time.UnixMilli(created)
		msg.Merged = merged
		msg.Revision = revision
		file.Messages = append(file.Messages, msg)
	}
	if err := rows.Err(); err != nil {
		return outboxFile{}, err
	}
	var rateRaw string
	err = s.db.QueryRow(`SELECT outbox_rate FROM bot_state WHERE id = 1`).Scan(&rateRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return outboxFile{}, err
	}
	if rateRaw != "" {
		_ = json.Unmarshal([]byte(rateRaw), &file.Rate)
	}
	return file, nil
}

func (s *sqliteStore) saveOutbox(file outboxFile) error {
	if file.Messages == nil {
		file.Messages = []Outbound{}
	}
	return s.withTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM bot_outbox`); err != nil {
			return err
		}
		for i, msg := range file.Messages {
			if err := insertOutbound(tx, i, msg); err != nil {
				return err
			}
		}
		return upsertOutboxRate(tx, file.Rate)
	})
}

func insertRun(x sqlExecer, rec RunRecord) error {
	eventIDs, err := json.Marshal(rec.EventIDs)
	if err != nil {
		return err
	}
	chatIDs, err := json.Marshal(rec.ChatIDs)
	if err != nil {
		return err
	}
	var finished any
	if rec.FinishedAt != nil {
		finished = rec.FinishedAt.UnixMilli()
	}
	_, err = x.Exec(`INSERT INTO bot_runs
(id, status, event_ids, chat_ids, started_at_ms, finished_at_ms, session_id, summary, err)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.Status, string(eventIDs), string(chatIDs), rec.StartedAt.UnixMilli(), finished,
		rec.SessionID, rec.Summary, rec.Error)
	return err
}

func (s *sqliteStore) loadRuns() ([]RunRecord, error) {
	rows, err := s.db.Query(`SELECT id, status, event_ids, chat_ids, started_at_ms, finished_at_ms,
session_id, summary, err FROM bot_runs ORDER BY seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []RunRecord
	for rows.Next() {
		var (
			rec        RunRecord
			eventIDs   string
			chatIDs    string
			startedMS  int64
			finishedMS sql.NullInt64
		)
		if err := rows.Scan(&rec.ID, &rec.Status, &eventIDs, &chatIDs, &startedMS, &finishedMS,
			&rec.SessionID, &rec.Summary, &rec.Error); err != nil {
			return nil, err
		}
		if eventIDs != "" {
			_ = json.Unmarshal([]byte(eventIDs), &rec.EventIDs)
		}
		if chatIDs != "" {
			_ = json.Unmarshal([]byte(chatIDs), &rec.ChatIDs)
		}
		rec.StartedAt = time.UnixMilli(startedMS)
		if finishedMS.Valid {
			finished := time.UnixMilli(finishedMS.Int64)
			rec.FinishedAt = &finished
		}
		records = append(records, rec)
	}
	return records, rows.Err()
}

func (s *sqliteStore) appendRun(rec RunRecord) error {
	return insertRun(s.db, rec)
}

func (s *sqliteStore) isEmpty() (bool, error) {
	for _, table := range []string{"bot_events", "bot_timers", "bot_outbox", "bot_runs"} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			return false, err
		}
		if n > 0 {
			return false, nil
		}
	}
	return true, nil
}

// importLegacy copies state written by an older JSON/JSONL build into an empty
// database. It runs once: a database that already has rows is left alone.
func (s *sqliteStore) importLegacy(dir string) error {
	empty, err := s.isEmpty()
	if err != nil || !empty {
		return err
	}
	legacyFiles := []string{
		inboxPath(dir), inboxStatePath(dir), timersPath(dir), outboxPath(dir), runsPath(dir),
	}
	exists := false
	for _, path := range legacyFiles {
		if _, err := os.Stat(path); err == nil {
			exists = true
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if !exists {
		return nil
	}
	file := &fileStore{root: dir}
	events, state, err := file.loadInbox()
	if err != nil {
		return err
	}
	for i := range events {
		if events[i].ID == "" {
			events[i].ID = eventID("evt", events[i].At, runtimeSeq.Add(1))
		}
		events[i].Payload = append(json.RawMessage(nil), events[i].Payload...)
		if key := events[i].Key(); key != "" {
			events[i].DedupeKey = key
		}
	}
	if state.Cursor < 0 {
		state.Cursor = 0
	}
	if state.Cursor > len(events) {
		state.Cursor = len(events)
	}
	for id := range state.Attempts {
		index := -1
		for i := range events {
			if events[i].ID == id {
				index = i
				break
			}
		}
		if index < state.Cursor {
			delete(state.Attempts, id)
		}
	}
	timers, err := file.loadTimers()
	if err != nil {
		return err
	}
	outbox, err := file.loadOutbox()
	if err != nil {
		return err
	}
	runs, err := file.loadRuns()
	if err != nil {
		return err
	}
	return s.withTx(func(tx *sql.Tx) error {
		for _, e := range events {
			if err := insertEvent(tx, e); err != nil {
				return err
			}
		}
		if err := upsertInboxState(tx, state); err != nil {
			return err
		}
		for _, timer := range timers {
			if err := insertTimer(tx, timer); err != nil {
				return err
			}
		}
		for i, msg := range outbox.Messages {
			if err := insertOutbound(tx, i, msg); err != nil {
				return err
			}
		}
		if err := upsertOutboxRate(tx, outbox.Rate); err != nil {
			return err
		}
		for _, rec := range runs {
			if err := insertRun(tx, rec); err != nil {
				return err
			}
		}
		return nil
	})
}
