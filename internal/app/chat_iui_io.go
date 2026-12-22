package app

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"

	"jijm/internal/iui"
)

type uiBlockEntry struct {
	snap       iui.Snapshot
	showSource bool
	onBump     func()
}

type uiBlockState struct {
	pool    *iui.Pool
	entries map[iui.BlockKey]*uiBlockEntry
	origins map[iui.BlockKey]chatFileOrigin
	dead    map[string]bool
	// viewDrop is registered by the UI layer (chat_iui_view.go) so this non-UI
	// file never touches mygo/ui types directly.
	viewDrop func(chatID string)
	// viewStop clears all UI-side signal caches when the app stops.
	viewStop func()
	// draftSync pushes a.draft changes to the active composer Signal.
	draftSync func(text string)
	// writeClipboard is a test seam; nil writes through mygo.Clipboard.
	writeClipboard func(text string) error
}

func (st *uiBlockState) init() {
	if st.entries == nil {
		st.entries = make(map[iui.BlockKey]*uiBlockEntry)
	}
	if st.origins == nil {
		st.origins = make(map[iui.BlockKey]chatFileOrigin)
	}
	if st.dead == nil {
		st.dead = make(map[string]bool)
	}
}

func (a *App) ensureUIBlockPool() *iui.Pool {
	st := &a.uiBlocks
	st.init()
	if st.pool != nil || a.stopping {
		return st.pool
	}
	st.pool = iui.NewPool(iui.PoolConfig{
		OnSnapshot: func(key iui.BlockKey, snap iui.Snapshot) {
			a.submit(func() { a.applyUIBlockSnapshot(key, snap) })
		},
		OnActions: func(key iui.BlockKey, actions []iui.Action) {
			a.submit(func() { a.handleUIBlockActions(key, actions) })
		},
	})
	return st.pool
}

func (a *App) applyUIBlockSnapshot(key iui.BlockKey, snap iui.Snapshot) {
	if a.stopping {
		return
	}
	st := &a.uiBlocks
	st.init()
	if key.ChatID != "" && st.dead[key.ChatID] {
		return
	}
	e := st.entries[key]
	if e == nil {
		e = &uiBlockEntry{}
		st.entries[key] = e
	}
	e.snap = snap
	if e.onBump != nil {
		e.onBump()
	}
}

func (a *App) requestUIBlock(key iui.BlockKey, origin chatFileOrigin, code string, streaming bool, onBump func()) iui.Snapshot {
	st := &a.uiBlocks
	st.init()
	if key.ChatID != "" && st.dead[key.ChatID] {
		return iui.Snapshot{Streaming: streaming}
	}
	st.origins[key] = origin
	e := st.entries[key]
	if e == nil {
		e = &uiBlockEntry{}
		st.entries[key] = e
	}
	e.onBump = onBump
	if pool := a.ensureUIBlockPool(); pool != nil {
		pool.Update(key, code, streaming)
	}
	return e.snap
}

func (a *App) dispatchUIBlock(key iui.BlockKey, handlerID string, payload any) {
	if a.stopping || handlerID == "" {
		return
	}
	if pool := a.uiBlocks.pool; pool != nil {
		pool.Dispatch(key, handlerID, payload)
	}
}

func (a *App) resetUIBlock(key iui.BlockKey) {
	if a.stopping {
		return
	}
	if pool := a.uiBlocks.pool; pool != nil {
		pool.Reset(key)
	}
}

func (a *App) toggleUIBlockSource(key iui.BlockKey) {
	st := &a.uiBlocks
	st.init()
	e := st.entries[key]
	if e == nil {
		e = &uiBlockEntry{}
		st.entries[key] = e
	}
	e.showSource = !e.showSource
	if e.onBump != nil {
		e.onBump()
	}
}

func (a *App) uiBlockShowingSource(key iui.BlockKey) bool {
	if e := a.uiBlocks.entries[key]; e != nil {
		return e.showSource
	}
	return false
}

func (a *App) handleUIBlockActions(key iui.BlockKey, actions []iui.Action) {
	if a.stopping || len(actions) == 0 {
		return
	}
	if key.ChatID != "" && a.uiBlocks.dead[key.ChatID] {
		return
	}
	for _, act := range iui.ValidateActions(actions) {
		switch act.Kind {
		case iui.ActionFillDraft:
			a.applyUIBlockDraft(key.ChatID, act.Text)
		case iui.ActionSendReply:
			if key.ChatID == "" || key.ChatID == a.activeChatID {
				a.send(act.Text)
			}
		case iui.ActionOpenFile:
			origin := a.uiBlocks.origins[key]
			if origin.ChatID == "" && origin.Err == "" {
				origin = a.chatFileOriginFor(a.chatByID(key.ChatID))
			}
			ref := chatFileRef{Path: act.Path, Line: act.Line}
			a.openChatFile(origin, ref, nil)
		case iui.ActionCopy:
			write := a.uiBlocks.writeClipboard
			if write == nil {
				write = func(s string) error {
					return mygo.Clipboard.Write(transfer.TextData(s))
				}
			}
			if err := write(act.Text); err != nil {
				a.notify("复制失败："+err.Error(), true)
				continue
			}
			a.notify("已复制", false)
		}
	}
}

func (a *App) applyUIBlockDraft(chatID, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	var target *chatState
	if chatID != "" {
		target = a.chatByID(chatID)
	} else {
		target = a.active()
	}
	if target == nil {
		return
	}
	isActive := target.meta.ID == a.activeChatID
	base := target.draft
	if isActive {
		base = a.draft
	}
	next := text
	if existing := strings.TrimSpace(base); existing != "" {
		next = existing + "\n\n" + text
	}
	target.draft = next
	if isActive {
		a.draft = next
		if a.uiBlocks.draftSync != nil {
			a.uiBlocks.draftSync(next)
		}
	}
	a.notify("已填入草稿", false)
	a.publishUI()
}

func (a *App) migrateUIBlockItem(chatID, oldItemID, newItemID string) {
	if chatID == "" || oldItemID == "" || newItemID == "" || oldItemID == newItemID {
		return
	}
	st := &a.uiBlocks
	st.init()
	if st.pool != nil {
		st.pool.MigrateItem(chatID, oldItemID, newItemID)
	}
	var moves []iui.BlockKey
	for k := range st.entries {
		if k.ChatID == chatID && k.ItemID == oldItemID {
			moves = append(moves, k)
		}
	}
	for _, oldKey := range moves {
		newKey := iui.BlockKey{ChatID: chatID, ItemID: newItemID, Ordinal: oldKey.Ordinal}
		if _, exists := st.entries[newKey]; exists {
			continue
		}
		st.entries[newKey] = st.entries[oldKey]
		delete(st.entries, oldKey)
		if origin, ok := st.origins[oldKey]; ok {
			st.origins[newKey] = origin
			delete(st.origins, oldKey)
		}
	}
	a.migrateUIBlockViews(chatID, oldItemID, newItemID)
}

func (a *App) dropChatUIBlocks(chatID string) {
	st := &a.uiBlocks
	st.init()
	if chatID != "" {
		st.dead[chatID] = true
	}
	if st.pool != nil {
		st.pool.DropChat(chatID)
	}
	for k := range st.entries {
		if k.ChatID == chatID {
			delete(st.entries, k)
		}
	}
	for k := range st.origins {
		if k.ChatID == chatID {
			delete(st.origins, k)
		}
	}
	if st.viewDrop != nil {
		st.viewDrop(chatID)
	}
}

func (a *App) stopUIBlocks() {
	st := &a.uiBlocks
	if st.pool != nil {
		st.pool.Close()
		st.pool = nil
	}
	st.entries = nil
	st.origins = nil
	st.dead = nil
	if st.viewStop != nil {
		st.viewStop()
	}
}

func isUICodeLang(lang string) bool {
	l := strings.ToLower(strings.TrimSpace(lang))
	return l == "ui" || l == "jsx-ui"
}

// countUIFencesBeforeLine counts fenced `ui` / `jsx-ui` code blocks opening
// strictly before the 1-based line number limit (or all of them if limit <= 0).
func countUIFencesBeforeLine(src string, limitLine int) int {
	lines := strings.Split(src, "\n")
	count := 0
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	for i, line := range lines {
		lineNum := i + 1
		if limitLine > 0 && lineNum >= limitLine {
			break
		}
		trimmed := strings.TrimLeft(line, " \t")
		if !inFence {
			if ch, n, info, ok := parseFenceOpen(trimmed); ok {
				inFence = true
				fenceChar = ch
				fenceLen = n
				if isUICodeLang(firstInfoWord(info)) {
					count++
				}
			}
			continue
		}
		if isFenceClose(trimmed, fenceChar, fenceLen) {
			inFence = false
		}
	}
	return count
}

func parseFenceOpen(trimmed string) (byte, int, string, bool) {
	if len(trimmed) < 3 {
		return 0, 0, "", false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	info := trimmed[n:]
	if ch == '`' && strings.ContainsRune(info, '`') {
		return 0, 0, "", false
	}
	return ch, n, info, true
}

func isFenceClose(trimmed string, ch byte, minLen int) bool {
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < minLen {
		return false
	}
	return strings.TrimSpace(trimmed[n:]) == ""
}

func firstInfoWord(info string) string {
	fields := strings.Fields(info)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}
