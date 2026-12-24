package localstore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/fileutil"
)

const (
	chatIndexFileName     = "chat-index.json"
	chatIndexDBFileName   = "chat-index.db"
	chatIndexVersion      = 1
	chatItemCacheMaxChats = 64
)

const (
	chatItemsDDL = `CREATE TABLE IF NOT EXISTS chat_items (
		chat_id TEXT NOT NULL,
		position INTEGER NOT NULL,
		item_id TEXT NOT NULL,
		doc_id TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL,
		role TEXT NOT NULL DEFAULT '',
		author TEXT NOT NULL DEFAULT '',
		time_ms INTEGER,
		tool_end_ms INTEGER,
		tool_name TEXT NOT NULL DEFAULT '',
		tool_detail TEXT NOT NULL DEFAULT '',
		tool_summary TEXT NOT NULL DEFAULT '',
		tool_input TEXT,
		tool_done INTEGER NOT NULL DEFAULT 0,
		tool_ok INTEGER NOT NULL DEFAULT 0,
		tool_unknown INTEGER NOT NULL DEFAULT 0,
		is_err INTEGER NOT NULL DEFAULT 0,
		action TEXT NOT NULL DEFAULT '',
		undelivered INTEGER NOT NULL DEFAULT 0,
		subagent INTEGER NOT NULL DEFAULT 0,
		run_id TEXT NOT NULL DEFAULT '',
		exec_state TEXT NOT NULL DEFAULT '',
		exec_attempt INTEGER NOT NULL DEFAULT 0,
		exec_error TEXT NOT NULL DEFAULT '',
		reply_to TEXT NOT NULL DEFAULT '',
		permission_id INTEGER NOT NULL DEFAULT 0,
		permission_state TEXT NOT NULL DEFAULT '',
		permission_note TEXT NOT NULL DEFAULT '',
		permission_error TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (chat_id, position)
	)`
	chatTextDDL = `CREATE TABLE IF NOT EXISTS chat_text (
		chat_id TEXT NOT NULL,
		item_id TEXT NOT NULL,
		item_position INTEGER NOT NULL,
		position INTEGER NOT NULL,
		text TEXT NOT NULL,
		PRIMARY KEY (chat_id, item_id, position)
	)`
	chatFieldsDDL = `CREATE TABLE IF NOT EXISTS chat_fields (
		chat_id TEXT NOT NULL,
		item_id TEXT NOT NULL,
		field TEXT NOT NULL,
		value_json TEXT NOT NULL,
		PRIMARY KEY (chat_id, item_id, field)
	)`
	chatItemsSelect = `SELECT position, item_id, doc_id, kind, role, author, time_ms, tool_end_ms,
		tool_name, tool_detail, tool_summary, tool_input, tool_done, tool_ok, tool_unknown,
		is_err, action, undelivered, subagent, run_id, exec_state, exec_attempt, exec_error,
		reply_to, permission_id, permission_state, permission_note, permission_error
		FROM chat_items WHERE chat_id = ? ORDER BY position`
	chatItemsInsert = `INSERT INTO chat_items (
		chat_id, position, item_id, doc_id, kind, role, author, time_ms, tool_end_ms,
		tool_name, tool_detail, tool_summary, tool_input, tool_done, tool_ok, tool_unknown,
		is_err, action, undelivered, subagent, run_id, exec_state, exec_attempt, exec_error,
		reply_to, permission_id, permission_state, permission_note, permission_error
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
)

type chatImageJSON struct {
	Name        string `json:"name,omitempty"`
	MediaType   string `json:"media_type,omitempty"`
	Data        []byte `json:"data"`
	Placeholder bool   `json:"placeholder,omitempty"`
	BlobID      string `json:"blob_id,omitempty"`
}

type FileStamp struct {
	Bytes   int64 `json:"bytes"`
	MtimeNS int64 `json:"mtime_ns"`
}

func (a *FileStamp) Equal(b *FileStamp) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Bytes == b.Bytes && a.MtimeNS == b.MtimeNS
}

type ChatIndexEntry struct {
	VV             doc.VV     `json:"vv,omitempty"`
	MaxHLC         doc.HLC    `json:"max_hlc,omitempty"`
	Snapshot       *FileStamp `json:"snapshot,omitempty"`
	Ops            *FileStamp `json:"ops,omitempty"`
	BlobIDs        []string   `json:"blob_ids,omitempty"`
	HasActiveExec  bool       `json:"has_active_exec,omitempty"`
	HasRunningExec bool       `json:"has_running_exec,omitempty"`
	Preview        string     `json:"preview,omitempty"`
	HasSummary     bool       `json:"has_summary,omitempty"`
	AssistantTurns int        `json:"assistant_turns,omitempty"`
	LastExecError  string     `json:"last_exec_error,omitempty"`
	PendingAuthors []string   `json:"pending_authors,omitempty"`
}

// HasPendingExecFor reports whether the indexed chat holds a non-running
// user item authored by a device other than deviceID. Legacy index entries
// without summary metadata fall back conservatively to HasActiveExec.
func (e ChatIndexEntry) HasPendingExecFor(deviceID string) bool {
	if !e.HasSummary {
		return e.HasActiveExec
	}
	for _, author := range e.PendingAuthors {
		if author != "" && author != deviceID {
			return true
		}
	}
	return false
}

type chatIndexFile struct {
	Version int                       `json:"version"`
	Chats   map[string]ChatIndexEntry `json:"chats"`
}

type ChatIndex struct {
	mu          sync.RWMutex
	writeMu     sync.Mutex // Always acquire writeMu before mu if both are taken.
	dir         string
	db          *sql.DB
	readDB      *sql.DB
	entries     map[string]ChatIndexEntry
	gens        map[string]uint64
	cachedChats map[string]bool
	invalidated map[string]bool
	dirty       bool
}

func LoadChatIndex(dir string) *ChatIndex {
	idx := &ChatIndex{
		dir:         dir,
		entries:     make(map[string]ChatIndexEntry),
		gens:        make(map[string]uint64),
		cachedChats: make(map[string]bool),
		invalidated: make(map[string]bool),
	}
	db, err := openChatIndexDB(dir)
	if err == nil {
		idx.db = db
		if idx.loadDB() {
			if len(idx.entries) == 0 {
				idx.importLegacy()
			}
			if readDB, rerr := openChatIndexReadDB(dir); rerr == nil {
				idx.readDB = readDB
			}
			return idx
		}
		_ = db.Close()
		idx.db = nil
	}
	idx.loadLegacy()
	return idx
}

func openChatIndexDB(dir string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", filepath.Join(dir, chatIndexDBFileName))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA busy_timeout=5000",
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA temp_store=MEMORY",
	} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	if err := migrateChatItemCacheSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	for _, pragma := range []string{
		`CREATE TABLE IF NOT EXISTS chat_index (chat_id TEXT PRIMARY KEY, entry TEXT NOT NULL)`,
		chatItemsDDL,
		chatTextDDL,
		chatFieldsDDL,
		`CREATE TABLE IF NOT EXISTS chat_item_meta (chat_id TEXT PRIMARY KEY, vv TEXT NOT NULL)`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS chat_fts USING fts5(chat_id UNINDEXED, item_id UNINDEXED, text, role UNINDEXED, time_ms UNINDEXED, tokenize='trigram')`,
		`CREATE TABLE IF NOT EXISTS chat_fts_map (chat_id TEXT NOT NULL, fts_rowid INTEGER NOT NULL, PRIMARY KEY (chat_id, fts_rowid))`,
	} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return db, nil
}

func openChatIndexReadDB(dir string) (*sql.DB, error) {
	u := url.URL{
		Scheme:   "file",
		Path:     filepath.Join(dir, chatIndexDBFileName),
		RawQuery: "mode=ro&_query_only=1&_pragma=busy_timeout(5000)",
	}
	readDB, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	readDB.SetMaxOpenConns(4)
	readDB.SetMaxIdleConns(4)
	var count int
	if err := readDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master`).Scan(&count); err != nil {
		_ = readDB.Close()
		return nil, err
	}
	return readDB, nil
}

func sqliteTableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := make(map[string]bool)
	for rows.Next() {
		var (
			cid       int
			name      string
			typ       string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dfltValue, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return cols, nil
}

func migrateChatItemCacheSchema(db *sql.DB) error {
	cols, err := sqliteTableColumns(db, "chat_items")
	if err != nil {
		return err
	}
	if len(cols) > 0 {
		_, oldJSON := cols["item_json"]
		ftsMapCols, err := sqliteTableColumns(db, "chat_fts_map")
		if err != nil {
			return err
		}
		if oldJSON || !cols["item_id"] || !cols["tool_input"] || len(ftsMapCols) == 0 {
			for _, stmt := range []string{
				`DROP TABLE IF EXISTS chat_items`,
				`DROP TABLE IF EXISTS chat_text`,
				`DROP TABLE IF EXISTS chat_fields`,
				`DROP TABLE IF EXISTS chat_item_meta`,
				`DROP TABLE IF EXISTS chat_fts`,
				`DROP TABLE IF EXISTS chat_fts_map`,
			} {
				if _, err := db.Exec(stmt); err != nil {
					return err
				}
			}
			if _, err := db.Exec(`VACUUM`); err != nil {
				return err
			}
		}
	}
	return nil
}

func (idx *ChatIndex) loadDB() bool {
	rows, err := idx.db.Query(`SELECT chat_id, entry FROM chat_index`)
	if err != nil {
		return false
	}
	defer rows.Close()
	entries := make(map[string]ChatIndexEntry)
	for rows.Next() {
		var chatID, raw string
		if err := rows.Scan(&chatID, &raw); err != nil {
			return false
		}
		var entry ChatIndexEntry
		if err := json.Unmarshal([]byte(raw), &entry); err != nil {
			continue
		}
		entries[chatID] = entry
	}
	if err := rows.Err(); err != nil {
		return false
	}
	metaRows, err := idx.db.Query(`SELECT chat_id FROM chat_item_meta`)
	if err != nil {
		return false
	}
	defer metaRows.Close()
	cached := make(map[string]bool)
	for metaRows.Next() {
		var chatID string
		if err := metaRows.Scan(&chatID); err != nil {
			return false
		}
		cached[chatID] = true
	}
	if err := metaRows.Err(); err != nil {
		return false
	}
	idx.entries = entries
	idx.cachedChats = cached
	return true
}

func (idx *ChatIndex) importLegacy() {
	raw, err := os.ReadFile(filepath.Join(idx.dir, chatIndexFileName))
	if err != nil {
		return
	}
	var decoded chatIndexFile
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.Version != chatIndexVersion || decoded.Chats == nil {
		return
	}
	idx.entries = decoded.Chats
	idx.dirty = true
	if err := idx.Save(); err != nil {
		return
	}
	_ = os.Rename(filepath.Join(idx.dir, chatIndexFileName), filepath.Join(idx.dir, chatIndexFileName+".migrated"))
}

func (idx *ChatIndex) loadLegacy() {
	raw, err := os.ReadFile(filepath.Join(idx.dir, chatIndexFileName))
	if err != nil {
		return
	}
	var decoded chatIndexFile
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.Version != chatIndexVersion {
		return
	}
	if decoded.Chats != nil {
		idx.entries = decoded.Chats
	}
}

func (idx *ChatIndex) Close() error {
	if idx == nil {
		return nil
	}
	idx.writeMu.Lock()
	defer idx.writeMu.Unlock()
	idx.mu.Lock()
	readDB := idx.readDB
	db := idx.db
	idx.readDB = nil
	idx.db = nil
	idx.mu.Unlock()
	// Close readers before writer so WAL checkpoint/cleanup succeeds cleanly.
	var firstErr error
	if readDB != nil {
		if err := readDB.Close(); err != nil {
			firstErr = err
		}
	}
	if db != nil {
		if err := db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func checkIndexDSN(path string) string {
	dsn := "file:" + path + "?mode=ro"
	if _, err := os.Stat(path + "-wal"); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(path + "-shm"); errors.Is(err, os.ErrNotExist) {
			dsn += "&immutable=1"
		}
	}
	return dsn
}

func CheckChatIndex(dir string) error {
	path := filepath.Join(dir, chatIndexDBFileName)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	db, err := sql.Open("sqlite", checkIndexDSN(path))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var result string
	if err := db.QueryRow(`PRAGMA quick_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("chat index: %s", result)
	}
	return nil
}

func StatFile(path string) (*FileStamp, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return &FileStamp{
		Bytes:   info.Size(),
		MtimeNS: info.ModTime().UnixNano(),
	}, nil
}

func (idx *ChatIndex) ValidEntry(store *doc.Store, chatID string) (ChatIndexEntry, bool) {
	if idx == nil || store == nil || chatID == "" {
		return ChatIndexEntry{}, false
	}
	idx.mu.RLock()
	entry, ok := idx.entries[chatID]
	idx.mu.RUnlock()
	if !ok {
		return ChatIndexEntry{}, false
	}
	snapStamp, err := StatFile(store.ChatSnapshotPath(chatID))
	if err != nil {
		return ChatIndexEntry{}, false
	}
	opsStamp, err := StatFile(store.ChatOpsPath(chatID))
	if err != nil {
		return ChatIndexEntry{}, false
	}
	if !entry.Snapshot.Equal(snapStamp) || !entry.Ops.Equal(opsStamp) {
		return ChatIndexEntry{}, false
	}
	return cloneChatIndexEntry(entry), true
}

func (idx *ChatIndex) UpdateFromDoc(store *doc.Store, chatID string, chat *doc.ChatDoc) {
	if idx == nil || store == nil || chat == nil || chatID == "" {
		return
	}
	snapStamp, err := StatFile(store.ChatSnapshotPath(chatID))
	if err != nil {
		return
	}
	opsStamp, err := StatFile(store.ChatOpsPath(chatID))
	if err != nil {
		return
	}
	entry := BuildChatIndexEntry(chat, snapStamp, opsStamp)
	idx.mu.Lock()
	idx.entries[chatID] = entry
	idx.dirty = true
	idx.mu.Unlock()
}

func BuildChatIndexEntry(chat *doc.ChatDoc, snapStamp, opsStamp *FileStamp) ChatIndexEntry {
	vv := make(doc.VV, len(chat.VV))
	for k, v := range chat.VV {
		vv[k] = v
	}
	var maxHLC doc.HLC
	var hasActive, hasRunning bool
	var pendingAuthorSet map[string]struct{}
	for _, item := range chat.Items {
		if item == nil {
			continue
		}
		if item.HLC.Compare(maxHLC) > 0 {
			maxHLC = item.HLC
		}
		for _, ch := range item.Text {
			if ch.HLC.Compare(maxHLC) > 0 {
				maxHLC = ch.HLC
			}
		}
		for _, f := range item.Fields {
			if f.Stamp.HLC.Compare(maxHLC) > 0 {
				maxHLC = f.Stamp.HLC
			}
		}
		if item.Exec != nil {
			if item.Exec.Stamp.HLC.Compare(maxHLC) > 0 {
				maxHLC = item.Exec.Stamp.HLC
			}
			switch item.Exec.State {
			case "running":
				hasRunning = true
				hasActive = true
			case "", "queued", "waiting_blob":
				hasActive = true
				if item.Kind == "user" && item.Author != "" {
					if pendingAuthorSet == nil {
						pendingAuthorSet = make(map[string]struct{})
					}
					pendingAuthorSet[item.Author] = struct{}{}
				}
			}
		} else if item.Kind == "user" {
			hasActive = true
			if item.Author != "" {
				if pendingAuthorSet == nil {
					pendingAuthorSet = make(map[string]struct{})
				}
				pendingAuthorSet[item.Author] = struct{}{}
			}
		}
	}
	var pendingAuthors []string
	if len(pendingAuthorSet) > 0 {
		pendingAuthors = make([]string, 0, len(pendingAuthorSet))
		for author := range pendingAuthorSet {
			pendingAuthors = append(pendingAuthors, author)
		}
		sort.Strings(pendingAuthors)
	}
	items := chatItemsFromDoc(chat)
	// HasRunningExec above is computed from the raw doc items; the summary's
	// own exec-running is the same fact over converted items and is not
	// needed here.
	preview, assistantTurns, lastExecError, _ := core.ChatBoardSummary(items)
	blobs := chat.ReferencedBlobIDs()
	sort.Strings(blobs)
	return ChatIndexEntry{
		VV:             vv,
		MaxHLC:         maxHLC,
		Snapshot:       snapStamp,
		Ops:            opsStamp,
		BlobIDs:        blobs,
		HasActiveExec:  hasActive,
		HasRunningExec: hasRunning,
		Preview:        preview,
		HasSummary:     true,
		AssistantTurns: assistantTurns,
		LastExecError:  lastExecError,
		PendingAuthors: pendingAuthors,
	}
}

// DeleteMeta removes chatID from the in-memory index entries without touching SQLite.
func (idx *ChatIndex) DeleteMeta(chatID string) {
	if idx == nil || chatID == "" {
		return
	}
	idx.mu.Lock()
	if _, ok := idx.entries[chatID]; ok {
		delete(idx.entries, chatID)
		idx.dirty = true
	}
	idx.mu.Unlock()
}

func (idx *ChatIndex) Delete(chatID string) {
	if idx == nil || chatID == "" {
		return
	}
	idx.DeleteMeta(chatID)
	_ = idx.InvalidateChatItems(chatID)
}

func (idx *ChatIndex) Reset() {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	idx.entries = make(map[string]ChatIndexEntry)
	idx.gens = make(map[string]uint64)
	idx.cachedChats = make(map[string]bool)
	idx.invalidated = make(map[string]bool)
	idx.dirty = true
	idx.mu.Unlock()
}

// Dirty reports whether the in-memory index entries have unsaved changes.
func (idx *ChatIndex) Dirty() bool {
	if idx == nil {
		return false
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.dirty
}

func (idx *ChatIndex) Save() error {
	if idx == nil || idx.dir == "" {
		return nil
	}
	idx.mu.Lock()
	if !idx.dirty {
		idx.mu.Unlock()
		return nil
	}
	snap := make(map[string]ChatIndexEntry, len(idx.entries))
	for k, v := range idx.entries {
		snap[k] = cloneChatIndexEntry(v)
	}
	hasDB := idx.db != nil
	idx.dirty = false
	idx.mu.Unlock()

	if !hasDB {
		if err := idx.saveJSON(snap); err != nil {
			idx.markDirty()
			return err
		}
		return nil
	}
	idx.writeMu.Lock()
	db := idx.dbHandle()
	if db == nil {
		idx.writeMu.Unlock()
		return nil
	}
	err := saveIndexDB(db, snap)
	idx.writeMu.Unlock()
	if err != nil {
		idx.markDirty()
		return err
	}
	return nil
}

func saveIndexDB(db *sql.DB, snap map[string]ChatIndexEntry) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM chat_index`); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO chat_index (chat_id, entry) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for id, entry := range snap {
		raw, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		if _, err := stmt.Exec(id, string(raw)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (idx *ChatIndex) saveJSON(snap map[string]ChatIndexEntry) error {
	data, err := json.Marshal(chatIndexFile{
		Version: chatIndexVersion,
		Chats:   snap,
	})
	if err != nil {
		return err
	}
	path := filepath.Join(idx.dir, chatIndexFileName)
	return fileutil.WriteFileAtomic(path, data, fileutil.AtomicWriteOptions{
		Perm:   0o600,
		Fixed:  true,
		NoSync: true,
	})
}

func (idx *ChatIndex) dbHandle() *sql.DB {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.db
}

func (idx *ChatIndex) isInvalidated(chatID string) bool {
	if idx == nil || chatID == "" {
		return false
	}
	idx.mu.RLock()
	inv := idx.invalidated[chatID]
	idx.mu.RUnlock()
	return inv
}

func sameVV(a, b doc.VV) bool {
	if len(a) != len(b) {
		return false
	}
	for device, seq := range a {
		if b[device] != seq {
			return false
		}
	}
	return true
}

func (idx *ChatIndex) LoadChatItems(chatID string, vv doc.VV) ([]core.ChatItem, bool) {
	if idx == nil || chatID == "" {
		return nil, false
	}
	idx.mu.RLock()
	db := idx.readDB
	if db == nil {
		db = idx.db
	}
	cachedOK := idx.cachedChats[chatID] && !idx.invalidated[chatID]
	genBefore := idx.gens[chatID]
	idx.mu.RUnlock()
	if db == nil || !cachedOK {
		return nil, false
	}
	var rawVV string
	if err := db.QueryRow(`SELECT vv FROM chat_item_meta WHERE chat_id = ?`, chatID).Scan(&rawVV); err != nil {
		return nil, false
	}
	var cached doc.VV
	if err := json.Unmarshal([]byte(rawVV), &cached); err != nil || !sameVV(cached, vv) {
		return nil, false
	}
	rows, err := db.Query(chatItemsSelect, chatID)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	items := make([]core.ChatItem, 0, 8)
	for rows.Next() {
		var (
			position                                 int
			kind, role, author                       string
			timeMS, toolEndMS                        sql.NullInt64
			toolInput                                sql.NullString
			toolDone, toolOK, toolUnknown            int
			isErr, undelivered, subagent             int
			execAttempt, permissionID                int
			execState, execError                     string
			permissionState, permissionNote, permErr string
			item                                     core.ChatItem
		)
		if err := rows.Scan(&position, &item.ID, &item.DocID, &kind, &role, &author,
			&timeMS, &toolEndMS, &item.ToolName, &item.ToolDetail, &item.ToolSummary,
			&toolInput, &toolDone, &toolOK, &toolUnknown, &isErr, &item.Action,
			&undelivered, &subagent, &item.RunID, &execState, &execAttempt, &execError,
			&item.ReplyTo, &permissionID, &permissionState, &permissionNote, &permErr); err != nil {
			return nil, false
		}
		item.Kind = core.ChatKind(kind)
		if timeMS.Valid {
			item.Time = time.UnixMilli(timeMS.Int64)
		}
		if toolEndMS.Valid {
			item.ToolEnd = time.UnixMilli(toolEndMS.Int64)
		}
		if toolInput.Valid {
			raw := strings.TrimSpace(toolInput.String)
			if raw != "" && raw != "null" {
				if !json.Valid([]byte(raw)) {
					return nil, false
				}
				item.ToolInput = json.RawMessage(raw)
			}
		}
		item.ToolDone = toolDone != 0
		item.ToolOK = toolOK != 0
		item.ToolUnknown = toolUnknown != 0
		item.IsErr = isErr != 0
		item.Undelivered = undelivered != 0
		item.Subagent = subagent != 0
		item.ExecState = execState
		item.ExecAttempt = execAttempt
		item.ExecError = execError
		item.PermissionID = permissionID
		item.PermissionState = permissionState
		item.PermissionNote = permissionNote
		item.PermissionError = permErr
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, false
	}
	if len(items) == 0 {
		return nil, false
	}
	byID := make(map[string]int, len(items))
	for i := range items {
		byID[items[i].ID] = i
	}
	if !loadChatItemText(db, chatID, items, byID) {
		return nil, false
	}
	if !loadChatItemFields(db, chatID, items, byID) {
		return nil, false
	}
	idx.mu.RLock()
	stillValid := idx.gens[chatID] == genBefore && idx.cachedChats[chatID] && !idx.invalidated[chatID]
	idx.mu.RUnlock()
	if !stillValid {
		return nil, false
	}
	return items, true
}

func loadChatItemText(db *sql.DB, chatID string, items []core.ChatItem, byID map[string]int) bool {
	rows, err := db.Query(`SELECT item_id, text FROM chat_text WHERE chat_id = ? ORDER BY item_position, position`, chatID)
	if err != nil {
		return false
	}
	defer rows.Close()
	blocks := make(map[string]*strings.Builder)
	for rows.Next() {
		var itemID, text string
		if err := rows.Scan(&itemID, &text); err != nil {
			return false
		}
		if _, ok := byID[itemID]; !ok {
			continue
		}
		builder := blocks[itemID]
		if builder == nil {
			builder = &strings.Builder{}
			blocks[itemID] = builder
		}
		builder.WriteString(text)
	}
	if err := rows.Err(); err != nil {
		return false
	}
	for id, builder := range blocks {
		items[byID[id]].Text = builder.String()
	}
	return true
}

func loadChatItemFields(db *sql.DB, chatID string, items []core.ChatItem, byID map[string]int) bool {
	rows, err := db.Query(`SELECT item_id, field, value_json FROM chat_fields WHERE chat_id = ?`, chatID)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var itemID, field, valueJSON string
		if err := rows.Scan(&itemID, &field, &valueJSON); err != nil {
			return false
		}
		i, ok := byID[itemID]
		if !ok {
			continue
		}
		switch field {
		case "images":
			var stored []chatImageJSON
			if err := json.Unmarshal([]byte(valueJSON), &stored); err != nil {
				return false
			}
			images := make([]core.ChatImage, 0, len(stored))
			for _, image := range stored {
				images = append(images, core.ChatImage{
					Name:        image.Name,
					MediaType:   image.MediaType,
					Data:        image.Data,
					Placeholder: image.Placeholder,
					BlobID:      image.BlobID,
				})
			}
			items[i].Images = images
		case "files":
			var stored []chatFileRefJSON
			if err := json.Unmarshal([]byte(valueJSON), &stored); err != nil {
				return false
			}
			files := make([]core.ChatFileRef, 0, len(stored))
			for _, ref := range stored {
				files = append(files, core.ChatFileRef{
					Path:           ref.Path,
					Dir:            ref.Dir,
					Line:           ref.Line,
					Tool:           ref.Tool,
					Counted:        ref.Counted,
					Added:          ref.Added,
					Deleted:        ref.Deleted,
					Patch:          ref.Patch,
					BeforeSnapshot: ref.BeforeSnapshot,
					AfterSnapshot:  ref.AfterSnapshot,
					BeforeText:     ref.BeforeText,
					AfterText:      ref.AfterText,
					Confidence:     ref.Confidence,
					Truncated:      ref.Truncated,
				})
			}
			items[i].Files = files
		case "questions":
			var stored []chatQuestionJSON
			if err := json.Unmarshal([]byte(valueJSON), &stored); err != nil {
				return false
			}
			questions := make([]core.ChatQuestion, 0, len(stored))
			for _, question := range stored {
				options := make([]core.ChatQuestionOption, 0, len(question.Options))
				for _, option := range question.Options {
					options = append(options, core.ChatQuestionOption{
						Label:       option.Label,
						Description: option.Description,
					})
				}
				questions = append(questions, core.ChatQuestion{
					Header:      question.Header,
					Question:    question.Question,
					MultiSelect: question.MultiSelect,
					Options:     options,
				})
			}
			items[i].Questions = questions
		case "question_answers":
			var stored map[string]string
			if err := json.Unmarshal([]byte(valueJSON), &stored); err != nil {
				return false
			}
			answers := make(map[string]string, len(stored))
			for key, value := range stored {
				answers[key] = value
			}
			items[i].QuestionAnswers = answers
		case "file_origin":
			var origin core.ChatFileOrigin
			if err := json.Unmarshal([]byte(valueJSON), &origin); err != nil {
				return false
			}
			items[i].FileOrigin = origin
		}
	}
	return rows.Err() == nil
}

type ChatSearchHit struct {
	ChatID string
	ItemID string
	Text   string
	Role   string
	TimeMS int64
}

func ftsQuery(raw string) string {
	terms := strings.Fields(raw)
	quoted := make([]string, 0, len(terms))
	for _, term := range terms {
		term = strings.ReplaceAll(term, `"`, `""`)
		if term == "" {
			continue
		}
		quoted = append(quoted, `"`+term+`"`)
	}
	return strings.Join(quoted, " AND ")
}

func (idx *ChatIndex) SearchChatItems(query string, limit int) ([]ChatSearchHit, bool, error) {
	if idx == nil {
		return nil, false, nil
	}
	idx.mu.RLock()
	db := idx.readDB
	if db == nil {
		db = idx.db
	}
	invCount := len(idx.invalidated)
	idx.mu.RUnlock()
	if db == nil {
		return nil, false, nil
	}
	match := ftsQuery(query)
	if match == "" {
		return nil, false, nil
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	queryLimit := limit
	if invCount > 0 {
		queryLimit = limit*2 + 16
		if queryLimit > 400 {
			queryLimit = 400
		}
	}
	rows, err := db.Query(`SELECT chat_id, item_id, text, role, time_ms FROM chat_fts WHERE chat_fts MATCH ? LIMIT ?`, match, queryLimit)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	hits := make([]ChatSearchHit, 0, limit)
	for rows.Next() {
		var hit ChatSearchHit
		if err := rows.Scan(&hit.ChatID, &hit.ItemID, &hit.Text, &hit.Role, &hit.TimeMS); err != nil {
			return nil, false, err
		}
		if idx.isInvalidated(hit.ChatID) {
			continue
		}
		hits = append(hits, hit)
		if len(hits) == limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return hits, len(hits) > 0, nil
}

func (idx *ChatIndex) HasChatItems(chatID string) bool {
	if idx == nil || chatID == "" {
		return false
	}
	idx.mu.RLock()
	ok := idx.db != nil && idx.cachedChats[chatID] && !idx.invalidated[chatID]
	idx.mu.RUnlock()
	return ok
}

func chatItemFTSText(item core.ChatItem) string {
	toolSummary := core.BotHistoryTruncateOutput(item.ToolSummary)
	toolInput := core.TruncateRunes(string(item.ToolInput), core.BotHistoryToolsFieldMaxRunes)
	parts := []string{item.Text, item.ToolName, item.ToolDetail, toolSummary, toolInput}
	kept := parts[:0]
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, " ")
}

func deleteChatFTS(tx *sql.Tx, chatID string) error {
	if _, err := tx.Exec(`DELETE FROM chat_fts WHERE rowid IN (SELECT fts_rowid FROM chat_fts_map WHERE chat_id = ?)`, chatID); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM chat_fts_map WHERE chat_id = ?`, chatID)
	return err
}

func (idx *ChatIndex) StoreChatItems(chatID string, items []core.ChatItem, vv doc.VV) error {
	if idx == nil || chatID == "" {
		return nil
	}
	rawVV, err := json.Marshal(vv)
	if err != nil {
		return err
	}
	idx.writeMu.Lock()
	defer idx.writeMu.Unlock()
	db := idx.dbHandle()
	if db == nil {
		return nil
	}
	genBefore := idx.ChatItemsGeneration(chatID)
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, table := range []string{"chat_items", "chat_text", "chat_fields", "chat_item_meta"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE chat_id = ?`, chatID); err != nil {
			return err
		}
	}
	if err := deleteChatFTS(tx, chatID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO chat_item_meta (chat_id, vv) VALUES (?, ?)`, chatID, string(rawVV)); err != nil {
		return err
	}
	stmt, err := tx.Prepare(chatItemsInsert)
	if err != nil {
		return err
	}
	defer stmt.Close()
	textStmt, err := tx.Prepare(`INSERT INTO chat_text (chat_id, item_id, item_position, position, text) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer textStmt.Close()
	fieldStmt, err := tx.Prepare(`INSERT INTO chat_fields (chat_id, item_id, field, value_json) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer fieldStmt.Close()
	fts, err := tx.Prepare(`INSERT INTO chat_fts (chat_id, item_id, text, role, time_ms) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer fts.Close()
	ftsMap, err := tx.Prepare(`INSERT INTO chat_fts_map (chat_id, fts_rowid) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer ftsMap.Close()
	for i, item := range items {
		var timeMS, toolEndMS any
		if !item.Time.IsZero() {
			timeMS = item.Time.UnixMilli()
		}
		if !item.ToolEnd.IsZero() {
			toolEndMS = item.ToolEnd.UnixMilli()
		}
		var toolInput any
		if len(item.ToolInput) > 0 && string(item.ToolInput) != "null" {
			if !json.Valid(item.ToolInput) {
				return fmt.Errorf("chat index: item %s tool input is not JSON", item.ID)
			}
			toolInput = string(item.ToolInput)
		}
		if _, err := stmt.Exec(chatID, i, item.ID, item.DocID, string(item.Kind), string(item.Kind), "",
			timeMS, toolEndMS, item.ToolName, item.ToolDetail, item.ToolSummary, toolInput,
			sqliteBool(item.ToolDone), sqliteBool(item.ToolOK), sqliteBool(item.ToolUnknown),
			sqliteBool(item.IsErr), item.Action, sqliteBool(item.Undelivered), sqliteBool(item.Subagent),
			item.RunID, item.ExecState, item.ExecAttempt, item.ExecError, item.ReplyTo,
			item.PermissionID, item.PermissionState, item.PermissionNote, item.PermissionError); err != nil {
			return err
		}
		if item.Text != "" {
			if _, err := textStmt.Exec(chatID, item.ID, i, 0, item.Text); err != nil {
				return err
			}
		}
		if item.Images != nil {
			if err := storeChatField(fieldStmt, chatID, item.ID, "images", chatImagesJSONValue(item.Images)); err != nil {
				return err
			}
		}
		if item.Files != nil {
			if err := storeChatField(fieldStmt, chatID, item.ID, "files", chatFileRefsJSONValue(item.Files)); err != nil {
				return err
			}
		}
		if item.Questions != nil {
			if err := storeChatField(fieldStmt, chatID, item.ID, "questions", chatQuestionsJSONValue(item.Questions)); err != nil {
				return err
			}
		}
		if item.QuestionAnswers != nil {
			if err := storeChatField(fieldStmt, chatID, item.ID, "question_answers", item.QuestionAnswers); err != nil {
				return err
			}
		}
		if item.FileOrigin != (core.ChatFileOrigin{}) {
			if err := storeChatField(fieldStmt, chatID, item.ID, "file_origin", item.FileOrigin); err != nil {
				return err
			}
		}
		text := chatItemFTSText(item)
		if text == "" {
			continue
		}
		var ftsTimeMS int64
		if !item.Time.IsZero() {
			ftsTimeMS = item.Time.UnixMilli()
		}
		res, err := fts.Exec(chatID, item.ID, text, string(item.Kind), ftsTimeMS)
		if err != nil {
			return err
		}
		rowid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := ftsMap.Exec(chatID, rowid); err != nil {
			return err
		}
	}
	victims, err := evictChatItems(tx)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	idx.mu.Lock()
	for _, victim := range victims {
		delete(idx.cachedChats, victim)
		delete(idx.invalidated, victim)
	}
	if idx.cachedChats == nil {
		idx.cachedChats = make(map[string]bool)
	}
	if idx.invalidated == nil {
		idx.invalidated = make(map[string]bool)
	}
	idx.cachedChats[chatID] = true
	if idx.gens[chatID] == genBefore {
		delete(idx.invalidated, chatID)
	} else {
		idx.invalidated[chatID] = true
	}
	idx.mu.Unlock()
	return nil
}

func sqliteBool(value bool) int {
	if value {
		return 1
	}
	return 0
}

func storeChatField(stmt *sql.Stmt, chatID, itemID, field string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = stmt.Exec(chatID, itemID, field, string(raw))
	return err
}

func chatImagesJSONValue(images []core.ChatImage) []chatImageJSON {
	out := make([]chatImageJSON, 0, len(images))
	for _, image := range images {
		out = append(out, chatImageJSON{
			Name:        image.Name,
			MediaType:   image.MediaType,
			Data:        image.Data,
			Placeholder: image.Placeholder,
			BlobID:      image.BlobID,
		})
	}
	return out
}

func chatFileRefsJSONValue(refs []core.ChatFileRef) []chatFileRefJSON {
	out := make([]chatFileRefJSON, 0, len(refs))
	for _, ref := range refs {
		out = append(out, chatFileRefJSON{
			Path:           ref.Path,
			Dir:            ref.Dir,
			Line:           ref.Line,
			Tool:           ref.Tool,
			Counted:        ref.Counted,
			Added:          ref.Added,
			Deleted:        ref.Deleted,
			Patch:          ref.Patch,
			BeforeSnapshot: ref.BeforeSnapshot,
			AfterSnapshot:  ref.AfterSnapshot,
			BeforeText:     ref.BeforeText,
			AfterText:      ref.AfterText,
			Confidence:     ref.Confidence,
			Truncated:      ref.Truncated,
		})
	}
	return out
}

func chatQuestionsJSONValue(questions []core.ChatQuestion) []chatQuestionJSON {
	out := make([]chatQuestionJSON, 0, len(questions))
	for _, question := range questions {
		options := make([]chatQuestionOptionJSON, 0, len(question.Options))
		for _, option := range question.Options {
			options = append(options, chatQuestionOptionJSON{
				Label:       option.Label,
				Description: option.Description,
			})
		}
		out = append(out, chatQuestionJSON{
			Header:      question.Header,
			Question:    question.Question,
			MultiSelect: question.MultiSelect,
			Options:     options,
		})
	}
	return out
}

func evictChatItems(tx *sql.Tx) ([]string, error) {
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM chat_item_meta`).Scan(&count); err != nil {
		return nil, err
	}
	excess := count - chatItemCacheMaxChats
	if excess <= 0 {
		return nil, nil
	}
	rows, err := tx.Query(`SELECT chat_id FROM chat_item_meta ORDER BY rowid ASC LIMIT ?`, excess)
	if err != nil {
		return nil, err
	}
	victims := make([]string, 0, excess)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		victims = append(victims, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, victim := range victims {
		for _, table := range []string{"chat_items", "chat_text", "chat_fields", "chat_item_meta"} {
			if _, err := tx.Exec(`DELETE FROM `+table+` WHERE chat_id = ?`, victim); err != nil {
				return nil, err
			}
		}
		if err := deleteChatFTS(tx, victim); err != nil {
			return nil, err
		}
	}
	return victims, nil
}

func (idx *ChatIndex) ChatItemsGeneration(chatID string) uint64 {
	if idx == nil || chatID == "" {
		return 0
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.gens[chatID]
}

func (idx *ChatIndex) bumpChatItemsGeneration(chatID string) {
	if idx == nil || chatID == "" {
		return
	}
	idx.mu.Lock()
	if idx.gens == nil {
		idx.gens = make(map[string]uint64)
	}
	idx.gens[chatID]++
	if idx.cachedChats[chatID] {
		if idx.invalidated == nil {
			idx.invalidated = make(map[string]bool)
		}
		idx.invalidated[chatID] = true
	}
	idx.mu.Unlock()
}

// MarkChatItemsInvalid bumps chatID's cache generation and marks any cached
// SQLite entry invalid in O(1) without touching disk. It returns true when
// SQLite rows may still need asynchronous cleanup.
func (idx *ChatIndex) MarkChatItemsInvalid(chatID string) bool {
	if idx == nil || chatID == "" {
		return false
	}
	idx.mu.Lock()
	if idx.gens == nil {
		idx.gens = make(map[string]uint64)
	}
	idx.gens[chatID]++
	wasCached := idx.cachedChats[chatID] || idx.invalidated[chatID]
	if idx.cachedChats[chatID] {
		if idx.invalidated == nil {
			idx.invalidated = make(map[string]bool)
		}
		idx.invalidated[chatID] = true
	}
	idx.mu.Unlock()
	return wasCached
}

func (idx *ChatIndex) InvalidateChatItems(chatID string) error {
	if !idx.MarkChatItemsInvalid(chatID) {
		return nil
	}
	return idx.clearChatItems(chatID)
}

func (idx *ChatIndex) clearChatItems(chatID string) error {
	if idx == nil || chatID == "" {
		return nil
	}
	idx.writeMu.Lock()
	defer idx.writeMu.Unlock()
	idx.mu.RLock()
	db := idx.db
	shouldClear := idx.cachedChats[chatID] || idx.invalidated[chatID]
	genBefore := idx.gens[chatID]
	idx.mu.RUnlock()
	if db == nil || !shouldClear {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, table := range []string{"chat_items", "chat_text", "chat_fields", "chat_item_meta"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE chat_id = ?`, chatID); err != nil {
			return err
		}
	}
	if err := deleteChatFTS(tx, chatID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	idx.mu.Lock()
	delete(idx.cachedChats, chatID)
	if idx.gens[chatID] == genBefore {
		delete(idx.invalidated, chatID)
	}
	idx.mu.Unlock()
	return nil
}

func (idx *ChatIndex) markDirty() {
	idx.mu.Lock()
	idx.dirty = true
	idx.mu.Unlock()
}

func cloneChatIndexEntry(e ChatIndexEntry) ChatIndexEntry {
	cp := e
	if len(e.VV) > 0 {
		cp.VV = make(doc.VV, len(e.VV))
		for k, v := range e.VV {
			cp.VV[k] = v
		}
	}
	if e.Snapshot != nil {
		s := *e.Snapshot
		cp.Snapshot = &s
	}
	if e.Ops != nil {
		o := *e.Ops
		cp.Ops = &o
	}
	if len(e.BlobIDs) > 0 {
		cp.BlobIDs = append([]string(nil), e.BlobIDs...)
	}
	if len(e.PendingAuthors) > 0 {
		cp.PendingAuthors = append([]string(nil), e.PendingAuthors...)
	}
	return cp
}
