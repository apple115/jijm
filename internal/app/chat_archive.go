package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"jijm/internal/core/bottools"
	"jijm/internal/host"
	"jijm/internal/i18n"
)

// Archiving is a reversible hide, never a delete. The stamp lives in
// jijm.chats (Chat.ArchivedAt); the chat, its session and every document row
// stay where they were. An archived chat leaves the sidebar groups and the
// ordinary lists, while the archive page and chatByID still find it.
//
// The stamp travels: the phone's snapshot carries archived_at, the same list
// the archive page shows here, and chat.presentation lets a phone move it. One
// host bit, so archiving on any device hides the chat on all of them.

// ErrChatArchiveRefused is the policy refusal for a chat that cannot be
// archived at all: only the project bot's own conversation.
var ErrChatArchiveRefused = errors.New("app: chat cannot be archived")

// chatArchived reports the persisted state. A chat loaded from a document
// written before the field existed decodes as zero and stays visible.
func chatArchived(c *chatState) bool {
	return c != nil && c.meta.ArchivedAt > 0
}

// archiveState projects what c is still doing: a live worker run, a running
// host turn and a pending question are shown beside 归档 as its status. They
// do not block archiving; the archive path tears the chat's hc workers down.
func (a *App) archiveState(c *chatState) bottools.ArchiveState {
	var state bottools.ArchiveState
	if c == nil {
		return state
	}
	state.Board.Running = c.sending || a.remoteChatWorking(c)
	if _, ok := firstPendingPrompt(c); ok {
		state.Board.Waiting = true
	}
	for _, r := range a.runs {
		if strings.TrimSpace(r.ChatID) != c.meta.ID {
			continue
		}
		if strings.ToLower(strings.TrimSpace(r.State)) == "live" {
			state.LiveRun = true
			break
		}
	}
	return state
}

// chatArchiveStatusLabel is the short trailing text the archive menu shows
// while a chat is still busy. The entry stays clickable; the label only says
// what archiving will put away.
func (a *App) chatArchiveStatusLabel(c *chatState) string {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return ""
	}
	return chatArchiveReasonLabel(bottools.ArchiveActivity(a.archiveState(c)))
}

// applyChatArchive is the pure state transition: it checks the policy and
// moves the stamp, but leaves persistence to the caller. Idempotent: a chat
// already in that state changes nothing. Only the bot chat is refused;
// restoring is always allowed.
func (a *App) applyChatArchive(c *chatState, archived bool, now time.Time) (bool, error) {
	if c == nil {
		return false, fmt.Errorf("%w: chat is not loaded", ErrChatArchiveRefused)
	}
	changed, err := bottools.PlanArchive(c.meta, archived)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrChatArchiveRefused, err)
	}
	if !changed {
		return false, nil
	}
	if archived {
		c.meta.ArchivedAt = now.UnixMilli()
	} else {
		c.meta.ArchivedAt = 0
	}
	return true, nil
}

// setChatArchived applies the requested state and persists it. It is
// idempotent: a chat already in that state changes nothing and writes
// nothing. When the desktop runs against a host, the change is also sent
// through chat.presentation so the host's next chats snapshot does not revert
// it and paired devices stay in step.
func (a *App) setChatArchived(c *chatState, archived bool, now time.Time) (bool, error) {
	if c == nil {
		return false, fmt.Errorf("%w: chat is not loaded", ErrChatArchiveRefused)
	}
	prevArchivedAt := c.meta.ArchivedAt
	changed, err := a.applyChatArchive(c, archived, now)
	if err != nil || !changed {
		return changed, err
	}
	if _, hosted, linkErr := a.chatPresentationLink(c); hosted && linkErr != nil {
		c.meta.ArchivedAt = prevArchivedAt
		return false, linkErr
	}
	if archived {
		a.setChatUnread(c.meta.ID, false)
	}
	a.saveChats()
	if archived {
		a.closeAllChatTerminals(c)
		a.closeChatHCWorkers(c.meta.ID)
	}
	chatID := c.meta.ID
	wantArchived := archived
	appliedStamp := c.meta.ArchivedAt
	a.submitChatPresentation(c, nil, &wantArchived, func(rpcErr error) {
		cur := a.chatByID(chatID)
		if cur != nil && cur.meta.ArchivedAt == appliedStamp {
			cur.meta.ArchivedAt = prevArchivedAt
			a.saveChats()
		}
		if wantArchived {
			a.notify("归档同步失败："+rpcErr.Error(), true)
		} else {
			a.notify("恢复归档同步失败："+rpcErr.Error(), true)
		}
	})
	return true, nil
}

// unarchiveChatForTurn clears the archive as a turn starts. A conversation
// that moves again must be visible again: desktop turns, bot chat_send, phone
// document turns and park wakes all reach this through sendTurnFor,
// sendRemoteTurn or the document executor. It never refuses and never blocks
// the turn.
func (a *App) unarchiveChatForTurn(c *chatState) {
	if !chatArchived(c) {
		return
	}
	c.meta.ArchivedAt = 0
	a.saveChats()
}

// chatArchiveReasonLabel turns an internal activity sentence into the short
// Chinese trailing text the sidebar menu shows. An internal sentence must
// never reach the person; an unknown reason stays quiet.
func chatArchiveReasonLabel(reason string) string {
	switch reason {
	case "":
		return ""
	case "the chat is running":
		return "运行中"
	case "the chat is waiting for the person":
		return "等待回答"
	case "the chat is running on its host":
		return "host 运行中"
	case "a worker run is live":
		return "worker 运行中"
	default:
		return ""
	}
}

// closeChatHCWorkers ends and removes the chat's hc workers in the
// background. Archiving hides the conversation, so its workers must not keep
// running unseen. Best effort: hc events reconcile the list afterwards.
func (a *App) closeChatHCWorkers(chatID string) {
	ops := a.workerRPC()
	chatID = strings.TrimSpace(chatID)
	if ops == nil || chatID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), chatTerminalRPCTimeout)
		defer cancel()
		_ = host.CloseChatWorkers(ctx, ops, chatID)
	}()
}

// archiveChatFromSidebar is the sidebar menu's archive: it applies the
// policy, reports a refusal, and when the archived chat was the window's
// conversation it moves to the chat right after it in the sidebar list
// (the one below it), or the one right before it when it was the last.
// Jumping to the top of the list instead would lose the person's place
// every time they archive a conversation from the middle. With none left
// it empties the window instead of showing a hidden chat.
func (a *App) archiveChatFromSidebar(c *chatState) {
	if c == nil {
		return
	}
	wasActive := c.meta.ID == a.activeChatID
	var order []*chatState
	if wasActive {
		a.stashActiveMirror()
		// The sidebar order the person sees, captured before the stamp
		// hides the row, so the neighbour below it can be found after.
		order = a.sidebarVisibleChatOrder()
	}
	changed, err := a.setChatArchived(c, true, time.Now())
	if err != nil {
		a.notify(err.Error(), true)
		return
	}
	if !changed {
		return
	}
	title := sidebarChatTitle(c.meta.Title)
	a.notifyUndo(i18n.Tf("Archived %q", "已归档「%s」", title), i18n.T("Undo", "撤销"), func() {
		if _, err := a.setChatArchived(c, false, time.Now()); err != nil {
			a.notify(err.Error(), true)
			a.publishUI()
			return
		}
		if wasActive || a.activeChatID == "" {
			a.openChatInWorkbench(c.meta.ID)
		}
		a.publishUI()
	})
	if !wasActive {
		return
	}
	if next := a.chatAfterArchived(c, order); next != nil {
		a.selectChat(next.meta.ID)
		return
	}
	a.clearActiveChat()
}

// clearActiveChat leaves the window with no conversation. Archiving the
// last visible chat must not fall back to a hidden one, so the mirror is
// emptied rather than repointed; the chat area draws its empty state and
// the archived title and messages leave the frame.
func (a *App) clearActiveChat() {
	a.detachChatTerminal()
	a.stashActiveMirror()
	a.activeChatID = ""
	a.chat = nil
	a.sending = false
	a.draft = ""
	a.draftImages = nil
	a.draftImageKeys = nil
	a.draftAttachments = nil
	a.draftAttachmentKeys = nil
	a.resetChatList()
	queueSettings(func(s *settingsState) { s.ActiveChat = "" })
	a.releaseChatImageCaches()
}

// archivedChats is the archive page's source, newest archived first. It
// includes chats whose project document is gone: the row still opens.
func (a *App) archivedChats() []*chatState {
	out := make([]*chatState, 0, len(a.chats))
	for _, c := range a.chats {
		if chatArchived(c) {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		li, ri := out[i].meta.ArchivedAt, out[j].meta.ArchivedAt
		if li != ri {
			return li > ri
		}
		return out[i].meta.ID < out[j].meta.ID
	})
	return out
}

// sidebarVisibleChatOrder is the sidebar's flattened row order: the
// general group first, then each project group, recency-sorted within a
// group — the order the person reads the list in.
func (a *App) sidebarVisibleChatOrder() []*chatState {
	var order []*chatState
	for _, group := range a.sidebarProjectGroups() {
		order = append(order, group.chats...)
	}
	return order
}

// chatAfterArchived is where the window lands after the active chat is
// archived: the next unarchived chat after it in order (the row below the
// archived one), else the one before it. When the archived chat is not in
// order — archived from a surface whose list is not the sidebar's — the
// same neighbour rule applies to the recency order instead. Nil when no
// unarchived chat remains.
func (a *App) chatAfterArchived(archived *chatState, order []*chatState) *chatState {
	usable := func(c *chatState) bool {
		return c != nil && c.meta.ID != archived.meta.ID && !chatArchived(c) && !a.chatDeleting(c.meta.ID)
	}
	idx := -1
	for i, c := range order {
		if c.meta.ID == archived.meta.ID {
			idx = i
			break
		}
	}
	if idx >= 0 {
		for i := idx + 1; i < len(order); i++ {
			if usable(order[i]) {
				return order[i]
			}
		}
		for i := idx - 1; i >= 0; i-- {
			if usable(order[i]) {
				return order[i]
			}
		}
	}
	visible := make([]*chatState, 0, len(a.chats))
	for _, c := range a.chats {
		if usable(c) {
			visible = append(visible, c)
		}
	}
	sortChatsByRecency(visible)
	for i, c := range visible {
		if newerChat(archived, c) {
			return c
		}
		if i == len(visible)-1 && len(visible) > 0 {
			return visible[i]
		}
	}
	return nil
}

// newestUnarchivedChat is the most recently active visible chat, or nil when
// every chat is archived.
func (a *App) newestUnarchivedChat() *chatState {
	var newest *chatState
	for _, c := range a.chats {
		if chatArchived(c) {
			continue
		}
		if newest == nil || newerChat(c, newest) {
			newest = c
		}
	}
	return newest
}

// --- bot deletion ----------------------------------------------------------

// archiveChatsForBot is the explicit bot-delete path. It archives one bot's
// own bot chat and every work chat it created, and it deliberately bypasses
// the ordinary policy: an archive normally refuses a bot chat and a running
// chat, but deleting a bot must hide exactly those to keep the record and the
// visible chats in step. Archiving stays reversible and no transcript is
// removed.
//
// It returns the chats it changed, so the caller can put the stamps back when
// the record write fails. A chat that was already archived is left alone and
// not reported.
func (a *App) archiveChatsForBot(projectID, botID string, now time.Time) []*chatState {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if projectID == "" || botID == "" {
		return nil
	}
	var changed []*chatState
	for _, c := range a.chats {
		if c == nil || chatArchived(c) {
			continue
		}
		if strings.TrimSpace(c.meta.ProjectID) != projectID {
			continue
		}
		if normalizeChatRef(c.meta.BotID) != botID {
			continue
		}
		switch ChatRoleOf(c.meta) {
		case ChatRoleBot, ChatRoleWork:
		default:
			continue
		}
		c.meta.ArchivedAt = now.UnixMilli()
		changed = append(changed, c)
	}
	return changed
}

// restoreChatArchives undoes archiveChatsForBot in memory.
func restoreChatArchives(chats []*chatState) {
	for _, c := range chats {
		if c == nil {
			continue
		}
		c.meta.ArchivedAt = 0
	}
}

// persistChatsNow writes the loaded chat list and adopts the result before it
// returns. Bot deletion needs a durable answer: it removes a record only after
// the archive stamps are on disk, and restores them when the record write
// fails, so a background save with an unobservable result is not enough here.
func (a *App) persistChatsNow(ctx context.Context) error {
	client := a.docStore()
	if !a.chatsLoaded || client == nil {
		return errors.New("app: the chats document is not open")
	}
	chats := a.ChatMetas()
	result, err := SaveChats(ctx, client, chats, a.chatsVersion, cloneChats(a.chatsBaseline))
	if err != nil {
		return err
	}
	a.chatsVersion = result.Version
	a.chatsBaseline = cloneChats(result.Items)
	return nil
}
