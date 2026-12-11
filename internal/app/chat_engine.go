package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
	"jijm/internal/fsutil"
	"jijm/internal/localstore"
)

// The chat engine controller. A chat belongs to jijm; each engine keeps its
// own native session on this host, and switching only changes who runs the
// next turn. The handoff text covers the turns one engine did not see.

var errChatEngineBusy = errors.New("聊天还在处理上一轮，停稳后再切换引擎")

var errChatEngineBot = errors.New("Bot 与 Work 聊天首版固定使用 Claude")

// findChatEngine is the availability probe for one engine. Tests replace it
// so a switch decision never depends on installed software.
var findChatEngine = func(id chatengine.ID, configured string) error {
	if id == chatengine.Claude {
		_, err := claude.FindClaude(configured)
		return err
	}
	_, err := chatengine.Find(id)
	return err
}

var chatEngineChoices = []chatengine.ID{chatengine.Claude, chatengine.Agy, chatengine.Codex, chatengine.Pi}

// chatEngineRef is one engine's native session for one chat, and the row up
// to which that session has already seen the conversation.
type chatEngineRef struct {
	ID      string `json:"id,omitempty"`
	Through string `json:"through,omitempty"`
	Model   string `json:"model,omitempty"`
}

type chatEngineRecord struct {
	Engines  map[string]chatEngineRef `json:"engines,omitempty"`
	CarryOff bool                     `json:"carry_off,omitempty"`
}

type chatEngineStore struct {
	Version int                          `json:"version"`
	Chats   map[string]*chatEngineRecord `json:"chats,omitempty"`
}

const chatEngineStoreVersion = 1

// chatEngineHandoffLimit bounds the text one switch carries into an engine
// that has not seen those turns.
const chatEngineHandoffLimit = 8000

func chatEngineStorePath() string {
	settings := settingsPath()
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "chat-engines.json")
}

var (
	chatEngineCacheMu    sync.Mutex
	chatEngineCachePath  string
	chatEngineCacheStore *chatEngineStore
	chatEngineWriter     = localstore.NewAsyncFileWriter(50 * time.Millisecond)
)

func cloneChatEngineStore(src *chatEngineStore) *chatEngineStore {
	out := &chatEngineStore{Version: chatEngineStoreVersion, Chats: map[string]*chatEngineRecord{}}
	if src == nil {
		return out
	}
	if src.Version != 0 {
		out.Version = src.Version
	}
	for id, rec := range src.Chats {
		if rec == nil {
			continue
		}
		cp := &chatEngineRecord{
			CarryOff: rec.CarryOff,
			Engines:  make(map[string]chatEngineRef, len(rec.Engines)),
		}
		for k, v := range rec.Engines {
			cp.Engines[k] = v
		}
		out.Chats[id] = cp
	}
	return out
}

func loadChatEngineStore() *chatEngineStore {
	path := chatEngineStorePath()
	if path == "" {
		return &chatEngineStore{Version: chatEngineStoreVersion, Chats: map[string]*chatEngineRecord{}}
	}
	chatEngineCacheMu.Lock()
	if chatEngineCachePath == path && chatEngineCacheStore != nil {
		cp := cloneChatEngineStore(chatEngineCacheStore)
		chatEngineCacheMu.Unlock()
		return cp
	}
	chatEngineCacheMu.Unlock()

	store := &chatEngineStore{Version: chatEngineStoreVersion, Chats: map[string]*chatEngineRecord{}}
	if raw, err := chatEngineWriter.ReadPendingOrDisk(path); err == nil {
		var decoded chatEngineStore
		if json.Unmarshal(raw, &decoded) == nil {
			if decoded.Chats == nil {
				decoded.Chats = map[string]*chatEngineRecord{}
			}
			store = &decoded
		}
	}
	chatEngineCacheMu.Lock()
	chatEngineCachePath = path
	chatEngineCacheStore = cloneChatEngineStore(store)
	chatEngineCacheMu.Unlock()
	return store
}

func saveChatEngineStore(store *chatEngineStore) error {
	path := chatEngineStorePath()
	if path == "" || store == nil {
		return nil
	}
	raw, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	chatEngineCacheMu.Lock()
	chatEngineCachePath = path
	chatEngineCacheStore = cloneChatEngineStore(store)
	chatEngineCacheMu.Unlock()
	chatEngineWriter.Write(path, raw, fsutil.AtomicWriteOptions{
		DirPerm: 0o700,
		Perm:    0o600,
		NoSync:  true,
	}, false)
	return nil
}

func flushChatEngineStore(ctx context.Context) error {
	return chatEngineWriter.Flush(ctx)
}

// record returns the chat's record, creating it when absent.
func (s *chatEngineStore) record(chatID string) *chatEngineRecord {
	if s.Chats == nil {
		s.Chats = map[string]*chatEngineRecord{}
	}
	record := s.Chats[chatID]
	if record == nil {
		record = &chatEngineRecord{}
		s.Chats[chatID] = record
	}
	if record.Engines == nil {
		record.Engines = map[string]chatEngineRef{}
	}
	return record
}

// chatEngineID folds a stored engine name onto a known engine. A row written
// before engines existed, or one naming an engine this build does not have,
// reads as Claude Code.
func chatEngineID(meta Chat) chatengine.ID {
	switch chatengine.ID(strings.ToLower(strings.TrimSpace(meta.Engine))) {
	case chatengine.Agy:
		return chatengine.Agy
	case chatengine.Codex:
		return chatengine.Codex
	case chatengine.Pi:
		return chatengine.Pi
	}
	return chatengine.Claude
}

// storedChatEngine is the chat document's value for an engine: Claude Code is
// the empty string, every other engine its own name.
func storedChatEngine(id chatengine.ID) string {
	if id == chatengine.Claude {
		return ""
	}
	return string(id)
}

// isCatalogEngine reports an engine whose model catalog comes from the
// engine itself and whose empty model value means that engine's default.
func isCatalogEngine(meta Chat) bool {
	id := chatEngineID(meta)
	return id == chatengine.Codex || id == chatengine.Pi
}

// chatEngineReference reads one engine's saved native session for a chat.
// Claude's id lives in the chat row; the other engines live in the host's
// engine store.
func (a *App) chatEngineReference(c *chatState, id chatengine.ID) chatEngineRef {
	if c == nil {
		return chatEngineRef{}
	}
	ref := loadChatEngineStore().record(c.meta.ID).Engines[string(id)]
	if id == chatengine.Claude {
		ref.ID = c.meta.SessionID
	}
	return ref
}

// forgetEngineSession drops one engine's native session for a chat and leaves
// every other engine's session alone. Clearing the through point makes the
// next start hand the recent rows to the new session, so a lost conversation
// continues with its context instead of starting blank.
func (a *App) forgetEngineSession(c *chatState, id chatengine.ID) {
	if c == nil {
		return
	}
	if id == chatengine.Claude {
		a.forgetChatSession(c)
		return
	}
	store := loadChatEngineStore()
	record := store.record(c.meta.ID)
	ref, ok := record.Engines[string(id)]
	if !ok || (ref.ID == "" && ref.Through == "") {
		return
	}
	ref.ID, ref.Through = "", ""
	record.Engines[string(id)] = ref
	if err := saveChatEngineStore(store); err != nil {
		a.notify("清除引擎会话失败："+err.Error(), true)
	}
}

func (a *App) chatEngineCarry(c *chatState) bool {
	if c == nil {
		return false
	}
	return !loadChatEngineStore().record(c.meta.ID).CarryOff
}

// setChatEngineCarry records whether a switch should carry the rows the
// target engine's session has not seen.
func (a *App) setChatEngineCarry(c *chatState, carry bool) {
	if c == nil {
		return
	}
	store := loadChatEngineStore()
	store.record(c.meta.ID).CarryOff = !carry
	if err := saveChatEngineStore(store); err != nil {
		a.notify("保存引擎偏好失败："+err.Error(), true)
	}
}

// chatEngineLastTextID is the newest assistant row, the point a native
// session has seen once its turn ends there.
func chatEngineLastTextID(c *chatState) string {
	if c == nil {
		return ""
	}
	for i := len(c.items) - 1; i >= 0; i-- {
		item := c.items[i]
		if item.Kind == ChatAssistant && !item.Subagent && item.ID != "" {
			return item.ID
		}
	}
	return ""
}

// noteNativeChatSession remembers the current engine's native session id.
// Claude keeps its established row field; every other engine is stored here.
func (a *App) noteNativeChatSession(c *chatState, sessionID string) {
	if c == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	id := chatEngineID(c.meta)
	if id == chatengine.Claude {
		a.noteChatSession(c, sessionID)
		return
	}
	store := loadChatEngineStore()
	record := store.record(c.meta.ID)
	ref := record.Engines[string(id)]
	ref.ID = strings.TrimSpace(sessionID)
	record.Engines[string(id)] = ref
	if err := saveChatEngineStore(store); err != nil {
		a.notify("保存引擎会话失败："+err.Error(), true)
	}
}

// noteChatEngineCompletion advances the engine's through point after a
// successful turn, so a later handoff carries only what it missed.
func (a *App) noteChatEngineCompletion(c *chatState) {
	if c == nil {
		return
	}
	id := chatEngineID(c.meta)
	if id == chatengine.Claude {
		return
	}
	through := chatEngineLastTextID(c)
	if through == "" {
		return
	}
	store := loadChatEngineStore()
	record := store.record(c.meta.ID)
	ref := record.Engines[string(id)]
	if ref.Through == through {
		return
	}
	ref.Through = through
	record.Engines[string(id)] = ref
	if err := saveChatEngineStore(store); err != nil {
		a.notify("保存引擎进度失败："+err.Error(), true)
	}
}

// chatEngineHandoff builds the reference text a target engine needs: the
// user and assistant rows after the point its native session already saw.
// An engine that exists but has not recorded a point has seen everything up
// to its own session start, so it needs nothing.
func (a *App) chatEngineHandoff(c *chatState, id chatengine.ID, carry bool) string {
	if c == nil || !carry {
		return ""
	}
	ref := a.chatEngineReference(c, id)
	if ref.ID != "" && ref.Through == "" {
		return ""
	}
	var lines []string
	total := 0
	for i := len(c.items) - 1; i >= 0; i-- {
		item := c.items[i]
		if ref.Through != "" && item.ID == ref.Through {
			break
		}
		if item.Subagent {
			continue
		}
		var line string
		switch item.Kind {
		case ChatUser:
			line = "用户：" + strings.TrimSpace(item.Text)
		case ChatAssistant:
			line = "助手：" + strings.TrimSpace(item.Text)
		default:
			continue
		}
		if strings.TrimSpace(item.Text) == "" {
			continue
		}
		if total+len(line) > chatEngineHandoffLimit && len(lines) > 0 {
			break
		}
		lines = append(lines, line)
		total += len(line) + 1
	}
	if len(lines) == 0 {
		return ""
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return strings.Join(lines, "\n")
}

// chatEngineInput builds one turn for the chat's current engine, with the
// handoff text when its native session has not seen the recent rows.
func (a *App) chatEngineInput(c *chatState, turnID, text string, images []ChatImage) chatengine.TurnInput {
	id := chatengine.Claude
	if c != nil {
		id = chatEngineID(c.meta)
	}
	input := chatengine.TurnInput{
		ID:      turnID,
		Text:    text,
		Handoff: a.chatEngineHandoff(c, id, a.chatEngineCarry(c)),
	}
	for _, image := range images {
		input.Images = append(input.Images, chatengine.Image{MediaType: image.MediaType, Data: image.Data})
	}
	return input
}

// switchChatEngine changes which engine runs the chat's later turns. It
// keeps chat identity, history and every engine's own session, and only
// runs while the chat is idle so no queued message can predate the switch.
func (a *App) switchChatEngine(c *chatState, id chatengine.ID, carry bool) error {
	if c == nil {
		return errors.New("没有打开的聊天")
	}
	switch id {
	case chatengine.Claude, chatengine.Agy, chatengine.Codex, chatengine.Pi:
	default:
		return fmt.Errorf("未知引擎 %q", string(id))
	}
	if ChatRoleOf(c.meta) != ChatRoleUser {
		return errChatEngineBot
	}
	if a.chatIsRemote(c) {
		if id == chatEngineID(c.meta) {
			return nil
		}
		return a.writeRemoteChatEngine(c, id)
	}
	a.adoptLegacyOrch(c)
	current := chatEngineID(c.meta)
	if id == current {
		a.setChatEngineCarry(c, carry)
		a.mirrorActive(c)
		return nil
	}
	// A sidecar still holding queued turns would drop them in the restart,
	// so the queue counts as busy even when no turn is running right now.
	if c.sending || c.flushing || c.orchWorking || c.orchStarting || c.orchActing ||
		c.orchQueued > 0 || len(c.pending) > 0 || a.chatTurnInFlight(c) {
		return errChatEngineBusy
	}
	configured := ""
	if id == chatengine.Claude {
		configured = a.cfg.ClaudePath
	}
	if err := findChatEngine(id, configured); err != nil {
		return fmt.Errorf("无法切换到 %s：%w", id.Name(), err)
	}
	// The leaving engine's session and progress are recorded only once the
	// switch is known to be possible, so a rejected click changes nothing.
	store := loadChatEngineStore()
	record := store.record(c.meta.ID)
	leave := record.Engines[string(current)]
	leave.ID = a.chatEngineReference(c, current).ID
	leave.Through = chatEngineLastTextID(c)
	leave.Model = c.meta.Model
	record.Engines[string(current)] = leave
	record.CarryOff = !carry
	if err := saveChatEngineStore(store); err != nil {
		return fmt.Errorf("保存引擎状态失败：%w", err)
	}
	c.meta.Engine = storedChatEngine(id)
	c.meta.Model = record.Engines[string(id)].Model
	c.models = nil
	c.modelsLoaded = false
	c.currentModel = ""
	c.noteUsed()
	a.saveChats()
	if c.orch != nil {
		// The next turn runs on the new engine; an idle sidecar is replaced
		// now so a stale native session cannot receive it.
		a.forceRestartChatOrchestrator(c)
	}
	a.mirrorActive(c)
	return nil
}

// writeRemoteChatEngine asks the host to switch engines. The host owns the
// handoff, the engine probe and the chat document; this side only marks the
// choice pending until the reply's settings projection reports the engine the
// host now runs.
func (a *App) writeRemoteChatEngine(c *chatState, id chatengine.ID) error {
	l, why := a.liveChatLink(c)
	if l == nil {
		return errors.New(why + "，无法切换引擎")
	}
	c.engineSeq++
	seq, chatID, gen := c.engineSeq, c.meta.ID, c.generation
	projectID, title := c.meta.ProjectID, c.meta.Title
	c.enginePending, c.engineError, c.engineTarget = true, "", string(id)
	a.mirrorActive(c)
	previous := c.engineWriteDone
	done := make(chan struct{})
	c.engineWriteDone = done
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		settings, settledID, err := a.callChatSetting(ctx, l, "chat.set_engine", chatID, projectID, title, string(id))
		chatID = settledID
		a.submit(func() {
			if c.meta.ID != chatID || c.generation != gen || c.engineSeq != seq {
				return
			}
			c.enginePending = false
			if err != nil {
				c.engineError = err.Error()
				a.notify("切换引擎失败："+err.Error(), true)
				a.mirrorActive(c)
				return
			}
			applyChatSettingsProjection(c, settings)
			a.mirrorActive(c)
		})
	}()
	return nil
}

// clearChatEngineSessions forgets every native session reference for one
// chat, the engine-aware form of startNewSession.
func clearChatEngineSessions(chatID string) {
	store := loadChatEngineStore()
	if record := store.Chats[chatID]; record != nil {
		record.Engines = nil
		_ = saveChatEngineStore(store)
	}
}

type chatEngineSidecar = chatengine.MessageSession

var newChatEngineSidecar = chatengine.NewMessageSession

var startEngineSession = func(ctx context.Context, id chatengine.ID, opts claude.Options, resume, handoff string) (engineSession, error) {
	return chatengine.OpenNativeSession(ctx, id, opts, resume, handoff)
}
