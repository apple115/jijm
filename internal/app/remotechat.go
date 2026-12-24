package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/host"
	"jijm/internal/hostcore"
	"jijm/internal/remote"

	"jijm/internal/i18n"
)

// The live chat links (spec 11.2). A chat bound to a remote host has no local
// sidecar: its rows, approval cards and run state arrive over the host
// protocol. Every paired host keeps one link for as long as the app runs, so
// switching between chats on that host never redials. The active chat's host
// link opens that chat; a link whose host has no active chat sends chat.close
// but keeps its connection, and a lost host is retried with the sync worker's
// backoff ladder. Every pushed event is routed by its ChatID, so a late event
// from a previously watched chat can never touch the active projection.

// remoteChatState is one link's connection state.
type remoteChatState string

const (
	remoteChatOffline    remoteChatState = "offline"
	remoteChatConnecting remoteChatState = "connecting"
	remoteChatOnline     remoteChatState = "online"
)

// remoteChatOpenTimeout bounds one chat.open on a fresh connection.
const remoteChatOpenTimeout = 5 * time.Second

// remoteChatRequestTimeout bounds one Call on a live chat link. Panel reads
// (github.snapshot runs githubLoadTimeout, git.repos and git.status run
// gitLoadTimeout) are legitimately longer than the client's 10s default, so
// the link sets its own budget. The sync worker keeps the default.
const remoteChatRequestTimeout = 120 * time.Second

// remoteRowPrefix marks a live row whose wire id is a chat-document item id.
// The doc: prefix belongs to document projections; keeping the two apart lets
// mergeDocRefreshRows prefer the live copy for the same document id.
const remoteRowPrefix = "remote:"

// errRemoteChatOffline reports that a live-chat request has no connection.
var errRemoteChatOffline = errors.New("远端聊天未连接")

// remoteChatLink is one paired host's live connection. It follows at most
// one chat (chatID); the host connection itself outlives every chat switch
// and is only closed when the host is removed or the app stops.
type remoteChatLink struct {
	app    *App
	mgr    *remoteHostManager
	record remoteHostRecord

	// desired is the chat the open connection should watch, read by the
	// background loop on any goroutine. nil means no chat. watchWake carries
	// one pending change; the loop reads the latest desired value, so a
	// switch while dialing never starts a second dial.
	desired   atomic.Pointer[string]
	watchWake chan struct{}

	ctx    context.Context
	cancel context.CancelFunc

	// client is the current connection, for Call from any goroutine. It is
	// the only field the background loop and action goroutines touch; every
	// other field below is UI-thread only.
	clientMu sync.Mutex
	client   core.PairedClient

	// UI-thread state.
	chatID string // the chat this link wants to watch; "" when none
	state  remoteChatState
	// projectedChatID names the chat snapshot belongs to. It lags chatID
	// while a switch is on the wire, so the old chat's rows are never read
	// as the new chat's projection.
	projectedChatID string
	lastErr         string
	gen             int
	version         uint64
	hasVersion      bool
	// liveRows keys the rows this link installed per chat, so a complete
	// snapshot can drop the live rows it no longer names without touching
	// document rows. A key is the row's document id, else its row id. The
	// per-chat split keeps one chat's rows out of another's snapshot and
	// survives a reconnect, when the next full snapshot still has cleanup to
	// do.
	liveRows map[string]map[string]bool
	snapshot remote.ChatSnapshot
	// appliedVersions is the last projection version applied per chat. Unlike
	// version/hasVersion it survives a reconnect and a watch switch, so the
	// next chat.open can ask the host to resume from the state this app
	// actually holds. The connection loop reads it while the UI loop writes,
	// so a mutex guards it.
	appliedMu       sync.Mutex
	appliedVersions map[string]uint64
	// loadedRows names the chats whose projection rows are in memory. A
	// version may only be resumed from when its rows came with it.
	loadedMu   sync.Mutex
	loadedRows map[string]bool
	// hostChats is the newest host chat list this connection pushed, keyed by
	// chat id. The host broadcasts it on every ready connection, so it is the
	// only evidence an unopened chat's turn runs. It dies with the
	// connection: leaving online or closing the link clears it, so a dead
	// link can never spin a row.
	hostChats          map[string]remote.ChatSummary
	readInFlight       map[string]int
	closed             bool
	restartUnsupported bool

	// hostHello, hostAPI and hostDomains are what the host announced in its
	// hello event. A panel reads them from a git goroutine, so they are
	// atomic; the UI loop writes them when the event arrives.
	hostHello       atomic.Bool
	hostAPI         atomic.Int64
	hostDomains     atomic.Uint32
	chatBlobImages  atomic.Bool
	chatAttachments atomic.Bool

	// subs are the panels listening to this link's pushed events. They are
	// registered and unregistered on the UI loop and called there for every
	// event of the current connection, after the chat projection merged it.
	subs    map[int]func(remote.Event)
	nextSub int

	// ackUnsupported records that the host answered chat.ack with an unknown
	// method, so this connection stops retrying it. A new connection resets
	// it; the projection cursor still advances locally either way.
	ackUnsupported atomic.Bool

	// frameSubs are the open terminal attachments listening to this link's
	// pushed screen frames. Unlike subs they are registered from the
	// attachment's own goroutine and called on the connection's reader
	// goroutine, so an attachment queues frames without a trip through the
	// UI loop; frameMu guards them.
	frameMu      sync.Mutex
	frameSubs    map[int]func(name string, data []byte)
	nextFrameSub int
}

func (l *remoteChatLink) storedClient() core.PairedClient {
	l.clientMu.Lock()
	defer l.clientMu.Unlock()
	return l.client
}

func (l *remoteChatLink) swapClientIf(old, new core.PairedClient) bool {
	l.clientMu.Lock()
	defer l.clientMu.Unlock()
	if l.client != old {
		return false
	}
	l.client = new
	return true
}

func (l *remoteChatLink) storeClient(c core.PairedClient) {
	l.clientMu.Lock()
	l.client = c
	l.clientMu.Unlock()
}

// newRemoteChatLink starts one host link with no watch. It must run on the UI
// loop. The link dials immediately so a host with no active chat still owns
// a live connection; watch selects the chat it should follow.
// turnTimeout bounds one live control call to a host.
const turnTimeout = 10 * time.Second

func (a *App) newRemoteChatLink(record remoteHostRecord) *remoteChatLink {
	parent := a.runCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	l := &remoteChatLink{
		app:             a,
		mgr:             a.remoteHosts,
		record:          record,
		watchWake:       make(chan struct{}, 1),
		ctx:             ctx,
		cancel:          cancel,
		state:           remoteChatConnecting,
		liveRows:        make(map[string]map[string]bool),
		appliedVersions: make(map[string]uint64),
	}
	go l.run(ctx)
	return l
}

// remoteChatLinkForHost returns hostID's live link, if the host has one.
func (a *App) remoteChatLinkForHost(hostID string) *remoteChatLink {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" || hostID == a.localDeviceID() {
		if a.mobileMode {
			hostID = a.mobilePrimaryHostID()
		} else {
			hostID = a.localExecutionHostID()
		}
	}
	if a.remoteChats == nil {
		return nil
	}
	return a.remoteChats[hostID]
}

// remoteChatLink returns the active chat's live link; nil when the active
// chat is not remote, has no pairing record, or the link is not watching it.
func (a *App) remoteChatLink() *remoteChatLink {
	c := a.active()
	if c == nil || !a.chatIsRemote(c) {
		return nil
	}
	l := a.remoteChatLinkForHost(c.meta.HostID)
	if l == nil || l.chatID != c.meta.ID {
		return nil
	}
	return l
}

// syncRemoteChatLink keeps the per-host links in step with the active chat.
// It is idempotent: an existing host link is reused, the active chat becomes
// its watch, and every other link releases its watch without losing its
// connection. It must run on the UI loop.
func (a *App) syncRemoteChatLink() {
	if a.remoteChats == nil {
		a.remoteChats = make(map[string]*remoteChatLink)
	}
	if a.remoteHosts == nil || a.stopping {
		a.stopRemoteChatLinks()
		return
	}
	// A host that lost its pairing record loses its link too.
	for hostID, l := range a.remoteChats {
		if _, ok := a.remoteHosts.registry.get(hostID); !ok {
			delete(a.remoteChats, hostID)
			l.close()
		}
	}
	// Every paired host owns a connection for as long as it stays paired,
	// even while no chat on it is active.
	for _, record := range a.remoteHosts.registry.list() {
		if a.remoteChats[record.HostID] == nil {
			a.remoteChats[record.HostID] = a.newRemoteChatLink(record)
		}
	}
	var active *remoteChatLink
	if c := a.active(); c != nil && a.chatIsRemote(c) {
		if record, ok := a.remoteHosts.registry.get(a.chatHostID(c)); ok {
			active = a.remoteChats[record.HostID]
			if active == nil {
				active = a.newRemoteChatLink(record)
				a.remoteChats[record.HostID] = active
			}
			active.watch(c.meta.ID)
		}
	}
	// Hosts without the active chat stay connected but watch nothing.
	for _, l := range a.remoteChats {
		if l != active {
			l.unwatch()
		}
	}
}

// closeRemoteChatLink closes and forgets one host's link. A re-pairing uses
// it so the new secret never rides the old connection.
func (a *App) closeRemoteChatLink(hostID string) {
	hostID = strings.TrimSpace(hostID)
	l := a.remoteChats[hostID]
	if l == nil {
		return
	}
	delete(a.remoteChats, hostID)
	l.close()
}

// stopRemoteChatLinks closes every host link. The app calls it on stop; a
// host that stays paired keeps its link across chat switches.
func (a *App) stopRemoteChatLinks() {
	for hostID, l := range a.remoteChats {
		delete(a.remoteChats, hostID)
		l.close()
	}
}

// watch points the link at chatID. It must run on the UI loop. The
// background loop reuses the open connection: chat.close for the old watch,
// then chat.open for this one, with no dial and no connecting state. While a
// dial is in flight the request waits for that connection. The projection is
// only reset when the loop actually changes the wire watch, so switching away
// and back before the loop notices keeps the still-live snapshot.
func (l *remoteChatLink) watch(chatID string) {
	if l == nil || l.closed || chatID == "" || l.chatID == chatID {
		return
	}
	l.chatID = chatID
	l.noteChatRows(chatID, l.app.chatHasProjectionRows(chatID))
	l.desired.Store(&chatID)
	l.wakeWatch()
}

// unwatch releases the current chat but keeps the connection alive, so a
// later return to this host never redials.
func (l *remoteChatLink) unwatch() {
	if l == nil || l.closed || l.chatID == "" {
		return
	}
	l.chatID = ""
	l.desired.Store(nil)
	l.wakeWatch()
}

// resetProjection forgets the chat this connection last pushed.
func (l *remoteChatLink) resetProjection() {
	l.projectedChatID = ""
	l.version = 0
	l.hasVersion = false
	l.snapshot = remote.ChatSnapshot{}
}

// postWatchReset clears the projection once the loop actually closes or
// opens a watch. It runs on the UI loop, after the reset's place in the
// event order, so the new watch's first event always lands on a clean slate.
func (l *remoteChatLink) postWatchReset(gen int) {
	l.app.submit(func() {
		if l.closed || gen != l.gen {
			return
		}
		l.resetProjection()
		l.resetRemoteChatCommands()
	})
}

func (l *remoteChatLink) resetRemoteChatCommands() {
	c := l.app.chatByID(l.chatID)
	if c == nil {
		return
	}
	st := &c.composer.commands
	st.pending, st.started, st.lastRequest, st.err, st.revision = false, time.Time{}, time.Time{}, "", 0
	st.inflight = false
}

// wakeWatch tells the connection loop that the desired watch changed. A
// pending wake already carries the newest value, so one is enough.
func (l *remoteChatLink) wakeWatch() {
	if l == nil || l.watchWake == nil {
		return
	}
	select {
	case l.watchWake <- struct{}{}:
	default:
	}
}

// desiredChat is the chat the connection should watch, safe from any
// goroutine.
func (l *remoteChatLink) desiredChat() string {
	if p := l.desired.Load(); p != nil {
		return *p
	}
	return ""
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
	l.hostChats = nil
	l.storeClient(nil)
	l.subs = nil
	l.frameMu.Lock()
	l.frameSubs = nil
	l.frameMu.Unlock()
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

// SubscribeFrames registers fn for the host's pushed screen frames. It is the
// host.FrameSource seam: an open terminal attachment subscribes before it asks
// for an attach, and the connection's reader goroutine calls fn with the
// event's name and raw payload, so the frames reach the terminal's queue
// without a trip through the UI loop. The returned stop is idempotent.
func (l *remoteChatLink) SubscribeFrames(fn func(name string, data []byte)) (stop func()) {
	if l == nil || fn == nil {
		return func() {}
	}
	l.frameMu.Lock()
	id := l.nextFrameSub
	l.nextFrameSub++
	if l.frameSubs == nil {
		l.frameSubs = make(map[int]func(name string, data []byte))
	}
	l.frameSubs[id] = fn
	l.frameMu.Unlock()
	return func() {
		l.frameMu.Lock()
		delete(l.frameSubs, id)
		l.frameMu.Unlock()
	}
}

// deliverFrames hands one pushed screen frame to the open attachments. It runs
// on the connection's reader goroutine, before the event reaches the UI loop,
// because a frame is a delta of the one before and a queued wait would only
// add latency to the terminal.
func (l *remoteChatLink) deliverFrames(ev remote.Event) {
	if l == nil || (ev.Name != "shell.frame" && ev.Name != "terminal.frame") {
		return
	}
	l.frameMu.Lock()
	subs := make([]func(name string, data []byte), 0, len(l.frameSubs))
	for _, fn := range l.frameSubs {
		subs = append(subs, fn)
	}
	l.frameMu.Unlock()
	for _, fn := range subs {
		fn(ev.Name, ev.Data)
	}
}

// ChatID is the chat this link currently watches; empty when the host has no
// active chat.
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

// Caps is the host interface contract the peer announced in hello. A host
// that predates the field reports version zero, which every panel reads as
// "older than this build requires".
func (l *remoteChatLink) Caps() host.Caps {
	if l == nil {
		return host.Caps{}
	}
	return host.Caps{Version: int(l.hostAPI.Load()), Domains: l.hostDomains.Load()}
}

// HelloSeen reports that the current connection's hello event arrived,
// separating "no contract yet" from an old host's omitted host_api.
func (l *remoteChatLink) HelloSeen() bool {
	return l != nil && l.hostHello.Load()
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
	client := l.storedClient()
	if client == nil {
		return errRemoteChatOffline
	}
	return client.Call(ctx, method, params, result)
}

// SupportsChatBlobImages reports that the connected host advertised blob_id
// attachments on chat.send. Unknown or older hosts keep the inline path.
func (l *remoteChatLink) SupportsChatBlobImages() bool {
	return l != nil && l.chatBlobImages.Load()
}

// SupportsChatAttachments reports that the host accepts generic file blob
// references through chat.send's attachments field.
func (l *remoteChatLink) SupportsChatAttachments() bool {
	return l != nil && l.chatAttachments.Load()
}

// PutBlob uploads one content-addressed attachment over this live connection.
func (l *remoteChatLink) PutBlob(ctx context.Context, id string, data []byte) error {
	if l == nil {
		return errRemoteChatOffline
	}
	client := l.storedClient()
	if client == nil {
		return errRemoteChatOffline
	}
	return hostcore.PutBlobChunks(ctx, client, id, data)
}

// remoteChatClientConfig is the dial config for the live chat link. It is the
// whole single-connection pairing config plus this link's longer request
// budget; the fallback path dials it as it is.
func remoteChatClientConfig(record remoteHostRecord, dialTimeout time.Duration) (remote.ClientConfig, error) {
	cfg, err := remoteDialConfig(record, dialTimeout)
	if err != nil {
		return cfg, err
	}
	cfg.RequestTimeout = remoteChatRequestTimeout
	return cfg, nil
}

// openClient opens this link's logical connection. When the host has a sync
// worker, the link opens a second logical connection on that worker's one
// transport — even before the worker's first handshake finishes, because the
// worker publishes the transport before it dials. The two connections of one
// host then cost one relay slot (and, direct, one QUIC connection), while each
// keeps its own handshake, request budget (120s here, 10s for sync) and event
// channel. Only a host with no worker at all gets a connection of its own.
func (l *remoteChatLink) openClient(ctx context.Context, cfg remote.ClientConfig) (core.PairedClient, error) {
	if l.mgr == nil {
		return remote.Dial(ctx, cfg)
	}
	if transport, ok, err := l.mgr.hostTransport(ctx, l.record.HostID); ok {
		if err != nil {
			return nil, err
		}
		return transport.OpenClient(ctx, cfg)
	}
	return l.mgr.Config().Dial(ctx, cfg)
}

// run is the host link's connection loop: dial with backoff, then keep the
// connection while the active chat changes. A reconnect opens whatever chat
// is wanted at that moment, so the watch follows the person without a second
// dial. A successful connection resets the ladder, exactly like the sync
// worker.
func (l *remoteChatLink) run(ctx context.Context) {
	cfg := l.mgr.Config()
	backoff := cfg.InitialBackoff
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
		clientCfg, err := remoteChatClientConfig(l.record, cfg.DialTimeout)
		if err != nil {
			failed = true
			l.postState(remoteChatOffline, err.Error())
			if !l.wait(ctx, backoff) {
				return
			}
			backoff = nextRemoteHostBackoff(backoff, cfg.MaxBackoff)
			continue
		}
		client, err := l.openClient(ctx, clientCfg)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			failed = true
			l.postState(remoteChatOffline, err.Error())
			if !l.wait(ctx, backoff) {
				return
			}
			backoff = nextRemoteHostBackoff(backoff, cfg.MaxBackoff)
			continue
		}
		backoff = cfg.InitialBackoff
		failed = false
		gen++
		l.postOpen(client, gen)
		// The chat.open resume parameters need the hello's sync_epoch. It is
		// the first frame the host sends, so a fresh open normally has it; the
		// wait only happens when there is a cached version worth resuming and
		// a host that never sends hello still gets a plain full-snapshot open.
		if desired := l.desiredChat(); desired != "" && l.resumeHaveVersion(desired) != 0 {
			l.awaitHello(ctx, client)
		}
		opened := ""
		if err := l.syncWatch(ctx, client, gen, &opened); err != nil {
			_ = client.Close()
			if ctx.Err() != nil {
				return
			}
			failed = true
			l.postState(remoteChatOffline, err.Error())
			if !l.wait(ctx, backoff) {
				return
			}
			backoff = nextRemoteHostBackoff(backoff, cfg.MaxBackoff)
			continue
		}
		cause := l.serve(ctx, client, gen, &opened)
		l.swapClientIf(client, nil)
		if ctx.Err() != nil {
			// The link is closing: tell the host this chat is no longer
			// watched before dropping the connection.
			l.closeWatch(client, &opened)
			_ = client.Close()
			return
		}
		// The connection ended. Name the transport error when there is one;
		// a clean close carries no error and the UI falls back to the sync
		// worker's last error.
		_ = client.Close()
		failed = true
		l.postState(remoteChatOffline, cause)
		if !l.wait(ctx, backoff) {
			return
		}
		backoff = nextRemoteHostBackoff(backoff, cfg.MaxBackoff)
	}
}

// serve forwards pushed events to the UI loop and applies watch changes on
// the open connection. Events are queued with their connection generation so
// a late event from a replaced connection cannot touch the projection. The
// returned string is the transport cause for a failed connection, empty for
// an intentional close or a link that is shutting down.
func (l *remoteChatLink) serve(ctx context.Context, client core.PairedClient, gen int, opened *string) string {
	events := client.Events()
	for {
		select {
		case <-ctx.Done():
			return ""
		case <-client.Done():
			if err := client.Err(); err != nil {
				return err.Error()
			}
			return ""
		case <-l.watchWake:
			if err := l.syncWatch(ctx, client, gen, opened); err != nil {
				if ctx.Err() != nil {
					return ""
				}
				return err.Error()
			}
		case ev, ok := <-events:
			if !ok {
				if err := client.Err(); err != nil {
					return err.Error()
				}
				return ""
			}
			// Screen frames feed the terminal attachments directly, in
			// arrival order; the UI loop still sees every event.
			l.deliverFrames(ev)
			l.app.submit(func() { l.handleEvent(gen, ev) })
		}
	}
}

// syncWatch makes the open connection watch the latest desired chat: it
// sends chat.close for the previous watch when there was one, then chat.open
// for the newest target. It never dials. The loop re-reads the target after
// every call, so a switch made while a call is in flight lands on the same
// connection in order.
//
// chat.open carries the last projection version this app applied for the
// chat, plus the host process epoch. The host may answer with a delta built
// from that version; the ack this link sends after applying tells the host
// when a delta went missing.
func isRemoteUnknownChatError(err error) bool {
	var protocolErr *remote.ProtocolError
	return errors.As(err, &protocolErr) && protocolErr.Code == "unknown_chat"
}

func (l *remoteChatLink) syncWatch(ctx context.Context, client core.PairedClient, gen int, opened *string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		desired := l.desiredChat()
		if desired == *opened {
			return nil
		}
		if *opened != "" {
			closeCtx, cancel := context.WithTimeout(ctx, time.Second)
			err := client.Call(closeCtx, "chat.close", map[string]any{"chat_id": *opened}, nil)
			cancel()
			if err != nil && !isRemoteUnknownChatError(err) {
				return err
			}
			*opened = ""
			// The host may have been pushing until this call; those rows
			// stop being a live claim now.
			l.postWatchReset(gen)
			continue
		}
		if desired == "" {
			return nil
		}
		params := map[string]any{"chat_id": desired}
		if version := l.resumeHaveVersion(desired); version != 0 {
			params["have_version"] = version
		}
		if hello, ok := client.Hello(); ok && hello.SyncEpoch != "" {
			params["sync_epoch"] = hello.SyncEpoch
		}
		openCtx, cancel := context.WithTimeout(ctx, remoteChatOpenTimeout)
		err := client.Call(openCtx, "chat.open", params, nil)
		cancel()
		if err != nil {
			// A chat missing on the host (e.g. a newly created local draft or
			// a chat deleted on the host) is not a transport failure: keep the
			// host link online instead of tearing down the connection in a
			// reconnect loop.
			if isRemoteUnknownChatError(err) {
				if l.desiredChat() != desired {
					continue
				}
				return nil
			}
			return err
		}
		*opened = desired
		// A chat's version numbering is its own; the new watch starts a
		// fresh projection before its first pushed event lands.
		l.postWatchReset(gen)
	}
}

// awaitHello waits for the host's hello event, which carries the process
// epoch chat.open echoes. The wait is bounded: a missing hello means the
// connection is already broken, and the caller still opens without resume.
func (l *remoteChatLink) awaitHello(ctx context.Context, client core.PairedClient) {
	if client == nil {
		return
	}
	deadline := time.Now().Add(time.Second)
	for {
		if _, ok := client.Hello(); ok {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-client.Done():
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// resumeHaveVersion is the version chat.open may resume from. A cold start
// holds the cached version but not the rows it names; resuming from it makes
// the host answer with a delta that lands on an empty thread.
func (l *remoteChatLink) resumeHaveVersion(chatID string) uint64 {
	if !l.chatRowsLoaded(chatID) {
		return 0
	}
	return l.resumeVersion(chatID)
}

// noteChatRows records whether this app already holds a chat's projection
// rows in memory. It runs on the UI loop; the connection loop reads it.
func (l *remoteChatLink) noteChatRows(chatID string, loaded bool) {
	if l == nil || chatID == "" {
		return
	}
	l.loadedMu.Lock()
	if l.loadedRows == nil {
		l.loadedRows = make(map[string]bool)
	}
	l.loadedRows[chatID] = loaded
	l.loadedMu.Unlock()
}

func (l *remoteChatLink) chatRowsLoaded(chatID string) bool {
	if l == nil || chatID == "" {
		return false
	}
	l.loadedMu.Lock()
	defer l.loadedMu.Unlock()
	return l.loadedRows[chatID]
}

// hydrateChatRows loads a chat's cached projection rows into the thread
// before a projection merges into it. A restart has the cache but not the
// rows in memory, and the host only serves a 200-row window: merging that
// window (or a delta built on it) onto an empty thread, then persisting the
// result, would drop everything the window no longer names.
func (a *App) hydrateChatRows(c *chatState) {
	if c == nil || a.projection == nil || a.chatHasProjectionRows(c.meta.ID) {
		return
	}
	items, err := a.projection.LoadChatItems(c.meta.ID)
	if err != nil || len(items) == 0 {
		return
	}
	origin := a.chatFileOriginFor(c)
	for i := range items {
		items[i].FileOrigin = origin
	}
	c.items = mergeHistoryRows(items, c.items)
	c.touchItems()
	a.mirrorActive(c)
}

// chatHasProjectionRows reports whether a conversation's rows came from a
// projection. Local runs and notices do not count: no version describes them.
func (a *App) chatHasProjectionRows(chatID string) bool {
	c := a.chatByID(chatID)
	if c == nil {
		return false
	}
	for _, item := range c.items {
		if strings.HasPrefix(item.ID, remoteRowPrefix) || strings.HasPrefix(item.ID, docRowPrefix) || strings.HasPrefix(item.ID, historyRowPrefix) {
			return true
		}
	}
	return false
}

// resumeVersion is the projection version this app applied for chatID,
// preferring the in-memory cursor over the projection cache. It is read from
// the connection loop while the UI loop applies events.
func (l *remoteChatLink) resumeVersion(chatID string) uint64 {
	if l == nil || chatID == "" {
		return 0
	}
	l.appliedMu.Lock()
	version := l.appliedVersions[chatID]
	l.appliedMu.Unlock()
	if version != 0 || l.app == nil || l.app.projection == nil {
		return version
	}
	return l.app.projection.ChatVersion(chatID)
}

// recordAppliedVersion sets the in-memory resume cursor. A newer connection
// can legitimately number from a smaller version (a restarted host), so the
// last applied projection wins rather than the largest number seen. The
// projection cache's copy is written with the rows it belongs to.
func (l *remoteChatLink) recordAppliedVersion(chatID string, version uint64) {
	if l == nil || chatID == "" || version == 0 {
		return
	}
	l.appliedMu.Lock()
	if l.appliedVersions == nil {
		l.appliedVersions = make(map[string]uint64)
	}
	l.appliedVersions[chatID] = version
	l.appliedMu.Unlock()
}

// acknowledgeChat tells the host which projection this app holds. It is a
// best-effort background call: a lost ack only means the next chat.open
// resumes from the older persisted version, which still answers correctly.
func (l *remoteChatLink) acknowledgeChat(chatID string, version uint64) {
	if l == nil || l.closed || chatID == "" || l.state != remoteChatOnline || l.ackUnsupported.Load() {
		return
	}
	client := l.storedClient()
	if client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteChatOpenTimeout)
		defer cancel()
		err := client.Call(ctx, "chat.ack", map[string]any{
			"chat_id": chatID,
			"version": version,
		}, nil)
		var protocolErr *remote.ProtocolError
		if errors.As(err, &protocolErr) && protocolErr.Code == "bad_request" &&
			strings.Contains(protocolErr.Message, "unknown method") {
			// A host that predates chat.ack keeps the old resume rules; the
			// next connection may be an upgraded host, so the flag resets
			// with it.
			l.ackUnsupported.Store(true)
		}
	}()
}

// closeWatch tells the host this connection no longer watches a chat. It is
// best-effort: the connection is going away, and the host drops the watch
// with it.
func (l *remoteChatLink) closeWatch(client core.PairedClient, opened *string) {
	if client == nil || opened == nil || *opened == "" {
		return
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	_ = client.Call(closeCtx, "chat.close", map[string]any{"chat_id": *opened}, nil)
	cancel()
	*opened = ""
}

// postOpen installs a fresh connection on the UI loop. The version guard
// restarts with the connection: a restarted host numbers its projection
// from its own document, not from what this desktop last saw. The old
// snapshot is dropped too: until the new connection pushes a projection, the
// runs it names may have died with the host.
func (l *remoteChatLink) postOpen(client core.PairedClient, gen int) {
	l.app.submit(func() {
		if l.closed || gen < l.gen {
			return
		}
		l.gen = gen
		l.state = remoteChatOnline
		l.restartUnsupported = false
		l.chatBlobImages.Store(false)
		l.chatAttachments.Store(false)
		l.ackUnsupported.Store(false)
		l.lastErr = ""
		l.projectedChatID = ""
		l.version = 0
		l.hasVersion = false
		l.snapshot = remote.ChatSnapshot{}
		l.storeClient(client)
		if l.record.Local && l.app.settingsOpen {
			l.app.refreshLocalMobile()
		}
		// A chip choice made while the host was offline waits for this
		// connection. Retry it now, before the next reconcile tick.
		l.app.flushRemoteChatPermissionModes()
		l.app.flushOutboxHost(l.record.HostID)
		// Offline writes queued against this host (offline archive/
		// rename presentations, doc-delete tombstones) replay on the
		// new connection. postOpen is the once-per-connection hook, so
		// it does not re-fire per message; the pendingBusy guard inside
		// flushPendingHostWrites makes the flushOutboxHost trigger
		// above (which funnels through the same point) harmless.
		l.app.flushPendingHostWrites(l.record.HostID, l)
		// If this app's document store is the local-host proxy, the
		// lists read at startup failed while this link was offline;
		// re-read them now that the local host answers (no-op for
		// every other host and for non-proxy stores).
		l.app.loadLocalHostDocsOnOpen(l.record.HostID)
	})
}

// projected reports that the current connection has delivered a projection
// for the chat this link now watches. Before that — or while a switch is on
// the wire — the snapshot and the chat's live rows belong to another chat or
// an older connection and are not claims about the host's runs.
func (l *remoteChatLink) projected() bool {
	return l != nil && l.hasVersion && l.chatID != "" && l.projectedChatID == l.chatID
}

// postState moves the link's visible state and its last error, unless it has
// closed meanwhile. An empty err keeps the previous error, so a connecting
// attempt can still say what failed last time; postOpen clears it.
func (l *remoteChatLink) postState(state remoteChatState, errText string) {
	l.app.submit(func() {
		if l.closed {
			return
		}
		if state != remoteChatOnline {
			// The host list describes the connection that delivered it.
			// Leaving online drops it, so a dead link cannot spin a row from
			// a running summary it saw before the drop.
			l.hostChats = nil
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
// The generation guard keeps an event from a replaced connection out of the
// chat projection, the host chat list and the fan-out; a chat event is routed
// by its ChatID and ignored unless this link is currently watching that chat,
// so a late event from the previous watch can never touch the active
// projection. The host chat list outlives chat switches within the
// connection: it names every chat on the host, not just the watched one.
func (l *remoteChatLink) handleEvent(gen int, ev remote.Event) {
	if l == nil || l.closed || gen != l.gen {
		return
	}
	if ev.Name == "hello" {
		var payload struct {
			HostAPI         int    `json:"host_api"`
			Domains         uint32 `json:"domains"`
			ChatBlobImages  *bool  `json:"chat_blob_images"`
			ChatAttachments *bool  `json:"chat_attachments"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err == nil {
			l.hostAPI.Store(int64(payload.HostAPI))
			l.hostDomains.Store(payload.Domains)
			l.chatBlobImages.Store(payload.ChatBlobImages != nil && *payload.ChatBlobImages)
			l.chatAttachments.Store(payload.ChatAttachments != nil && *payload.ChatAttachments)
			l.hostHello.Store(true)
		}
	}
	switch ev.Name {
	case "chat":
		var payload struct {
			ChatID           string            `json:"chat_id"`
			Version          uint64            `json:"version"`
			Items            []remote.ChatItem `json:"items"`
			Truncated        bool              `json:"truncated"`
			ObservedRepo     string            `json:"observed_repo"`
			ObservedWorktree string            `json:"observed_worktree"`
			ObservedRev      uint64            `json:"observed_rev"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return
		}
		l.applyObserved(payload.ChatID, payload.ObservedRepo, payload.ObservedWorktree, payload.ObservedRev)
		l.applyChatData(payload.ChatID, payload.Version, payload.Items, payload.Truncated)
	case "chat.delta":
		var payload struct {
			ChatID           string            `json:"chat_id"`
			BaseVersion      uint64            `json:"base_version"`
			Version          uint64            `json:"version"`
			Upsert           []remote.ChatItem `json:"upsert"`
			Remove           []string          `json:"remove"`
			Reset            bool              `json:"reset"`
			ObservedRepo     string            `json:"observed_repo"`
			ObservedWorktree string            `json:"observed_worktree"`
			ObservedRev      uint64            `json:"observed_rev"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return
		}
		l.applyObserved(payload.ChatID, payload.ObservedRepo, payload.ObservedWorktree, payload.ObservedRev)
		l.applyChatDeltaData(payload.ChatID, payload.BaseVersion, payload.Version, payload.Upsert, payload.Remove, payload.Reset)
	case "chats":
		var payload struct {
			Chats []remote.ChatSummary `json:"chats"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return
		}
		l.applyHostChats(payload.Chats)
	case "projects":
		var payload struct {
			Projects []remote.ProjectSummary `json:"projects"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return
		}
		l.app.ingestHostProjects(l.record.HostID, payload.Projects)
	case "docs.changed":
		// The local host broadcasts this when a document in its library
		// changed (peer sync, bound-host execution, or a write from
		// another surface). Route it through the same refresh the
		// local document hook uses: a chat doc refreshes its open
		// projection, the workspace doc refreshes both lists. The
		// legacy chat/chat.delta snapshots keep flowing beside it.
		var payload struct {
			DocID      string `json:"doc_id"`
			DocumentID string `json:"document_id"`
			ID         string `json:"id"`
			Doc        string `json:"doc"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return
		}
		docID := payload.DocID
		if docID == "" {
			docID = payload.DocumentID
		}
		if docID == "" {
			docID = payload.ID
		}
		if docID == "" {
			docID = payload.Doc
		}
		// A change that arrived from elsewhere can move host bindings
		// the proxy cached for its synchronous draw-path accessors;
		// drop them so the next accessor re-reads through the link.
		if store, ok := l.app.localDocs.(*localHostDocStore); ok {
			store.InvalidateBindingCaches()
		}
		l.app.onLocalDocumentChanged(docID)
	case "chat.settings":
		var payload struct {
			ChatID   string              `json:"chat_id"`
			Settings remote.ChatSettings `json:"settings"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return
		}
		applyRemoteChatSettings(l, payload.ChatID, payload.Settings)
	case "chat.commands":
		var payload struct {
			ChatID string `json:"chat_id"`
			remote.ChatCommandsResult
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return
		}
		applyRemoteChatCommands(l, payload.ChatID, payload.ChatCommandsResult, false)
	case "chat.btw":
		var payload remote.ChatBtwState
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return
		}
		applyRemoteChatBtw(l, payload)
	case "chat.agent_status":
		var payload remote.ChatAgentStatus
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return
		}
		applyRemoteChatAgentStatus(l, payload)
	}
	l.dispatchEvent(ev)
}

// applyRemoteChatSettings merges the host's live settings projection into the
// watched chat. The event carries the host sidecar's real acknowledgement
// state, so it is what settles a model or effort spinner after the
// chat.set_model / chat.set_effort response only said "pending". A late event
// for another watch, chat or host is ignored. It never persists or resends:
// writes still belong to the chip actions and the permission retry loop.
func applyRemoteChatSettings(l *remoteChatLink, chatID string, settings remote.ChatSettings) {
	if l == nil || chatID == "" || chatID != l.chatID {
		return
	}
	c := l.app.chatByID(chatID)
	// chatHostID resolves a row that carries no host id to the local host,
	// which is what a chat opened in this window reads as before its first
	// send materializes it on the host.
	if c == nil || l.app.chatHostID(c) != l.record.HostID {
		return
	}
	l.app.applyChatSettingsProjection(c, settings)
	l.app.mirrorActive(c)
}

// applyChatSettingsProjection copies the host's settings projection onto one
// remote chat. The engine line is read back too: the host owns the switch, so
// the chip shows the engine the host reports, never the last click. It also
// remembers the catalog under its host and engine, which is what a chat
// opened in this window shows until the host answers for that chat.
func (a *App) applyChatSettingsProjection(c *chatState, settings remote.ChatSettings) {
	oldEngine := chatEngineID(c.meta)
	if settings.Engine != "" {
		engine := chatEngineID(Chat{Engine: settings.Engine})
		c.meta.Engine = storedChatEngine(engine)
		if c.enginePending && c.engineTarget == string(engine) {
			c.enginePending, c.engineError = false, ""
		}
	}
	c.modelsLoaded = settings.ModelsLoaded
	c.remoteEfforts = c.remoteEfforts[:0]
	for _, choice := range settings.Efforts {
		c.remoteEfforts = append(c.remoteEfforts, choice.Value)
	}
	models := make([]claude.ModelInfo, 0, len(settings.Models))
	for _, choice := range settings.Models {
		if choice.Value == "" {
			continue
		}
		name := choice.Name
		if name == "" {
			name = choice.Value
		}
		models = append(models, claude.ModelInfo{Value: choice.Value, DisplayName: name})
	}
	// Keep the keyboard highlight on the same model as rows move.
	if s := &c.composer; s.modelOpen {
		offset := 0
		if c.hasDefaultModelRow() {
			offset = 1
		}
		old, next := s.modelCursor-offset, 0
		if oldEngine == chatEngineID(c.meta) && old >= 0 && old < len(c.models) {
			for i, m := range models {
				if m.Value == c.models[old].Value {
					next = i + offset
					break
				}
			}
		}
		if next != s.modelCursor {
			s.modelCursor, s.modelReveal = next, true
		}
	}
	c.models = models
	applySettingsModel(c, settings)
	a.rememberEngineCatalog(c, settings)
	c.effortPending, c.effortError = settings.EffortPending, settings.EffortError
	if c.modePending && c.modeTarget == settings.Mode && settings.ModeError == "" {
		c.modeAck = settings.Mode
		c.modePending = false
	}
	if settings.ModeError != "" {
		c.modeError = settings.ModeError
	}
}

// applySettingsModel copies the host's model report onto one chat. The
// effective model is what the engine runs, so it wins even while a switch is
// pending and even when the selection is "default": the chip names the model
// the next turn uses instead of a word that hides it. A host that reports no
// effective model keeps the old rule, where only a settled switch counts.
func applySettingsModel(c *chatState, settings remote.ChatSettings) {
	c.modelPending, c.modelError = settings.ModelPending, settings.ModelError
	switch {
	case settings.EffectiveModel != "":
		c.currentModel = settings.EffectiveModel
	case settings.ModelError == "" && !settings.ModelPending:
		c.currentModel = settings.Model
	}
}

// engineCatalog is what one host last reported about one engine's models.
// It is a memory, not a claim: the host's answer for the chat itself always
// replaces it.
type engineCatalog struct {
	models       []claude.ModelInfo
	efforts      []string
	defaultModel string
	defaultName  string
}

// rememberEngineCatalog keeps the catalog a host reported for a chat's engine,
// keyed by host and engine. A chat opened in this window has no host row yet,
// so the host cannot answer for it, and this is what the composer shows there
// instead of "Default".
func (a *App) rememberEngineCatalog(c *chatState, settings remote.ChatSettings) {
	if a == nil || c == nil || !settings.ModelsLoaded || settings.DefaultModel == "" {
		return
	}
	entry := engineCatalog{defaultModel: settings.DefaultModel}
	for _, choice := range settings.Models {
		if choice.Value == "" {
			continue
		}
		name := choice.Name
		if name == "" {
			name = choice.Value
		}
		entry.models = append(entry.models, claude.ModelInfo{Value: choice.Value, DisplayName: name})
		if choice.Value == settings.DefaultModel {
			entry.defaultName = name
		}
	}
	if entry.defaultName == "" {
		entry.defaultName = settings.DefaultModel
	}
	for _, choice := range settings.Efforts {
		entry.efforts = append(entry.efforts, choice.Value)
	}
	if a.engineCatalogs == nil {
		a.engineCatalogs = map[string]engineCatalog{}
	}
	a.engineCatalogs[a.engineCatalogKey(c)] = entry
	// A chat opened before this report -- a brand-new one the host has no row
	// for -- is still waiting for exactly this.
	if active := a.active(); active != nil && len(active.items) == 0 {
		a.adoptEngineCatalog(active)
	}
}

func (a *App) engineCatalogKey(c *chatState) string {
	if a == nil || c == nil {
		return ""
	}
	return a.chatHostID(c) + "|" + string(chatEngineID(c.meta))
}

// adoptEngineCatalog is what lets a brand-new chat name the model it runs
// before its first message: the host has no row for this chat yet, so it has
// said nothing, and the last catalog it reported for the same engine stands
// in. The host's own answer replaces it the moment one arrives.
func (a *App) adoptEngineCatalog(c *chatState) {
	if a == nil || c == nil || c.modelsLoaded || !a.chatIsRemote(c) {
		return
	}
	entry, ok := a.engineCatalogs[a.engineCatalogKey(c)]
	if !ok || len(entry.models) == 0 {
		return
	}
	c.models = append([]claude.ModelInfo(nil), entry.models...)
	c.modelsLoaded = true
	c.remoteEfforts = append([]string(nil), entry.efforts...)
	if c.currentModel == "" {
		c.currentModel = entry.defaultModel
	}
}

// The host publishes the updated catalog via chat.settings, independently
// of slash command discovery and any turn currently streaming.
func (a *App) refreshChatModels(c *chatState, retry bool) {
	engine := chatEngineID(c.meta)
	l, why := a.liveChatLink(c)
	if l == nil {
		c.modelError = why
		return
	}
	chatID, gen, linkGen := c.meta.ID, c.generation, l.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), composerCommandsTimeout)
		defer cancel()
		err := l.Call(ctx, "chat.refresh_models", map[string]string{"chat_id": chatID}, nil)
		if err == nil {
			return
		}
		a.submit(func() {
			if c.meta.ID != chatID || c.generation != gen || l.gen != linkGen || chatEngineID(c.meta) != engine {
				return
			}
			if remoteChatMethodUnavailable(err) || isRemoteUnknownChatError(err) {
				if !c.modelsLoaded && (retry || a.composerModelsFailure(c) == "") {
					a.retryRemoteChatCommands(c)
				}
				return
			}
			c.modelError = err.Error()
		})
	}()
}

func (a *App) requestRemoteChatCommands(c *chatState, l *remoteChatLink, refresh bool) {
	st := a.chatCommands(c)
	st.attempt++
	attempt := st.attempt
	chatID, gen, linkGen := c.meta.ID, c.generation, l.gen
	projectID := c.meta.ProjectID
	engineName := string(chatEngineID(c.meta))
	now := time.Now()
	st.pending, st.err, st.started, st.lastRequest = true, "", now, now
	st.inflight = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), composerCommandsTimeout)
		defer cancel()
		var result remote.ChatCommandsResult
		err := l.Call(ctx, "chat.commands", map[string]any{
			"chat_id":    chatID,
			"project_id": projectID,
			"engine":     engineName,
			"refresh":    refresh,
		}, &result)
		a.submit(func() {
			if st.attempt != attempt {
				return
			}
			st.inflight = false
			if c.meta.ID != chatID || c.generation != gen {
				return
			}
			if l.gen != linkGen || l.State() != remoteChatOnline {
				st.pending = false
				return
			}
			if err != nil {
				st.pending = false
				st.err = remoteChatCommandsError(err)
				a.mirrorActive(c)
				return
			}
			applyRemoteChatCommands(l, chatID, result, true)
		})
	}()
}

func (a *App) retryRemoteChatCommands(chat *chatState) {
	if chat == nil {
		return
	}
	st := a.chatCommands(chat)
	if st.inflight {
		return
	}
	if st.generation < 0 {
		st.pending, st.err = false, "正在切换项目会话"
		return
	}
	l, why := remoteChatSession{app: a, chat: chat}.link()
	if l == nil {
		st.pending, st.err = false, why
		return
	}
	if l.HelloSeen() && l.Caps().Version < host.HostChatCommandsAPIVersion {
		st.pending, st.err = false, remoteCommandsUnsupported
		return
	}
	st.started = time.Time{}
	st.lastRequest = time.Time{}
	a.requestRemoteChatCommands(chat, l, true)
}

func remoteChatCommandsError(err error) string {
	var protocol *remote.ProtocolError
	if errors.As(err, &protocol) {
		if protocol.Code == "unsupported" ||
			(protocol.Code == "bad_request" && strings.Contains(protocol.Message, "unknown method")) {
			return remoteCommandsUnsupported
		}
	}
	return err.Error()
}

func applyRemoteChatCommands(l *remoteChatLink, chatID string, result remote.ChatCommandsResult, settle bool) {
	if l == nil || chatID == "" || chatID != l.chatID {
		return
	}
	c := l.app.chatByID(chatID)
	if c == nil || !l.app.chatIsRemote(c) ||
		l.app.chatHostID(c) != l.record.HostID {
		return
	}
	st := l.app.chatCommands(c)
	if settle {
		st.pending = false
	}
	if result.Revision < st.revision {
		return
	}
	st.revision = result.Revision
	commands := make([]claude.SlashCommand, 0, len(result.Commands))
	for _, command := range result.Commands {
		commands = append(commands, claude.SlashCommand{
			Name:         command.Name,
			Description:  command.Description,
			ArgumentHint: command.ArgumentHint,
			Aliases:      append([]string(nil), command.Aliases...),
			Builtin:      command.Builtin,
		})
	}
	commands = filterSupportedSlashCommands(commands)
	st.cache = commands
	if result.Loaded || result.Error != "" {
		st.pending = false
	}
	st.err = result.Error
	c.commandsLoaded = result.Loaded
	if result.Loaded {
		c.commands = commands
		if l.app.projection != nil {
			l.app.projection.SaveCachedCommands(l.record.HostID, c.meta.ProjectID, string(chatEngineID(c.meta)), commands)
		}
	}
	l.app.mirrorActive(c)
}

// applyHostChats installs the host chat list the frame names. Every clear of
// the list is a claim too: an empty frame or one that omits a chat means the
// host reports no running turn there, so replacing the map is the whole
// update.
func (l *remoteChatLink) applyHostChats(chats []remote.ChatSummary) {
	if l == nil {
		return
	}
	l.app.ingestHostChats(l.record.HostID, chats)
	live := l.hostChats != nil && l.State() == remoteChatOnline
	next := make(map[string]remote.ChatSummary, len(chats))
	for _, chat := range chats {
		if chat.ID == "" {
			continue
		}
		if l.readInFlight[chat.ID] > 0 {
			chat.Unread = false
		}
		next[chat.ID] = chat
		if live {
			l.notifyHostChatAttention(l.hostChats[chat.ID], chat)
		}
	}
	l.hostChats = next
	if l.chatID != "" && l.projectedChatID != l.chatID {
		if _, ok := next[l.chatID]; ok {
			l.wakeWatch()
		}
	}
}

func (a *App) remoteChatUnread(c *chatState) bool {
	if !a.chatIsRemote(c) || chatArchived(c) {
		return false
	}
	l := a.remoteChatLinkForHost(c.meta.HostID)
	if l == nil || l.state != remoteChatOnline {
		return false
	}
	summary, ok := l.hostChats[c.meta.ID]
	return ok && summary.Unread
}

// remoteChatHibernated reports a chat with no engine process resident: it
// was reclaimed for being idle, exited, or never started on this host. The
// next turn starts it again. The row draws only its resting state quieter
// for it, so a chat that still has something to say stays loud. A host that
// predates the field never says so, and an offline link says nothing at all.
func (a *App) remoteChatHibernated(c *chatState) bool {
	if c == nil || chatArchived(c) {
		return false
	}
	l := a.remoteChatLinkForHost(c.meta.HostID)
	if l == nil || l.state != remoteChatOnline {
		return false
	}
	return l.hostChats[c.meta.ID].Hibernated
}

func (a *App) markRemoteChatRead(c *chatState) {
	if !a.chatIsRemote(c) {
		return
	}
	l := a.remoteChatLinkForHost(c.meta.HostID)
	if l == nil || l.state != remoteChatOnline {
		return
	}
	summary, ok := l.hostChats[c.meta.ID]
	if !ok || !summary.Unread {
		return
	}
	chatID := c.meta.ID
	summary.Unread = false
	l.hostChats[chatID] = summary
	if l.readInFlight == nil {
		l.readInFlight = make(map[string]int)
	}
	l.readInFlight[chatID]++
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		_ = l.Call(ctx, "chat.mark_read", map[string]any{"chat_id": chatID}, nil)
		a.submit(func() {
			if n := l.readInFlight[chatID]; n > 1 {
				l.readInFlight[chatID] = n - 1
			} else {
				delete(l.readInFlight, chatID)
			}
		})
	}()
}

func (l *remoteChatLink) notifyHostChatAttention(previous, current remote.ChatSummary) {
	c := l.app.chatByID(current.ID)
	if c == nil || !l.app.chatIsRemote(c) || chatArchived(c) {
		return
	}
	reply := current.ReplyAttention
	newReply := reply != nil && reply.ItemID != "" && reply.Summary != "" &&
		(previous.ReplyAttention == nil || previous.ReplyAttention.ItemID != reply.ItemID)
	// Older hosts only signal replies explicitly marked ready for review.
	completed := current.CompletedTurnID != "" && current.CompletedTurnID != previous.CompletedTurnID
	if current.CompletedTurnID == "" {
		completed = newReply && reply.Kind == core.ChatReplyReview
	}
	silentReview := false
	if previous.ID != "" && completed {
		silentReview = l.app.cfg.MuteCompletionSound || l.app.playCompletionSound()
	}
	if newReply {
		if status := notificationAttentionStatus(reply.Kind); status != "" {
			note := l.app.attentionNotification(notificationTarget{Chat: current.ID, Project: current.ProjectID, Item: reply.ItemID}, "", status, reply.Summary)
			note.Silent = silentReview && reply.Kind == core.ChatReplyReview
			l.app.deliverNotification(nil, note)
		}
	}
	old := make(map[string]bool, len(previous.Prompts))
	for _, prompt := range previous.Prompts {
		old[prompt.ItemID] = true
	}
	for _, prompt := range current.Prompts {
		if !old[prompt.ItemID] {
			tool := prompt.Tool
			if prompt.Question {
				tool = "AskUserQuestion"
			}
			l.app.notifyPromptCard(c, ChatItem{ID: prompt.ItemID, Kind: ChatPermission, ToolName: tool, PermissionState: permissionPending})
		}
		delete(old, prompt.ItemID)
	}
	for itemID := range old {
		l.app.dismissNotificationPrompt(c, ChatItem{ID: itemID})
	}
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

// applyChatData merges one chat projection into the chat the event names.
// Items replace rows with the same document id in place and append new ones
// in payload order, the same rule the iPhone uses. An older version never
// overwrites a newer row. A complete snapshot drops the live rows it no
// longer names; a truncated one keeps persisted rows outside the window,
// while dropping ephemeral stream rows it no longer names. An event for a
// chat this link is not watching is ignored: a link never shows or applies
// another chat's projection.
// applyObserved stores the host-decided checkout this chat's agent most
// recently wrote in. It rides the same chat/chat.delta projections as the
// items, ahead of the version fence, so a delta carrying only an observed
// move still lands; a stale rev never overwrites a newer one.
func (l *remoteChatLink) applyObserved(chatID, repo, worktree string, rev uint64) {
	if l == nil || chatID == "" || chatID != l.chatID {
		return
	}
	if rev < l.snapshot.ObservedRev {
		return
	}
	l.snapshot.ObservedRepo, l.snapshot.ObservedWorktree, l.snapshot.ObservedRev = repo, worktree, rev
}

func (l *remoteChatLink) applyChatData(chatID string, version uint64, items []remote.ChatItem, truncated bool) {
	if l == nil || chatID == "" || chatID != l.chatID {
		return
	}
	if l.hasVersion && version <= l.version {
		return
	}
	live := l.hasVersion && l.State() == remoteChatOnline
	l.version, l.hasVersion = version, true
	l.projectedChatID = chatID
	l.snapshot = remote.ChatSnapshot{Version: version, Items: items, Truncated: truncated, ObservedRepo: l.snapshot.ObservedRepo, ObservedWorktree: l.snapshot.ObservedWorktree, ObservedRev: l.snapshot.ObservedRev}
	l.app.hydrateChatRows(l.app.chatByID(chatID))
	incoming := make(map[string]bool, len(items))
	for _, item := range items {
		incoming[item.ID] = true
	}
	if l.liveRows == nil {
		l.liveRows = make(map[string]map[string]bool)
	}
	rows := l.liveRows[chatID]

	c := l.app.chatByID(chatID)
	if c == nil {
		if !truncated {
			l.liveRows[chatID] = incoming
		} else if rows != nil {
			for key := range rows {
				if core.IsStreamReplyID(key) && !incoming[key] {
					delete(rows, key)
				}
			}
			for key := range incoming {
				rows[key] = true
			}
		}
		return
	}
	echoRows := l.app.reconcileOutboxEcho(chatID, items)
	kept := make([]ChatItem, 0, len(c.items))
	var retiredStreamAssistants []ChatItem
	for _, row := range c.items {
		key := liveRowKey(row)
		// A row this link never installed can still belong to the projection:
		// it may have come back from the cache after a restart, and a
		// complete snapshot that does not name it means it left the thread.
		// An ephemeral stream row lives only in the host's live turn tail,
		// so even a truncated snapshot that stops naming it retires it.
		if !incoming[key] && (isEphemeralStreamRow(row) || (!truncated && (rows[key] || chatProjectionRow(row)))) {
			if isEphemeralStreamRow(row) && row.Kind == ChatAssistant {
				retiredStreamAssistants = append(retiredStreamAssistants, row)
			}
			l.app.dismissNotificationPrompt(c, row)
			continue
		}
		kept = append(kept, row)
	}
	oldByKey := make(map[string]ChatItem, len(kept))
	firstIncoming := -1
	for i, row := range kept {
		key := liveRowKey(row)
		if incoming[key] && firstIncoming < 0 {
			firstIncoming = i
		}
		if key == "" {
			continue
		}
		if prev, exists := oldByKey[key]; exists {
			oldByKey[key] = mergeLiveRow(prev, row)
		} else {
			oldByKey[key] = row
		}
	}
	var prefix, suffix []ChatItem
	for i, row := range kept {
		key := liveRowKey(row)
		if incoming[key] {
			continue
		}
		if firstIncoming >= 0 {
			if i < firstIncoming {
				prefix = append(prefix, row)
			} else {
				suffix = append(suffix, row)
			}
			continue
		}
		if strings.HasPrefix(row.ID, docRowPrefix) || strings.HasPrefix(row.ID, remoteRowPrefix) {
			prefix = append(prefix, row)
		} else {
			suffix = append(suffix, row)
		}
	}
	out := make([]ChatItem, 0, len(prefix)+len(items)+len(suffix))
	out = append(out, prefix...)
	var newCommittedAssistants []ChatItem
	for _, item := range items {
		row := l.remoteRow(item)
		if old, ok := echoRows[item.ID]; ok {
			row.Images = old.Images
			row.Time = old.Time
		}
		if prev, ok := oldByKey[liveRowKey(row)]; ok {
			row = mergeLiveRow(prev, row)
		} else if row.Kind == ChatAssistant && row.DocID != "" {
			newCommittedAssistants = append(newCommittedAssistants, row)
		}
		out = append(out, row)
		if row.Kind == ChatPermission {
			if row.PermissionState != permissionPending {
				l.app.dismissNotificationPrompt(c, row)
			} else if live && !rows[liveRowKey(row)] {
				l.app.notifyPromptCard(c, row)
			}
		}
	}
	for _, oldRow := range retiredStreamAssistants {
		var matched string
		for _, newRow := range newCommittedAssistants {
			if oldRow.ReplyTo != "" && newRow.ReplyTo == oldRow.ReplyTo {
				matched = newRow.ID
				break
			}
		}
		if matched == "" && len(retiredStreamAssistants) == 1 && len(newCommittedAssistants) == 1 {
			matched = newCommittedAssistants[0].ID
		}
		if matched != "" {
			l.app.migrateUIBlockItem(chatID, oldRow.ID, matched)
		}
	}
	for _, row := range suffix {
		out = core.InsertTurnOrderedItem(out, row)
	}
	c.items = out
	if truncated {
		if rows == nil {
			rows = make(map[string]bool)
		}
		for key := range rows {
			if core.IsStreamReplyID(key) && !incoming[key] {
				delete(rows, key)
			}
		}
		for key := range incoming {
			rows[key] = true
		}
		l.liveRows[chatID] = rows
	} else {
		l.liveRows[chatID] = incoming
	}
	c.touchItems()
	l.noteChatRows(chatID, true)
	l.app.persistProjectionChat(chatID, version, c.items)
	l.recordAppliedVersion(chatID, version)
	l.acknowledgeChat(chatID, version)
	l.app.mirrorActive(c)
	if target := l.app.notifications.pending; target != nil && target.Chat == chatID && target.Item != "" {
		l.app.applyNotificationTarget()
	}
}

// applyChatDeltaData merges one incremental projection. A delta is only valid
// on top of the exact version it names: when the link holds a different one
// (an event was missed, or a reconnect resumed from an older cache), the
// delta is dropped and chat.ack reports the version the app actually holds,
// which makes the host answer with a full snapshot. A reset delta carries the
// whole window and replaces the thread instead.
func (l *remoteChatLink) applyChatDeltaData(chatID string, baseVersion, version uint64, upsert []remote.ChatItem, remove []string, reset bool) {
	if l == nil || chatID == "" || chatID != l.chatID {
		return
	}
	if l.hasVersion && version <= l.version {
		return
	}
	if reset {
		l.applyChatData(chatID, version, upsert, false)
		return
	}
	base := l.version
	if !l.hasVersion {
		base = l.resumeVersion(chatID)
	}
	l.app.hydrateChatRows(l.app.chatByID(chatID))
	if l.app.chatHasProjectionRows(chatID) {
		l.noteChatRows(chatID, true)
	}
	if baseVersion != base {
		// Do not merge a delta onto a projection it was not built for. The
		// ack is the repair request: the host sees a version behind its send
		// watermark and pushes the stored full projection.
		l.acknowledgeChat(chatID, base)
		return
	}
	if !l.hasVersion && !l.chatRowsLoaded(chatID) {
		// The rows this delta extends were never loaded (a restart before the
		// cache replay ran). Merging it would leave the delta as the whole
		// conversation, and persisting that would drop the rest for good.
		l.acknowledgeChat(chatID, 0)
		return
	}
	l.mergeChatDelta(chatID, version, upsert, remove)
}

// mergeChatDelta applies upserts and removals to the visible rows without
// assuming the delta carries the whole window, so it also works on a
// projection restored from the cache. Existing rows keep their place, new
// rows append in payload order, and removed rows leave the projection.
func (l *remoteChatLink) mergeChatDelta(chatID string, version uint64, upsert []remote.ChatItem, remove []string) {
	wasProjected := l.hasVersion
	if l.liveRows == nil {
		l.liveRows = make(map[string]map[string]bool)
	}
	removed := make(map[string]bool, len(remove))
	for _, id := range remove {
		removed[id] = true
	}
	previousRows := l.liveRows[chatID]
	rows := make(map[string]bool, len(previousRows)+len(upsert))
	for key := range previousRows {
		rows[key] = true
	}
	for id := range removed {
		delete(rows, id)
	}
	incomingRows := make([]ChatItem, 0, len(upsert))
	incomingIndex := make(map[string]int, len(upsert))
	wireIDs := make([]string, 0, len(upsert))
	for _, item := range upsert {
		if removed[item.ID] {
			continue
		}
		row := l.remoteRow(item)
		key := liveRowKey(row)
		if _, exists := incomingIndex[key]; exists {
			continue
		}
		incomingIndex[key] = len(incomingRows)
		incomingRows = append(incomingRows, row)
		wireIDs = append(wireIDs, item.ID)
		rows[key] = true
	}
	l.liveRows[chatID] = rows
	l.version, l.hasVersion, l.projectedChatID = version, true, chatID
	c := l.app.chatByID(chatID)
	base := l.snapshot.Items
	if !wasProjected && len(base) == 0 {
		// A reconnect can resume with a delta instead of a full snapshot.
		// Rebuild the status-relevant wire projection from the cached rows so
		// running-state and run detection still see the whole thread.
		base = resumeSnapshotBase(c)
	}
	l.snapshot = remote.ChatSnapshot{
		Version:          version,
		Items:            mergeChatDeltaItems(base, upsert, remove),
		Truncated:        l.snapshot.Truncated,
		ObservedRepo:     l.snapshot.ObservedRepo,
		ObservedWorktree: l.snapshot.ObservedWorktree,
		ObservedRev:      l.snapshot.ObservedRev,
	}

	if c == nil {
		l.recordAppliedVersion(chatID, version)
		return
	}
	live := wasProjected && l.State() == remoteChatOnline
	echoRows := l.app.reconcileOutboxEcho(chatID, upsert)
	applied := make(map[string]bool, len(incomingIndex))
	out := make([]ChatItem, 0, len(c.items)+len(incomingRows))
	for _, row := range c.items {
		key := liveRowKey(row)
		if key != "" && removed[key] {
			if row.Kind == ChatPermission {
				l.app.dismissNotificationPrompt(c, row)
			}
			continue
		}
		if key != "" {
			if idx, ok := incomingIndex[key]; ok && !applied[key] {
				merged := mergeLiveRow(row, incomingRows[idx])
				if old, ok := echoRows[wireIDs[idx]]; ok {
					merged.Images = old.Images
					merged.Time = old.Time
				}
				out = append(out, merged)
				applied[key] = true
				continue
			}
		}
		out = append(out, row)
	}
	for idx, row := range incomingRows {
		key := liveRowKey(row)
		if applied[key] || removed[key] {
			continue
		}
		applied[key] = true
		if old, ok := echoRows[wireIDs[idx]]; ok {
			row.Images = old.Images
			row.Time = old.Time
		}
		out = append(out, row)
	}
	for _, row := range incomingRows {
		if row.Kind != ChatPermission {
			continue
		}
		if row.PermissionState != permissionPending {
			l.app.dismissNotificationPrompt(c, row)
		} else if live && !previousRows[liveRowKey(row)] {
			l.app.notifyPromptCard(c, row)
		}
	}
	c.items = out
	c.touchItems()
	l.noteChatRows(chatID, true)
	l.app.persistProjectionChat(chatID, version, c.items)
	l.recordAppliedVersion(chatID, version)
	l.acknowledgeChat(chatID, version)
	l.app.mirrorActive(c)
	if target := l.app.notifications.pending; target != nil && target.Chat == chatID && target.Item != "" {
		l.app.applyNotificationTarget()
	}
}

// resumeSnapshotBase rebuilds the status-relevant wire projection behind a
// cached chat. It exists only so the first delta after a reconnect starts
// from the whole thread: the working indicator and run lookup read the wire
// snapshot, and a delta alone names just the rows that changed.
func resumeSnapshotBase(c *chatState) []remote.ChatItem {
	if c == nil || len(c.items) == 0 {
		return nil
	}
	items := make([]remote.ChatItem, 0, len(c.items))
	for _, row := range c.items {
		id := row.DocID
		if id == "" {
			id = strings.TrimPrefix(row.ID, remoteRowPrefix)
		}
		if id == "" {
			continue
		}
		items = append(items, remote.ChatItem{
			ID:          id,
			Kind:        string(row.Kind),
			RunID:       row.RunID,
			Files:       chatFileRefsToRemote(row.Files),
			ExecState:   row.ExecState,
			ExecAttempt: row.ExecAttempt,
			ExecError:   row.ExecError,
		})
	}
	return items
}

// mergeChatDeltaItems folds a delta into a wire projection: upserts replace
// by ID, new IDs append in payload order, and removals drop IDs. The visible
// rows merge independently; the projection is what running-state and run
// lookup read.
func mergeChatDeltaItems(prev, upsert []remote.ChatItem, remove []string) []remote.ChatItem {
	out := make([]remote.ChatItem, 0, len(prev)+len(upsert))
	index := make(map[string]int, len(prev)+len(upsert))
	for _, item := range prev {
		index[item.ID] = len(out)
		out = append(out, item)
	}
	for _, item := range upsert {
		if i, ok := index[item.ID]; ok {
			out[i] = item
			continue
		}
		index[item.ID] = len(out)
		out = append(out, item)
	}
	if len(remove) == 0 {
		return out
	}
	dropped := make(map[string]bool, len(remove))
	for _, id := range remove {
		dropped[id] = true
	}
	kept := out[:0]
	for _, item := range out {
		if !dropped[item.ID] {
			kept = append(kept, item)
		}
	}
	return kept
}

// remoteRow projects one wire item into a chat row. The wire id is the row's
// chat-document id when it is 16 hex; keeping it in DocID lets a document
// refresh prefer this live row over its older document copy.
func (l *remoteChatLink) remoteRow(item remote.ChatItem) ChatItem {
	row := ChatItem{
		ID:              item.ID,
		ReplyTo:         item.ReplyTo,
		Kind:            ChatKind(item.Kind),
		Text:            item.Text,
		RunID:           item.RunID,
		ToolName:        item.ToolName,
		ToolDetail:      item.ToolDetail,
		ToolSummary:     item.ToolSummary,
		ToolInput:       normalizeChatToolInput(item.ToolInput),
		Files:           chatFileRefsFromRemote(item.Files),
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
		IsErr:           item.IsErr,
	}
	if isLocalHexID(item.ID) {
		row.DocID = item.ID
		row.ID = remoteRowPrefix + item.ID
	}
	if row.Kind == ChatUser {
		for _, ref := range item.Images {
			row.Images = append(row.Images, ChatImage{
				Name: ref.Name, MediaType: ref.MediaType, Placeholder: true,
			})
		}
		for _, ref := range item.Attachments {
			row.Attachments = append(row.Attachments, ChatAttachment{
				BlobID: ref.BlobID, Name: ref.Name, MediaType: ref.MediaType,
				Size: ref.Size, Placeholder: true,
			})
		}
	}
	if len(row.Questions) > 0 {
		row.QuestionDraft = newChatQuestionDraft(row.Questions)
	}
	return row
}

// isEphemeralStreamRow reports an in-flight reply row the host streams under
// an engine id (as:…) before it has a document id. Such a row lives only in
// the host's live turn tail and never in document history, so any host
// snapshot — complete or truncated — that stops naming it means it has
// retired.
func isEphemeralStreamRow(row ChatItem) bool {
	return row.DocID == "" && core.IsStreamReplyID(row.ID)
}

// chatProjectionRow reports a row the host's chat projection owns, so a
// complete snapshot that stopped naming it really means it left the thread.
// A document row, a live row and a streamed reply are all projection rows; a
// run card, a notice, a typed-but-unsent message and a transcript replay are
// this app's own, and a snapshot says nothing about them.
func chatProjectionRow(row ChatItem) bool {
	// A document-layer row and an unsent message are this app's own reads and
	// writes; the host's projection says nothing about either.
	if strings.HasPrefix(row.ID, docRowPrefix) || strings.HasPrefix(row.DocID, outboxItemPrefix) {
		return false
	}
	if row.DocID != "" || strings.HasPrefix(row.ID, remoteRowPrefix) {
		return true
	}
	return isEphemeralStreamRow(row)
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
	if len(row.Attachments) == 0 {
		row.Attachments = old.Attachments
	}
	if row.ReplyTo == "" {
		row.ReplyTo = old.ReplyTo
	}
	if len(row.ToolInput) == 0 {
		row.ToolInput = old.ToolInput
	}
	if row.Kind == ChatTool && old.Kind == ChatTool {
		// Tool files describe the call, not the visible detail text. A live
		// projection truncates long commands (and the wire carries no Files),
		// so requiring equal ToolDetail used to drop the document's observed
		// files for every long Bash edit on the next refresh.
		if len(row.Files) == 0 || (len(old.Files) > 0 && hasObservedChatFiles(old.Files) && !hasObservedChatFiles(row.Files)) {
			row.Files = old.Files
		}
	} else if row.Text == old.Text && row.ToolDetail == old.ToolDetail {
		if len(row.Files) == 0 || (len(old.Files) > 0 && !hasObservedChatFiles(row.Files)) {
			row.Files = old.Files
		}
	}
	if row.FileOrigin.ChatID == "" && row.FileOrigin.Target.Root == "" && row.FileOrigin.Err == "" {
		row.FileOrigin = old.FileOrigin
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

func chatFileRefsFromRemote(files []remote.ChatFileRef) []ChatFileRef {
	if len(files) == 0 {
		return nil
	}
	out := make([]ChatFileRef, 0, len(files))
	for _, ref := range files {
		out = append(out, ChatFileRef{
			Path:           ref.Path,
			Dir:            ref.Dir,
			Line:           ref.Line,
			Tool:           ref.Tool,
			Counted:        ref.Counted,
			Added:          ref.Added,
			Deleted:        ref.Deleted,
			Patch:          ref.Patch,
			BeforeSnapshot: ref.BeforeSnapshot,
			AfterSnapshot:  ref.AfterSnapshot,
			BeforeText:     ref.BeforeText,
			AfterText:      ref.AfterText,
			Confidence:     ref.Confidence,
			Truncated:      ref.Truncated,
		})
	}
	return out
}

func chatFileRefsToRemote(files []ChatFileRef) []remote.ChatFileRef {
	if len(files) == 0 {
		return nil
	}
	out := make([]remote.ChatFileRef, 0, len(files))
	for _, ref := range files {
		if !ref.Tool || ref.Dir || (!ref.Counted && ref.Patch == "" && ref.BeforeSnapshot == "" && ref.AfterSnapshot == "") {
			continue
		}
		out = append(out, remote.ChatFileRef{
			Path:           ref.Path,
			Dir:            ref.Dir,
			Line:           ref.Line,
			Tool:           ref.Tool,
			Counted:        ref.Counted,
			Added:          ref.Added,
			Deleted:        ref.Deleted,
			Patch:          ref.Patch,
			BeforeSnapshot: ref.BeforeSnapshot,
			AfterSnapshot:  ref.AfterSnapshot,
			BeforeText:     ref.BeforeText,
			AfterText:      ref.AfterText,
			Confidence:     ref.Confidence,
			Truncated:      ref.Truncated,
		})
	}
	return out
}

func hasObservedChatFiles(refs []chatFileRef) bool {
	for _, ref := range refs {
		if ref.Tool && !ref.Dir && (ref.Counted || ref.Patch != "" || ref.BeforeSnapshot != "" || ref.AfterSnapshot != "") {
			return true
		}
	}
	return false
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
		return i18n.T("Host connected", "host 已连接")
	case remoteChatConnecting:
		return i18n.T("Connecting to host", "正在连接 host")
	default:
		return i18n.T("Host offline", "host 离线")
	}
}

// Tip is the tooltip behind Word. A real failure carries its error text; a
// connecting attempt may still name the failure that preceded it.
func (h remoteChatHealth) Tip() string {
	switch h.State {
	case remoteChatOnline:
		return i18n.T("Host connected", "host 已连接")
	case remoteChatConnecting:
		if h.Err != "" {
			return i18n.T("Connecting to host\nLast error: ", "正在连接 host\n上次错误：") + h.Err
		}
		return i18n.T("Connecting to host", "正在连接 host")
	default:
		if h.Err != "" {
			return i18n.T("Host offline: ", "host 离线：") + h.Err
		}
		return i18n.T("Host offline", "host 离线")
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
	if l := a.remoteChatLinkForHost(c.meta.HostID); l != nil {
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

// remoteChatWorking reports whether the chat is executing a turn on its host.
// Two sources feed it:
//
//   - the chat the link watches and has projected: one of the person's rows
//     running there is the signal. A queued or blob-bound row is waiting, not
//     running, so it is not busy yet.
//   - the host chat list: the host projects only the watched chat, so a
//     background chat has no snapshot. The list is also the only evidence for
//     a turn the host started from this client's own chat.send: the host
//     appended that row itself and only document-queued items carry a row
//     exec state.
//
// An offline or connecting link makes no claim about the host at all — its
// projection and its summaries are history, and the status surfaces say
// offline instead. A local chat is never working. The sidebar and the header
// both read this one signal, so they cannot disagree while a remote turn
// runs.
func (a *App) remoteChatWorking(c *chatState) bool {
	if !a.chatIsRemote(c) {
		return false
	}
	l := a.remoteChatLinkForHost(c.meta.HostID)
	if l == nil || l.state != remoteChatOnline {
		return false
	}
	if l.chatID == c.meta.ID && l.projected() {
		for _, item := range l.snapshot.Items {
			if item.ExecState == "running" {
				return true
			}
		}
	}
	summary, ok := l.hostChats[c.meta.ID]
	if !ok {
		return false
	}
	if summary.TurnRunning != nil {
		return *summary.TurnRunning
	}
	return summary.Status == "running"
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

// interruptRemoteChatTurn asks the host to interrupt the chat's current turn
// in the sidecar that owns it; the host keeps every worker it started, just
// like the local stop control. No run id is involved: only the host can stop
// its own chat turn, and its projection already says whether one is running.
func (a *App) interruptRemoteChatTurn(c *chatState) {
	link := a.remoteChatLink()
	if link == nil || link.ChatID() != c.meta.ID || link.State() != remoteChatOnline || !link.projected() {
		a.appendRemoteNotice(c, "host 未连接，无法中断运行", true)
		return
	}
	chatID := c.meta.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		if err := link.Call(ctx, "chat.interrupt", map[string]any{"chat_id": chatID}, nil); err != nil {
			a.submit(func() { a.appendRemoteNotice(c, "中断运行失败："+err.Error(), true) })
		}
	}()
}
