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

type remoteChatState string

const (
	remoteChatOffline    remoteChatState = "offline"
	remoteChatConnecting remoteChatState = "connecting"
	remoteChatOnline     remoteChatState = "online"
)

const remoteChatOpenTimeout = 5 * time.Second

const remoteChatRequestTimeout = 120 * time.Second

const remoteRowPrefix = "remote:"

var errRemoteChatOffline = errors.New("远端聊天未连接")

type remoteChatLink struct {
	app    *App
	mgr    *remoteHostManager
	record remoteHostRecord

	desired   atomic.Pointer[string]
	watchWake chan struct{}

	ctx    context.Context
	cancel context.CancelFunc

	clientMu sync.Mutex
	client   core.PairedClient

	chatID string
	state  remoteChatState

	projectedChatID string
	lastErr         string
	gen             int
	version         uint64
	hasVersion      bool

	liveRows map[string]map[string]bool
	snapshot remote.ChatSnapshot

	appliedMu       sync.Mutex
	appliedVersions map[string]uint64

	loadedMu   sync.Mutex
	loadedRows map[string]bool

	hostChats          map[string]remote.ChatSummary
	readInFlight       map[string]int
	closed             bool
	restartUnsupported bool

	hostHello       atomic.Bool
	hostAPI         atomic.Int64
	hostDomains     atomic.Uint32
	chatBlobImages  atomic.Bool
	chatAttachments atomic.Bool

	subs    map[int]func(remote.Event)
	nextSub int

	ackUnsupported atomic.Bool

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

func (a *App) syncRemoteChatLink() {
	if a.remoteChats == nil {
		a.remoteChats = make(map[string]*remoteChatLink)
	}
	if a.remoteHosts == nil || a.stopping {
		a.stopRemoteChatLinks()
		return
	}

	for hostID, l := range a.remoteChats {
		if _, ok := a.remoteHosts.registry.get(hostID); !ok {
			delete(a.remoteChats, hostID)
			l.close()
		}
	}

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

	for _, l := range a.remoteChats {
		if l != active {
			l.unwatch()
		}
	}
}

func (a *App) closeRemoteChatLink(hostID string) {
	hostID = strings.TrimSpace(hostID)
	l := a.remoteChats[hostID]
	if l == nil {
		return
	}
	delete(a.remoteChats, hostID)
	l.close()
}

func (a *App) stopRemoteChatLinks() {
	for hostID, l := range a.remoteChats {
		delete(a.remoteChats, hostID)
		l.close()
	}
}

func (l *remoteChatLink) watch(chatID string) {
	if l == nil || l.closed || chatID == "" || l.chatID == chatID {
		return
	}
	l.chatID = chatID
	l.noteChatRows(chatID, l.app.chatHasProjectionRows(chatID))
	l.desired.Store(&chatID)
	l.wakeWatch()
}

func (l *remoteChatLink) unwatch() {
	if l == nil || l.closed || l.chatID == "" {
		return
	}
	l.chatID = ""
	l.desired.Store(nil)
	l.wakeWatch()
}

func (l *remoteChatLink) resetProjection() {
	l.projectedChatID = ""
	l.version = 0
	l.hasVersion = false
	l.snapshot = remote.ChatSnapshot{}
}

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

func (l *remoteChatLink) wakeWatch() {
	if l == nil || l.watchWake == nil {
		return
	}
	select {
	case l.watchWake <- struct{}{}:
	default:
	}
}

func (l *remoteChatLink) desiredChat() string {
	if p := l.desired.Load(); p != nil {
		return *p
	}
	return ""
}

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

func (l *remoteChatLink) deliverFrames(ev remote.Event) {
	if ev.Name != "shell.frame" && ev.Name != "terminal.frame" {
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

func (l *remoteChatLink) ChatID() string {
	if l == nil {
		return ""
	}
	return l.chatID
}

func (l *remoteChatLink) State() remoteChatState {
	if l == nil {
		return remoteChatOffline
	}
	return l.state
}

func (l *remoteChatLink) Caps() host.Caps {
	if l == nil {
		return host.Caps{}
	}
	return host.Caps{Version: int(l.hostAPI.Load()), Domains: l.hostDomains.Load()}
}

func (l *remoteChatLink) HelloSeen() bool {
	return l != nil && l.hostHello.Load()
}

func (l *remoteChatLink) LastError() string {
	if l == nil {
		return ""
	}
	return l.lastErr
}

func (l *remoteChatLink) Snapshot() remote.ChatSnapshot {
	if l == nil {
		return remote.ChatSnapshot{}
	}
	return l.snapshot
}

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

func (l *remoteChatLink) SupportsChatBlobImages() bool {
	return l != nil && l.chatBlobImages.Load()
}

func (l *remoteChatLink) SupportsChatAttachments() bool {
	return l != nil && l.chatAttachments.Load()
}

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

func remoteChatClientConfig(record remoteHostRecord, dialTimeout time.Duration) (remote.ClientConfig, error) {
	cfg, err := remoteDialConfig(record, dialTimeout)
	if err != nil {
		return cfg, err
	}
	cfg.RequestTimeout = remoteChatRequestTimeout
	return cfg, nil
}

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

func (l *remoteChatLink) run(ctx context.Context) {
	cfg := l.mgr.Config()
	backoff := cfg.InitialBackoff
	gen := 0
	failed := false
	for {
		if ctx.Err() != nil {
			return
		}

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

			l.closeWatch(client, &opened)
			_ = client.Close()
			return
		}

		_ = client.Close()
		failed = true
		l.postState(remoteChatOffline, cause)
		if !l.wait(ctx, backoff) {
			return
		}
		backoff = nextRemoteHostBackoff(backoff, cfg.MaxBackoff)
	}
}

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

			l.deliverFrames(ev)
			if apply := l.parseEvent(ev); apply != nil {
				l.app.submit(func() {
					if l.closed || gen != l.gen {
						return
					}
					apply()
				})
			}
		}
	}
}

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

			if isRemoteUnknownChatError(err) {
				if l.desiredChat() != desired {
					continue
				}
				return nil
			}
			return err
		}
		*opened = desired

		l.postWatchReset(gen)
	}
}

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

func (l *remoteChatLink) resumeHaveVersion(chatID string) uint64 {
	if !l.chatRowsLoaded(chatID) {
		return 0
	}
	return l.resumeVersion(chatID)
}

func (l *remoteChatLink) noteChatRows(chatID string, loaded bool) {
	if chatID == "" {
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
	if chatID == "" {
		return false
	}
	l.loadedMu.Lock()
	defer l.loadedMu.Unlock()
	return l.loadedRows[chatID]
}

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

func (l *remoteChatLink) resumeVersion(chatID string) uint64 {
	if chatID == "" {
		return 0
	}
	l.appliedMu.Lock()
	version := l.appliedVersions[chatID]
	l.appliedMu.Unlock()
	return version
}

func (l *remoteChatLink) recordAppliedVersion(chatID string, version uint64) {
	if chatID == "" || version == 0 {
		return
	}
	l.appliedMu.Lock()
	if l.appliedVersions == nil {
		l.appliedVersions = make(map[string]uint64)
	}
	l.appliedVersions[chatID] = version
	l.appliedMu.Unlock()
}

func (l *remoteChatLink) acknowledgeChat(chatID string, version uint64) {
	if l.closed || chatID == "" || l.state != remoteChatOnline || l.ackUnsupported.Load() {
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

			l.ackUnsupported.Store(true)
		}
	}()
}

func (l *remoteChatLink) closeWatch(client core.PairedClient, opened *string) {
	if client == nil || opened == nil || *opened == "" {
		return
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	_ = client.Call(closeCtx, "chat.close", map[string]any{"chat_id": *opened}, nil)
	cancel()
	*opened = ""
}

func (l *remoteChatLink) postOpen(client core.PairedClient, gen int) {
	l.app.submit(func() {
		if l.closed || gen < l.gen {
			return
		}
		l.gen = gen
		l.state = remoteChatOnline
		l.hostChats = nil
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

		l.app.flushRemoteChatPermissionModes()

		l.app.loadLocalHostDocsOnOpen(l.record.HostID)
	})
}

func (l *remoteChatLink) projected() bool {
	return l != nil && l.hasVersion && l.chatID != "" && l.projectedChatID == l.chatID
}

func (l *remoteChatLink) postState(state remoteChatState, errText string) {
	l.app.submit(func() {
		if l.closed {
			return
		}
		if state != remoteChatOnline {

			l.hostChats = nil
		}
		l.state = state
		if errText != "" {
			l.lastErr = truncateUTF8(errText, 2048)
		}
	})
}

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

func (l *remoteChatLink) handleEvent(gen int, ev remote.Event) {
	if l.closed || gen != l.gen {
		return
	}
	if apply := l.parseEvent(ev); apply != nil {
		apply()
	}
}

func (l *remoteChatLink) parseEvent(ev remote.Event) func() {
	if ev.Name == "hello" {
		var payload struct {
			HostAPI         int    `json:"host_api"`
			Domains         uint32 `json:"domains"`
			ChatBlobImages  *bool  `json:"chat_blob_images"`
			ChatAttachments *bool  `json:"chat_attachments"`
		}
		err := json.Unmarshal(ev.Data, &payload)
		return func() {
			if err == nil {
				l.hostAPI.Store(int64(payload.HostAPI))
				l.hostDomains.Store(payload.Domains)
				l.chatBlobImages.Store(payload.ChatBlobImages != nil && *payload.ChatBlobImages)
				l.chatAttachments.Store(payload.ChatAttachments != nil && *payload.ChatAttachments)
				l.hostHello.Store(true)
			}
			l.dispatchEvent(ev)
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
			return nil
		}
		return func() {
			l.applyObserved(payload.ChatID, payload.ObservedRepo, payload.ObservedWorktree, payload.ObservedRev)
			l.applyChatData(payload.ChatID, payload.Version, payload.Items, payload.Truncated)
			l.dispatchEvent(ev)
		}
	case "chat.delta":
		var payload struct {
			ChatID           string            `json:"chat_id"`
			BaseVersion      uint64            `json:"base_version"`
			Version          uint64            `json:"version"`
			Upsert           []remote.ChatItem `json:"upsert"`
			Remove           []string          `json:"remove"`
			Reset            bool              `json:"reset"`
			Truncated        bool              `json:"truncated"`
			ObservedRepo     string            `json:"observed_repo"`
			ObservedWorktree string            `json:"observed_worktree"`
			ObservedRev      uint64            `json:"observed_rev"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return nil
		}
		return func() {
			l.applyObserved(payload.ChatID, payload.ObservedRepo, payload.ObservedWorktree, payload.ObservedRev)
			l.applyChatDeltaData(payload.ChatID, payload.BaseVersion, payload.Version, payload.Upsert, payload.Remove, payload.Reset, payload.Truncated)
			l.dispatchEvent(ev)
		}
	case "chats":
		var payload struct {
			Chats []remote.ChatSummary `json:"chats"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return nil
		}
		return func() {
			l.applyHostChats(payload.Chats)
			l.dispatchEvent(ev)
		}
	case "projects":
		var payload struct {
			Projects []remote.ProjectSummary `json:"projects"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return nil
		}
		return func() {
			l.app.refreshProjects()
			l.dispatchEvent(ev)
		}
	case "docs.changed":

		var payload struct {
			DocID      string `json:"doc_id"`
			DocumentID string `json:"document_id"`
			ID         string `json:"id"`
			Doc        string `json:"doc"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return nil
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

		return func() {
			if store, ok := l.app.localDocs.(*localHostDocStore); ok {
				store.InvalidateBindingCaches()
			}
			l.app.onLocalDocumentChanged(docID)
			l.dispatchEvent(ev)
		}
	case "chat.settings":
		var payload struct {
			ChatID   string              `json:"chat_id"`
			Settings remote.ChatSettings `json:"settings"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return nil
		}
		return func() {
			applyRemoteChatSettings(l, payload.ChatID, payload.Settings)
			l.dispatchEvent(ev)
		}
	case "chat.commands":
		var payload struct {
			ChatID string `json:"chat_id"`
			remote.ChatCommandsResult
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return nil
		}
		return func() {
			applyRemoteChatCommands(l, payload.ChatID, payload.ChatCommandsResult, false)
			l.dispatchEvent(ev)
		}
	case "chat.btw":
		var payload remote.ChatBtwState
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return nil
		}
		return func() {
			applyRemoteChatBtw(l, payload)
			l.dispatchEvent(ev)
		}
	case "chat.agent_status":
		var payload remote.ChatAgentStatus
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return nil
		}
		return func() {
			applyRemoteChatAgentStatus(l, payload)
			l.dispatchEvent(ev)
		}
	}
	return func() { l.dispatchEvent(ev) }
}

func applyRemoteChatSettings(l *remoteChatLink, chatID string, settings remote.ChatSettings) {
	if l == nil || chatID == "" || chatID != l.chatID {
		return
	}
	c := l.app.chatByID(chatID)

	if c == nil || l.app.chatHostID(c) != l.record.HostID {
		return
	}
	l.app.applyChatSettingsProjection(c, settings)
	l.app.mirrorActive(c)
}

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

func applySettingsModel(c *chatState, settings remote.ChatSettings) {
	c.modelPending, c.modelError = settings.ModelPending, settings.ModelError
	switch {
	case settings.EffectiveModel != "":
		c.currentModel = settings.EffectiveModel
	case settings.ModelError == "" && !settings.ModelPending:
		c.currentModel = settings.Model
	}
}

type engineCatalog struct {
	models       []claude.ModelInfo
	efforts      []string
	defaultModel string
	defaultName  string
}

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
	}
	l.app.mirrorActive(c)
}

func (l *remoteChatLink) applyHostChats(chats []remote.ChatSummary) {
	l.app.refreshChats()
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
	if previous.ID == "" {
		// No baseline summary (first sync after a (re)connect): seed
		// silently instead of replaying stored attention as fresh.
		return
	}
	reply := current.ReplyAttention
	newReply := reply != nil && reply.ItemID != "" && reply.Summary != "" &&
		(previous.ReplyAttention == nil || previous.ReplyAttention.ItemID != reply.ItemID)

	completed := current.CompletedTurnID != "" && current.CompletedTurnID != previous.CompletedTurnID
	if current.CompletedTurnID == "" {
		completed = newReply && reply.Kind == core.ChatReplyReview
	}
	silentReview := false
	if completed {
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

func (l *remoteChatLink) dispatchEvent(ev remote.Event) {
	if len(l.subs) == 0 {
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

func (l *remoteChatLink) applyObserved(chatID, repo, worktree string, rev uint64) {
	if chatID == "" || chatID != l.chatID {
		return
	}
	if rev < l.snapshot.ObservedRev {
		return
	}
	l.snapshot.ObservedRepo, l.snapshot.ObservedWorktree, l.snapshot.ObservedRev = repo, worktree, rev
}

func (l *remoteChatLink) applyChatData(chatID string, version uint64, items []remote.ChatItem, truncated bool) {
	if chatID == "" || chatID != l.chatID {
		return
	}
	if l.hasVersion && version <= l.version {
		return
	}
	live := l.hasVersion && l.State() == remoteChatOnline
	l.version, l.hasVersion = version, true
	l.projectedChatID = chatID
	l.snapshot = remote.ChatSnapshot{Version: version, Items: items, Truncated: truncated, ObservedRepo: l.snapshot.ObservedRepo, ObservedWorktree: l.snapshot.ObservedWorktree, ObservedRev: l.snapshot.ObservedRev}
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
	prevLen := len(c.items)
	prevFirst, prevLast := chatItemBounds(c.items)
	kept := make([]ChatItem, 0, len(c.items))
	var retiredStreamAssistants []ChatItem
	for _, row := range c.items {
		key := liveRowKey(row)
		if len(items) > 0 && row.Kind == ChatNotice && isHistoryNoticeText(row.Text) {
			continue
		}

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
		if isPersistedChatRow(row) {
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
	if truncated || len(out) < prevLen || chatDiagDocMismatch(c) {
		first, last := chatItemBounds(out)
		fn := logChatDiag
		if len(out) < prevLen || chatDiagDocMismatch(c) {
			fn = logChatDiagWarn
		}
		fn("chat.remote_snapshot", map[string]any{
			"chat_id":      chatID,
			"version":      version,
			"truncated":    truncated,
			"prev_len":     prevLen,
			"incoming_len": len(items),
			"next_len":     len(out),
			"dropped_len":  prevLen - len(kept),
			"loaded_start": c.docLoadedStart,
			"has_more":     c.docHasMoreBefore,
			"doc_total":    c.docTotal,
			"prev_first":   prevFirst,
			"prev_last":    prevLast,
			"next_first":   first,
			"next_last":    last,
		})
	}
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
	l.recordAppliedVersion(chatID, version)
	l.acknowledgeChat(chatID, version)
	l.app.mirrorActive(c)
	if target := l.app.notifications.pending; target != nil && target.Chat == chatID && target.Item != "" {
		l.app.applyNotificationTarget()
	}
}

func (l *remoteChatLink) applyChatDeltaData(chatID string, baseVersion, version uint64, upsert []remote.ChatItem, remove []string, reset, truncated bool) {
	if chatID == "" || chatID != l.chatID {
		return
	}
	if l.hasVersion && version <= l.version {
		return
	}
	if reset {
		l.applyChatData(chatID, version, upsert, truncated)
		return
	}
	base := l.version
	if !l.hasVersion {
		base = l.resumeVersion(chatID)
	}
	if l.app.chatHasProjectionRows(chatID) {
		l.noteChatRows(chatID, true)
	}
	if baseVersion != base {

		l.acknowledgeChat(chatID, base)
		return
	}
	if !l.hasVersion && !l.chatRowsLoaded(chatID) {

		l.acknowledgeChat(chatID, 0)
		return
	}
	l.mergeChatDelta(chatID, version, upsert, remove)
}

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
	applied := make(map[string]bool, len(incomingIndex))
	inPlace := len(removed) == 0 && len(incomingRows) > 0
	if inPlace {
		for i := range c.items {
			row := c.items[i]
			if row.Kind == ChatNotice && isHistoryNoticeText(row.Text) {
				inPlace = false
				break
			}
			key := liveRowKey(row)
			if key == "" {
				continue
			}
			if idx, ok := incomingIndex[key]; ok && !applied[key] {
				c.items[i] = mergeLiveRow(row, incomingRows[idx])
				applied[key] = true
			}
		}
		if inPlace && len(applied) != len(incomingRows) {
			inPlace = false
		}
	}
	if !inPlace {
		prevLen := len(c.items)
		prevFirst, prevLast := chatItemBounds(c.items)
		applied = make(map[string]bool, len(incomingIndex))
		out := make([]ChatItem, 0, len(c.items)+len(incomingRows))
		for _, row := range c.items {
			if len(incomingRows) > 0 && row.Kind == ChatNotice && isHistoryNoticeText(row.Text) {
				continue
			}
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
					out = append(out, merged)
					applied[key] = true
					continue
				}
			}
			out = append(out, row)
		}
		for _, row := range incomingRows {
			key := liveRowKey(row)
			if applied[key] || removed[key] {
				continue
			}
			applied[key] = true
			if row.Kind != ChatUser && row.ReplyTo != "" {
				out = core.InsertTurnOrderedItem(out, row)
			} else {
				out = append(out, row)
			}
		}
		c.items = out
		if len(out) < prevLen || chatDiagDocMismatch(c) {
			first, last := chatItemBounds(out)
			logChatDiagWarn("chat.remote_delta_shrink", map[string]any{
				"chat_id":      chatID,
				"version":      version,
				"prev_len":     prevLen,
				"incoming_len": len(incomingRows),
				"removed_len":  len(removed),
				"next_len":     len(out),
				"loaded_start": c.docLoadedStart,
				"has_more":     c.docHasMoreBefore,
				"doc_total":    c.docTotal,
				"prev_first":   prevFirst,
				"prev_last":    prevLast,
				"next_first":   first,
				"next_last":    last,
			})
		}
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
	c.touchItems()
	l.noteChatRows(chatID, true)
	l.recordAppliedVersion(chatID, version)
	l.acknowledgeChat(chatID, version)
	l.app.mirrorActive(c)
	if target := l.app.notifications.pending; target != nil && target.Chat == chatID && target.Item != "" {
		l.app.applyNotificationTarget()
	}
}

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

func mergeChatDeltaItems(prev, upsert []remote.ChatItem, remove []string) []remote.ChatItem {
	if len(remove) == 0 && len(upsert) <= 4 {
		out := prev
		for _, item := range upsert {
			found := false
			for i := len(out) - 1; i >= 0; i-- {
				if out[i].ID == item.ID {
					out[i] = item
					found = true
					break
				}
			}
			if !found {
				out = append(out, item)
			}
		}
		return out
	}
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
	if item.CreatedMS != 0 {
		row.Time = time.UnixMilli(item.CreatedMS)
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

func isEphemeralStreamRow(row ChatItem) bool {
	return row.DocID == "" && core.IsStreamReplyID(row.ID)
}

func chatProjectionRow(row ChatItem) bool {

	if strings.HasPrefix(row.ID, docRowPrefix) {
		return false
	}
	if row.DocID != "" || strings.HasPrefix(row.ID, remoteRowPrefix) {
		return true
	}
	return isEphemeralStreamRow(row)
}

func liveRowKey(row ChatItem) string {
	if row.DocID != "" {
		return row.DocID
	}
	return row.ID
}

func mergeLiveRow(old, row ChatItem) ChatItem {
	// Keep canonical doc row identity once hydrated so remote updates cannot
	// flip doc: rows back to remote: (breaking pagination/search/list keys).
	if strings.HasPrefix(old.ID, docRowPrefix) && strings.HasPrefix(row.ID, remoteRowPrefix) {
		row.ID = old.ID
	}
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

type remoteChatHealth struct {
	State remoteChatState

	Err string
}

func (h remoteChatHealth) Online() bool     { return h.State == remoteChatOnline }
func (h remoteChatHealth) Connecting() bool { return h.State == remoteChatConnecting }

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

type remoteChatHealthInput struct {
	haveLink      bool
	linkState     remoteChatState
	linkErr       string
	paired        bool
	syncConnected bool
	syncErr       string
}

func remoteChatHealthFor(in remoteChatHealthInput) remoteChatHealth {
	switch {
	case in.haveLink && in.linkState == remoteChatOnline:
		return remoteChatHealth{State: remoteChatOnline}
	case in.haveLink && in.linkState == remoteChatConnecting:
		return remoteChatHealth{State: remoteChatConnecting, Err: in.linkErr}
	case in.haveLink:

		errText := in.linkErr
		if errText == "" {
			errText = in.syncErr
		}
		return remoteChatHealth{State: remoteChatOffline, Err: errText}
	case in.syncConnected:

		return remoteChatHealth{State: remoteChatConnecting, Err: in.syncErr}
	}
	errText := in.syncErr
	if errText == "" && !in.paired {
		errText = "host 未配对"
	}
	return remoteChatHealth{State: remoteChatOffline, Err: errText}
}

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

func (a *App) remoteChatHealth() remoteChatHealth {
	return a.remoteChatHealthForChat(a.active())
}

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

func trimHostError(errText string) string {
	return truncateUTF8(strings.TrimSpace(errText), 2048)
}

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
