// Package history is the raw-history retrieval layer of a project: a
// rebuildable full-text index over that project's chat transcripts.
//
// The index is derived, never truth. Transcripts (Claude Code JSONL files read
// with package transcript) stay the only source of record; this package never
// writes to them. Deleting the index file loses nothing but speed: Open
// recreates the schema and Rebuild re-reads every transcript from scratch.
//
// One index holds one project. The caller chooses the path, conventionally
// <settings>/memory/projects/<project_id>/history/index.sqlite; the file is
// created with mode 0600 and the schema is created on demand.
//
// Search is FTS5 over a projection of each message or turn: chat id, message
// or turn id, role, timestamp, message text, tool call names and inputs, and
// tool outputs truncated to about 2 KiB. Worker terminal output is not
// indexed; it is not part of a chat transcript.
//
// Chinese is searchable mid-sentence. FTS5's unicode61 tokenizer treats a run
// of Han characters as one token, so a word in the middle of a sentence would
// never match. The indexed projection is therefore re-tokenized in Go
// (analyze in tokenize.go): Han/Kana/Hangul runs contribute every character
// and every adjacent character pair as separate tokens, and Latin runs
// contribute lowercased words. Queries are tokenized the same way, so the
// Chinese word 记忆 matches inside 项目记忆的存储方案. FTS5's trigram tokenizer
// was not used because it cannot match a query shorter than three characters,
// and most Chinese words are two.
package history

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite"
)

// fileMode is the index file permission, matching the other memory files.
const fileMode = 0o600

// dirMode is used only when Open has to create missing parent directories.
const dirMode = 0o700

// schemaVersion is stored in PRAGMA user_version. A database with a newer
// version is refused rather than silently misread; an older one is rebuilt by
// the caller.
const schemaVersion = 1

// schema creates the derived tables. entries holds the searchable projection
// and its metadata; entries_fts holds only the re-tokenized text used for
// matching, with rowid = entries.id. The original projection stays in
// entries.body so snippets show real text instead of the token stream.
const schema = `
CREATE TABLE IF NOT EXISTS entries (
	id       INTEGER PRIMARY KEY,
	chat_id  TEXT    NOT NULL,
	entry_id TEXT    NOT NULL,
	seq      INTEGER NOT NULL,
	role     TEXT    NOT NULL,
	ts       INTEGER NOT NULL,
	text     TEXT    NOT NULL,
	tools    TEXT    NOT NULL,
	output   TEXT    NOT NULL,
	body     TEXT    NOT NULL,
	hash     TEXT    NOT NULL,
	UNIQUE (chat_id, entry_id)
);
CREATE INDEX IF NOT EXISTS entries_chat_seq ON entries (chat_id, seq);
CREATE INDEX IF NOT EXISTS entries_ts ON entries (ts);
CREATE VIRTUAL TABLE IF NOT EXISTS entries_fts USING fts5 (
	tokens,
	tokenize = 'unicode61'
);
`

// Index is one project's history index. It is safe for concurrent use; the
// database is opened with a single connection so writers and readers
// serialize instead of fighting over SQLite's file lock.
type Index struct {
	db   *sql.DB
	path string

	mu     sync.Mutex
	closed bool
}

// Open opens or creates the index at path. Missing parent directories are
// created with mode 0700 and the database file with mode 0600. The schema is
// created if absent.
func Open(path string) (*Index, error) {
	if path == "" {
		return nil, errors.New("history: empty index path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("history: resolve index path: %w", err)
	}
	abs = filepath.Clean(abs)
	if dir := filepath.Dir(abs); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, dirMode); err != nil {
			return nil, fmt.Errorf("history: create index directory: %w", err)
		}
	}
	if err := createFile(abs); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", dsn(abs))
	if err != nil {
		return nil, fmt.Errorf("history: open index: %w", err)
	}
	// One connection keeps a single process from deadlocking against itself
	// and makes the 0600 mode on the database file apply to every journal.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	ix := &Index{db: db, path: abs}
	if err := ix.init(); err != nil {
		db.Close()
		return nil, err
	}
	// An existing file may predate this call with wider permissions.
	if err := os.Chmod(abs, fileMode); err != nil {
		db.Close()
		return nil, fmt.Errorf("history: set index permissions: %w", err)
	}
	return ix, nil
}

// createFile creates the database file with mode 0600 if it does not exist.
// SQLite would otherwise create it with the process umask, typically 0644.
func createFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return fmt.Errorf("history: create index file: %w", err)
	}
	return f.Close()
}

// dsn builds a file: URI so the driver applies the pragmas before any
// statement runs. journal_mode stays the default rollback journal: WAL would
// add -wal and -shm files whose permissions are harder to keep at 0600 and
// buys nothing for a single-process, single-connection index.
func dsn(path string) string {
	u := url.URL{Scheme: "file", Path: path}
	q := u.Query()
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "synchronous(NORMAL)")
	u.RawQuery = q.Encode()
	return u.String()
}

// init checks the schema version and creates the schema when needed.
func (ix *Index) init() error {
	var version int
	if err := ix.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("history: read schema version: %w", err)
	}
	switch {
	case version > schemaVersion:
		return fmt.Errorf("history: index schema %d is newer than %d; rebuild it", version, schemaVersion)
	case version == schemaVersion:
		return nil
	}
	tx, err := ix.db.Begin()
	if err != nil {
		return fmt.Errorf("history: begin schema transaction: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema); err != nil {
		return fmt.Errorf("history: create schema: %w", err)
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
		return fmt.Errorf("history: record schema version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("history: commit schema: %w", err)
	}
	return nil
}

// Path is the absolute path of the index file.
func (ix *Index) Path() string { return ix.path }

// Close closes the database. It is safe to call more than once.
func (ix *Index) Close() error {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if ix.closed {
		return nil
	}
	ix.closed = true
	return ix.db.Close()
}

// checkClosed reports a use after Close instead of letting database/sql panic.
func (ix *Index) checkClosed() error {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if ix.closed {
		return errors.New("history: index is closed")
	}
	return nil
}
