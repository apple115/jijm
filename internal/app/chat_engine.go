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
	"jijm/internal/fileutil"
	"jijm/internal/localstore"
	"jijm/internal/remote"
)

var errChatEngineBusy = errors.New("聊天还在处理上一轮，停稳后再切换引擎")

var errChatEngineBot = errors.New("Bot 与 Work 聊天首版固定使用 Claude")

var findChatEngine = func(id chatengine.ID, configured string) error {
	if id == chatengine.Claude {
		_, err := claude.FindClaude(configured)
		return err
	}
	_, err := chatengine.Find(id)
	return err
}

var chatEngineChoices = []chatengine.ID{chatengine.Claude, chatengine.Agy, chatengine.Codex, chatengine.Pi}

type chatEngineRef struct {
	ID      string `json:"id,omitempty"`
	Through string `json:"through,omitempty"`
	Model   string `json:"model,omitempty"`
	Turns   int    `json:"turns,omitempty"`
}

type chatEngineRecord struct {
	Engines  map[string]chatEngineRef `json:"engines,omitempty"`
	CarryOff bool                     `json:"carry_off,omitempty"`
}

type chatEngineStore struct {
	Version int                          `json:"version"`
	Chats   map[string]*chatEngineRecord `json:"chats,omitempty"`
}

const chatEngineStoreVersion = 2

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

func decodeChatEngineStoreFromDisk(path string) *chatEngineStore {
	store := &chatEngineStore{Version: chatEngineStoreVersion, Chats: map[string]*chatEngineRecord{}}
	if raw, err := chatEngineWriter.ReadPendingOrDisk(path); err == nil {
		var decoded chatEngineStore
		if json.Unmarshal(raw, &decoded) == nil {
			if decoded.Chats == nil {
				decoded.Chats = map[string]*chatEngineRecord{}
			}
			if decoded.Version < chatEngineStoreVersion {
				for _, record := range decoded.Chats {
					if record == nil {
						continue
					}
					for name, ref := range record.Engines {
						if ref.ID != "" || ref.Through != "" {
							ref.Turns = 1
						}
						record.Engines[name] = ref
					}
				}
				decoded.Version = chatEngineStoreVersion
			}
			store = &decoded
		}
	}
	return store
}

func readChatEngineStore(fn func(*chatEngineStore)) {
	path := chatEngineStorePath()
	if path == "" {
		fn(&chatEngineStore{Version: chatEngineStoreVersion, Chats: map[string]*chatEngineRecord{}})
		return
	}
	chatEngineCacheMu.Lock()
	if chatEngineCachePath == path && chatEngineCacheStore != nil {
		fn(chatEngineCacheStore)
		chatEngineCacheMu.Unlock()
		return
	}
	chatEngineCacheMu.Unlock()

	store := decodeChatEngineStoreFromDisk(path)
	chatEngineCacheMu.Lock()
	if chatEngineCachePath != path || chatEngineCacheStore == nil {
		chatEngineCachePath = path
		chatEngineCacheStore = store
	}
	fn(chatEngineCacheStore)
	chatEngineCacheMu.Unlock()
}

func loadChatEngineStore() *chatEngineStore {
	var cp *chatEngineStore
	readChatEngineStore(func(store *chatEngineStore) {
		cp = cloneChatEngineStore(store)
	})
	return cp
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
	chatEngineWriter.Write(path, raw, fileutil.AtomicWriteOptions{
		DirPerm: 0o700,
		Perm:    0o600,
		NoSync:  true,
	}, false)
	return nil
}

func flushChatEngineStore(ctx context.Context) error {
	return chatEngineWriter.Flush(ctx)
}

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

type chatEngineMark uint8

const (
	chatEngineMarkClaude chatEngineMark = iota
	chatEngineMarkCodex
	chatEngineMarkPi
	chatEngineMarkAgy
)

func chatEngineMarkOf(id string) chatEngineMark {
	switch chatengine.ID(strings.ToLower(strings.TrimSpace(id))) {
	case chatengine.Pi:
		return chatEngineMarkPi
	case chatengine.Codex:
		return chatEngineMarkCodex
	case chatengine.Agy:
		return chatEngineMarkAgy
	}
	return chatEngineMarkClaude
}

func chatEngineNameOf(id string) string {
	return chatEngineDisplayName(chatengine.ID(strings.ToLower(strings.TrimSpace(id))))
}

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

func storedChatEngine(id chatengine.ID) string {
	if id == chatengine.Claude {
		return ""
	}
	return string(id)
}

func isCatalogEngine(meta Chat) bool {
	id := chatEngineID(meta)
	return id == chatengine.Codex || id == chatengine.Pi
}

func (a *App) chatEngineReference(c *chatState, id chatengine.ID) chatEngineRef {
	if c == nil {
		return chatEngineRef{}
	}
	var ref chatEngineRef
	readChatEngineStore(func(store *chatEngineStore) {
		if rec := store.Chats[c.meta.ID]; rec != nil {
			ref = rec.Engines[string(id)]
		}
	})
	if id == chatengine.Claude {
		ref.ID = c.meta.SessionID
	}
	return ref
}

func (a *App) chatEngineCarry(c *chatState) bool {
	if c == nil {
		return false
	}
	carry := true
	readChatEngineStore(func(store *chatEngineStore) {
		if rec := store.Chats[c.meta.ID]; rec != nil {
			carry = !rec.CarryOff
		}
	})
	return carry
}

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

func (a *App) switchChatEngine(c *chatState, id chatengine.ID, carry bool) error {
	if c == nil {
		return errors.New("没有打开的聊天")
	}
	switch id {
	case chatengine.Claude, chatengine.Agy, chatengine.Codex, chatengine.Pi:
	default:
		return fmt.Errorf("未知引擎 %q", string(id))
	}
	if ChatRoleOf(c.meta) == ChatRoleBot {
		return errChatEngineBot
	}
	if id == chatEngineID(c.meta) {
		return nil
	}
	return a.writeRemoteChatEngine(c, id)
}

func (a *App) writeRemoteChatEngine(c *chatState, id chatengine.ID) error {
	l, why := a.liveChatLink(c)
	if l == nil {
		return errors.New(why + "，无法切换引擎")
	}
	c.engineSeq++
	seq, chatID, gen := c.engineSeq, c.meta.ID, c.generation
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
		var settings remote.ChatSettings
		err := l.Call(ctx, "chat.set_engine", map[string]any{
			"chat_id": chatID,
			"value":   string(id),
		}, &settings)
		draft := isRemoteUnknownChatError(err)
		a.submit(func() {
			if c.meta.ID != chatID || c.generation != gen || c.engineSeq != seq {
				return
			}
			if draft {
				a.applyDraftChatEngine(c, id)
				return
			}
			c.enginePending = false
			if err != nil {
				c.engineError = err.Error()
				a.notify("切换引擎失败："+err.Error(), true)
				a.mirrorActive(c)
				return
			}
			a.applyChatSettingsProjection(c, settings)

			a.saveChats()
			a.mirrorActive(c)
		})
	}()
	return nil
}

func (a *App) applyDraftChatEngine(c *chatState, id chatengine.ID) {
	if c == nil {
		return
	}
	a.applyChatSettingsProjection(c, remote.ChatSettings{Engine: string(id)})
	c.meta.Model = ""
	a.adoptEngineCatalog(c)
	a.saveChats()
	a.mirrorActive(c)
}
