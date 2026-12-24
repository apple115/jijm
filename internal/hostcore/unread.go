package hostcore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/model"
)

var runtimeUnreadMu sync.Mutex

func (r *ChatRuntime) unreadPath() string {
	if r == nil {
		return ""
	}
	if strings.TrimSpace(r.cfg.Settings) != "" {
		return filepath.Join(filepath.Dir(r.cfg.Settings), "unread-chats.json")
	}
	settings := core.SettingsPath()
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "unread-chats.json")
}

func loadRuntimeUnreadChats(path string) map[string]bool {
	out := make(map[string]bool)
	if path == "" {
		return out
	}
	runtimeUnreadMu.Lock()
	raw, err := os.ReadFile(path)
	runtimeUnreadMu.Unlock()
	if err != nil {
		return out
	}
	var decoded map[string]bool
	if json.Unmarshal(raw, &decoded) != nil {
		return out
	}
	for id, unread := range decoded {
		if id != "" && unread {
			out[id] = true
		}
	}
	return out
}

func saveRuntimeUnreadChats(path string, unread map[string]bool) error {
	if path == "" {
		return nil
	}
	snapshot := make(map[string]bool, len(unread))
	for id, on := range unread {
		if id != "" && on {
			snapshot[id] = true
		}
	}
	raw, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	runtimeUnreadMu.Lock()
	defer runtimeUnreadMu.Unlock()
	return fileutil.WriteFileAtomic(path, raw, fileutil.AtomicWriteOptions{Perm: 0o600, DirPerm: 0o700, NoSync: true})
}

func (r *ChatRuntime) setChatUnread(chatID string, unread bool) {
	if r == nil || chatID == "" || r.unread[chatID] == unread {
		return
	}
	if unread {
		if r.unread == nil {
			r.unread = make(map[string]bool)
		}
		r.unread[chatID] = true
	} else {
		delete(r.unread, chatID)
	}
	_ = saveRuntimeUnreadChats(r.unreadPath(), r.unread)
	r.changed()
}

func (r *ChatRuntime) markChatUnread(chatID string) {
	if r == nil || chatID == "" {
		return
	}
	c := r.chat(chatID)
	if c == nil || c.meta.ArchivedAt > 0 {
		return
	}
	r.setChatUnread(chatID, true)
}

func (r *ChatRuntime) clearChatUnread(chatID string) {
	r.setChatUnread(chatID, false)
}

func (r *ChatRuntime) MarkChatRead(chatID string) error {
	if r == nil {
		return model.ErrNotReady
	}
	if r.chat(chatID) == nil {
		return model.ErrRemoteUnknownChat
	}
	r.clearChatUnread(chatID)
	return nil
}

func (r *ChatRuntime) pruneUnreadChats(metas []core.Chat) {
	if r == nil || len(r.unread) == 0 {
		return
	}
	live := make(map[string]bool, len(metas))
	for _, meta := range metas {
		if meta.ID != "" && meta.ArchivedAt == 0 {
			live[meta.ID] = true
		}
	}
	changed := false
	for id := range r.unread {
		if !live[id] {
			delete(r.unread, id)
			changed = true
		}
	}
	if changed {
		_ = saveRuntimeUnreadChats(r.unreadPath(), r.unread)
	}
}
