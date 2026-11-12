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
	lastErr    string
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

// LastError is the most recent dial, open or transport failure, kept until a
// connection actually opens. It is the text the UI names when the host is
// offline.
func (l *remoteChatLink) LastError() string {
	if l == nil {
		return ""
	}
	return l.lastErr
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
	failed := false
	for {
		if ctx.Err() != nil {
			return
		}
		// The first dial starts in connecting, never in offline: the person
		// who just switched to the chat is waiting for it. A retry after a
		// failure keeps the offline state and its error until a connection
		// actually opens, so the panels do not flip back and forth between
		// 离线 and 连接中 every backoff step.
		if !failed {
			l.postState(remoteChatConnecting, "")
		}
		clientCfg, err := remoteClientConfig(l.record, cfg.dialTimeout)
		if err != nil {
			failed = true
			l.postState(remoteChatOffline, err.Error())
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
			failed = true
			l.postState(remoteChatOffline, err.Error())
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
			failed = true
			l.postState(remoteChatOffline, err.Error())
			if !l.wait(ctx, backoff) {
				return
			}
			backoff = nextRemoteHostBackoff(backoff, cfg.maxBackoff)
			continue
		}
		backoff = cfg.initialBackoff
		failed = false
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
		// The connection ended. Name the transport error when there is one;
		// a clean close carries no error and the UI falls back to the sync
		// worker's last error.
		cause := ""
		if err := client.Err(); err != nil {
			cause = err.Error()
		}
		_ = client.Close()
		failed = true
		l.postState(remoteChatOffline, cause)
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
		l.lastErr = ""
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

// postState moves the link's visible state and its last error, unless it has
// closed meanwhile. An empty err keeps the previous error, so a connecting
// attempt can still say what failed last time; postOpen clears it.
func (l *remoteChatLink) postState(state remoteChatState, errText string) {
	l.app.submit(func() {
		if l.closed {
			return
		}
		l.state = state
		if errText != "" {
			l.lastErr = truncateUTF8(errText, 2048)
		}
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

// remoteChatHealth is the one status every surface of a remote chat draws:
// the header indicator, the inspector's host panels, the Terminal and
// Computer tabs, the Shell entry and the person's-row state. It joins the
// chat's own live link with the host's sync worker so two panels can never
// disagree about the same conversation.
type remoteChatHealth struct {
	State remoteChatState
	// Err is the last dial, open or transport error, empty while the link
	// has opened at least once since the last failure.
	Err string
}

func (h remoteChatHealth) Online() bool     { return h.State == remoteChatOnline }
func (h remoteChatHealth) Connecting() bool { return h.State == remoteChatConnecting }

// Word is the short phrase the surfaces print. A host that is only being
// contacted is connecting, never offline.
func (h remoteChatHealth) Word() string {
	switch h.State {
	case remoteChatOnline:
		return "host 已连接"
	case remoteChatConnecting:
		return "正在连接 host"
	default:
		return "host 离线"
	}
}

// Tip is the tooltip behind Word. A real failure carries its error text; a
// connecting attempt may still name the failure that preceded it.
func (h remoteChatHealth) Tip() string {
	switch h.State {
	case remoteChatOnline:
		return "host 已连接"
	case remoteChatConnecting:
		if h.Err != "" {
			return "正在连接 host\n上次错误：" + h.Err
		}
		return "正在连接 host"
	default:
		if h.Err != "" {
			return "host 离线：" + h.Err
		}
		return "host 离线"
	}
}

// remoteChatHealthInput is everything the one status rule may read, so the
// rule itself stays pure and testable without a connection.
type remoteChatHealthInput struct {
	haveLink      bool
	linkState     remoteChatState
	linkErr       string
	paired        bool
	syncConnected bool
	syncErr       string
}

// remoteChatHealthFor derives the chat's status from its own link first and
// the host's sync worker second:
//
//   - an open link is online, even while the sync worker is between sessions;
//   - a link that is dialing or opening is connecting;
//   - a link that failed is offline with its own error. A sync worker that
//     still looks connected never overrides that: it can sit on a dead
//     connection until its next reconcile;
//   - before a link exists, a connected sync worker means the host answers
//     and the link is being established, so the chat is connecting;
//   - offline is reserved for a host nothing can reach, and carries the last
//     error when either half has one.
func remoteChatHealthFor(in remoteChatHealthInput) remoteChatHealth {
	switch {
	case in.haveLink && in.linkState == remoteChatOnline:
		return remoteChatHealth{State: remoteChatOnline}
	case in.haveLink && in.linkState == remoteChatConnecting:
		return remoteChatHealth{State: remoteChatConnecting, Err: in.linkErr}
	case in.haveLink:
		// The link is the authority once it exists: its dial or transport
		// failed. A sync connection that still looks open cannot undo that —
		// it may be waiting hours for its next reconcile.
		errText := in.linkErr
		if errText == "" {
			errText = in.syncErr
		}
		return remoteChatHealth{State: remoteChatOffline, Err: errText}
	case in.syncConnected:
		// No link for this chat yet, but the host answers: the link is
		// being established.
		return remoteChatHealth{State: remoteChatConnecting, Err: in.syncErr}
	}
	errText := in.syncErr
	if errText == "" && !in.paired {
		errText = "host 未配对"
	}
	return remoteChatHealth{State: remoteChatOffline, Err: errText}
}

// remoteChatHealthForChat gathers one chat's inputs on the UI thread. A local
// chat has no remote half and is always online.
func (a *App) remoteChatHealthForChat(c *chatState) remoteChatHealth {
	if !a.chatIsRemote(c) {
		return remoteChatHealth{State: remoteChatOnline}
	}
	var in remoteChatHealthInput
	if l := a.remoteChat; l != nil && l.chatID == c.meta.ID {
		in.haveLink = true
		in.linkState = l.state
		in.linkErr = l.LastError()
	}
	if state, ok := a.remoteHostStateFor(strings.TrimSpace(c.meta.HostID)); ok {
		in.paired = true
		in.syncConnected = state.Connected
		in.syncErr = trimHostError(state.LastError)
	}
	return remoteChatHealthFor(in)
}

// remoteChatHealth is the active chat's status.
func (a *App) remoteChatHealth() remoteChatHealth {
	return a.remoteChatHealthForChat(a.active())
}

// remoteChatWorking reports whether the chat is executing a turn on its
// host: the live link is open, it has delivered a projection, and one of the
// person's rows is running there. A queued or blob-bound row is waiting, not
// running, so it is not busy yet. An offline or connecting link makes no
// claim about the host at all — a projection left over from a dead
// connection is history, and the status surfaces say offline instead. The
// link follows the active chat, so a background chat has no live projection
// to read and keeps its saved row. The sidebar and the header both read this
// one signal, so they cannot disagree while a remote turn runs.
func (a *App) remoteChatWorking(c *chatState) bool {
	if !a.chatIsRemote(c) {
		return false
	}
	l := a.remoteChat
	if l == nil || l.chatID != c.meta.ID || l.state != remoteChatOnline || !l.projected() {
		return false
	}
	for _, item := range l.snapshot.Items {
		if item.ExecState == "running" {
			return true
		}
	}
	return false
}

// trimHostError shortens a sync worker's last error for a tooltip.
func trimHostError(errText string) string {
	return truncateUTF8(strings.TrimSpace(errText), 2048)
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
