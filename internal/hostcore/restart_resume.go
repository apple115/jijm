package hostcore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/localstore"
)

const (
	restartResumeFileName = "restart-resume.json"
	restartResumeMaxAge   = 15 * time.Minute

	restartResumeNoticeText         = "宿主已重启，正在自动继续执行上一轮任务"
	restartResumeContinuationPrompt = "宿主因更新或重启导致上一轮执行中断。请先检查当前工作区与上下文中的已完成进度，避免重复执行已完成的修改，继续完成上一轮未完成的任务。"
)

type restartResumeCheckpoint struct {
	SavedAtMS int64                `json:"saved_at_ms"`
	Chats     []restartResumeEntry `json:"chats"`
}

type restartResumeEntry struct {
	ChatID           string                 `json:"chat_id"`
	ActiveItemID     string                 `json:"active_item_id,omitempty"`
	ActiveText       string                 `json:"active_text,omitempty"`
	ActiveBlobs      []doc.BlobRef          `json:"active_blobs,omitempty"`
	ActiveEarlierIDs []string               `json:"active_earlier_ids,omitempty"`
	HadProgress      bool                   `json:"had_progress,omitempty"`
	ExecItemID       string                 `json:"exec_item_id,omitempty"`
	SourceBotID      string                 `json:"source_bot_id,omitempty"`
	Pending          []restartResumePending `json:"pending,omitempty"`
}

type restartResumePending struct {
	ID             string        `json:"id,omitempty"`
	Text           string        `json:"text,omitempty"`
	Blobs          []doc.BlobRef `json:"blobs,omitempty"`
	EarlierItemIDs []string      `json:"earlier_item_ids,omitempty"`
	UserInput      bool          `json:"user_input,omitempty"`
	SourceBotID    string        `json:"source_bot_id,omitempty"`
}

func (r *ChatRuntime) restartResumePath() string {
	if r == nil || r.cfg.Docs == nil {
		return ""
	}
	dir := strings.TrimSpace(r.cfg.Docs.Dir())
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, restartResumeFileName)
}

func turnHasProgress(c *runtimeSession, userItemID string) bool {
	if c == nil || len(c.items) == 0 {
		return false
	}
	start := 0
	if userItemID != "" {
		found := false
		for i := len(c.items) - 1; i >= 0; i-- {
			if c.items[i].ID == userItemID || c.items[i].DocID == userItemID {
				start = i + 1
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	for i := start; i < len(c.items); i++ {
		switch c.items[i].Kind {
		case core.ChatAssistant, core.ChatTool:
			return true
		}
	}
	return false
}

// saveRestartResume writes a consume-once checkpoint of in-flight and queued
// turns during graceful shutdown (e.g. host update or service restart) so the
// next process can resume them automatically without risking crash loops.
func (r *ChatRuntime) saveRestartResume() {
	path := r.restartResumePath()
	if path == "" {
		return
	}
	entries := make([]restartResumeEntry, 0)
	chatIDs := make([]string, 0, len(r.chats))
	for id := range r.chats {
		chatIDs = append(chatIDs, id)
	}
	sort.Strings(chatIDs)

	for _, id := range chatIDs {
		c := r.chats[id]
		if c == nil {
			continue
		}
		if pendingPermission(c.items) || pendingQuestion(c.items) {
			continue
		}
		var entry restartResumeEntry
		entry.ChatID = c.meta.ID
		if c.turn != nil && c.busy() {
			entry.ActiveItemID = strings.TrimSpace(c.turn.pending.id)
			entry.ActiveText = strings.TrimSpace(c.turn.pending.text)
			entry.ActiveBlobs = restartBlobRefs(c.turn.pending.images, c.turn.pending.attachments)
			entry.ActiveEarlierIDs = c.turn.pending.earlierItemIDs
			entry.SourceBotID = c.turn.pending.sourceBotID
			entry.HadProgress = turnHasProgress(c, entry.ActiveItemID)
			if c.turn.exec != nil {
				entry.ExecItemID = strings.TrimSpace(c.turn.exec.ItemID)
			}
		}
		for _, p := range c.pending {
			// Remote durable exec items already stay queued in localstore.
			if p.exec != nil {
				continue
			}
			text := strings.TrimSpace(p.text)
			if text == "" && len(p.images) == 0 && len(p.attachments) == 0 {
				continue
			}
			entry.Pending = append(entry.Pending, restartResumePending{
				ID:             strings.TrimSpace(p.id),
				Text:           text,
				Blobs:          restartBlobRefs(p.images, p.attachments),
				EarlierItemIDs: p.earlierItemIDs,
				UserInput:      p.userInput,
				SourceBotID:    p.sourceBotID,
			})
		}
		if entry.ActiveItemID == "" && entry.ActiveText == "" && entry.ExecItemID == "" && len(entry.Pending) == 0 {
			continue
		}
		entries = append(entries, entry)
	}

	if len(entries) == 0 {
		_ = os.Remove(path)
		return
	}
	cp := restartResumeCheckpoint{
		SavedAtMS: time.Now().UnixMilli(),
		Chats:     entries,
	}
	data, err := json.Marshal(cp)
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func restartBlobRefs(images []core.ChatImage, attachments []core.ChatAttachment) []doc.BlobRef {
	if len(images) == 0 && len(attachments) == 0 {
		return nil
	}
	refs := make([]doc.BlobRef, 0, len(images)+len(attachments))
	for i, image := range images {
		refs = append(refs, doc.BlobRef{
			BlobID: localstore.ChatBlobID(image, i), Name: image.Name, MediaType: image.MediaType,
		})
	}
	for _, attachment := range attachments {
		refs = append(refs, doc.BlobRef{
			BlobID: attachment.BlobID, Name: attachment.Name, MediaType: attachment.MediaType, Size: attachment.Size,
		})
	}
	return refs
}

// restoreRestartResume consumes the graceful-restart checkpoint once on
// startup and re-queues eligible turns that were interrupted by a planned
// restart or update.
func (r *ChatRuntime) restoreRestartResume() {
	path := r.restartResumePath()
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	// Always consume once before resuming so a subsequent crash can never loop.
	_ = os.Remove(path)

	var cp restartResumeCheckpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return
	}
	if cp.SavedAtMS <= 0 {
		return
	}
	age := time.Since(time.UnixMilli(cp.SavedAtMS))
	if age < 0 || age > restartResumeMaxAge {
		return
	}
	for _, entry := range cp.Chats {
		c := r.chat(entry.ChatID)
		if c == nil {
			continue
		}
		r.loadItems(c)
		if pendingPermission(c.items) || pendingQuestion(c.items) {
			continue
		}
		resumedActive := false
		if entry.ExecItemID != "" && r.cfg.Docs != nil {
			if attempt, err := r.cfg.Docs.RetryChatItem(entry.ChatID, entry.ExecItemID); err == nil && attempt > 0 {
				if entry.HadProgress {
					if r.resumeOverride == nil {
						r.resumeOverride = make(map[string]string)
					}
					r.resumeOverride[entry.ExecItemID] = restartResumeContinuationPrompt
				}
				r.execIDs[entry.ChatID] = true
				r.appendNotice(c, restartResumeNoticeText, false)
				resumedActive = true
			}
		} else if entry.ActiveText != "" || entry.ActiveItemID != "" {
			prompt := entry.ActiveText
			blobs := entry.ActiveBlobs
			if entry.HadProgress || (prompt == "" && len(blobs) == 0) {
				prompt = restartResumeContinuationPrompt
				blobs = nil
			}
			r.appendNotice(c, restartResumeNoticeText, false)
			resumedActive = r.restoreRestartInput(c, restartResumePending{
				ID: entry.ActiveItemID, Text: prompt, Blobs: blobs,
				EarlierItemIDs: entry.ActiveEarlierIDs, SourceBotID: entry.SourceBotID,
			})
		}
		for _, p := range entry.Pending {
			if strings.TrimSpace(p.Text) != "" || len(p.Blobs) != 0 {
				r.restoreRestartInput(c, p)
			}
		}
		if resumedActive {
			r.changed()
		}
	}
}

func (r *ChatRuntime) restoreRestartInput(c *runtimeSession, saved restartResumePending) bool {
	pending := runtimePending{
		id: saved.ID, text: saved.Text, earlierItemIDs: saved.EarlierItemIDs,
		userInput: saved.UserInput, sourceBotID: saved.SourceBotID,
	}
	images, attachments, err := r.loadUserBlobs(saved.Blobs)
	if err != nil {
		r.markInputUndelivered(c, pending)
		r.notice(err.Error(), true)
		return false
	}
	pending.images = images
	pending.attachments = attachments
	r.enqueue(c, pending)
	return true
}
