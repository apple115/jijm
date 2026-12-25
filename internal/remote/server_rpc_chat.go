package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"jijm/internal/core"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

func captureChat(backend PublishSource, chatID string) (ChatSnapshot, func([]ChatItem), error) {
	if capturer, ok := backend.(chatCaptureBackend); ok {
		return capturer.CaptureChat(chatID)
	}
	chat, err := backend.Chat(chatID)
	return chat, nil, err
}

var (
	effortValues         = []string{"", "low", "medium", "high", "xhigh", "max"}
	permissionModeValues = []string{"dontAsk", "default", "acceptEdits", "plan", "auto", "bypassPermissions"}
)

func validEffortValue(value string) bool {
	for _, choice := range effortValues {
		if value == choice {
			return true
		}
	}
	return false
}

func validPermissionModeValue(value string) bool {
	for _, choice := range permissionModeValues {
		if value == choice {
			return true
		}
	}
	return false
}

func validEngineValue(value string) bool {
	switch value {
	case "claude", "agy", "codex", "pi":
		return true
	default:
		return false
	}
}

func validChatItemID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == ':', r == '.':
		default:
			return false
		}
	}
	return true
}

func validClientChatID(id string) bool { return core.IsHexID(id, 8) }

const (
	clientMsgSeenTTL   = 24 * time.Hour
	clientMsgSeenLimit = 2048
)

func (s *Server) isClientMsgSeen(chatID, msgID string) bool {
	if msgID == "" {
		return false
	}
	key := chatID + "\x00" + msgID
	s.mu.Lock()
	defer s.mu.Unlock()
	ts, ok := s.sentClientMsgs[key]
	if !ok {
		return false
	}
	if time.Since(ts) > clientMsgSeenTTL {
		delete(s.sentClientMsgs, key)
		return false
	}
	return true
}

func (s *Server) markClientMsgSeen(chatID, msgID string) {
	if msgID == "" {
		return
	}
	now := time.Now()
	key := chatID + "\x00" + msgID
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sentClientMsgs == nil {
		s.sentClientMsgs = make(map[string]time.Time)
	}
	if len(s.sentClientMsgs) >= clientMsgSeenLimit {
		cutoff := now.Add(-clientMsgSeenTTL)
		for k, ts := range s.sentClientMsgs {
			if ts.Before(cutoff) {
				delete(s.sentClientMsgs, k)
			}
		}
		if len(s.sentClientMsgs) >= clientMsgSeenLimit {
			clear(s.sentClientMsgs)
		}
	}
	s.sentClientMsgs[key] = now
}

func chatSendError(text string, images []ChatImageUpload, attachments []ChatAttachmentUpload) string {
	if len(images) > MaxChatImages {
		return fmt.Sprintf("at most %d images per message", MaxChatImages)
	}
	if len(attachments) > MaxChatAttachments {
		return fmt.Sprintf("at most %d attachments per message", MaxChatAttachments)
	}
	if strings.TrimSpace(text) == "" && len(images) == 0 && len(attachments) == 0 {
		return "text, images or attachments required"
	}
	for i, attachment := range attachments {
		if !ValidBlobID(attachment.BlobID) {
			return fmt.Sprintf("attachment %d has invalid blob id", i+1)
		}
		if strings.TrimSpace(attachment.Name) == "" {
			return fmt.Sprintf("attachment %d has no name", i+1)
		}
	}
	total := 0
	for i, img := range images {
		switch img.MediaType {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			return fmt.Sprintf("image %d has unsupported media type", i+1)
		}
		if img.BlobID != "" {
			if !ValidBlobID(img.BlobID) {
				return fmt.Sprintf("image %d has invalid blob id", i+1)
			}
			if len(img.Data) > 0 {
				return fmt.Sprintf("image %d has both blob_id and data", i+1)
			}
			continue
		}
		if len(img.Data) == 0 {
			return fmt.Sprintf("image %d has no data", i+1)
		}
		total += len(img.Data)
	}
	if total > MaxChatUploadBytes {
		return fmt.Sprintf("images exceed %d KiB", MaxChatUploadBytes>>10)
	}
	return ""
}

func clampChatFileResult(result ChatFileResult) ChatFileResult {
	if len(result.ImageData) > MaxChatImageBytes {
		result.ImageData = nil
		result.ImageMediaType = ""
		result.ImageWidth = 0
		result.ImageHeight = 0
		result.Binary = true
	}
	for {
		raw, err := json.Marshal(result)
		if err == nil && len(raw) <= maxFilesResultBytes {
			return result
		}
		if len(result.ImageData) > 0 {
			result.ImageData = nil
			result.ImageMediaType = ""
			result.ImageWidth = 0
			result.ImageHeight = 0
			result.Binary = true
			continue
		}
		if len(result.Entries) > 0 {
			result.Entries = result.Entries[:len(result.Entries)/2]
			result.Truncated = true
			continue
		}
		if len(result.Candidates) > 0 {
			result.Candidates = result.Candidates[:len(result.Candidates)/2]
			result.Truncated = true
			continue
		}
		if err != nil || result.Text == "" {
			return result
		}
		cut := len(result.Text) * 3 / 4
		for cut > 0 && !utf8.RuneStart(result.Text[cut]) {
			cut--
		}
		result.Text = result.Text[:cut]
		result.Truncated = true
	}
}

var (
	chatCommandsPollEvery = 50 * time.Millisecond
	chatCommandsWait      = 6 * time.Second
)

func (c *conn) serveChatCommands(id int64, backend ChatCommandsBackend, chatID, projectID, engine string, refresh bool) {
	useProject := chatID == ""
	projBackend, hasProjectBackend := backend.(ProjectCommandsBackend)
	snapshot := func() (ChatCommandsResult, error, bool) {
		var result ChatCommandsResult
		var callErr error
		if useProject {
			if !hasProjectBackend {
				return ChatCommandsResult{}, ErrUnsupported, true
			}
			if !c.srv.callUI(func() { result, callErr = projBackend.ProjectCommandsSnapshot(projectID, engine) }) {
				return ChatCommandsResult{}, nil, false
			}
			return result, callErr, true
		}
		if !c.srv.callUI(func() { result, callErr = backend.ChatCommandsSnapshot(chatID) }) {
			return ChatCommandsResult{}, nil, false
		}
		return result, callErr, true
	}
	result, callErr, ok := snapshot()
	if !ok {
		c.respondError(id, "not_ready", "desktop is busy")
		return
	}
	if !useProject && errors.Is(callErr, ErrUnknownChat) && hasProjectBackend && (projectID != "" || engine != "") {
		useProject = true
		result, callErr, ok = snapshot()
		if !ok {
			c.respondError(id, "not_ready", "desktop is busy")
			return
		}
	}
	if callErr != nil {
		c.respondError(id, errorCode(callErr), callErr.Error())
		return
	}
	if result.Loaded || (result.Error != "" && !refresh) {
		c.respond(id, nonNilChatCommands(result))
		return
	}
	if !c.srv.callUI(func() {
		if useProject {
			callErr = projBackend.RefreshProjectCommands(projectID, engine)
		} else {
			callErr = backend.RefreshChatCommands(chatID)
		}
	}) {
		c.respondError(id, "not_ready", "desktop is busy")
		return
	}
	if callErr != nil {
		c.respondError(id, errorCode(callErr), callErr.Error())
		return
	}
	deadline := time.Now().Add(chatCommandsWait)
	for time.Now().Before(deadline) {
		select {
		case <-c.done:
			return
		case <-time.After(chatCommandsPollEvery):
		}
		result, callErr, ok = snapshot()
		if !ok {
			c.respondError(id, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(id, errorCode(callErr), callErr.Error())
			return
		}
		if result.Loaded || result.Error != "" {
			c.respond(id, nonNilChatCommands(result))
			return
		}
	}
	result.Error = "命令加载超时"
	c.respond(id, nonNilChatCommands(result))
}

func (s *Server) pushChatOpen(c *conn, chatID string, chat ChatSnapshot, haveVersion uint64, epoch string) {
	deviceID := c.authenticatedDeviceID()
	prev, seen := s.chatSeen(deviceID, chatID)
	capable := epoch != "" || (seen && prev.delta)
	if haveVersion != 0 && epoch != "" && epoch == s.syncEpoch && seen && prev.version == haveVersion &&
		(!prev.ackSeen || prev.acked == haveVersion) {
		if s.pushChatDelta(c, chatID, prev, chat) {
			s.rememberChat(deviceID, chatID, chat, true)
			return
		}
	}
	c.pushEvent("chat", chatEvent{
		ChatID: chatID, Version: chat.Version,
		Items: nonNilItems(chat.Items), Truncated: chat.Truncated,
		ObservedRepo: chat.ObservedRepo, ObservedWorktree: chat.ObservedWorktree,
		ObservedRev: chat.ObservedRev,
	})
	s.rememberChat(deviceID, chatID, chat, capable)
}

func (s *Server) pushChatUpdate(c *conn, chatID string, chat ChatSnapshot) {
	deviceID := c.authenticatedDeviceID()
	if prev, ok := s.chatSeen(deviceID, chatID); ok && prev.delta {
		if s.pushChatDelta(c, chatID, prev, chat) {
			s.rememberChat(deviceID, chatID, chat, true)
			return
		}
	}
	c.pushEvent("chat", chatEvent{
		ChatID: chatID, Version: chat.Version,
		Items: nonNilItems(chat.Items), Truncated: chat.Truncated,
		ObservedRepo: chat.ObservedRepo, ObservedWorktree: chat.ObservedWorktree,
		ObservedRev: chat.ObservedRev,
	})

	s.rememberChat(deviceID, chatID, chat, false)
}

func (s *Server) pushChatDelta(c *conn, chatID string, prev deviceChatSeen, chat ChatSnapshot) bool {
	delta := buildChatDelta(chatID, prev, chat)
	raw, err := json.Marshal(delta)
	if err != nil || len(raw) > maxEventBodyBytes {
		return false
	}
	c.pushEvent("chat.delta", delta)
	return true
}

func buildChatDelta(chatID string, prev deviceChatSeen, chat ChatSnapshot) chatDeltaEvent {
	delta := chatDeltaEvent{
		ChatID:           chatID,
		BaseVersion:      prev.version,
		Version:          chat.Version,
		Upsert:           []ChatItem{},
		Truncated:        chat.Truncated,
		ObservedRepo:     chat.ObservedRepo,
		ObservedWorktree: chat.ObservedWorktree,
		ObservedRev:      chat.ObservedRev,
	}
	prevByID := make(map[string]ChatItem, len(prev.items))
	prevPos := make(map[string]int, len(prev.items))
	for i, item := range prev.items {
		prevByID[item.ID] = item
		prevPos[item.ID] = i
	}
	current := make(map[string]ChatItem, len(chat.Items))
	overlap := 0
	orderBroken := false
	lastPrevIdx := -1
	sawNew := false
	for _, item := range chat.Items {
		current[item.ID] = item
		if idx, ok := prevPos[item.ID]; ok {
			overlap++
			if idx <= lastPrevIdx || sawNew {
				orderBroken = true
			}
			lastPrevIdx = idx
		} else {
			sawNew = true
		}
	}

	reset := orderBroken || (len(chat.Items) > 0 && overlap*2 < len(chat.Items))
	if reset {
		delta.Reset = true
		delta.Upsert = nonNilItems(chat.Items)
	} else {
		for _, item := range chat.Items {
			if old, ok := prevByID[item.ID]; !ok || !chatItemsEqual(old, item) {
				delta.Upsert = append(delta.Upsert, item)
			}
		}
	}
	if !chat.Truncated || reset {
		for id := range prevByID {
			if _, ok := current[id]; !ok {
				delta.Remove = append(delta.Remove, id)
			}
		}
	} else {

		for id := range prevByID {
			if _, ok := current[id]; !ok && core.IsStreamReplyID(id) {
				delta.Remove = append(delta.Remove, id)
			}
		}
	}
	sort.Strings(delta.Remove)
	return delta
}

func chatItemsEqual(a, b ChatItem) bool {
	if a.ID != b.ID || a.ReplyTo != b.ReplyTo || a.Kind != b.Kind || a.Text != b.Text || a.CreatedMS != b.CreatedMS || a.RunID != b.RunID ||
		a.ToolName != b.ToolName || a.ToolDetail != b.ToolDetail || a.ToolSummary != b.ToolSummary ||
		a.ToolDone != b.ToolDone || a.ToolOK != b.ToolOK || a.ToolUnknown != b.ToolUnknown ||
		a.PermissionID != b.PermissionID || a.PermissionState != b.PermissionState ||
		a.PermissionNote != b.PermissionNote || a.PermissionError != b.PermissionError ||
		a.HasImages != b.HasImages || a.HasAttachments != b.HasAttachments ||

		a.ExecState != b.ExecState || a.ExecAttempt != b.ExecAttempt ||
		a.ExecError != b.ExecError {
		return false
	}
	if !chatQuestionsEqual(a.Questions, b.Questions) || !chatAnswersEqual(a.QuestionAnswers, b.QuestionAnswers) {
		return false
	}
	if len(a.Images) != len(b.Images) {
		return false
	}
	for i := range a.Images {
		if a.Images[i] != b.Images[i] {
			return false
		}
	}
	if len(a.Attachments) != len(b.Attachments) {
		return false
	}
	for i := range a.Attachments {
		if a.Attachments[i] != b.Attachments[i] {
			return false
		}
	}
	return true
}

func chatQuestionsEqual(a, b []ChatQuestion) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Header != b[i].Header || a[i].Question != b[i].Question ||
			a[i].MultiSelect != b[i].MultiSelect || len(a[i].Options) != len(b[i].Options) {
			return false
		}
		for j := range a[i].Options {
			if a[i].Options[j] != b[i].Options[j] {
				return false
			}
		}
	}
	return true
}

func chatAnswersEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for question, answer := range a {
		if other, ok := b[question]; !ok || other != answer {
			return false
		}
	}
	return true
}

func (s *Server) chatSeen(deviceID, chatID string) (deviceChatSeen, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen, ok := s.seen[seenKey{deviceID: deviceID, chatID: chatID}]
	if !ok {
		return deviceChatSeen{}, false
	}
	return seen, true
}

func (s *Server) rememberChat(deviceID, chatID string, chat ChatSnapshot, delta bool) {
	items := append([]ChatItem(nil), chat.Items...)
	key := seenKey{deviceID: deviceID, chatID: chatID}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, exists := s.seen[key]
	if exists && old.version > chat.Version {

		return
	}
	if !exists {
		if s.deviceChatCountLocked(deviceID) >= maxChatSeenChats {
			s.evictOldestChatLocked(deviceID)
		}
		if s.deviceChatCountLocked(deviceID) == 0 &&
			s.deviceCountLocked() >= maxChatSeenDevices {
			s.evictOldestDeviceLocked()
		}
	}
	delta = delta || old.delta
	s.seenSeq++
	s.seen[key] = deviceChatSeen{
		version:          chat.Version,
		acked:            old.acked,
		ackSeen:          old.ackSeen,
		items:            items,
		truncated:        chat.Truncated,
		delta:            delta,
		touched:          s.seenSeq,
		observedRepo:     chat.ObservedRepo,
		observedWorktree: chat.ObservedWorktree,
		observedRev:      chat.ObservedRev,
	}
}

func (s *Server) ackChat(c *conn, chatID string, version uint64) {
	deviceID := c.authenticatedDeviceID()
	key := seenKey{deviceID: deviceID, chatID: chatID}
	s.mu.Lock()
	prev, ok := s.seen[key]
	if !ok {
		s.mu.Unlock()
		return
	}
	if version > prev.version {

		version = prev.version
	}
	if version > prev.acked || !prev.ackSeen {
		prev.acked = version
	}
	prev.ackSeen = true

	prev.delta = true
	s.seenSeq++
	prev.touched = s.seenSeq
	s.seen[key] = prev
	s.mu.Unlock()

	if version >= prev.version {
		return
	}

	c.chatSendMu.Lock()
	defer c.chatSendMu.Unlock()
	if c.chatState().id != chatID {
		return
	}
	latest, ok := s.chatSeen(deviceID, chatID)
	if !ok || version >= latest.version {
		return
	}
	c.pushEvent("chat", chatEvent{
		ChatID: chatID, Version: latest.version,
		Items: nonNilItems(latest.items), Truncated: latest.truncated,
	})
}

func (s *Server) deviceChatCountLocked(deviceID string) int {
	count := 0
	for key := range s.seen {
		if key.deviceID == deviceID {
			count++
		}
	}
	return count
}

func (s *Server) deviceCountLocked() int {
	devices := make(map[string]struct{}, len(s.seen))
	for key := range s.seen {
		devices[key.deviceID] = struct{}{}
	}
	return len(devices)
}

func (s *Server) evictOldestChatLocked(deviceID string) {
	var oldest seenKey
	var oldestTouched uint64
	found := false
	for key, seenByChat := range s.seen {
		if key.deviceID != deviceID {
			continue
		}
		if !found || seenByChat.touched < oldestTouched {
			oldest = key
			oldestTouched = seenByChat.touched
			found = true
		}
	}
	if found {
		delete(s.seen, oldest)
	}
}

func (s *Server) evictOldestDeviceLocked() {
	var oldestDevice string
	var oldestTouched uint64
	found := false
	for key, seenByChat := range s.seen {
		if !found || seenByChat.touched < oldestTouched {
			oldestDevice = key.deviceID
			oldestTouched = seenByChat.touched
			found = true
		}
	}
	if !found {
		return
	}
	for key := range s.seen {
		if key.deviceID == oldestDevice {
			delete(s.seen, key)
		}
	}
}

func (c *conn) handleChatRPC(req request) bool {
	s := c.srv
	switch req.Method {
	case "chat.open":
		var params struct {
			ChatID      string `json:"chat_id"`
			HaveVersion uint64 `json:"have_version"`
			SyncEpoch   string `json:"sync_epoch"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		var snapshot ChatSnapshot
		var resolveImages func([]ChatItem)
		var settings ChatSettings
		var settingsErr error
		var callErr error
		seq := c.chatOpenSeq.Add(1)
		s.callUIAsync(func() {
			if err := s.backend.SubscribeChat(params.ChatID); err != nil {
				callErr = err
				return
			}
			snapshot, resolveImages, callErr = captureChat(s.backend, params.ChatID)
			if callErr != nil {
				return
			}
			settings, settingsErr = s.backend.ChatSettings(params.ChatID)
		}, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			snapshot = completeChatSnapshot(params.ChatID, snapshot, resolveImages)
			c.chatSendMu.Lock()
			if c.chatOpenSeq.Load() != seq {
				c.respond(req.ID, map[string]any{})
				c.chatSendMu.Unlock()
				return
			}
			c.setChat(params.ChatID, snapshot.Version)
			c.respond(req.ID, map[string]any{})
			s.pushChatOpen(c, params.ChatID, snapshot, params.HaveVersion, params.SyncEpoch)
			if settingsErr == nil {
				c.pushSettings(params.ChatID, settings, true)
			}
			c.chatSendMu.Unlock()
		})

	case "chat.close":
		c.chatOpenSeq.Add(1)
		c.chatSendMu.Lock()
		c.setChat("", 0)
		c.respond(req.ID, map[string]any{})
		c.chatSendMu.Unlock()

	case "chat.ack":
		var params struct {
			ChatID  string `json:"chat_id"`
			Version uint64 `json:"version"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		c.respond(req.ID, map[string]any{})
		s.ackChat(c, params.ChatID, params.Version)

	case "chat.mark_read":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		reader, ok := s.backend.(ChatReadBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat read state is not supported")
			return true
		}
		c.runUI(req.ID, func() error { return reader.MarkChatRead(params.ChatID) })

	case "chat.doc_delete":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		deleter, ok := s.backend.(ChatDocDeleteBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat doc delete is not supported")
			return true
		}
		c.runUI(req.ID, func() error { return deleter.DeleteChatDoc(params.ChatID) })

	case "chat.send":
		var params struct {
			ChatID      string                 `json:"chat_id"`
			Text        string                 `json:"text"`
			ItemID      string                 `json:"item_id"`
			ClientMsgID string                 `json:"client_msg_id"`
			Images      []ChatImageUpload      `json:"images"`
			Attachments []ChatAttachmentUpload `json:"attachments"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		if params.ItemID != "" && !validChatItemID(params.ItemID) {
			c.respondError(req.ID, "bad_request", "invalid item_id")
			return true
		}
		if params.ClientMsgID != "" && !validChatItemID(params.ClientMsgID) {
			c.respondError(req.ID, "bad_request", "invalid client_msg_id")
			return true
		}
		if msg := chatSendError(params.Text, params.Images, params.Attachments); msg != "" {
			c.respondError(req.ID, "bad_request", msg)
			return true
		}
		if params.ClientMsgID != "" && s.isClientMsgSeen(params.ChatID, params.ClientMsgID) {
			c.respond(req.ID, map[string]any{})
			return true
		}
		c.runSyncUI(req, 0, func() error {
			if params.ClientMsgID != "" && s.isClientMsgSeen(params.ChatID, params.ClientMsgID) {
				return nil
			}
			err := s.backend.Send(params.ChatID, params.Text, params.ItemID, params.Images, params.Attachments)
			if err == nil && params.ClientMsgID != "" {
				s.markClientMsgSeen(params.ChatID, params.ClientMsgID)
			}
			return err
		})

	case "chat.interrupt":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		c.runUI(req.ID, func() error { return s.backend.InterruptChat(params.ChatID) })

	case "chat.commands":
		var params struct {
			ChatID    string `json:"chat_id"`
			ProjectID string `json:"project_id"`
			Engine    string `json:"engine"`
			Refresh   bool   `json:"refresh"`
		}
		if err := decodeParams(req.Params, &params); err != nil || (params.ChatID == "" && params.ProjectID == "" && params.Engine == "") {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		backend, ok := s.backend.(ChatCommandsBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.commands is unavailable")
			return true
		}

		go c.serveChatCommands(req.ID, backend, params.ChatID, params.ProjectID, params.Engine, params.Refresh)

	case "chat.btw.send":
		var params struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" || strings.TrimSpace(params.Text) == "" {
			c.respondError(req.ID, "bad_request", "chat_id and text required")
			return true
		}
		backend, ok := s.backend.(ChatBtwBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.btw is unavailable")
			return true
		}
		c.runUI(req.ID, func() error { return backend.SendChatBtw(params.ChatID, params.Text) })

	case "chat.btw.interrupt":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		backend, ok := s.backend.(ChatBtwBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.btw is unavailable")
			return true
		}
		c.runUI(req.ID, func() error { return backend.InterruptChatBtw(params.ChatID) })

	case "chat.btw.close":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		backend, ok := s.backend.(ChatBtwBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.btw is unavailable")
			return true
		}
		c.runUI(req.ID, func() error { return backend.CloseChatBtw(params.ChatID) })

	case "chat.restart", "chat.refresh_models":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		var action func(string) error
		if req.Method == "chat.refresh_models" {
			if backend, ok := s.backend.(interface{ RefreshChatModels(string) error }); ok {
				action = backend.RefreshChatModels
			}
		} else if backend, ok := s.backend.(ChatRestartBackend); ok {
			action = backend.RestartChat
		}
		if action == nil {
			c.respondError(req.ID, "unsupported", req.Method+" is unavailable")
			return true
		}
		c.runUI(req.ID, func() error { return action(params.ChatID) })

	case "chat.settings":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		runUIResult(c, req.ID, func() (ChatSettings, error) { return s.backend.ChatSettings(params.ChatID) })

	case "chat.set_model", "chat.set_effort", "chat.set_permission", "chat.set_engine":
		var params struct {
			ChatID string `json:"chat_id"`
			Value  string `json:"value"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		var setter func(chatID, value string) error
		switch req.Method {
		case "chat.set_model":
			setter = s.backend.SetChatModel
		case "chat.set_effort":
			setter = s.backend.SetChatEffort
		case "chat.set_engine":
			if !validEngineValue(params.Value) {
				c.respondError(req.ID, "bad_request", "unknown engine")
				return true
			}
			setter = s.backend.SetChatEngine
		default:
			if !validPermissionModeValue(params.Value) {
				c.respondError(req.ID, "bad_request", "unknown permission mode")
				return true
			}
			setter = s.backend.SetChatPermission
		}
		var settings ChatSettings
		var callErr error
		var unknownEffort bool
		s.callUIAsync(func() {
			if req.Method == "chat.set_effort" && !validEffortValue(params.Value) {
				current, err := s.backend.ChatSettings(params.ChatID)
				if err != nil {
					callErr = err
					return
				}
				if current.Engine != "codex" || !slices.ContainsFunc(current.Efforts, func(choice ChatSettingsChoice) bool {
					return choice.Value == params.Value
				}) {
					unknownEffort = true
					return
				}
			}
			if err := setter(params.ChatID, params.Value); err != nil {
				callErr = err
				return
			}
			settings, callErr = s.backend.ChatSettings(params.ChatID)
		}, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if unknownEffort {
				c.respondError(req.ID, "bad_request", "unknown effort")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, settings)
		})

	case "chat.new":
		var params struct {
			ProjectID string           `json:"project_id"`
			ChatID    string           `json:"chat_id"`
			Title     string           `json:"title"`
			AutoTitle *bool            `json:"auto_title"`
			Settings  *NewChatSettings `json:"settings"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return true
		}
		params.ChatID = strings.ToLower(strings.TrimSpace(params.ChatID))
		if params.ChatID != "" && !validClientChatID(params.ChatID) {
			c.respondError(req.ID, "bad_request", "invalid chat_id")
			return true
		}
		if settings := params.Settings; settings != nil {
			if settings.Engine != nil {
				value := strings.ToLower(strings.TrimSpace(*settings.Engine))
				if value != "" && !validEngineValue(value) {
					c.respondError(req.ID, "bad_request", "unknown engine")
					return true
				}
			}
			if settings.Mode != nil {
				value := strings.TrimSpace(*settings.Mode)
				if value != "" && !validPermissionModeValue(value) {
					c.respondError(req.ID, "bad_request", "unknown permission mode")
					return true
				}
			}
		}
		runUIResult(c, req.ID, func() (map[string]any, error) {
			var chatID string
			var err error
			if creator, ok := s.backend.(ClientChatCreator); ok {
				chatID, err = creator.CreateChat(NewChatParams{
					ProjectID: params.ProjectID,
					ChatID:    params.ChatID,
					Title:     params.Title,
					AutoTitle: params.AutoTitle,
					Settings:  params.Settings,
				})
			} else {
				chatID, err = s.backend.NewChat(params.ProjectID)
			}
			return map[string]any{"chat_id": chatID}, err
		})

	case "approval.resolve":
		var params struct {
			ChatID       string `json:"chat_id"`
			PermissionID int    `json:"permission_id"`
			Allow        bool   `json:"allow"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		c.runUI(req.ID, func() error {
			return s.backend.ResolveApproval(params.ChatID, params.PermissionID, params.Allow)
		})

	case "chat.answer_question":
		var params struct {
			ChatID       string            `json:"chat_id"`
			PermissionID int               `json:"permission_id"`
			Answers      map[string]string `json:"answers"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return true
		}
		if len(params.Answers) == 0 {
			c.respondError(req.ID, "bad_request", "answers required")
			return true
		}
		c.runUI(req.ID, func() error {
			return s.backend.AnswerQuestion(params.ChatID, params.PermissionID, params.Answers)
		})

	case "chat.image":
		var params struct {
			ChatID string `json:"chat_id"`
			ItemID string `json:"item_id"`
			Index  int    `json:"index"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" ||
			params.ItemID == "" || params.Index < 0 {
			c.respondError(req.ID, "bad_request", "chat_id, item_id and index required")
			return true
		}

		go func() {
			result, err := s.backend.ChatImage(params.ChatID, params.ItemID, params.Index)
			if err != nil {
				c.respondError(req.ID, errorCode(err), err.Error())
				return
			}

			if len(result.Data) > MaxChatImageBytes {
				c.respondError(req.ID, errorCode(ErrUnsupported), "image exceeds the frame budget")
				return
			}
			raw, err := json.Marshal(response{ID: req.ID, OK: true, Result: result})
			if err != nil || len(raw)+aeadTagSize > MaxFrameSize {
				c.respondError(req.ID, errorCode(ErrUnsupported), "image response exceeds one frame")
				return
			}
			c.send(raw)
		}()

	case "chat.file":
		var params struct {
			ChatID string `json:"chat_id"`
			Path   string `json:"path"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" ||
			strings.TrimSpace(params.Path) == "" {
			c.respondError(req.ID, "bad_request", "chat_id and path required")
			return true
		}
		fileBackend, ok := s.backend.(ChatFileBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.file is unavailable")
			return true
		}
		go func() {
			result, err := fileBackend.ChatFile(params.ChatID, params.Path)
			if err != nil {
				c.respondError(req.ID, errorCode(err), err.Error())
				return
			}
			result = clampChatFileResult(result)
			raw, err := json.Marshal(response{ID: req.ID, OK: true, Result: result})
			if err != nil || len(raw)+aeadTagSize > MaxFrameSize {
				c.respondError(req.ID, errorCode(ErrUnsupported), "file response exceeds one frame")
				return
			}
			c.send(raw)
		}()

	default:
		return false
	}
	return true
}
