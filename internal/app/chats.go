package app

import (
	"fmt"
	"strings"
	"time"

	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/remote"
)

type chatUsageSummary struct {
	Turns               int
	InputTokens         int
	OutputTokens        int
	CacheReadTokens     int
	CacheCreationTokens int
	TotalCostUSD        float64
}

type chatState struct {
	contextUsage   chatContextState
	usageSummary   chatUsageSummary
	meta           Chat
	items          []ChatItem
	replyAttention *remote.ChatReplyAttention

	itemsRev    int
	lastViewed  uint64
	rowsMemo    chatRowsMemo
	facts       chatFacts
	textParts   map[string]*chatTextParts
	streamedIDs map[string]bool

	docTotal         int
	docLoadedStart   int
	docHasMoreBefore bool
	docLoadingOlder  bool
	docPageSeq       int
	docTurns         []core.ChatTurnSummary
	docTurnsLoaded   bool
	docFileChanges   []core.ChatFileRef
	docChangesLoaded bool
	docAuxSeq        int

	sending     bool
	draft       string
	images      []ChatImage
	attachments []ChatAttachment
	btw         chatBtwState
	agentStatus chatAgentStatusState
	list        chatViewState

	panel      chatPanelState
	seq        int
	generation int

	currentModel   string
	commands       []claude.SlashCommand
	models         []claude.ModelInfo
	commandsLoaded bool
	modelsLoaded   bool
	remoteEfforts  []string
	composer       composerState
	modelWriteDone <-chan struct{}

	modelSeq        int
	modelPending    bool
	modelError      string
	modelRestarts   int
	effortSeq       int
	effortPending   bool
	effortKnown     bool
	effortEffective *string
	effortError     string
	effortWriteDone <-chan struct{}

	engineSeq       int
	enginePending   bool
	engineError     string
	engineTarget    string
	engineWriteDone <-chan struct{}

	modeSeq       int
	modePending   bool
	modeError     string
	modeWriteDone <-chan struct{}

	modeTarget string

	modeAck string

	modeRemoteSeq      int
	modeRemoteInFlight bool

	resultErrorShown bool

	historyPending bool

	placeholder bool

	busyNotified bool
}

func (c *chatState) noteUsed() {
	c.placeholder = false
}

func (c *chatState) isPlaceholderChat() bool {
	if c == nil || !c.placeholder {
		return false
	}

	return len(c.items) == 0 && c.seq == 0 && !c.sending &&
		strings.TrimSpace(c.draft) == ""
}

var newChatEngine = defaultChatEngine

func newChatState(title, projectID string) *chatState {
	now := time.Now()

	c := &chatState{meta: Chat{
		ID:        newChatIDFunc(),
		Title:     title,
		ProjectID: projectID,
		Role:      ChatRoleUser,
		Engine:    newChatEngine,
		Effort:    defaultEffort,
		Created:   now.Unix(),
		Updated:   now.UnixMilli(),
	}}
	c.list.FollowEnd = true
	c.list.initChatViewState()
	return c
}

func (a *App) freshChatState(title, projectID string) *chatState {
	for i := 0; i < 100; i++ {
		c := newChatState(title, projectID)
		if a.chatByID(c.meta.ID) == nil {
			return c
		}
	}

	for n := 0; ; n++ {
		id := fmt.Sprintf("%08x", n)
		if a.chatByID(id) != nil {
			continue
		}
		c := newChatState(title, projectID)
		c.meta.ID = id
		return c
	}
}

var newChatIDFunc = newChatID

func runBelongsToChat(r Run, chatID string, includeUnlabelled bool) bool {
	if r.ChatID != "" {
		return r.ChatID == chatID
	}
	return includeUnlabelled
}

func syncChatItems(items []ChatItem, runs []Run, chatID string, includeUnlabelled bool) (out []ChatItem, changed bool) {
	var live map[string]struct{}
	for i := range runs {
		if runBelongsToChat(runs[i], chatID, includeUnlabelled) {
			if live == nil {
				live = make(map[string]struct{})
			}
			live[runs[i].ID] = struct{}{}
		}
	}

	if len(live) == 0 {
		hasRun := false
		for i := range items {
			if items[i].Kind == ChatRun {
				hasRun = true
				break
			}
		}
		if !hasRun {
			return items, false
		}
	}

	w := 0
	var seen map[string]bool
	for i := range items {
		if items[i].Kind != ChatRun {
			if w != i {
				items[w] = items[i]
			}
			w++
			continue
		}
		if len(live) == 0 {
			changed = true
			continue
		}
		if _, ok := live[items[i].RunID]; !ok {
			changed = true
			continue
		}
		if seen == nil {
			seen = make(map[string]bool, len(live))
		}
		if seen[items[i].RunID] {
			changed = true
			continue
		}
		seen[items[i].RunID] = true
		if w != i {
			items[w] = items[i]
		}
		w++
	}
	if w < len(items) {
		clear(items[w:])
	}
	kept := items[:w]
	if len(live) > 0 {
		for i := range runs {
			if !runBelongsToChat(runs[i], chatID, includeUnlabelled) {
				continue
			}
			if seen != nil && seen[runs[i].ID] {
				continue
			}
			if seen == nil {
				seen = make(map[string]bool, len(live))
			}
			seen[runs[i].ID] = true
			changed = true
			kept = append(kept, ChatItem{ID: "run:" + runs[i].ID, Kind: ChatRun, RunID: runs[i].ID})
		}
	}
	return kept, changed
}

func (a *App) rebuildChatIndex() {
	if a.chatIndex == nil {
		a.chatIndex = make(map[string]int, len(a.chats))
	} else {
		clear(a.chatIndex)
	}
	for i, c := range a.chats {
		if c != nil && c.meta.ID != "" {
			if _, exists := a.chatIndex[c.meta.ID]; !exists {
				a.chatIndex[c.meta.ID] = i
			}
		}
	}
}

func (a *App) chatByID(id string) *chatState {
	if id == "" || len(a.chats) == 0 {
		return nil
	}
	if a.chatIndex != nil {
		if idx, ok := a.chatIndex[id]; ok && idx >= 0 && idx < len(a.chats) {
			if c := a.chats[idx]; c != nil && c.meta.ID == id {
				return c
			}
		}
	}
	a.rebuildChatIndex()
	if idx, ok := a.chatIndex[id]; ok && idx >= 0 && idx < len(a.chats) {
		return a.chats[idx]
	}
	return nil
}

func (a *App) active() *chatState {
	if c := a.chatByID(a.activeChatID); c != nil {
		return c
	}
	if len(a.chats) == 0 {
		return nil
	}

	for _, c := range a.chats {
		if !chatArchived(c) {
			a.activeChatID = c.meta.ID
			return c
		}
	}
	return nil
}

func chatUpdatedMS(c *chatState) int64 {
	if c.meta.Updated != 0 {
		return c.meta.Updated
	}
	return c.meta.Created * 1000
}

func newerChat(left, right *chatState) bool {
	if l, r := chatUpdatedMS(left), chatUpdatedMS(right); l != r {
		return l > r
	}
	return left.meta.ID < right.meta.ID
}

func (a *App) selectProjectChat(id string) {
	if a.stopping {
		return
	}
	if _, ok := a.projectByID(id); !ok {
		return
	}
	if c := a.active(); c != nil {
		if c.meta.ProjectID == id {
			return
		}

		c.noteUsed()
	}
	var newest *chatState
	for _, c := range a.chats {

		if chatArchived(c) {
			continue
		}
		if c.meta.ProjectID == id && (newest == nil || newerChat(c, newest)) {
			newest = c
		}
	}
	if newest != nil {
		a.selectChat(newest.meta.ID)
		return
	}
	c := a.freshChatState(defaultChatTitle(len(a.chats)+1), id)
	a.bindNewChatHost(c, id, "")
	a.chats = append(a.chats, c)
	a.selectChat(c.meta.ID)
	a.syncChats()
	a.saveChats()
}

func (a *App) ChatMetas() []Chat {
	out := make([]Chat, len(a.chats))
	for i, c := range a.chats {
		out[i] = c.meta
	}
	return out
}
