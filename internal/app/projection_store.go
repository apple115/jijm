package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"jijm/internal/blobstore"
	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/remote"
)

const (
	projectionDBFile      = "projection.db"
	projectionBlobLimit   = 512 << 20
	projectionDeviceKey   = "device"
	projectionChatsKey    = "chats"
	projectionProjectKey  = "projects"
	projectionDeletedKey  = "deleted"
	projectionPresetsKey  = "presets"
	projectionCommandsKey = "commands_cache"
	projectionChatsVer    = "chats_version"
	projectionProjVer     = "projects_version"
	// projectionChatVersionPrefix keys the last projection version applied
	// per chat. It is written after that version's rows, so a version never
	// claims rows the cache does not hold.
	projectionChatVersionPrefix = "chat_version:"
	projectionChatRepairKey     = "chat_version_repair"
	// pendingDocDeletesKey holds the JSON string array of chat ids whose
	// chat.doc_delete tombstone still has to reach the owning host.
	pendingDocDeletesKey = "pending_doc_deletes"
	// pendingPresentationsKey holds the JSON object array of archive/title
	// changes made while the owning host was offline (or whose send failed
	// transiently), replayed on the next online transition.
	pendingPresentationsKey = "pending_presentations"
	outboxQueued            = "queued"
	outboxSending           = "sending"
	outboxSent              = "sent"
	outboxFailed            = "error"
	outboxItemPrefix        = "outbox:"
)

type projectionOutboxEntry struct {
	ID          string                 `json:"id"`
	ChatID      string                 `json:"chat_id"`
	HostID      string                 `json:"host_id"`
	ProjectID   string                 `json:"project_id"`
	ItemID      string                 `json:"item_id"`
	Text        string                 `json:"text"`
	Images      []projectionImage      `json:"images,omitempty"`
	Attachments []projectionAttachment `json:"attachments,omitempty"`
	CreatedMS   int64                  `json:"created_ms"`
	State       string                 `json:"state"`
	Error       string                 `json:"error,omitempty"`
	Attempt     int                    `json:"attempt"`
}

type projectionImage struct {
	BlobID    string `json:"blob_id,omitempty"`
	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type"`
	// Data is read only for outbox rows queued by older builds. New rows keep
	// the bytes in the document blob store and queue just the content address.
	Data []byte `json:"data,omitempty"`
}

type projectionAttachment struct {
	BlobID    string `json:"blob_id,omitempty"`
	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Data      []byte `json:"data,omitempty"`
}

// pendingPresentation is one queued chat.presentation change: the chat id
// plus whichever of title/archived the person changed while offline.
type pendingPresentation struct {
	ChatID   string  `json:"chat_id"`
	Title    *string `json:"title,omitempty"`
	Archived *bool   `json:"archived,omitempty"`
}

type projectionDeleted struct {
	Chats    map[string]bool `json:"chats,omitempty"`
	Projects map[string]bool `json:"projects,omitempty"`
}

type projectionProjectsFile struct {
	Projects []core.ProjectWire `json:"projects"`
}

type projectionStore struct {
	dir   string
	db    *sql.DB
	blobs *blobstore.Store

	mu        sync.Mutex
	closed    bool
	deviceID  string
	workspace string
	hostID    string

	chats           []core.Chat
	chatsVersion    uint64
	projects        []core.Project
	projectsVersion uint64
	deletedChats    map[string]bool
	deletedProjects map[string]bool
	presets         []core.TerminalPreset
	commandsCache   map[string][]claude.SlashCommand

	docHook func(string)

	// pendingMu serialises read-modify-write cycles on the pending host
	// write queues (doc deletes and presentations) so a queue append from
	// the UI loop and a removal from a flush goroutine cannot lose entries.
	pendingMu sync.Mutex

	itemMu      sync.Mutex
	items       map[string][]core.ChatItem
	itemsLoaded map[string]bool
	itemPending map[string][]core.ChatItem
	// versionPending holds projection versions waiting for the item loop,
	// which writes them after the rows they belong to.
	versionPending map[string]uint64
	itemWake       chan struct{}
	itemDone       chan struct{}
	itemClosed     bool
}

func openProjectionStore(dir string) (*projectionStore, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("projection: empty cache directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("projection: create cache directory: %w", err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, projectionDBFile))
	if err != nil {
		return nil, fmt.Errorf("projection: open cache: %w", err)
	}
	db.SetMaxOpenConns(1)
	blobs, err := blobstore.Open(filepath.Join(dir, "blobs"), projectionBlobLimit)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("projection: open blob cache: %w", err)
	}
	p := &projectionStore{
		dir:             dir,
		db:              db,
		blobs:           blobs,
		deletedChats:    make(map[string]bool),
		deletedProjects: make(map[string]bool),
		commandsCache:   make(map[string][]claude.SlashCommand),
		items:           make(map[string][]core.ChatItem),
		itemsLoaded:     make(map[string]bool),
		itemPending:     make(map[string][]core.ChatItem),
		versionPending:  make(map[string]uint64),
		itemWake:        make(chan struct{}, 1),
		itemDone:        make(chan struct{}),
	}
	if err := p.migrate(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("projection: initialize cache: %w", err)
	}
	if err := p.load(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("projection: load cache: %w", err)
	}
	if p.deviceID == "" {
		p.deviceID = newProjectionHexID()
		_ = p.setKV(projectionDeviceKey, []byte(p.deviceID))
	}
	_, _ = p.db.Exec(`UPDATE outbox SET state = ? WHERE state = ?`, outboxQueued, outboxSending)
	_, _ = p.db.Exec(`DELETE FROM outbox WHERE state = ? AND created_ms < ?`, outboxSent, time.Now().Add(-7*24*time.Hour).UnixMilli())
	go p.itemLoop()
	return p, nil
}

func newProjectionHexID() string { return core.NewHexID(8) }

func (p *projectionStore) migrate() error {
	for _, stmt := range []string{
		"PRAGMA busy_timeout=5000",
		"PRAGMA journal_mode=WAL",
		`CREATE TABLE IF NOT EXISTS kv (key TEXT PRIMARY KEY, value BLOB NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS chat_items (chat_id TEXT NOT NULL, position INTEGER NOT NULL, item_json TEXT NOT NULL, PRIMARY KEY (chat_id, position))`,
		`CREATE TABLE IF NOT EXISTS outbox (id TEXT PRIMARY KEY, chat_id TEXT NOT NULL, host_id TEXT NOT NULL, project_id TEXT NOT NULL, item_id TEXT NOT NULL, text TEXT NOT NULL, images TEXT NOT NULL, attachments TEXT NOT NULL DEFAULT '[]', created_ms INTEGER NOT NULL, state TEXT NOT NULL, error TEXT NOT NULL, attempt INTEGER NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS outbox_state ON outbox (state, created_ms)`,
	} {
		if _, err := p.db.Exec(stmt); err != nil {
			return err
		}
	}
	// Older caches predate the generic attachment column.
	_, _ = p.db.Exec(`ALTER TABLE outbox ADD COLUMN attachments TEXT NOT NULL DEFAULT '[]'`)
	// An earlier build could resume from a version whose rows were never
	// loaded, then persist the delta-only thread over the cache. The versions
	// it wrote cannot be trusted; the rows can. Drop them once so the next
	// open of each chat asks for the full projection.
	//
	// A second bug left retired ephemeral stream rows (as:…, empty DocID) in
	// truncated snapshots and deltas. Drop cached chat versions and any stale
	// stream rows atomically once so existing caches heal on open.
	if p.version(projectionChatRepairKey) < 2 {
		if err := p.repairStaleStreamRows(); err != nil {
			return err
		}
	}
	return nil
}

// repairStaleStreamRows removes cached ephemeral stream rows (as:…, empty
// DocID) left behind by earlier truncated snapshots and deltas and resets
// cached chat versions so each chat requests a fresh snapshot on next open.
func (p *projectionStore) repairStaleStreamRows() error {
	tx, err := p.db.Begin()
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if _, err := tx.Exec("DELETE FROM kv WHERE key LIKE 'chat_version:%'"); err != nil {
		return err
	}

	rows, err := tx.Query(`SELECT chat_id, position, item_json FROM chat_items WHERE item_json LIKE '%"as:%'`)
	if err != nil {
		return err
	}
	type staleRow struct {
		chatID   string
		position int
	}
	var stale []staleRow
	for rows.Next() {
		var (
			chatID   string
			position int
			raw      string
		)
		if err := rows.Scan(&chatID, &position, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		var item core.ChatItem
		if json.Unmarshal([]byte(raw), &item) != nil {
			continue
		}
		if item.DocID == "" && core.IsStreamReplyID(item.ID) {
			stale = append(stale, staleRow{chatID: chatID, position: position})
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	if len(stale) > 0 {
		stmt, err := tx.Prepare(`DELETE FROM chat_items WHERE chat_id = ? AND position = ?`)
		if err != nil {
			return err
		}
		for _, target := range stale {
			if _, err := stmt.Exec(target.chatID, target.position); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		if err := stmt.Close(); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(
		`INSERT INTO kv (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		projectionChatRepairKey, []byte("2"),
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (p *projectionStore) load() error {
	if raw, ok, err := p.getKV(projectionDeviceKey); err != nil {
		return err
	} else if ok {
		p.deviceID = strings.TrimSpace(string(raw))
	}
	raw, ok, err := p.getKV(projectionChatsKey)
	if err != nil {
		return err
	}
	if ok {
		var value core.ChatsDocValue
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		p.chats = value.Chats
	}
	if raw, ok, err = p.getKV(projectionProjectKey); err != nil {
		return err
	} else if ok {
		var value projectionProjectsFile
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		p.projects = make([]core.Project, 0, len(value.Projects))
		for _, wire := range value.Projects {
			project := wire.Project
			project.HostID = wire.HostID
			p.projects = append(p.projects, project)
		}
	}
	if raw, ok, err = p.getKV(projectionDeletedKey); err != nil {
		return err
	} else if ok {
		var value projectionDeleted
		if err := json.Unmarshal(raw, &value); err == nil {
			if value.Chats != nil {
				p.deletedChats = value.Chats
			}
			if value.Projects != nil {
				p.deletedProjects = value.Projects
			}
		}
	}
	if raw, ok, err = p.getKV(projectionPresetsKey); err != nil {
		return err
	} else if ok {
		_ = json.Unmarshal(raw, &p.presets)
	}
	if raw, ok, err = p.getKV(projectionCommandsKey); err != nil {
		return err
	} else if ok {
		var cached map[string][]claude.SlashCommand
		if json.Unmarshal(raw, &cached) == nil && cached != nil {
			p.commandsCache = cached
		}
	}
	p.chatsVersion = p.version(projectionChatsVer)
	p.projectsVersion = p.version(projectionProjVer)
	return nil
}

func (p *projectionStore) getKV(key string) ([]byte, bool, error) {
	var value []byte
	err := p.db.QueryRow(`SELECT value FROM kv WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return value, true, nil
}

func (p *projectionStore) setKV(key string, value []byte) error {
	_, err := p.db.Exec(`INSERT INTO kv (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (p *projectionStore) version(key string) uint64 {
	raw, ok, err := p.getKV(key)
	if err != nil || !ok {
		return 0
	}
	var v uint64
	_, _ = fmt.Sscanf(string(raw), "%d", &v)
	return v
}

func (p *projectionStore) setVersion(key string, v uint64) {
	_ = p.setKV(key, []byte(fmt.Sprintf("%d", v)))
}

func (p *projectionStore) ChatList() []core.Chat {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]core.Chat, 0, len(p.chats))
	for _, chat := range p.chats {
		if p.deletedChats[chat.ID] {
			continue
		}
		out = append(out, chat)
	}
	sortProjectionChats(out)
	return out
}

func (p *projectionStore) ChatMeta(chatID string) (core.Chat, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, chat := range p.chats {
		if chat.ID == chatID {
			return chat, !p.deletedChats[chatID]
		}
	}
	return core.Chat{}, false
}

func (p *projectionStore) ChatTitle(chatID string) (string, bool) {
	chat, ok := p.ChatMeta(chatID)
	if !ok {
		return "", false
	}
	return chat.Title, true
}

func (p *projectionStore) ProjectList() []core.Project {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]core.Project, 0, len(p.projects))
	for _, project := range p.projects {
		if p.deletedProjects[project.ID] {
			continue
		}
		out = append(out, project)
	}
	sortProjectionProjects(out)
	return out
}

func (p *projectionStore) projectLocked(projectID string) (core.Project, bool) {
	for _, project := range p.projects {
		if project.ID == projectID {
			return project, !p.deletedProjects[projectID]
		}
	}
	return core.Project{}, false
}

func (p *projectionStore) ProjectHostBinding(projectID string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	project, ok := p.projectLocked(projectID)
	if !ok {
		return ""
	}
	return project.HostID
}

func (p *projectionStore) ChatHostBinding(projectID string) (string, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	project, ok := p.projectLocked(projectID)
	if !ok {
		return "", ""
	}
	return project.HostID, ""
}

func (p *projectionStore) HostName(string) string { return "" }

func (p *projectionStore) ProjectDeleted(projectID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.deletedProjects[projectID]
}

func (p *projectionStore) UpsertProject(project core.Project) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errLocalDocsClosed
	}
	project.ID = strings.TrimSpace(project.ID)
	if project.ID == "" {
		return errors.New("projection: project has an empty id")
	}
	if strings.TrimSpace(project.HostID) == "" {
		project.HostID = p.hostID
	}
	delete(p.deletedProjects, project.ID)
	found := false
	for i := range p.projects {
		if p.projects[i].ID == project.ID {
			if len(project.Bots) == 0 {
				project.Bots = p.projects[i].Bots
			}
			if project.Created == 0 {
				project.Created = p.projects[i].Created
			}
			p.projects[i] = project
			found = true
			break
		}
	}
	if !found {
		p.projects = append(p.projects, project)
	}
	p.projectsVersion++
	p.setVersion(projectionProjVer, p.projectsVersion)
	return p.persistProjectsLocked()
}

func (p *projectionStore) CreateChatRow(chat core.Chat) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errLocalDocsClosed
	}
	chat.ID = strings.TrimSpace(chat.ID)
	if chat.ID == "" {
		return errors.New("projection: chat has an empty id")
	}
	if chat.Created == 0 {
		chat.Created = time.Now().Unix()
	}
	if chat.Updated == 0 {
		chat.Updated = time.Now().UnixMilli()
	}
	wasDeleted := p.deletedChats[chat.ID]
	delete(p.deletedChats, chat.ID)
	found := false
	changed := false
	for i := range p.chats {
		if p.chats[i].ID == chat.ID {
			if chat.HostID == "" {
				chat.HostID = p.chats[i].HostID
			}
			if chat.SessionID == "" {
				chat.SessionID = p.chats[i].SessionID
			}
			chat.ArchivedAt = p.chats[i].ArchivedAt
			if p.chats[i] != chat {
				p.chats[i] = chat
				changed = true
			}
			found = true
			break
		}
	}
	if !found {
		p.chats = append(p.chats, chat)
		changed = true
	}
	if wasDeleted {
		if err := p.persistDeletedLocked(); err != nil {
			return err
		}
	}
	if !changed {
		return nil
	}
	p.chatsVersion++
	p.setVersion(projectionChatsVer, p.chatsVersion)
	return p.persistChatsLocked()
}

func (p *projectionStore) RebindChatHost(chatID, hostID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errLocalDocsClosed
	}
	for i := range p.chats {
		if p.chats[i].ID != chatID {
			continue
		}
		p.chats[i].HostID = strings.TrimSpace(hostID)
		p.chatsVersion++
		p.setVersion(projectionChatsVer, p.chatsVersion)
		return p.persistChatsLocked()
	}
	return nil
}

func (p *projectionStore) RebindProjectHost(projectID, hostID string) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errLocalDocsClosed
	}
	hostID = strings.TrimSpace(hostID)
	oldHost := ""
	for i := range p.projects {
		if p.projects[i].ID == projectID {
			oldHost = p.projects[i].HostID
			p.projects[i].HostID = hostID
			break
		}
	}
	var moved []string
	for i := range p.chats {
		if p.chats[i].ProjectID != projectID {
			continue
		}
		binding := strings.TrimSpace(p.chats[i].HostID)
		if binding != "" && binding != oldHost {
			continue
		}
		p.chats[i].HostID = hostID
		moved = append(moved, p.chats[i].ID)
	}
	p.projectsVersion++
	p.chatsVersion++
	p.setVersion(projectionProjVer, p.projectsVersion)
	p.setVersion(projectionChatsVer, p.chatsVersion)
	if err := p.persistProjectsLocked(); err != nil {
		return moved, err
	}
	return moved, p.persistChatsLocked()
}

func (p *projectionStore) AppendChatItem(chatID string, item core.ChatItem) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return "", errLocalDocsClosed
	}
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return "", errors.New("projection: chat has an empty id")
	}
	chat, ok := p.chatLocked(chatID)
	if !ok {
		return "", fmt.Errorf("projection: unknown chat %s", chatID)
	}
	if item.Time.IsZero() {
		item.Time = time.Now()
	}
	item = cloneProjectionItem(item)
	// Outgoing bytes live in the local projection blob cache until the host
	// acknowledges them; the queued row and outbox keep only content ids.
	for i := range item.Images {
		if len(item.Images[i].Data) == 0 || p.blobs == nil {
			continue
		}
		id, err := p.blobs.Put(item.Images[i].Data)
		if err != nil {
			return "", err
		}
		if item.Images[i].BlobID == "" {
			item.Images[i].BlobID = id
		}
	}
	for i := range item.Attachments {
		att := &item.Attachments[i]
		if len(att.Data) > 0 && p.blobs != nil {
			id, err := p.blobs.Put(att.Data)
			if err != nil {
				return "", err
			}
			att.BlobID = id
			att.Size = int64(len(att.Data))
			continue
		}
		if att.BlobID != "" && att.Size == 0 && p.blobs != nil {
			if size, err := p.blobs.Size(att.BlobID); err == nil {
				att.Size = size
			}
		}
	}
	docID := ""
	if item.Kind == core.ChatUser && (strings.TrimSpace(item.Text) != "" || len(item.Images) > 0 || len(item.Attachments) > 0) {
		id := newProjectionHexID()
		docID = outboxItemPrefix + id
		item.DocID = docID
		entry := projectionOutboxEntry{
			ID:          id,
			ChatID:      chatID,
			HostID:      chat.HostID,
			ProjectID:   chat.ProjectID,
			ItemID:      docID,
			Text:        item.Text,
			Images:      projectionImages(item.Images),
			Attachments: projectionAttachments(item.Attachments),
			CreatedMS:   time.Now().UnixMilli(),
			State:       outboxQueued,
		}
		if err := p.insertOutboxLocked(entry); err != nil {
			return "", err
		}
	}
	p.itemMu.Lock()
	items := p.loadItemsLocked(chatID)
	items = append(items, item)
	p.items[chatID] = items
	p.itemsLoaded[chatID] = true
	p.queueItemsLocked(chatID, items)
	p.itemMu.Unlock()
	return docID, nil
}

func (p *projectionStore) RetryChatItem(chatID, docID string) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, errLocalDocsClosed
	}
	var attempt int
	err := p.db.QueryRow(`SELECT attempt FROM outbox WHERE item_id = ? AND chat_id = ?`, docID, chatID).Scan(&attempt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	attempt++
	if _, err := p.db.Exec(`UPDATE outbox SET state = ?, error = '', attempt = ? WHERE item_id = ? AND chat_id = ?`,
		outboxQueued, attempt, docID, chatID); err != nil {
		return 0, err
	}
	p.updateItemLocked(chatID, docID, func(item *core.ChatItem) {
		item.ExecState = ""
		item.ExecError = ""
		item.Undelivered = false
	})
	return attempt, nil
}

func (p *projectionStore) SetChatItemText(chatID, docID, text string) error {
	return p.mutateItem(chatID, docID, func(item *core.ChatItem) { item.Text = text })
}

func (p *projectionStore) SetChatItemFields(chatID, docID string, fields map[string]any) error {
	return p.mutateItem(chatID, docID, func(item *core.ChatItem) {
		for key, value := range fields {
			switch key {
			case "permission_state":
				if text, ok := value.(string); ok {
					item.PermissionState = text
				}
			case "permission_error":
				if text, ok := value.(string); ok {
					item.PermissionError = text
				}
			case "undelivered":
				if flag, ok := value.(bool); ok {
					item.Undelivered = flag
				}
			}
		}
	})
}

func (p *projectionStore) SetChatItemExec(chatID, docID, state, _ string, attempt int, errText string) error {
	return p.mutateItem(chatID, docID, func(item *core.ChatItem) {
		item.ExecState = state
		item.ExecAttempt = attempt
		item.ExecError = errText
	})
}

func (p *projectionStore) mutateItem(chatID, docID string, fn func(*core.ChatItem)) error {
	p.itemMu.Lock()
	defer p.itemMu.Unlock()
	if p.itemClosed {
		return errLocalDocsClosed
	}
	items := p.loadItemsLocked(chatID)
	for i := range items {
		if items[i].DocID == docID || items[i].ID == docID {
			fn(&items[i])
			items[i] = cloneProjectionItem(items[i])
			p.items[chatID] = items
			p.queueItemsLocked(chatID, items)
			return nil
		}
	}
	return nil
}

func (p *projectionStore) updateItemLocked(chatID, docID string, fn func(*core.ChatItem)) {
	p.itemMu.Lock()
	defer p.itemMu.Unlock()
	items := p.loadItemsLocked(chatID)
	for i := range items {
		if items[i].DocID == docID || items[i].ID == docID {
			fn(&items[i])
			items[i] = cloneProjectionItem(items[i])
			p.items[chatID] = items
			p.queueItemsLocked(chatID, items)
			return
		}
	}
}

func (p *projectionStore) LoadChatItems(chatID string) ([]core.ChatItem, error) {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return nil, errLocalDocsClosed
	}
	p.itemMu.Lock()
	items := p.loadItemsLocked(chatID)
	out := cloneProjectionItems(items)
	p.itemMu.Unlock()
	hydrateProjectionImages(out)
	return out, nil
}

func (p *projectionStore) loadItemsLocked(chatID string) []core.ChatItem {
	if p.itemsLoaded[chatID] {
		return p.items[chatID]
	}
	p.itemsLoaded[chatID] = true
	rows, err := p.db.Query(`SELECT item_json FROM chat_items WHERE chat_id = ? ORDER BY position`, chatID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var items []core.ChatItem
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil
		}
		var item core.ChatItem
		if err := json.Unmarshal([]byte(raw), &item); err != nil {
			continue
		}
		item.ToolInput = normalizeChatToolInput(item.ToolInput)
		items = append(items, item)
	}
	p.items[chatID] = items
	return items
}

func (p *projectionStore) queueItemsLocked(chatID string, items []core.ChatItem) {
	if p.itemClosed {
		return
	}
	p.itemPending[chatID] = cloneProjectionItems(items)
	select {
	case p.itemWake <- struct{}{}:
	default:
	}
}

func (p *projectionStore) QueueChatItems(chatID string, items []core.ChatItem) {
	p.itemMu.Lock()
	if p.itemClosed {
		p.itemMu.Unlock()
		return
	}
	p.items[chatID] = cloneProjectionItems(items)
	p.itemsLoaded[chatID] = true
	p.queueItemsLocked(chatID, items)
	p.itemMu.Unlock()
}

// ChatVersion reads the last projection version written for one chat. It is
// zero when the cache predates versioning or the chat was never applied.
func (p *projectionStore) ChatVersion(chatID string) uint64 {
	if strings.TrimSpace(chatID) == "" {
		return 0
	}
	return p.version(projectionChatVersionPrefix + chatID)
}

// QueueChatVersion records a projection version for the item loop, which
// writes it after the rows queued for that version. A crash between the two
// writes leaves the version behind, which makes the next open request a full
// snapshot rather than resume from rows the cache might not hold.
func (p *projectionStore) QueueChatVersion(chatID string, version uint64) {
	if strings.TrimSpace(chatID) == "" || version == 0 {
		return
	}
	p.itemMu.Lock()
	if p.itemClosed {
		p.itemMu.Unlock()
		return
	}
	p.versionPending[chatID] = version
	select {
	case p.itemWake <- struct{}{}:
	default:
	}
	p.itemMu.Unlock()
}

func (p *projectionStore) itemLoop() {
	defer close(p.itemDone)
	for {
		<-p.itemWake
		for {
			p.itemMu.Lock()
			if len(p.itemPending) == 0 && len(p.versionPending) == 0 {
				closed := p.itemClosed
				p.itemMu.Unlock()
				if closed {
					return
				}
				break
			}
			batch := p.itemPending
			p.itemPending = make(map[string][]core.ChatItem)
			versions := p.versionPending
			p.versionPending = make(map[string]uint64)
			p.itemMu.Unlock()
			failed := make(map[string]bool, len(batch))
			for chatID, items := range batch {
				if !p.writeChatItems(chatID, items) {
					failed[chatID] = true
				}
			}
			for chatID, version := range versions {
				if failed[chatID] {
					continue
				}
				p.setVersion(projectionChatVersionPrefix+chatID, version)
			}
		}
	}
}

// writeChatItems replaces one chat's cached rows in one transaction and
// reports whether they committed. The caller only advances the chat's
// projection version after a successful write.
func (p *projectionStore) writeChatItems(chatID string, items []core.ChatItem) bool {
	tx, err := p.db.Begin()
	if err != nil {
		return false
	}
	if _, err := tx.Exec(`DELETE FROM chat_items WHERE chat_id = ?`, chatID); err != nil {
		_ = tx.Rollback()
		return false
	}
	stmt, err := tx.Prepare(`INSERT INTO chat_items (chat_id, position, item_json) VALUES (?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return false
	}
	for i, item := range items {
		raw, err := json.Marshal(item)
		if err != nil {
			continue
		}
		if _, err := stmt.Exec(chatID, i, string(raw)); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return false
		}
	}
	_ = stmt.Close()
	return tx.Commit() == nil
}

func (p *projectionStore) TerminalPresets() []core.TerminalPreset {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]core.TerminalPreset(nil), p.presets...)
}

func (p *projectionStore) UpsertTerminalPreset(preset core.TerminalPreset) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errLocalDocsClosed
	}
	found := false
	for i := range p.presets {
		if p.presets[i].ID == preset.ID {
			p.presets[i] = preset
			found = true
			break
		}
	}
	if !found {
		p.presets = append(p.presets, preset)
	}
	return p.persistPresetsLocked()
}

func (p *projectionStore) DeleteTerminalPreset(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errLocalDocsClosed
	}
	kept := p.presets[:0]
	for _, preset := range p.presets {
		if preset.ID != id {
			kept = append(kept, preset)
		}
	}
	p.presets = kept
	return p.persistPresetsLocked()
}

func (p *projectionStore) DocGet(ctx context.Context, name string) (json.RawMessage, uint64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, 0, errLocalDocsClosed
	}
	var value any
	var version uint64
	switch name {
	case core.ProjectsDoc:
		projects := make([]core.Project, 0, len(p.projects))
		for _, project := range p.projects {
			if p.deletedProjects[project.ID] {
				continue
			}
			projects = append(projects, project)
		}
		sortProjectionProjects(projects)
		value = core.ProjectsWireDoc{Projects: core.ProjectWireList(projects)}
		version = p.projectsVersion
	case core.ChatsDoc:
		chats := make([]core.Chat, 0, len(p.chats))
		for _, chat := range p.chats {
			if p.deletedChats[chat.ID] {
				continue
			}
			chats = append(chats, chat)
		}
		sortProjectionChats(chats)
		value = core.ChatsDocValue{Chats: chats}
		version = p.chatsVersion
	default:
		return nil, 0, core.ErrNotFound
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, 0, err
	}
	return raw, version, nil
}

func (p *projectionStore) DocSet(ctx context.Context, name string, value any, version uint64) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, errLocalDocsClosed
	}
	switch name {
	case core.ProjectsDoc:
		if p.projectsVersion != version {
			return 0, fmt.Errorf("%w: %s is at %d, write carried %d", core.ErrVersionConflict, name, p.projectsVersion, version)
		}
		var projects []core.Project
		switch v := value.(type) {
		case core.ProjectsDocValue:
			projects = v.Projects
		case *core.ProjectsDocValue:
			if v != nil {
				projects = v.Projects
			}
		default:
			return 0, fmt.Errorf("projection: %s value is %T", name, value)
		}
		next := make([]core.Project, 0, len(projects))
		seen := make(map[string]bool, len(projects))
		for _, project := range projects {
			project.ID = strings.TrimSpace(project.ID)
			if project.ID == "" || seen[project.ID] {
				continue
			}
			seen[project.ID] = true
			if strings.TrimSpace(project.HostID) == "" {
				if existing, ok := p.projectLocked(project.ID); ok {
					project.HostID = existing.HostID
				}
			}
			delete(p.deletedProjects, project.ID)
			next = append(next, project)
		}
		for _, project := range p.projects {
			if !seen[project.ID] {
				p.deletedProjects[project.ID] = true
			}
		}
		p.projects = next
		p.projectsVersion++
		if err := p.persistProjectsLocked(); err != nil {
			return 0, err
		}
		if err := p.persistDeletedLocked(); err != nil {
			return 0, err
		}
		p.setVersion(projectionProjVer, p.projectsVersion)
		return p.projectsVersion, nil
	case core.ChatsDoc:
		if p.chatsVersion != version {
			return 0, fmt.Errorf("%w: %s is at %d, write carried %d", core.ErrVersionConflict, name, p.chatsVersion, version)
		}
		var chats []core.Chat
		switch v := value.(type) {
		case core.ChatsDocValue:
			chats = v.Chats
		case *core.ChatsDocValue:
			if v != nil {
				chats = v.Chats
			}
		default:
			return 0, fmt.Errorf("projection: %s value is %T", name, value)
		}
		next := make([]core.Chat, 0, len(chats))
		seen := make(map[string]bool, len(chats))
		for _, chat := range chats {
			chat.ID = strings.TrimSpace(chat.ID)
			if chat.ID == "" || seen[chat.ID] {
				continue
			}
			seen[chat.ID] = true
			if chat.HostID == "" {
				if existing, ok := p.chatLocked(chat.ID); ok {
					chat.HostID = existing.HostID
				}
			}
			delete(p.deletedChats, chat.ID)
			next = append(next, chat)
		}
		for _, chat := range p.chats {
			if !seen[chat.ID] {
				p.deletedChats[chat.ID] = true
			}
		}
		p.chats = next
		p.chatsVersion++
		if err := p.persistChatsLocked(); err != nil {
			return 0, err
		}
		if err := p.persistDeletedLocked(); err != nil {
			return 0, err
		}
		p.setVersion(projectionChatsVer, p.chatsVersion)
		return p.chatsVersion, nil
	}
	return 0, core.ErrNotFound
}

func (p *projectionStore) chatLocked(chatID string) (core.Chat, bool) {
	for _, chat := range p.chats {
		if chat.ID == chatID {
			return chat, !p.deletedChats[chatID]
		}
	}
	return core.Chat{}, false
}

func (p *projectionStore) persistChatsLocked() error {
	raw, err := json.Marshal(core.ChatsDocValue{Chats: p.chats})
	if err != nil {
		return err
	}
	return p.setKV(projectionChatsKey, raw)
}

func (p *projectionStore) persistProjectsLocked() error {
	raw, err := json.Marshal(projectionProjectsFile{Projects: core.ProjectWireList(p.projects)})
	if err != nil {
		return err
	}
	return p.setKV(projectionProjectKey, raw)
}

func (p *projectionStore) persistDeletedLocked() error {
	raw, err := json.Marshal(projectionDeleted{Chats: p.deletedChats, Projects: p.deletedProjects})
	if err != nil {
		return err
	}
	return p.setKV(projectionDeletedKey, raw)
}

func (p *projectionStore) persistPresetsLocked() error {
	raw, err := json.Marshal(p.presets)
	if err != nil {
		return err
	}
	return p.setKV(projectionPresetsKey, raw)
}

func (p *projectionStore) insertOutboxLocked(entry projectionOutboxEntry) error {
	images, err := json.Marshal(entry.Images)
	if err != nil {
		return err
	}
	attachments, err := json.Marshal(entry.Attachments)
	if err != nil {
		return err
	}
	_, err = p.db.Exec(`INSERT INTO outbox (id, chat_id, host_id, project_id, item_id, text, images, attachments, created_ms, state, error, attempt)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.ID, entry.ChatID, entry.HostID, entry.ProjectID, entry.ItemID, entry.Text,
		string(images), string(attachments), entry.CreatedMS, entry.State, entry.Error, entry.Attempt)
	return err
}

func (p *projectionStore) NextOutbox(hostID string) (projectionOutboxEntry, bool) {
	var entry projectionOutboxEntry
	var images, attachments string
	err := p.db.QueryRow(`SELECT id, chat_id, host_id, project_id, item_id, text, images, attachments, created_ms, state, error, attempt
		FROM outbox WHERE state = ? AND host_id = ? ORDER BY created_ms, id LIMIT 1`, outboxQueued, hostID).
		Scan(&entry.ID, &entry.ChatID, &entry.HostID, &entry.ProjectID, &entry.ItemID, &entry.Text,
			&images, &attachments, &entry.CreatedMS, &entry.State, &entry.Error, &entry.Attempt)
	if err != nil {
		return projectionOutboxEntry{}, false
	}
	_ = json.Unmarshal([]byte(images), &entry.Images)
	_ = json.Unmarshal([]byte(attachments), &entry.Attachments)
	return entry, true
}

func (p *projectionStore) MarkOutboxSending(id string) {
	_, _ = p.db.Exec(`UPDATE outbox SET state = ? WHERE id = ?`, outboxSending, id)
}

func (p *projectionStore) MarkOutboxQueued(id string) {
	_, _ = p.db.Exec(`UPDATE outbox SET state = ? WHERE id = ?`, outboxQueued, id)
}

func (p *projectionStore) MarkOutboxSent(id string) {
	_, _ = p.db.Exec(`UPDATE outbox SET state = ? WHERE id = ?`, outboxSent, id)
}

func (p *projectionStore) MarkOutboxError(id, errText string) {
	_, _ = p.db.Exec(`UPDATE outbox SET state = ?, error = ? WHERE id = ?`, outboxFailed, errText, id)
}

func (p *projectionStore) DeleteOutbox(id string) {
	_, _ = p.db.Exec(`DELETE FROM outbox WHERE id = ?`, id)
}

func (p *projectionStore) OutboxForChat(chatID string) []projectionOutboxEntry {
	rows, err := p.db.Query(`SELECT id, chat_id, host_id, project_id, item_id, text, images, attachments, created_ms, state, error, attempt
		FROM outbox WHERE chat_id = ? AND state IN (?, ?) ORDER BY created_ms, id`, chatID, outboxSent, outboxQueued)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []projectionOutboxEntry
	for rows.Next() {
		var entry projectionOutboxEntry
		var images, attachments string
		if err := rows.Scan(&entry.ID, &entry.ChatID, &entry.HostID, &entry.ProjectID, &entry.ItemID, &entry.Text,
			&images, &attachments, &entry.CreatedMS, &entry.State, &entry.Error, &entry.Attempt); err != nil {
			return nil
		}
		_ = json.Unmarshal([]byte(images), &entry.Images)
		_ = json.Unmarshal([]byte(attachments), &entry.Attachments)
		out = append(out, entry)
	}
	return out
}

// PendingDocDeletes returns the chat ids whose chat.doc_delete tombstone
// has not yet been delivered to the owning host. The queue is durable:
// it lives in the projection KV cache and survives a restart.
func (p *projectionStore) PendingDocDeletes() []string {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	return p.pendingDocDeletesLocked()
}

func (p *projectionStore) pendingDocDeletesLocked() []string {
	raw, ok, err := p.getKV(pendingDocDeletesKey)
	if err != nil || !ok {
		return nil
	}
	var ids []string
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil
	}
	return ids
}

// AddPendingDocDelete queues one tombstone for delivery. It is idempotent:
// a chat deleted twice (or a delete retried after a crash) queues once.
func (p *projectionStore) AddPendingDocDelete(chatID string) {
	if strings.TrimSpace(chatID) == "" {
		return
	}
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	ids := p.pendingDocDeletesLocked()
	for _, id := range ids {
		if id == chatID {
			return
		}
	}
	ids = append(ids, chatID)
	if raw, err := json.Marshal(ids); err == nil {
		_ = p.setKV(pendingDocDeletesKey, raw)
	}
}

// RemovePendingDocDelete drops one delivered tombstone from the queue.
func (p *projectionStore) RemovePendingDocDelete(chatID string) {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	ids := p.pendingDocDeletesLocked()
	kept := ids[:0]
	for _, id := range ids {
		if id != chatID {
			kept = append(kept, id)
		}
	}
	if len(kept) == len(ids) {
		return
	}
	if kept == nil {
		kept = []string{}
	}
	if raw, err := json.Marshal(kept); err == nil {
		_ = p.setKV(pendingDocDeletesKey, raw)
	}
}

// PendingPresentations returns the archive/title changes still waiting for
// their host. Like the doc-delete queue it is durable across restarts.
func (p *projectionStore) PendingPresentations() []pendingPresentation {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	return p.pendingPresentationsLocked()
}

func (p *projectionStore) pendingPresentationsLocked() []pendingPresentation {
	raw, ok, err := p.getKV(pendingPresentationsKey)
	if err != nil || !ok {
		return nil
	}
	var pending []pendingPresentation
	if err := json.Unmarshal(raw, &pending); err != nil {
		return nil
	}
	return pending
}

func samePendingPresentation(a, b pendingPresentation) bool {
	if a.ChatID != b.ChatID {
		return false
	}
	if (a.Title == nil) != (b.Title == nil) || (a.Title != nil && *a.Title != *b.Title) {
		return false
	}
	if (a.Archived == nil) != (b.Archived == nil) || (a.Archived != nil && *a.Archived != *b.Archived) {
		return false
	}
	return true
}

// AddPendingPresentation queues one presentation change for the next
// online transition. An identical entry already queued is not duplicated.
func (p *projectionStore) AddPendingPresentation(pending pendingPresentation) {
	if strings.TrimSpace(pending.ChatID) == "" || (pending.Title == nil && pending.Archived == nil) {
		return
	}
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	pendingList := p.pendingPresentationsLocked()
	for _, queued := range pendingList {
		if samePendingPresentation(queued, pending) {
			return
		}
	}
	pendingList = append(pendingList, pending)
	if raw, err := json.Marshal(pendingList); err == nil {
		_ = p.setKV(pendingPresentationsKey, raw)
	}
}

// RemovePendingPresentation drops the first queued entry equal to pending
// (a delivered, or permanently refused-by-unknown-host, change).
func (p *projectionStore) RemovePendingPresentation(pending pendingPresentation) {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	pendingList := p.pendingPresentationsLocked()
	out := pendingList[:0]
	removed := false
	for _, queued := range pendingList {
		if !removed && samePendingPresentation(queued, pending) {
			removed = true
			continue
		}
		out = append(out, queued)
	}
	if !removed {
		return
	}
	if out == nil {
		out = []pendingPresentation{}
	}
	if raw, err := json.Marshal(out); err == nil {
		_ = p.setKV(pendingPresentationsKey, raw)
	}
}

func (p *projectionStore) RenameOutboxChat(oldID, newID string) {
	_, _ = p.db.Exec(`UPDATE outbox SET chat_id = ? WHERE chat_id = ?`, newID, oldID)
}

func (p *projectionStore) AssignOutboxHost(oldHost, newHost string) {
	_, _ = p.db.Exec(`UPDATE outbox SET host_id = ? WHERE host_id = ?`, newHost, oldHost)
}

func (p *projectionStore) RenameChat(oldID, newID string) {
	p.mu.Lock()
	if p.closed || oldID == newID {
		p.mu.Unlock()
		return
	}
	oldIdx, newIdx := -1, -1
	for i := range p.chats {
		switch p.chats[i].ID {
		case oldID:
			oldIdx = i
		case newID:
			newIdx = i
		}
	}
	wasDeleted := p.deletedChats[oldID] || p.deletedChats[newID]
	delete(p.deletedChats, oldID)
	delete(p.deletedChats, newID)
	if oldIdx < 0 && !wasDeleted {
		p.mu.Unlock()
		return
	}
	changed := false
	if oldIdx >= 0 {
		if newIdx >= 0 {
			merged := p.chats[oldIdx]
			merged.ID = newID
			existing := p.chats[newIdx]
			if merged.HostID == "" {
				merged.HostID = existing.HostID
			}
			if merged.SessionID == "" {
				merged.SessionID = existing.SessionID
			}
			merged.Updated = max(merged.Updated, existing.Updated)
			p.chats[newIdx] = merged
			p.chats = append(p.chats[:oldIdx], p.chats[oldIdx+1:]...)
		} else {
			p.chats[oldIdx].ID = newID
		}
		changed = true
	}
	if wasDeleted {
		_ = p.persistDeletedLocked()
	}
	if changed {
		p.chatsVersion++
		p.setVersion(projectionChatsVer, p.chatsVersion)
		_ = p.persistChatsLocked()
	}
	p.mu.Unlock()

	p.itemMu.Lock()
	items, hadItems := p.items[oldID]
	if hadItems {
		delete(p.items, oldID)
		delete(p.itemsLoaded, oldID)
		p.items[newID] = items
		p.itemsLoaded[newID] = true
	}
	p.itemMu.Unlock()
	if hadItems || changed {
		_, _ = p.db.Exec(`DELETE FROM chat_items WHERE chat_id = ? AND EXISTS (SELECT 1 FROM chat_items WHERE chat_id = ?)`, newID, oldID)
		_, _ = p.db.Exec(`UPDATE chat_items SET chat_id = ? WHERE chat_id = ?`, newID, oldID)
	}
}

func (p *projectionStore) UpdateHostChats(hostID string, summaries []remote.ChatSummary) (chatsChanged, projectsChanged bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false, false
	}
	byID := make(map[string]int, len(p.chats))
	for i, chat := range p.chats {
		byID[chat.ID] = i
	}
	for _, summary := range summaries {
		id := strings.TrimSpace(summary.ID)
		if id == "" || p.deletedChats[id] {
			continue
		}
		host := strings.TrimSpace(summary.HostID)
		if host == "" {
			host = hostID
		}
		if i, ok := byID[id]; ok {
			chat := &p.chats[i]
			before := *chat
			if title := strings.TrimSpace(summary.Title); title != "" &&
				(summary.ArchivedAt != nil || chat.Title == "" || isDefaultChatTitle(chat.Title)) {
				chat.Title = title
			}
			chat.ProjectID = summary.ProjectID
			chat.Updated = max(chat.Updated, summary.UpdatedMS)
			if chat.Role == "" || summary.Role != "" {
				chat.Role = summary.Role
			}
			chat.BotID = summary.BotID
			if chat.HostID == "" {
				chat.HostID = host
			}
			// The host owns the archive stamp now that it sends one: a chat
			// archived on the phone leaves this sidebar too, and restoring it
			// there brings it back. A host that predates the field omits it, and
			// this desktop keeps its own row as it did before.
			if summary.ArchivedAt != nil {
				chat.ArchivedAt = *summary.ArchivedAt
			}
			if *chat != before {
				chatsChanged = true
			}
			continue
		}
		created := summary.UpdatedMS / 1000
		p.chats = append(p.chats, core.Chat{
			ID: id, Title: summary.Title, ProjectID: summary.ProjectID,
			Updated: summary.UpdatedMS, Created: created, Role: summary.Role,
			BotID: summary.BotID, HostID: host, ArchivedAt: archivedStamp(summary.ArchivedAt),
		})
		byID[id] = len(p.chats) - 1
		chatsChanged = true
	}
	projectsChanged = p.deriveBotsLocked()
	if chatsChanged {
		p.chatsVersion++
		p.setVersion(projectionChatsVer, p.chatsVersion)
		_ = p.persistChatsLocked()
	}
	if projectsChanged {
		p.projectsVersion++
		p.setVersion(projectionProjVer, p.projectsVersion)
		_ = p.persistProjectsLocked()
	}
	return chatsChanged, projectsChanged
}

func (p *projectionStore) UpdateHostProjects(hostID string, summaries []remote.ProjectSummary) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	byID := make(map[string]int, len(p.projects))
	for i, project := range p.projects {
		byID[project.ID] = i
	}
	seen := make(map[string]bool, len(summaries))
	changed := false
	for _, summary := range summaries {
		id := strings.TrimSpace(summary.ID)
		if id == "" || p.deletedProjects[id] {
			continue
		}
		seen[id] = true
		host := strings.TrimSpace(summary.HostID)
		if host == "" {
			host = hostID
		}
		if i, ok := byID[id]; ok {
			project := &p.projects[i]
			nextName := strings.TrimSpace(summary.Name)
			nextMachine := strings.TrimSpace(summary.Machine)
			nextPath := strings.TrimSpace(summary.Path)
			nextHost := project.HostID
			if nextHost == "" {
				nextHost = host
			}
			nextBots := project.Bots
			if summary.Bots != nil {
				nextBots, _ = core.NormalizeProjectBots(id, summaryBots(summary), nil)
			}
			nextOwnerHome := strings.TrimSpace(summary.OwnerHomeID)
			nextOwnerBot := strings.TrimSpace(summary.OwnerBotID)
			botChanged := summary.Bots != nil && !core.SameBotList(core.ProjectBots(*project), nextBots)
			if project.Name != nextName || project.Machine != nextMachine || project.Path != nextPath ||
				project.HostID != nextHost || project.BotHome != summary.BotHome ||
				project.OwnerHomeID != nextOwnerHome || project.OwnerBotID != nextOwnerBot || botChanged {
				project.Name = nextName
				project.Machine = nextMachine
				project.Path = nextPath
				project.HostID = nextHost
				project.BotHome = summary.BotHome
				project.OwnerHomeID, project.OwnerBotID = nextOwnerHome, nextOwnerBot
				if summary.Bots != nil {
					project.Bots = nextBots
				}
				changed = true
			}
			continue
		}
		project := core.Project{
			ID: id, Name: strings.TrimSpace(summary.Name), Machine: strings.TrimSpace(summary.Machine),
			Path: strings.TrimSpace(summary.Path), HostID: host, Created: time.Now().Unix(),
			BotHome: summary.BotHome, OwnerHomeID: strings.TrimSpace(summary.OwnerHomeID),
			OwnerBotID: strings.TrimSpace(summary.OwnerBotID), Bots: summaryBots(summary),
		}
		if project.Name == "" && project.Path != "" {
			project.Name = filepath.Base(project.Path)
		}
		p.projects = append(p.projects, project)
		byID[id] = len(p.projects) - 1
		changed = true
	}
	if host := strings.TrimSpace(hostID); host != "" {
		kept := p.projects[:0]
		for _, project := range p.projects {
			if project.BotHome && strings.TrimSpace(project.HostID) == host && !seen[project.ID] {
				changed = true
				continue
			}
			kept = append(kept, project)
		}
		p.projects = kept
	}
	if p.deriveBotsLocked() {
		changed = true
	}
	if !changed {
		return false
	}
	p.projectsVersion++
	p.setVersion(projectionProjVer, p.projectsVersion)
	_ = p.persistProjectsLocked()
	return true
}

// DeleteBotHome prunes a deleted standalone bot home, clears ownership on
// projects assigned to it, and marks any archived chat ids in the projection.
func (p *projectionStore) DeleteBotHome(homeID, botID string, archivedIDs ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	homeID = strings.TrimSpace(homeID)
	botID = core.NormalizeChatRef(botID)
	if homeID == "" {
		return
	}
	p.deletedProjects[homeID] = true
	next := make([]core.Project, 0, len(p.projects))
	for _, project := range p.projects {
		if project.ID == homeID {
			continue
		}
		if strings.TrimSpace(project.OwnerHomeID) == homeID &&
			(botID == "" || core.NormalizeChatRef(project.OwnerBotID) == botID) {
			project.OwnerHomeID, project.OwnerBotID = "", ""
		}
		next = append(next, project)
	}
	p.projects = next
	p.projectsVersion++
	p.setVersion(projectionProjVer, p.projectsVersion)
	_ = p.persistDeletedLocked()
	_ = p.persistProjectsLocked()

	if len(archivedIDs) > 0 {
		archived := make(map[string]bool, len(archivedIDs))
		for _, id := range archivedIDs {
			if id = strings.TrimSpace(id); id != "" {
				archived[id] = true
			}
		}
		nowMS := time.Now().UnixMilli()
		chatsChanged := false
		for i := range p.chats {
			if archived[p.chats[i].ID] && p.chats[i].ArchivedAt == 0 {
				p.chats[i].ArchivedAt = nowMS
				chatsChanged = true
			}
		}
		if chatsChanged {
			p.chatsVersion++
			p.setVersion(projectionChatsVer, p.chatsVersion)
			_ = p.persistChatsLocked()
		}
	}
}

func commandsCacheKey(hostID, projectID, engine string) string {
	return strings.TrimSpace(hostID) + "\x00" + strings.TrimSpace(projectID) + "\x00" + strings.ToLower(strings.TrimSpace(engine))
}

func (p *projectionStore) CachedCommands(hostID, projectID, engine string) []claude.SlashCommand {
	p.mu.Lock()
	defer p.mu.Unlock()
	cmds := p.commandsCache[commandsCacheKey(hostID, projectID, engine)]
	if len(cmds) == 0 {
		return nil
	}
	out := make([]claude.SlashCommand, len(cmds))
	for i, cmd := range cmds {
		cmd.Aliases = append([]string(nil), cmd.Aliases...)
		out[i] = cmd
	}
	return out
}

func (p *projectionStore) SaveCachedCommands(hostID, projectID, engine string, cmds []claude.SlashCommand) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	if p.commandsCache == nil {
		p.commandsCache = make(map[string][]claude.SlashCommand)
	}
	copied := make([]claude.SlashCommand, len(cmds))
	for i, cmd := range cmds {
		cmd.Aliases = append([]string(nil), cmd.Aliases...)
		copied[i] = cmd
	}
	p.commandsCache[commandsCacheKey(hostID, projectID, engine)] = copied
	raw, err := json.Marshal(p.commandsCache)
	if err != nil {
		return
	}
	_ = p.setKV(projectionCommandsKey, raw)
}

func (p *projectionStore) deriveBotsLocked() bool {
	changed := false
	for _, chat := range p.chats {
		if chat.ArchivedAt > 0 {
			continue
		}
		if strings.TrimSpace(chat.ProjectID) == "" || p.deletedProjects[chat.ProjectID] ||
			core.NormalizeChatRole(chat.Role) != core.ChatRoleBot {
			continue
		}
		key := strings.TrimSpace(chat.BotID)
		if key == "" {
			if core.NormalizeChatRole(chat.Role) != core.ChatRoleBot {
				continue
			}
			key = chat.ProjectID
		}
		index := -1
		for i := range p.projects {
			if p.projects[i].ID == chat.ProjectID {
				index = i
				break
			}
		}
		if index < 0 {
			continue
		}
		found := false
		for j := range p.projects[index].Bots {
			if p.projects[index].Bots[j].Key() == key {
				found = true
				if strings.TrimSpace(p.projects[index].Bots[j].Name) == "" && strings.TrimSpace(chat.Title) != "" {
					p.projects[index].Bots[j].Name = strings.TrimSpace(chat.Title)
					changed = true
				}
				break
			}
		}
		if found {
			continue
		}
		bot := core.Bot{ProjectID: chat.ProjectID, Name: strings.TrimSpace(chat.Title), Created: chat.Created}
		if key != chat.ProjectID {
			bot.ID = key
		}
		p.projects[index].Bots = append(p.projects[index].Bots, bot)
		changed = true
	}
	return changed
}

func (p *projectionStore) DeviceID() string    { return p.deviceID }
func (p *projectionStore) Dir() string         { return p.dir }
func (p *projectionStore) MigrationDone() bool { return true }

func (p *projectionStore) WorkspaceID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.workspace
}

func (p *projectionStore) SetHostIdentity(workspaceID, hostID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.workspace = strings.TrimSpace(workspaceID)
	p.hostID = strings.TrimSpace(hostID)
}

func (p *projectionStore) SetReplicaHost(string)                            {}
func (p *projectionStore) SetBlobPruneLogf(func(string, ...any))            {}
func (p *projectionStore) SetWriteErrorHook(func(error))                    {}
func (p *projectionStore) SweepOrphanBlobsAsync(time.Duration, func(error)) {}

func (p *projectionStore) SetDocumentChangeHook(fn func(string)) {
	p.mu.Lock()
	p.docHook = fn
	p.mu.Unlock()
}

func (p *projectionStore) SetBlobStoredHook(func(string))          {}
func (p *projectionStore) SetActiveChatDoc(string)                 {}
func (p *projectionStore) RepairChatProjectBindings() (int, error) { return 0, nil }
func (p *projectionStore) RepairChatSessionHosts() (int, error)    { return 0, nil }

func (p *projectionStore) BlobRange(blobID string, offset, length int64) ([]byte, int64, bool, error) {
	if p.blobs == nil {
		return nil, 0, false, errors.New("projection: blobs are not cached")
	}
	return p.blobs.GetRange(blobID, offset, length)
}

func (p *projectionStore) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()

	p.itemMu.Lock()
	if !p.itemClosed {
		p.itemClosed = true
		select {
		case p.itemWake <- struct{}{}:
		default:
		}
	}
	p.itemMu.Unlock()
	<-p.itemDone
	return p.db.Close()
}

func sortProjectionChats(chats []core.Chat) {
	sort.Slice(chats, func(i, j int) bool {
		if chats[i].Created != chats[j].Created {
			return chats[i].Created < chats[j].Created
		}
		return chats[i].ID < chats[j].ID
	})
}

func sortProjectionProjects(projects []core.Project) {
	sort.Slice(projects, func(i, j int) bool {
		if projects[i].Created != projects[j].Created {
			return projects[i].Created < projects[j].Created
		}
		return projects[i].ID < projects[j].ID
	})
}

func cloneProjectionItem(item core.ChatItem) core.ChatItem {
	out := item
	if item.Images != nil {
		out.Images = make([]core.ChatImage, len(item.Images))
		for i, image := range item.Images {
			image.Source = nil
			out.Images[i] = image
		}
	}
	if item.Attachments != nil {
		out.Attachments = append([]core.ChatAttachment(nil), item.Attachments...)
	}
	if item.Files != nil {
		out.Files = append([]core.ChatFileRef(nil), item.Files...)
	}
	if item.Questions != nil {
		out.Questions = append([]core.ChatQuestion(nil), item.Questions...)
	}
	if item.ToolInput != nil {
		out.ToolInput = append(json.RawMessage(nil), item.ToolInput...)
	}
	if item.QuestionAnswers != nil {
		out.QuestionAnswers = make(map[string]string, len(item.QuestionAnswers))
		for key, value := range item.QuestionAnswers {
			out.QuestionAnswers[key] = value
		}
	}
	if item.QuestionDraft.Selected != nil {
		out.QuestionDraft.Selected = make([][]string, len(item.QuestionDraft.Selected))
		for i, selected := range item.QuestionDraft.Selected {
			out.QuestionDraft.Selected[i] = append([]string(nil), selected...)
		}
	}
	if item.QuestionDraft.Other != nil {
		out.QuestionDraft.Other = append([]string(nil), item.QuestionDraft.Other...)
	}
	return out
}

func cloneProjectionItems(items []core.ChatItem) []core.ChatItem {
	if items == nil {
		return nil
	}
	out := make([]core.ChatItem, len(items))
	for i, item := range items {
		out[i] = cloneProjectionItem(item)
	}
	return out
}

func projectionImages(images []core.ChatImage) []projectionImage {
	out := make([]projectionImage, 0, len(images))
	for i, image := range images {
		if len(image.Data) == 0 && image.BlobID == "" {
			continue
		}
		out = append(out, projectionImage{
			BlobID:    chatBlobID(image, i),
			Name:      image.Name,
			MediaType: image.MediaType,
		})
	}
	return out
}

func projectionAttachments(attachments []core.ChatAttachment) []projectionAttachment {
	out := make([]projectionAttachment, 0, len(attachments))
	for _, attachment := range attachments {
		if len(attachment.Data) == 0 && attachment.BlobID == "" {
			continue
		}
		out = append(out, projectionAttachment{
			BlobID:    attachment.BlobID,
			Name:      attachment.Name,
			MediaType: attachment.MediaType,
			Size:      attachment.Size,
		})
	}
	return out
}

func hydrateProjectionImages(items []core.ChatItem) {
	for i := range items {
		for j := range items[i].Images {
			image := &items[i].Images[j]
			if image.Source != nil || len(image.Data) == 0 {
				continue
			}
			if src, err := decodePicture(image.Data); err == nil {
				image.Source = src
			}
		}
	}
}

func summaryBots(summary remote.ProjectSummary) []core.Bot {
	out := make([]core.Bot, 0, len(summary.Bots))
	for _, bot := range summary.Bots {
		if strings.TrimSpace(bot.ID) == "" {
			continue
		}
		out = append(out, core.Bot{ID: bot.ID, ProjectID: summary.ID, Name: bot.Name})
	}
	return out
}

// archivedStamp reads a host's optional archive stamp. A host that predates the
// field omits it, and the row it describes arrives in the ordinary list.
func archivedStamp(stamp *int64) int64 {
	if stamp == nil {
		return 0
	}
	return *stamp
}
