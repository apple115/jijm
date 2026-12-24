package hostcore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jijm/internal/core"
	"jijm/internal/engine"
	"jijm/internal/fileutil"
	"jijm/internal/remote"
)

// The engine's loop projection is in-memory, but a Claude Code cron job keeps
// running in the resumed session after a host restart. Persisting the last
// known loops lets the host warm those chats again and keep them from being
// hibernated before their next fire.
const runtimeLoopStoreVersion = 1

type runtimeLoopStore struct {
	Version int                              `json:"version"`
	Chats   map[string][]remote.ChatActivity `json:"chats,omitempty"`
}

var runtimeLoopStoreMu sync.Mutex

func (r *ChatRuntime) loopStorePath() string {
	if r == nil {
		return ""
	}
	settings := r.settingsPath()
	if strings.TrimSpace(settings) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "chat-loops.json")
}

func loadRuntimeLoops(path string) map[string][]remote.ChatActivity {
	out := make(map[string][]remote.ChatActivity)
	if path == "" {
		return out
	}
	runtimeLoopStoreMu.Lock()
	raw, err := os.ReadFile(path)
	runtimeLoopStoreMu.Unlock()
	if err != nil {
		return out
	}
	var decoded runtimeLoopStore
	if json.Unmarshal(raw, &decoded) != nil {
		return out
	}
	for id, loops := range decoded.Chats {
		durable := durableLoopActivities(loops)
		if id == "" || len(durable) == 0 {
			continue
		}
		out[id] = durable
	}
	return out
}

func saveRuntimeLoops(path string, chats map[string][]remote.ChatActivity) error {
	if path == "" {
		return nil
	}
	store := runtimeLoopStore{Version: runtimeLoopStoreVersion, Chats: map[string][]remote.ChatActivity{}}
	for id, loops := range chats {
		if id != "" && len(loops) > 0 {
			store.Chats[id] = loops
		}
	}
	raw, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	runtimeLoopStoreMu.Lock()
	defer runtimeLoopStoreMu.Unlock()
	return fileutil.WriteFileAtomic(path, raw, fileutil.AtomicWriteOptions{Perm: 0o600, DirPerm: 0o700, NoSync: true})
}

func durableLoopActivities(loops []remote.ChatActivity) []remote.ChatActivity {
	return filterActivities(loops, func(a remote.ChatActivity) bool { return a.Durable })
}

func cloneLoopActivities(loops []remote.ChatActivity) []remote.ChatActivity {
	if len(loops) == 0 {
		return nil
	}
	out := append([]remote.ChatActivity(nil), loops...)
	for i := range out {
		if out[i].Stop != nil {
			stop := *out[i].Stop
			out[i].Stop = &stop
		}
	}
	return out
}

func sameLoopActivity(x, y remote.ChatActivity) bool {
	if (x.Stop == nil) != (y.Stop == nil) {
		return false
	}
	if x.Stop != nil && *x.Stop != *y.Stop {
		return false
	}
	x.Stop, y.Stop = nil, nil
	return x == y
}

func sameLoopActivities(x, y []remote.ChatActivity) bool {
	return slices.EqualFunc(x, y, sameLoopActivity)
}

// persistLoops writes the chat's durable loops (the ones Claude Code persists
// to .claude/scheduled_tasks.json and restores on --resume), pruning expired
// entries at the same time. Session-only CronCreate jobs and ScheduleWakeup
// die when Claude exits, so they stay in memory only while the process lives.
func (r *ChatRuntime) persistLoops(c *runtimeSession) {
	if r == nil || c == nil || c.meta.ID == "" {
		return
	}
	loops := durableLoopActivities(c.agentStatus.Loops(time.Now()))
	old := r.loopStore[c.meta.ID]
	if len(loops) == 0 && len(old) == 0 {
		return
	}
	if sameLoopActivities(old, loops) {
		return
	}
	if len(loops) == 0 {
		delete(r.loopStore, c.meta.ID)
	} else {
		r.loopStore[c.meta.ID] = cloneLoopActivities(loops)
	}
	_ = saveRuntimeLoops(r.loopStorePath(), r.loopStore)
}

func (r *ChatRuntime) clearPersistedLoops(chatID string) {
	if r == nil || chatID == "" {
		return
	}
	if _, ok := r.loopStore[chatID]; !ok {
		return
	}
	delete(r.loopStore, chatID)
	_ = saveRuntimeLoops(r.loopStorePath(), r.loopStore)
}

// resumePersistedLoops warms every chat whose Claude session may still own a
// scheduled loop. Claude Code restores session and durable cron jobs on
// --resume; the resumed process needs to stay alive for them to fire.
func (r *ChatRuntime) resumePersistedLoops() {
	if r == nil || len(r.loopStore) == 0 {
		return
	}
	now := time.Now()
	changed := false
	for chatID, loops := range r.loopStore {
		c := r.chat(chatID)
		if c == nil || core.ChatRoleOf(c.meta) != core.ChatRoleUser || runtimeEngine(c.meta) != engine.Claude {
			delete(r.loopStore, chatID)
			changed = true
			continue
		}
		kept := filterExpiredLoops(loops, now)
		if len(kept) == 0 {
			delete(r.loopStore, chatID)
			changed = true
			continue
		}
		if len(kept) != len(loops) {
			r.loopStore[chatID] = cloneLoopActivities(kept)
			changed = true
		}
		c.agentStatus.SeedLoops(cloneLoopActivities(kept))
		if c.orch == nil && !c.starting {
			r.start(c)
		}
	}
	if changed {
		_ = saveRuntimeLoops(r.loopStorePath(), r.loopStore)
	}
}
