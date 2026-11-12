package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"jijm/internal/remote"
)

// The live chat link (spec 11.2). A chat bound to a remote host has no local
// sidecar: its rows, approval cards and run state arrive over the host
// protocol. One link follows the active chat, opens that chat, and posts
// every pushed event to the UI loop, which merges it into the chat's
// projection by item id. Leaving the chat, stopping the app or removing the
// host's pairing record closes the link; a lost host is retried with the sync
// worker's backoff ladder.

// remoteChatState is one link's connection state.
type remoteChatState string

const (
	remoteChatOffline    remoteChatState = "offline"
	remoteChatConnecting remoteChatState = "connecting"
	remoteChatOnline     remoteChatState = "online"
)

// remoteChatOpenTimeout bounds one chat.open on a fresh connection.
const remoteChatOpenTimeout = 5 * time.Second

// remoteRowPrefix marks a live row whose wire id is a chat-document item id.
// The doc: prefix belongs to document projections; keeping the two apart lets
// mergeDocRefreshRows prefer the live copy for the same document id.
const remoteRowPrefix = "remote:"

// errRemoteChatOffline reports that a live-chat request has no connection.
var errRemoteChatOffline = errors.New("远端聊天未连接")

// remoteChatLink is one active remote chat's live connection.
type remoteChatLink struct {
	app    *App
	mgr    *remoteHostManager
	record remoteHostRecord
	chatID string

	ctx    context.Context
	cancel context.CancelFunc

	// client is the current connection, for Call from any goroutine. It is
	// the only field the background loop and action goroutines touch; every
	// other field below is UI-thread only.
	client atomic.Pointer[remote.Client]

	// UI-thread state.
	state      remoteChatState
	gen        int
	version    uint64
	hasVersion bool
	// liveRows keys the rows this link installed, so a complete snapshot
	// can drop the live rows it no longer names without touching document
	// rows. A key is the row's document id, else its row id.
	liveRows map[string]bool
	snapshot remote.ChatSnapshot
	closed   bool

	// subs are the panels listening to this link's pushed events. They are
	// registered and unregistered on the UI loop and called there for every
	// event of the current connection, after the chat projection merged it.
	subs    map[int]func(remote.Event)
	nextSub int
}

// newRemoteChatLink starts one link for chatID. It must run on the UI loop.
func (a *App) newRemoteChatLink(chatID string, record remoteHostRecord) *remoteChatLink {
	parent := a.runCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	l := &remoteChatLink{
		app:      a,
		mgr:      a.remoteHosts,
		record:   record,
		chatID:   chatID,
		ctx:      ctx,
		cancel:   cancel,
		state:    remoteChatConnecting,
		liveRows: make(map[string]bool),
	}
	go l.run(ctx)
	return l
}

// remoteChatLink returns the active chat's live link; nil when the active
// chat is not remote or has no pairing record.
func (a *App) remoteChatLink() *remoteChatLink {
	l := a.remoteChat
	if l == nil || a.activeChatID != l.chatID {
		return nil
	}
	return l
}

// syncRemoteChatLink makes the live link follow the active chat. It is
// idempotent: the same remote chat and host keep the connection they have.
func (a *App) syncRemoteChatLink() {
	c := a.active()
	var record remoteHostRecord
	haveRecord := false
	if a.remoteHosts != nil && !a.stopping && c != nil && a.chatIsRemote(c) {
		if rec, ok := a.remoteHosts.registry.get(strings.TrimSpace(c.meta.HostID)); ok {
			record, haveRecord = rec, true
		}
	}
	if !haveRecord {
		a.stopRemoteChatLink()
		return
	}
	if l := a.remoteChat; l != nil && l.chatID == c.meta.ID && l.record.HostID == record.HostID {
		return
	}
	a.stopRemoteChatLink()
	a.remoteChat = a.newRemoteChatLink(c.meta.ID, record)
}

// stopRemoteChatLink closes the active chat's link. The connection is closed
// off the UI thread; the projection keeps its last live rows (the sidebar and
// status code own the "host 离线" claim).
func (a *App) stopRemoteChatLink() {
	l := a.remoteChat
	if l == nil {
		return
	}
	a.remoteChat = nil
	l.close()
}

// close ends the link. It must run on the UI loop. The connection itself is
// owned by the background loop, which sends a best-effort chat.close and
// closes the client after ctx is canceled.
func (l *remoteChatLink) close() {
	if l == nil || l.closed {
		return
	}
	l.closed = true
	l.state = remoteChatOffline
	l.client.Store(nil)
	l.subs = nil
	l.cancel()
}

// onEvent registers fn for every pushed event on this link's current
// connection: "chat" after its projection merged, and every other event
// untouched. It must run on the UI loop, like the rest of the link's
// visible state. The returned stop is idempotent; calling it after the
// link closed is harmless. A closed link and an event from a replaced
// connection generation deliver nothing.
func (l *remoteChatLink) onEvent(fn func(remote.Event)) (stop func()) {
	if l == nil || fn == nil {
		return func() {}
	}
	id := l.nextSub
	l.nextSub++
	if l.subs == nil {
		l.subs = make(map[int]func(remote.Event))
	}
	l.subs[id] = fn
	return func() {
		if l == nil {
			return
		}
		delete(l.subs, id)
	}
}

// ChatID is the chat this link follows.
func (l *remoteChatLink) ChatID() string {
	if l == nil {
		return ""
	}
	return l.chatID
}

// State is the link's connection state.
func (l *remoteChatLink) State() remoteChatState {
	if l == nil {
		return remoteChatOffline
	}
	return l.state
}

// Snapshot is the newest chat projection the host pushed.
func (l *remoteChatLink) Snapshot() remote.ChatSnapshot {
	if l == nil {
		return remote.ChatSnapshot{}
	}
	return l.snapshot
}

// Call sends one request over the live connection. It is safe for concurrent
// callers and fails with errRemoteChatOffline once the link has no
// connection.
func (l *remoteChatLink) Call(ctx context.Context, method string, params, result any) error {
	if l == nil {
		return errRemoteChatOffline
	}
	client := l.client.Load()
	if client == nil {
		return errRemoteChatOffline
	}
	return client.Call(ctx, method, params, result)
}

// run is the link's connection loop: dial with backoff, open the chat, and
// forward events until the connection dies. A successful open resets the
// ladder, exactly like the sync worker.
func (l *remoteChatLink) run(ctx context.Context) {
	cfg := l.mgr.cfg
	backoff := cfg.initialBackoff
	gen := 0
	for {
		if ctx.Err() != nil {
			return
		}
		clientCfg, err := remoteClientConfig(l.record, cfg.dialTimeout)
		if err != nil {
			l.postState(remoteChatOffline)
			if !l.wait(ctx, backoff) {
				return
			}
			backoff = nextRemoteHostBackoff(backoff, cfg.maxBackoff)
			continue
		}
		client, err := cfg.dial(ctx, clientCfg)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			l.postState(remoteChatOffline)
			if !l.wait(ctx, backoff) {
				return
			}
			backoff = nextRemoteHostBackoff(backoff, cfg.maxBackoff)
			continue
		}
		openCtx, cancel := context.WithTimeout(ctx, remoteChatOpenTimeout)
		err = client.Call(openCtx, "chat.open", map[string]any{"chat_id": l.chatID}, nil)
		cancel()
		if err != nil {
			_ = client.Close()
			if ctx.Err() != nil {
				return
			}
			l.postState(remoteChatOffline)
			if !l.wait(ctx, backoff) {
				return
			}
			backoff = nextRemoteHostBackoff(backoff, cfg.maxBackoff)
			continue
		}
		backoff = cfg.initialBackoff
		gen++
		l.postOpen(client, gen)
		l.consume(ctx, client, gen)
		l.client.CompareAndSwap(client, nil)
		if ctx.Err() != nil {
			// The link is closing: tell the host this chat is no longer
			// watched before dropping the connection.
			closeCtx, closeCancel := context.WithTimeout(context.Background(), time.Second)
			_ = client.Call(closeCtx, "chat.close", map[string]any{"chat_id": l.chatID}, nil)
			closeCancel()
			_ = client.Close()
			return
		}
		_ = client.Close()
		l.postState(remoteChatOffline)
		if !l.wait(ctx, backoff) {
			return
		}
		backoff = nextRemoteHostBackoff(backoff, cfg.maxBackoff)
	}
}

// consume forwards pushed events to the UI loop until the connection or the
// link ends. Events are queued with their connection generation so a late
// event from a replaced connection cannot touch the projection.
func (l *remoteChatLink) consume(ctx context.Context, client *remote.Client, gen int) {
	events := client.Events()
	for {
		select {
		case <-ctx.Done():
			return
		case <-client.Done():
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			l.app.submit(func() { l.handleEvent(gen, ev) })
		}
	}
}

// postOpen installs a fresh connection on the UI loop. The version guard
// restarts with the connection: a restarted host numbers its projection
// from its own document, not from what this desktop last saw. The old
// snapshot is dropped too: until the new connection pushes a projection, the
// runs it names may have died with the host.
func (l *remoteChatLink) postOpen(client *remote.Client, gen int) {
	l.app.submit(func() {
		if l.closed || gen < l.gen {
			return
		}
		l.gen = gen
		l.state = remoteChatOnline
		l.version = 0
		l.hasVersion = false
		l.snapshot = remote.ChatSnapshot{}
		l.client.Store(client)
	})
}

// projected reports that the current connection has delivered a chat
// projection. Before that, the link's snapshot and the chat's live rows
// belong to an older connection and are not claims about the host's runs.
func (l *remoteChatLink) projected() bool {
	return l != nil && l.hasVersion
}

// postState moves the link's visible state, unless it has closed meanwhile.
func (l *remoteChatLink) postState(state remoteChatState) {
	l.app.submit(func() {
		if l.closed {
			return
		}
		l.state = state
	})
}

// wait sleeps for d and reports false when the link is closing.
func (l *remoteChatLink) wait(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// handleEvent applies one pushed event for the connection that delivered it.
// The generation guard keeps an event from a replaced connection out of both
// the chat projection and the fan-out.
func (l *remoteChatLink) handleEvent(gen int, ev remote.Event) {
	if l == nil || l.closed || gen != l.gen {
		return
	}
	switch ev.Name {
	case "chat":
		var payload struct {
			ChatID    string            `json:"chat_id"`
			Version   uint64            `json:"version"`
			Items     []remote.ChatItem `json:"items"`
			Truncated bool              `json:"truncated"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return
		}
		l.applyChatData(payload.ChatID, payload.Version, payload.Items, payload.Truncated)
	}
	l.dispatchEvent(ev)
}

// dispatchEvent delivers one event to a snapshot of the subscribers, so a
// handler that unsubscribes itself during the call is safe.
func (l *remoteChatLink) dispatchEvent(ev remote.Event) {
	if l == nil || len(l.subs) == 0 {
		return
	}
	subs := make([]func(remote.Event), 0, len(l.subs))
	for _, fn := range l.subs {
		subs = append(subs, fn)
	}
	for _, fn := range subs {
		fn(ev)
	}
}

// applyChatData merges one chat projection into the open chat. Items replace
// rows with the same document id in place and append new ones in payload
// order, the same rule the iPhone uses. An older version never overwrites a
// newer row. A complete snapshot drops the live rows it no longer names; a
// truncated one keeps them, because the window cannot say what left.
func (l *remoteChatLink) applyChatData(chatID string, version uint64, items []remote.ChatItem, truncated bool) {
	if l == nil || chatID != l.chatID {
		return
	}
	if l.hasVersion && version <= l.version {
		return
	}
	l.version, l.hasVersion = version, true
	l.snapshot = remote.ChatSnapshot{Version: version, Items: items, Truncated: truncated}
	incoming := make(map[string]bool, len(items))
	for _, item := range items {
		incoming[item.ID] = true
	}

	c := l.app.chatByID(l.chatID)
	if c == nil {
		l.liveRows = incoming
		return
	}
	if !truncated {
		kept := c.items[:0]
		for _, row := range c.items {
			if key := liveRowKey(row); l.liveRows[key] && !incoming[key] {
				continue
			}
			kept = append(kept, row)
		}
		c.items = kept
	}
	for _, item := range items {
		row := l.remoteRow(item)
		index := -1
		for i := range c.items {
			if liveRowKey(c.items[i]) == liveRowKey(row) {
				index = i
				break
			}
		}
		if index < 0 {
			c.items = append(c.items, row)
			continue
		}
		c.items[index] = mergeLiveRow(c.items[index], row)
	}
	if truncated {
		for key := range incoming {
			l.liveRows[key] = true
		}
	} else {
		l.liveRows = incoming
	}
	c.touchItems()
	l.app.mirrorActive(c)
}

// remoteRow projects one wire item into a chat row. The wire id is the row's
// chat-document id when it is 16 hex; keeping it in DocID lets a document
// refresh prefer this live row over its older document copy.
func (l *remoteChatLink) remoteRow(item remote.ChatItem) ChatItem {
	row := ChatItem{
		ID:              item.ID,
		Kind:            ChatKind(item.Kind),
		Text:            item.Text,
		RunID:           item.RunID,
		ToolName:        item.ToolName,
		ToolDetail:      item.ToolDetail,
		ToolSummary:     item.ToolSummary,
		ToolDone:        item.ToolDone,
		ToolOK:          item.ToolOK,
		ToolUnknown:     item.ToolUnknown,
		PermissionID:    item.PermissionID,
		PermissionState: item.PermissionState,
		PermissionNote:  item.PermissionNote,
		PermissionError: item.PermissionError,
		ExecState:       item.ExecState,
		ExecAttempt:     item.ExecAttempt,
		ExecError:       item.ExecError,
		Questions:       remoteChatQuestionsForApp(item.Questions),
		QuestionAnswers: remoteChatAnswersCopy(item.QuestionAnswers),
	}
	if isLocalHexID(item.ID) {
		row.DocID = item.ID
		row.ID = remoteRowPrefix + item.ID
	}
	if len(row.Questions) > 0 {
		row.QuestionDraft = newChatQuestionDraft(row.Questions)
	}
	return row
}

// liveRowKey identifies one row across the live and document projections.
func liveRowKey(row ChatItem) string {
	if row.DocID != "" {
		return row.DocID
	}
	return row.ID
}

// mergeLiveRow keeps the in-memory parts of a row that the wire cannot carry:
// the draft of an unanswered question card, its settled answers, attached
// picture bytes and the row's timestamp.
func mergeLiveRow(old, row ChatItem) ChatItem {
	if row.Time.IsZero() {
		row.Time = old.Time
	}
	if len(row.Images) == 0 {
		row.Images = old.Images
	}
	if len(row.Questions) > 0 && old.PermissionID == row.PermissionID &&
		len(old.QuestionDraft.Other) == len(row.Questions) {
		row.QuestionDraft = old.QuestionDraft
	}
	if row.QuestionAnswers == nil && old.PermissionID == row.PermissionID {
		row.QuestionAnswers = old.QuestionAnswers
	}
	return row
}

// remoteChatQuestionsForApp projects wire questions into the UI's card shape.
func remoteChatQuestionsForApp(questions []remote.ChatQuestion) []ChatQuestion {
	if len(questions) == 0 {
		return nil
	}
	out := make([]ChatQuestion, 0, len(questions))
	for _, q := range questions {
		options := make([]ChatQuestionOption, 0, len(q.Options))
		for _, option := range q.Options {
			options = append(options, ChatQuestionOption{
				Label:       option.Label,
				Description: option.Description,
			})
		}
		out = append(out, ChatQuestion{
			Header:      q.Header,
			Question:    q.Question,
			MultiSelect: q.MultiSelect,
			Options:     options,
		})
	}
	return out
}

// remoteChatAnswersCopy copies a settled card's answers.
func remoteChatAnswersCopy(answers map[string]string) map[string]string {
	if len(answers) == 0 {
		return nil
	}
	out := make(map[string]string, len(answers))
	for question, answer := range answers {
		out[question] = answer
	}
	return out
}

// appendRemoteNotice adds a local-only notice row to a remote chat. The chat
// document belongs to its host: a failed local action must not write its own
// explanation into the shared conversation.
func (a *App) appendRemoteNotice(c *chatState, text string, isErr bool) {
	if c == nil {
		return
	}
	text = strings.TrimSpace(stripANSI(text))
	if text == "" {
		return
	}
	c.seq++
	c.items = append(c.items, ChatItem{
		ID:    fmt.Sprintf("notice:%d", c.seq),
		Kind:  ChatNotice,
		Text:  truncate(text, 4000),
		IsErr: isErr,
		Time:  time.Now(),
	})
	c.touchItems()
	a.mirrorActive(c)
}

// latestRunID is the newest run the host's projection names.
func (l *remoteChatLink) latestRunID() string {
	if l == nil {
		return ""
	}
	for i := len(l.snapshot.Items) - 1; i >= 0; i-- {
		item := l.snapshot.Items[i]
		if item.Kind == string(ChatRun) && item.RunID != "" {
			return item.RunID
		}
	}
	return ""
}

// interruptRemoteChatTurn asks the host to interrupt its live run. The run
// card's own id is not enough: the projection may have rebuilt its run rows,
// so the newest run in the host's snapshot is the fallback.
func (a *App) interruptRemoteChatTurn(c *chatState) {
	link := a.remoteChatLink()
	if link == nil || link.ChatID() != c.meta.ID || link.State() != remoteChatOnline {
		a.appendRemoteNotice(c, "host 未连接，无法中断运行", true)
		return
	}
	runID := a.remoteRunID(link, c)
	if runID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		if err := link.Call(ctx, "run.interrupt", map[string]any{"run_id": runID}, nil); err != nil {
			a.submit(func() { a.appendRemoteNotice(c, "中断运行失败："+err.Error(), true) })
		}
	}()
}
