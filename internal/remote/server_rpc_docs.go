package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"jijm/internal/core"
	"jijm/internal/localsync"
	"strings"
	"time"
)

func (c *conn) blobChunkCount() int {
	total := 0
	for _, t := range c.blobTransfers {
		total += len(t.chunks)
	}
	return total
}

func (c *conn) addBlobChunk(id, transferID string, seq uint64, final bool, data []byte) ([]byte, error) {
	t := c.blobTransfers[transferID]
	if t == nil {
		if len(c.blobTransfers) >= maxBlobTransfers {
			return nil, errors.New("too many concurrent blob transfers")
		}
		t = &blobTransfer{id: id, chunks: make(map[uint64][]byte)}
		c.blobTransfers[transferID] = t
	}
	if t.id != id {
		return nil, errors.New("transfer_id belongs to another blob")
	}
	if t.hasFinal && seq > t.final {
		return nil, errors.New("chunk after the final chunk")
	}
	if existing, ok := t.chunks[seq]; ok {
		if !bytes.Equal(existing, data) {
			return nil, errors.New("duplicate chunk carries different bytes")
		}
	} else {

		if len(t.chunks) >= maxBlobChunksPerTransfer {
			delete(c.blobTransfers, transferID)
			return nil, fmt.Errorf("transfer exceeds %d chunks", maxBlobChunksPerTransfer)
		}
		if c.blobChunkCount() >= maxBlobChunksPerConn {
			delete(c.blobTransfers, transferID)
			return nil, errors.New("connection has too many pending blob chunks")
		}
		if t.size+int64(len(data)) > MaxBlobBytes {
			delete(c.blobTransfers, transferID)
			return nil, fmt.Errorf("blob exceeds %d MiB", MaxBlobBytes>>20)
		}
		t.chunks[seq] = append([]byte(nil), data...)
		t.size += int64(len(data))
	}
	if !final {
		return nil, nil
	}
	if t.hasFinal && seq != t.final {
		delete(c.blobTransfers, transferID)
		return nil, errors.New("conflicting final chunk")
	}
	for got := range t.chunks {
		if got > seq {

			delete(c.blobTransfers, transferID)
			return nil, errors.New("final chunk is not the last sequence")
		}
	}
	t.hasFinal, t.final = true, seq
	if uint64(len(t.chunks)) != seq+1 {

		return nil, errors.New("final chunk arrived before its earlier chunks")
	}
	out := make([]byte, 0, t.size)
	for i := uint64(0); i <= seq; i++ {
		chunk, ok := t.chunks[i]
		if !ok {
			return nil, errors.New("final chunk arrived before its earlier chunks")
		}
		out = append(out, chunk...)
	}
	delete(c.blobTransfers, transferID)
	return out, nil
}

type queuedSyncMessage struct {
	msg  localsync.Message
	size int
}

func encodeSyncMessages(messages []localsync.Message) ([]queuedSyncMessage, error) {
	encoded := make([]queuedSyncMessage, 0, len(messages))
	for _, msg := range messages {
		raw, err := json.Marshal(msg)
		if err != nil {
			return nil, fmt.Errorf("encode %s message: %w", msg.Type, err)
		}
		encoded = append(encoded, queuedSyncMessage{msg: msg, size: len(raw)})
	}
	return encoded, nil
}

func takeSyncPage(q []queuedSyncMessage, budget int) ([]localsync.Message, []queuedSyncMessage) {
	page := make([]localsync.Message, 0, len(q))
	total := 0
	n := 0
	for n < len(q) {
		size := q[n].size
		if len(page) > 0 && total+size > budget {
			break
		}
		page = append(page, q[n].msg)
		total += size
		n++
	}
	return page, q[n:]
}

func wrapSyncResult(page []localsync.Message, more bool, acceptZstd bool) SyncResult {
	if acceptZstd {
		if compressed, ok, err := EncodeSyncMessagesZstd(page); err == nil && ok {
			return SyncResult{
				Messages:     []localsync.Message{},
				MessagesZstd: compressed,
				More:         more,
			}
		}
	}
	return SyncResult{Messages: page, More: more}
}

func (c *conn) queueSyncReply(messages []localsync.Message, acceptZstd bool) (SyncResult, error) {
	if acceptZstd && len(messages) > 0 {
		if compressed, ok, err := EncodeSyncMessagesZstd(messages); err == nil && ok {
			c.mu.Lock()
			c.syncPending = nil
			c.mu.Unlock()
			return SyncResult{
				Messages:     []localsync.Message{},
				MessagesZstd: compressed,
				More:         false,
			}, nil
		}
	}
	encoded, err := encodeSyncMessages(messages)
	if err != nil {
		return SyncResult{}, err
	}
	page, rest := takeSyncPage(encoded, syncReplyPageBytes)
	queued := 0
	for _, item := range rest {
		queued += item.size
	}
	if queued > syncReplyQueueBytes {
		return SyncResult{}, fmt.Errorf("%w: reply leaves %d KiB queued, limit %d KiB",
			ErrSyncBacklog, queued>>10, syncReplyQueueBytes>>10)
	}
	c.mu.Lock()
	c.syncPending = rest
	c.mu.Unlock()
	return wrapSyncResult(page, len(rest) > 0, acceptZstd), nil
}

func (c *conn) drainSyncPage(acceptZstd bool) SyncResult {
	c.mu.Lock()
	page, rest := takeSyncPage(c.syncPending, syncReplyPageBytes)
	c.syncPending = rest
	c.mu.Unlock()
	return wrapSyncResult(page, len(rest) > 0, acceptZstd)
}

func (c *conn) syncReplyPending() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.syncPending) > 0
}

type docsChangedEvent struct {
	DocID string `json:"doc_id"`
}

func (s *Server) BroadcastDocsChanged(docID string) {
	if s == nil {
		return
	}
	docID = strings.TrimSpace(docID)
	if docID != "workspace" && !strings.HasPrefix(docID, "chat-") {
		return
	}
	s.mu.Lock()
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	event := docsChangedEvent{DocID: docID}
	for _, c := range conns {
		if c.authenticatedDeviceID() == "" {
			continue
		}
		c.pushEvent("docs.changed", event)
	}
}

func validChatDocName(name string) bool {
	id, ok := strings.CutPrefix(name, "chat-")
	return ok && id != "" && id != "." && id != ".." &&
		!strings.ContainsAny(id, `/\`) && !strings.Contains(id, "..")
}

func (s *Server) handleChatDocChannel(c *conn, req request) {
	backend := func() (ChatDocBackend, bool) {
		b, ok := s.backend.(ChatDocBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", req.Method+" is not supported")
		}
		return b, ok
	}
	fail := func(err error) {
		c.respondError(req.ID, errorCode(err), err.Error())
	}
	badRequest := func(msg string) {
		c.respondError(req.ID, "bad_request", msg)
	}

	switch req.Method {
	case "docs.get":
		var params struct {
			Name string `json:"name"`
		}
		if err := decodeParams(req.Params, &params); err != nil || !validChatDocName(params.Name) {
			badRequest("unknown document name")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		value, version, err := b.DocGet(params.Name)
		if err != nil {
			fail(err)
			return
		}
		if len(value) == 0 {
			value = json.RawMessage("null")
		}
		if len(value) > MaxFrameSize-1024 {
			c.respondError(req.ID, "too_large", fmt.Sprintf("docs.get %s: %d bytes exceeds the frame limit", params.Name, len(value)))
			return
		}
		c.respond(req.ID, struct {
			Value   json.RawMessage `json:"value"`
			Version uint64          `json:"version"`
		}{Value: value, Version: version})

	case "chat.doc_append":
		var params struct {
			ChatID string          `json:"chat_id"`
			Item   json.RawMessage `json:"item"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" ||
			len(params.Item) == 0 || string(params.Item) == "null" {
			badRequest("chat_id and item required")
			return
		}
		var item core.ChatItem
		if err := json.Unmarshal(params.Item, &item); err != nil {
			badRequest("invalid item")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		docID, err := b.AppendChatDocItem(params.ChatID, item)
		if err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, struct {
			DocID string `json:"doc_id"`
		}{DocID: docID})

	case "chat.doc_set_text":
		var params struct {
			ChatID string  `json:"chat_id"`
			ItemID string  `json:"item_id"`
			Text   *string `json:"text"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" ||
			params.ItemID == "" || params.Text == nil {
			badRequest("chat_id, item_id and text required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		if err := b.SetChatDocItemText(params.ChatID, params.ItemID, *params.Text); err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.doc_set_fields":
		var params struct {
			ChatID string         `json:"chat_id"`
			ItemID string         `json:"item_id"`
			Fields map[string]any `json:"fields"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" ||
			params.ItemID == "" || params.Fields == nil {
			badRequest("chat_id, item_id and fields required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		if err := b.SetChatDocItemFields(params.ChatID, params.ItemID, params.Fields); err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.doc_retry":
		var params struct {
			ChatID string `json:"chat_id"`
			ItemID string `json:"item_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" || params.ItemID == "" {
			badRequest("chat_id and item_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		attempt, err := b.RetryChatDocItem(params.ChatID, params.ItemID)
		if err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, struct {
			Attempt int `json:"attempt"`
		}{Attempt: attempt})

	case "chat.doc_create_row":
		var params struct {
			Chat json.RawMessage `json:"chat"`
		}
		if err := decodeParams(req.Params, &params); err != nil ||
			len(params.Chat) == 0 || string(params.Chat) == "null" {
			badRequest("chat required")
			return
		}
		var chat core.Chat
		if err := json.Unmarshal(params.Chat, &chat); err != nil || chat.ID == "" {
			badRequest("invalid chat")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		if err := b.CreateChatRow(chat); err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.doc_update_chat":
		var params struct {
			Chat json.RawMessage `json:"chat"`
		}
		if err := decodeParams(req.Params, &params); err != nil ||
			len(params.Chat) == 0 || string(params.Chat) == "null" {
			badRequest("chat required")
			return
		}
		var chat core.Chat
		if err := json.Unmarshal(params.Chat, &chat); err != nil || chat.ID == "" {
			badRequest("invalid chat")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		if err := b.UpdateChatFields(chat); err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.doc_upsert_project":
		var params struct {
			Project json.RawMessage `json:"project"`
		}
		if err := decodeParams(req.Params, &params); err != nil ||
			len(params.Project) == 0 || string(params.Project) == "null" {
			badRequest("project required")
			return
		}

		var wire core.ProjectWire
		if err := json.Unmarshal(params.Project, &wire); err != nil || wire.ID == "" {
			badRequest("invalid project")
			return
		}
		project := wire.Project
		project.HostID = wire.HostID
		b, ok := backend()
		if !ok {
			return
		}
		if err := b.UpsertProject(project); err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.doc_delete_project":
		var params struct {
			ProjectID string `json:"project_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
			badRequest("project_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		if err := b.RemoveProject(params.ProjectID); err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.doc_rebind_chat":
		var params struct {
			ChatID string `json:"chat_id"`
			HostID string `json:"host_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			badRequest("chat_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		if err := b.RebindChatHost(params.ChatID, params.HostID); err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.doc_rebind_project":
		var params struct {
			ProjectID string `json:"project_id"`
			HostID    string `json:"host_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
			badRequest("project_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		moved, err := b.RebindProjectHost(params.ProjectID, params.HostID)
		if err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, struct {
			Moved []string `json:"moved"`
		}{Moved: nonNilStrings(moved)})

	case "chat.doc_meta":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			badRequest("chat_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		chat, found := b.ChatDocMeta(params.ChatID)
		result := struct {
			Chat core.Chat `json:"chat"`
			OK   bool      `json:"ok"`
		}{Chat: chat, OK: found}
		c.respond(req.ID, result)

	case "chat.doc_list":
		b, ok := backend()
		if !ok {
			return
		}
		chats := b.ChatDocList()
		if chats == nil {
			chats = []core.Chat{}
		}
		c.respond(req.ID, struct {
			Chats []core.Chat `json:"chats"`
		}{Chats: chats})

	case "project.doc_list":
		b, ok := backend()
		if !ok {
			return
		}
		projects := b.ProjectDocList()
		if projects == nil {
			projects = []core.Project{}
		}

		c.respond(req.ID, struct {
			Projects []core.ProjectWire `json:"projects"`
		}{Projects: core.ProjectWireList(projects)})

	case "asset.doc_list":
		b, ok := backend()
		if !ok {
			return
		}
		ab, ok := b.(core.AssetDocBackend)
		if !ok {
			c.respond(req.ID, struct {
				Assets []core.Asset `json:"assets"`
			}{Assets: []core.Asset{}})
			return
		}
		assets := ab.AssetDocList()
		if assets == nil {
			assets = []core.Asset{}
		}
		c.respond(req.ID, struct {
			Assets []core.Asset `json:"assets"`
		}{Assets: assets})

	case "asset.doc_upsert":
		var params struct {
			Asset core.Asset `json:"asset"`
		}
		if err := decodeParams(req.Params, &params); err != nil || !core.ValidAssetID(params.Asset.ID) {
			badRequest("valid asset required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		ab, ok := b.(core.AssetDocBackend)
		if !ok {
			c.respondError(req.ID, "unavailable", "asset doc backend unavailable")
			return
		}
		if err := ab.UpsertAsset(params.Asset); err != nil {
			c.respondError(req.ID, "internal_error", err.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "asset.doc_delete":
		var params struct {
			AssetID string `json:"asset_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || !core.ValidAssetID(params.AssetID) {
			badRequest("valid asset_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		ab, ok := b.(core.AssetDocBackend)
		if !ok {
			c.respondError(req.ID, "unavailable", "asset doc backend unavailable")
			return
		}
		if err := ab.DeleteAsset(params.AssetID); err != nil {
			c.respondError(req.ID, "internal_error", err.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.doc_host_binding":
		var params struct {
			ProjectID string `json:"project_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
			badRequest("project_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		hostID, name := b.ChatDocHostBinding(params.ProjectID)
		c.respond(req.ID, struct {
			HostID string `json:"host_id"`
			Name   string `json:"name"`
		}{HostID: hostID, Name: name})

	case "project.doc_host_binding":
		var params struct {
			ProjectID string `json:"project_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
			badRequest("project_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		c.respond(req.ID, struct {
			HostID string `json:"host_id"`
		}{HostID: b.ProjectDocHostBinding(params.ProjectID)})

	case "project.doc_deleted":
		var params struct {
			ProjectID string `json:"project_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
			badRequest("project_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		c.respond(req.ID, struct {
			Deleted bool `json:"deleted"`
		}{Deleted: b.ProjectDocDeleted(params.ProjectID)})

	case "host.doc_name":
		var params struct {
			HostID string `json:"host_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.HostID == "" {
			badRequest("host_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		c.respond(req.ID, struct {
			Name string `json:"name"`
		}{Name: b.HostDocName(params.HostID)})

	case "chat.doc_title":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			badRequest("chat_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		title, found := b.ChatDocTitle(params.ChatID)
		c.respond(req.ID, struct {
			Title string `json:"title"`
			OK    bool   `json:"ok"`
		}{Title: title, OK: found})

	case "chat.doc_items_page":
		var params struct {
			ChatID      string `json:"chat_id"`
			BeforeIndex int    `json:"before_index"`
			Limit       int    `json:"limit"`
		}
		params.BeforeIndex = -1
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			badRequest("chat_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		page, err := b.LoadChatDocItemsPage(params.ChatID, params.BeforeIndex, params.Limit)
		if err != nil {
			fail(err)
			return
		}
		if page.Items == nil {
			page.Items = []core.ChatItem{}
		}
		c.respond(req.ID, page)

	case "chat.doc_search":
		var params struct {
			ChatID string `json:"chat_id"`
			Query  string `json:"query"`
			Limit  int    `json:"limit"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			badRequest("chat_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		matches, err := b.SearchChatDocItems(params.ChatID, params.Query, params.Limit)
		if err != nil {
			fail(err)
			return
		}
		if matches == nil {
			matches = []core.ChatInThreadMatch{}
		}
		c.respond(req.ID, struct {
			Matches []core.ChatInThreadMatch `json:"matches"`
		}{Matches: matches})

	case "chat.doc_turns":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			badRequest("chat_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		turns, err := b.ChatDocTurnSummaries(params.ChatID)
		if err != nil {
			fail(err)
			return
		}
		if turns == nil {
			turns = []core.ChatTurnSummary{}
		}
		c.respond(req.ID, struct {
			Turns []core.ChatTurnSummary `json:"turns"`
		}{Turns: turns})

	case "chat.doc_changes":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			badRequest("chat_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		files, err := b.ChatDocFileChanges(params.ChatID)
		if err != nil {
			fail(err)
			return
		}
		if files == nil {
			files = []core.ChatFileRef{}
		}
		c.respond(req.ID, struct {
			Files []core.ChatFileRef `json:"files"`
		}{Files: files})

	case "chat.doc_snapshot":
		var params struct {
			ChatID     string `json:"chat_id"`
			SnapshotID string `json:"snapshot_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.SnapshotID == "" {
			badRequest("snapshot_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		data, found, err := b.LoadChatDocSnapshot(params.ChatID, params.SnapshotID)
		if err != nil {
			fail(err)
			return
		}
		if len(data) > MaxFrameSize-1024 {
			c.respondError(req.ID, "too_large", fmt.Sprintf("chat.doc_snapshot %s: %d bytes exceeds the frame limit", params.SnapshotID, len(data)))
			return
		}
		c.respond(req.ID, struct {
			Data  []byte `json:"data,omitempty"`
			Found bool   `json:"found"`
		}{Data: data, Found: found})

	default:
		c.respondError(req.ID, "unsupported", req.Method+" is not supported")
	}
}

func (c *conn) handleBlobRPC(req request) bool {
	s := c.srv
	switch req.Method {
	case "blob.check":
		var params struct {
			IDs []string `json:"ids"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "ids must be an array")
			return true
		}
		if len(params.IDs) > MaxBlobCheckIDs {
			c.respondError(req.ID, "bad_request", fmt.Sprintf("at most %d blob ids", MaxBlobCheckIDs))
			return true
		}
		for _, id := range params.IDs {
			if !ValidBlobID(id) {
				c.respondError(req.ID, "bad_request", "invalid blob id")
				return true
			}
		}
		runUIResult(c, req.ID, func() (BlobCheckResult, error) {
			missing, err := s.backend.BlobCheck(params.IDs)
			return BlobCheckResult{Missing: nonNilStrings(missing)}, err
		})

	case "blob.put":
		var params struct {
			ID         string `json:"id"`
			TransferID string `json:"transfer_id"`
			Seq        uint64 `json:"seq"`
			Final      bool   `json:"final"`
			Data       []byte `json:"data"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed blob.put params")
			return true
		}
		if !ValidBlobID(params.ID) {
			c.respondError(req.ID, "bad_request", "invalid blob id")
			return true
		}
		if params.TransferID == "" || len(params.TransferID) > 128 {
			c.respondError(req.ID, "bad_request", "transfer_id required")
			return true
		}
		if len(params.Data) == 0 {
			c.respondError(req.ID, "bad_request", "chunk has no data")
			return true
		}
		if len(params.Data) > MaxBlobPutChunkBytes {
			c.respondError(req.ID, "bad_request",
				fmt.Sprintf("chunk exceeds %d KiB", MaxBlobPutChunkBytes>>10))
			return true
		}
		c.blobMu.Lock()
		assembled, err := c.addBlobChunk(params.ID, params.TransferID, params.Seq, params.Final, params.Data)
		c.blobMu.Unlock()
		if err != nil {
			c.respondError(req.ID, "bad_request", err.Error())
			return true
		}
		if !params.Final {
			c.respond(req.ID, BlobPutResult{Received: params.Seq})
			return true
		}
		runUIResult(c, req.ID, func() (BlobPutResult, error) {
			return BlobPutResult{Received: params.Seq}, s.backend.BlobPut(params.ID, assembled)
		})

	case "blob.get":
		var params struct {
			ID     string `json:"id"`
			Offset int64  `json:"offset"`
			Max    int64  `json:"max"`
		}
		if err := decodeParams(req.Params, &params); err != nil ||
			params.Offset < 0 || params.Max < 0 {
			c.respondError(req.ID, "bad_request", "id, offset and max required")
			return true
		}
		if !ValidBlobID(params.ID) {
			c.respondError(req.ID, "bad_request", "invalid blob id")
			return true
		}
		max := params.Max
		if max <= 0 || max > MaxBlobGetBytes {
			max = MaxBlobGetBytes
		}
		var page BlobGetResult
		var callErr error
		s.callUIAsync(func() { page, callErr = s.backend.BlobGet(params.ID, params.Offset, int(max)) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}

			if len(page.Data) > MaxBlobGetBytes {
				c.respondError(req.ID, errorCode(ErrUnsupported), "blob page exceeds the frame budget")
				return
			}
			c.respond(req.ID, page)
		})

	default:
		return false
	}
	return true
}

func syncHelloDeviceID(messages []localsync.Message) string {
	for _, msg := range messages {
		if msg.Type != localsync.TypeHello {
			continue
		}
		var hello localsync.Hello
		if err := msg.Decode(&hello); err == nil && hello.DeviceID != "" {
			return hello.DeviceID
		}
	}
	return ""
}

func (c *conn) handleSyncRPC(req request) {
	s := c.srv
	go func() {
		c.syncMu.Lock()
		defer c.syncMu.Unlock()
		var params struct {
			Messages     []localsync.Message `json:"messages"`
			MessagesZstd []byte              `json:"messages_zstd"`
			AcceptZstd   bool                `json:"accept_zstd"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "messages must be an array of sync messages")
			return
		}
		if len(params.MessagesZstd) > 0 {
			decoded, err := DecodeSyncMessagesZstd(params.MessagesZstd)
			if err != nil {
				c.respondError(req.ID, "bad_request", err.Error())
				return
			}
			params.Messages = decoded
		}
		deviceID := c.authenticatedDeviceID()
		if deviceID == "" {
			c.respondError(req.ID, "not_ready", "connection is not authenticated")
			return
		}

		if len(params.MessagesZstd) == 0 && params.Messages != nil && len(params.Messages) == 0 {
			result := c.drainSyncPage(params.AcceptZstd)
			result.SyncEpoch = s.syncEpoch
			c.respond(req.ID, result)
			return
		}
		if c.syncReplyPending() {
			c.respondError(req.ID, "bad_request", "drain the previous sync reply first")
			return
		}

		trusted := c.local || (s.cfg.TrustedDevice != nil && s.cfg.TrustedDevice(deviceID))
		peerDoc := c.announcedDocDeviceID()
		if peerDoc == "" {
			peerDoc = syncHelloDeviceID(params.Messages)
		}
		policy := localsync.Policy{
			Epoch:       s.syncEpoch,
			Trusted:     trusted,
			BindAuthors: !trusted,
			PeerDoc:     peerDoc,
		}
		var out []localsync.Message
		var ok bool
		var callErr error
		if concurrent, isConcurrent := s.backend.(ConcurrentSyncBackend); isConcurrent {
			const slow = 250 * time.Millisecond
			ok = true
			start := time.Now()
			out, callErr = concurrent.SyncWithPolicy(deviceID, policy, params.Messages)
			elapsed := time.Since(start)
			if elapsed >= slow || callErr != nil {
				code := "ok"
				if callErr != nil {
					code = errorCode(callErr)
				}
				s.logf("rpc method=%s client=%s id=%d conn=%s messages=%d params_bytes=%d status=completed code=%s ui_queue_ms=0 ui_exec_ms=%d",
					req.Method, syncTrace(req.Trace), req.ID, c.id, len(params.Messages), len(req.Params), code, elapsed.Milliseconds())
			}
		} else {
			ok, callErr = c.callSyncUI(req, len(params.Messages), func() error {
				if policyBackend, ok := s.backend.(SyncPolicyBackend); ok {
					policyBackend.SetSyncPolicy(deviceID, policy)
				}
				var err error
				out, err = s.backend.Sync(deviceID, params.Messages)
				return err
			})
		}
		if !ok {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}

		for _, msg := range params.Messages {
			if msg.Type != localsync.TypeHello {
				continue
			}
			var hello localsync.Hello
			if err := msg.Decode(&hello); err != nil || hello.DeviceID == "" {
				continue
			}
			c.mu.Lock()
			c.docDeviceID = hello.DeviceID
			c.mu.Unlock()
		}
		result, err := c.queueSyncReply(out, params.AcceptZstd)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		result.SyncEpoch = s.syncEpoch
		c.respond(req.ID, result)
	}()
}
