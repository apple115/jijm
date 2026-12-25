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

var ErrChatArchiveRefused = errors.New("app: chat cannot be archived")

func chatArchived(c *chatState) bool {
	return c != nil && c.meta.ArchivedAt > 0
}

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

func (a *App) chatArchiveStatusLabel(c *chatState) string {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return ""
	}
	return chatArchiveReasonLabel(bottools.ArchiveActivity(a.archiveState(c)))
}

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

func (a *App) setChatArchived(c *chatState, archived bool, now time.Time) (bool, error) {
	if c == nil {
		return false, fmt.Errorf("%w: chat is not loaded", ErrChatArchiveRefused)
	}
	changed, err := a.applyChatArchive(c, archived, now)
	if err != nil || !changed {
		return changed, err
	}
	if archived {
		a.setChatUnread(c.meta.ID, false)
	}
	a.saveChats()
	if archived {
		a.closeAllChatTerminals(c)
		a.closeChatHCWorkers(c.meta.ID)
	}

	a.publishUI()
	return true, nil
}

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

func (a *App) archiveChatFromSidebar(c *chatState) {
	if c == nil {
		return
	}
	wasActive := c.meta.ID == a.activeChatID
	var order []*chatState
	if wasActive {
		a.stashActiveMirror()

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

func (a *App) sidebarVisibleChatOrder() []*chatState {
	var order []*chatState
	for _, group := range a.sidebarProjectGroups() {
		order = append(order, group.chats...)
	}
	return order
}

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

func restoreChatArchives(chats []*chatState) {
	for _, c := range chats {
		if c == nil {
			continue
		}
		c.meta.ArchivedAt = 0
	}
}

func (a *App) persistChatsNow(ctx context.Context, chats []*chatState) error {
	client := a.docStore()
	if !a.chatsLoaded || client == nil {
		return errors.New("app: the chats document is not open")
	}
	for _, c := range chats {
		if c == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := client.UpdateChatFields(c.meta); err != nil {
			return err
		}
		a.setSavedChat(c.meta)
	}
	return nil
}
