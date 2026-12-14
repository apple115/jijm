package hostcore

import (
	"errors"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/memory"
	"jijm/internal/remote"
)

func (r *BotRuntime) EditBotMemory(edit remote.BotMemoryEdit, deleting bool) (remote.BotMemorySaved, error) {
	var result remote.BotMemorySaved
	if r == nil || r.cfg.Docs == nil || r.cfg.Memory == nil {
		return result, remote.ErrNotReady
	}
	home, ok := r.localProject(edit.HomeID)
	botID := core.NormalizeChatRef(edit.BotID)
	if !ok || !home.BotHome {
		return result, remote.ErrUnknownProject
	}
	if _, ok := core.FindBot(home, botID); !ok {
		return result, core.ErrProjectBotMissing
	}
	store, err := r.cfg.Memory()
	if err != nil {
		return result, err
	}
	entry := memory.Entry{Scope: memory.ScopeBot, ProjectID: home.ID, BotID: botID, Source: "manual", Confidence: memory.ConfidenceExplicit}
	if edit.ID != "" {
		entry, err = store.GetEntry(edit.ID)
		if err != nil {
			return result, err
		}
		if !entry.Active() || entry.Scope == memory.ScopeGlobal || len(entry.Body) > remote.BotBodyMaxBytes {
			return result, errors.New("这条记忆只读")
		}
		if entry.Scope != memory.ScopeProjectShared && core.NormalizeBotScope(entry.ProjectID, entry.BotID) != core.NormalizeBotScope(entry.ProjectID, botID) {
			return result, memory.ErrNotFound
		}
		if edit.Revision != "" && edit.Revision != entry.Updated.UTC().Format(time.RFC3339Nano) {
			return result, errors.New("这条记忆已更新，请刷新后重试")
		}
	} else if deleting {
		return result, memory.ErrNotFound
	} else if edit.Scope != "" && edit.Scope != string(memory.ScopeBot) {
		entry.Scope = memory.Scope(edit.Scope)
		if entry.Scope != memory.ScopeProjectShared && entry.Scope != memory.ScopeProject {
			return result, errors.New("不支持的记忆范围")
		}
		entry.ProjectID = strings.TrimSpace(edit.ProjectID)
		if entry.Scope == memory.ScopeProjectShared {
			entry.BotID = ""
		}
		if entry.ProjectID == home.ID {
			return result, remote.ErrUnknownProject
		}
	}
	if entry.ProjectID != home.ID {
		target, ok := r.localProject(entry.ProjectID)
		if !ok || target.BotHome || entry.Scope == memory.ScopeBot || target.OwnerHomeID != home.ID || core.NormalizeChatRef(target.OwnerBotID) != botID {
			return result, remote.ErrUnknownProject
		}
	}
	if deleting {
		result.ID = entry.ID
		return result, store.DeleteWithReason(entry.ID, "手动删除")
	}
	entry.Kind, err = memory.ParseKind(edit.Kind)
	if err != nil {
		return result, err
	}
	entry.Body = strings.TrimSpace(edit.Body)
	if len(entry.Body) > remote.BotBodyMaxBytes {
		return result, errors.New("记忆内容过长")
	}
	entry.Updated = time.Now().UTC()
	tags := make([]string, 0, len(entry.Tags)+1)
	for _, t := range entry.Tags {
		if !strings.EqualFold(t, memory.TagFact) {
			tags = append(tags, t)
		}
	}
	if edit.Fact && entry.Kind == memory.KindNote {
		tags = append(tags, memory.TagFact)
	}
	entry.Tags = tags
	saved, err := store.WriteEntry(entry)
	if err != nil {
		return result, err
	}
	result.ID = saved.ID
	return result, nil
}
