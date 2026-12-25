package localstore

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"jijm/internal/core"
)

const (
	maxChatPageLimit     = 200
	maxChatPageWireBytes = 512 << 10
	maxChatSearchLimit   = 200
	maxChatChangesFiles  = 128
	maxTurnPreviewRunes  = 110
)

func (s *Service) LoadChatItemsPage(chatID string, beforeIndex, limit int) (core.ChatItemsPage, error) {
	items, err := s.LoadChatItems(chatID)
	if err != nil {
		return core.ChatItemsPage{}, err
	}
	return SliceChatItemsPage(items, beforeIndex, limit), nil
}

func SliceChatItemsPage(items []core.ChatItem, beforeIndex, limit int) core.ChatItemsPage {
	total := len(items)
	if total == 0 {
		return core.ChatItemsPage{Items: []core.ChatItem{}}
	}
	if limit <= 0 {
		limit = core.DefaultChatPageSize
	}
	if limit > maxChatPageLimit {
		limit = maxChatPageLimit
	}
	end := total
	if beforeIndex >= 0 && beforeIndex < end {
		end = beforeIndex
	}
	if end <= 0 {
		return core.ChatItemsPage{Items: []core.ChatItem{}, StartIndex: 0, Total: total, HasMoreBefore: false}
	}
	start := max(0, end-limit)
	kept := make([]core.ChatItem, 0, end-start)
	usedBytes := 0
	for i := end - 1; i >= start; i-- {
		row := compactPageItem(items[i])
		raw, err := json.Marshal(row)
		if err != nil {
			continue
		}
		sz := len(raw) + 1
		if sz > maxChatPageWireBytes {
			row = clampOversizedPageItem(row, maxChatPageWireBytes)
			if raw2, err := json.Marshal(row); err == nil {
				sz = len(raw2) + 1
			}
		}
		if len(kept) > 0 && usedBytes+sz > maxChatPageWireBytes {
			break
		}
		usedBytes += sz
		kept = append(kept, row)
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	actualStart := end - len(kept)
	return core.ChatItemsPage{
		Items:         kept,
		StartIndex:    actualStart,
		Total:         total,
		HasMoreBefore: actualStart > 0,
	}
}

func compactPageItem(item core.ChatItem) core.ChatItem {
	if len(item.Files) == 0 {
		return item
	}
	needStrip := false
	for _, ref := range item.Files {
		if ref.BeforeText != "" || ref.AfterText != "" {
			needStrip = true
			break
		}
	}
	if !needStrip {
		return item
	}
	files := make([]core.ChatFileRef, len(item.Files))
	copy(files, item.Files)
	for i := range files {
		if files[i].BeforeSnapshot != "" && files[i].AfterSnapshot != "" {
			files[i].BeforeText = ""
			files[i].AfterText = ""
		}
	}
	item.Files = files
	return item
}

func clampOversizedPageItem(item core.ChatItem, budget int) core.ChatItem {
	limit := max(budget/4, 4096)
	item.ToolSummary = truncateUTF8Bytes(item.ToolSummary, limit)
	item.ToolDetail = truncateUTF8Bytes(item.ToolDetail, limit)
	if len(item.ToolInput) > limit {
		item.ToolInput = nil
	}
	if len(item.Files) > 0 {
		files := make([]core.ChatFileRef, len(item.Files))
		copy(files, item.Files)
		for i := range files {
			files[i].BeforeText = ""
			files[i].AfterText = ""
			if len(files[i].Patch) > limit {
				files[i].Patch = truncateUTF8Bytes(files[i].Patch, limit)
				files[i].Truncated = true
			}
		}
		item.Files = files
	}
	return item
}

func truncateUTF8Bytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func (s *Service) SearchChatItemsInChat(chatID, query string, limit int) ([]core.ChatInThreadMatch, error) {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return []core.ChatInThreadMatch{}, nil
	}
	if limit <= 0 || limit > maxChatSearchLimit {
		limit = maxChatSearchLimit
	}
	items, err := s.LoadChatItems(chatID)
	if err != nil {
		return nil, err
	}
	matches := make([]core.ChatInThreadMatch, 0, 16)
	for i, it := range items {
		if it.Subagent {
			continue
		}
		matched := false
		switch it.Kind {
		case core.ChatUser, core.ChatAssistant, core.ChatNotice:
			matched = strings.Contains(strings.ToLower(it.Text), needle)
		case core.ChatTool:
			matched = strings.Contains(strings.ToLower(it.ToolDetail), needle)
		}
		if !matched {
			continue
		}
		matches = append(matches, core.ChatInThreadMatch{
			Index: i,
			DocID: it.DocID,
			Kind:  it.Kind,
		})
		if len(matches) >= limit {
			break
		}
	}
	return matches, nil
}

func chatTurnSummaryPreview(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return "（图片或空消息）"
	}
	if utf8.RuneCountInString(text) <= maxTurnPreviewRunes {
		return text
	}
	return string([]rune(text)[:maxTurnPreviewRunes]) + "…"
}

func (s *Service) ChatTurnSummaries(chatID string) ([]core.ChatTurnSummary, error) {
	items, err := s.LoadChatItems(chatID)
	if err != nil {
		return nil, err
	}
	turns := make([]core.ChatTurnSummary, 0, 16)
	for i, it := range items {
		if it.Subagent || it.Kind != core.ChatUser {
			continue
		}
		var timeMS int64
		if !it.Time.IsZero() {
			timeMS = it.Time.UnixMilli()
		}
		turns = append(turns, core.ChatTurnSummary{
			Index:   i,
			DocID:   it.DocID,
			Preview: chatTurnSummaryPreview(it.Text),
			TimeMS:  timeMS,
		})
	}
	return turns, nil
}

func (s *Service) LoadChatSnapshot(chatID, snapshotID string) ([]byte, bool, error) {
	snapshotID = strings.TrimSpace(snapshotID)
	if snapshotID == "" {
		return nil, false, nil
	}
	if snapshotID == "missing" {
		return []byte{}, true, nil
	}
	if data, err := s.Blob(snapshotID); err == nil {
		return data, true, nil
	}
	if strings.TrimSpace(chatID) == "" {
		return nil, false, nil
	}
	items, err := s.LoadChatItems(chatID)
	if err != nil {
		return nil, false, err
	}
	for _, it := range items {
		for _, ref := range it.Files {
			if ref.BeforeSnapshot == snapshotID && (ref.BeforeText != "" || ref.BeforeSnapshot == "missing") {
				return []byte(ref.BeforeText), true, nil
			}
			if ref.AfterSnapshot == snapshotID && (ref.AfterText != "" || ref.AfterSnapshot == "missing") {
				return []byte(ref.AfterText), true, nil
			}
		}
	}
	return nil, false, nil
}

func (s *Service) ChatFileChanges(chatID string) ([]core.ChatFileRef, error) {
	items, err := s.LoadChatItems(chatID)
	if err != nil {
		return nil, err
	}
	type agg struct {
		ref        core.ChatFileRef
		allSnap    bool
		hasSnap    bool
		beforeText string
		afterText  string
		hasInline  bool
	}
	var order []string
	byPath := make(map[string]*agg)

	for _, item := range items {
		if item.Kind != core.ChatTool {
			continue
		}
		var refs []core.ChatFileRef
		for _, ref := range item.Files {
			if ref.Tool && !ref.Dir && len(ref.Ops) == 0 && strings.TrimSpace(ref.Patch) != "" {
				refs = append(refs, ref)
			}
		}
		if len(refs) == 0 {
			parsed := core.ParseToolFileRefs(item.ToolName, item.ToolInput)
			if len(parsed) == 0 {
				for _, ref := range item.Files {
					if ref.Tool && !ref.Dir {
						refs = append(refs, ref)
					}
				}
			} else if !item.ToolDone || item.ToolOK {
				refs = parsed
			}
		}
		for _, ref := range refs {
			if !ref.Tool || ref.Dir || strings.TrimSpace(ref.Path) == "" {
				continue
			}
			entry, seen := byPath[ref.Path]
			if !seen {
				if len(order) >= maxChatChangesFiles {
					continue
				}
				entry = &agg{
					ref:     core.ChatFileRef{Path: ref.Path, Tool: true},
					allSnap: true,
				}
				byPath[ref.Path] = entry
				order = append(order, ref.Path)
			}
			if len(ref.Ops) > 0 {
				entry.ref.Ops = append(entry.ref.Ops, ref.Ops...)
			} else if strings.TrimSpace(ref.Patch) != "" {
				entry.ref.Ops = append(entry.ref.Ops, core.ChatFileEdit{Kind: "patch", Patch: ref.Patch})
			}
			if ref.Counted {
				entry.ref.Added += ref.Added
				entry.ref.Deleted += ref.Deleted
				entry.ref.Counted = true
			}
			if ref.BeforeSnapshot != "" && ref.AfterSnapshot != "" {
				if entry.allSnap {
					if !entry.hasSnap {
						entry.ref.BeforeSnapshot = ref.BeforeSnapshot
						entry.beforeText = ref.BeforeText
						entry.hasSnap = true
					}
					entry.ref.AfterSnapshot = ref.AfterSnapshot
					entry.afterText = ref.AfterText
					if ref.BeforeText != "" || ref.AfterText != "" {
						entry.hasInline = true
					}
				}
				entry.ref.Confidence = strongerFileConfidence(entry.ref.Confidence, ref.Confidence)
			} else {
				entry.allSnap = false
				entry.hasSnap = false
				entry.ref.BeforeSnapshot = ""
				entry.ref.AfterSnapshot = ""
			}
		}
	}

	out := make([]core.ChatFileRef, 0, len(order))
	totalBytes := 0
	for _, path := range order {
		entry := byPath[path]
		if entry.allSnap && entry.hasSnap {
			before, beforeOK := s.resolveSnapshotString(entry.ref.BeforeSnapshot, entry.beforeText, entry.hasInline)
			after, afterOK := s.resolveSnapshotString(entry.ref.AfterSnapshot, entry.afterText, entry.hasInline)
			if beforeOK && afterOK {
				entry.ref.Added, entry.ref.Deleted = core.LineDiffCounts(before, after)
				entry.ref.Counted = true
			}
		} else if !entry.ref.Counted && len(entry.ref.Ops) > 0 {
			entry.ref.Added, entry.ref.Deleted = core.CountFileEditLines(entry.ref.Ops)
			entry.ref.Counted = true
		}
		// Keep summary payload bounded for single-frame RPC: when snapshots exist,
		// omit large inline patches/ops if total payload would grow too large.
		if raw, err := json.Marshal(entry.ref); err == nil {
			if totalBytes+len(raw) > maxChatPageWireBytes && entry.ref.BeforeSnapshot != "" && entry.ref.AfterSnapshot != "" {
				entry.ref.Ops = nil
				entry.ref.Patch = ""
				raw, _ = json.Marshal(entry.ref)
			}
			totalBytes += len(raw)
		}
		out = append(out, entry.ref)
	}
	return out, nil
}

func (s *Service) resolveSnapshotString(id, inline string, hasInline bool) (string, bool) {
	if id == "missing" {
		return "", true
	}
	if id != "" {
		if data, err := s.Blob(id); err == nil {
			return string(data), true
		}
	}
	if hasInline {
		return inline, true
	}
	return "", false
}

func strongerFileConfidence(old, next string) string {
	rank := func(v string) int {
		switch v {
		case "exact":
			return 3
		case "scoped":
			return 2
		case "inferred":
			return 1
		}
		return 0
	}
	if rank(next) > rank(old) {
		return next
	}
	return old
}
