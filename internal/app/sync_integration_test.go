package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

// syncEngine is one peer's protocol endpoint in the loopback fixture: a
// localsync.Engine for a client peer, or the host's authenticated sync method.
type syncEngine interface {
	Handle(localsync.Message) ([]localsync.Message, error)
	HelloMessage() (localsync.Message, error)
}

// appSyncEngine routes a peer's frames through App.Sync, so the host engine
// map, workspace join and bound-only store run exactly as on the wire.
type appSyncEngine struct {
	app      *App
	deviceID string
}

func (e *appSyncEngine) Handle(msg localsync.Message) ([]localsync.Message, error) {
	return e.app.Sync(e.deviceID, []localsync.Message{msg})
}

func (e *appSyncEngine) HelloMessage() (localsync.Message, error) {
	return localsync.New(newLocalSyncStore(e.app.localDocs, true),
		e.app.localDocs.WorkspaceID(), e.app.localDocs.DeviceID()).HelloMessage()
}

// syncPeer is one desktop instance in the loopback fixture: its own docs
// directory, document service, sync adapter and engine.
type syncPeer struct {
	name   string
	dir    string
	svc    *localDocsService
	store  *localSyncStore
	engine syncEngine
}

// syncFrame is one protocol message in flight. to is the index of the peer
// that must handle it.
type syncFrame struct {
	to  int
	msg localsync.Message
}

// pushedSnapshot remembers a snapshot the driver sent outside a pull so the
// ack can be told apart from a push ack and accepted from rejected.
type pushedSnapshot struct {
	to       int
	vv       doc.VV
	thenPull bool
}

// syncFixture drives two desktop peers over an in-memory loopback. The
// default exchange is deterministic; faulty mode duplicates every engine
// frame and picks the next frame at random from the queue, which reorders
// independent messages while preserving request/response causality.
type syncFixture struct {
	t             *testing.T
	peers         [2]*syncPeer
	queue         []syncFrame
	steps         int
	maxSteps      int
	faulty        bool
	rng           *rand.Rand
	planned       bool
	pending       map[string]bool
	awaiting      map[string]bool
	pushed        map[string]pushedSnapshot
	resend        map[string]int
	attempts      map[string]int
	maxAttempts   int
	deferred      []localsync.PlanDoc
	planRequester int
	pullMaxBytes  int
	chunks        int
	reassemblers  [2]*localsync.Reassembler
}

// newSyncFixture opens two independent document services and pairs them by
// giving the second peer the first peer's workspace id. Pairing is persisted
// before any sync, as a real pairing flow would.
func newSyncFixture(t *testing.T) *syncFixture {
	t.Helper()
	dirs := [2]string{t.TempDir(), t.TempDir()}
	a := mustOpenLocalDocs(t, dirs[0])
	b := mustOpenLocalDocs(t, dirs[1])
	adoptWorkspaceID(t, b, a.WorkspaceID())

	// The adopted identity must survive a reopen, not only live in memory.
	store, err := doc.OpenStore(dirs[1])
	if err != nil {
		t.Fatalf("open peer 1 store: %v", err)
	}
	persisted, err := store.LoadWorkspace()
	if err != nil {
		t.Fatalf("reload peer 1 workspace: %v", err)
	}
	if persisted.WorkspaceID != a.WorkspaceID() {
		t.Fatalf("peer 1 persisted workspace id %q, want %q", persisted.WorkspaceID, a.WorkspaceID())
	}

	f := newSyncFixtureDriver(t)
	for i, svc := range [2]*localDocsService{a, b} {
		store := newLocalSyncStore(svc, false)
		f.peers[i] = &syncPeer{
			name:   fmt.Sprintf("peer-%d", i),
			dir:    dirs[i],
			svc:    svc,
			store:  store,
			engine: localsync.New(store, svc.WorkspaceID(), svc.DeviceID()),
		}
	}
	return f
}

func newSyncFixtureDriver(t *testing.T) *syncFixture {
	return &syncFixture{
		t:            t,
		maxSteps:     4000,
		maxAttempts:  12,
		rng:          rand.New(rand.NewSource(1)),
		reassemblers: [2]*localsync.Reassembler{{}, {}},
	}
}

// newAdoptingSyncFixture opens a phone and an empty host with different
// workspace ids. The phone is a client engine; the host goes through App.Sync
// so a hello mismatch exercises the workspace join path.
func newAdoptingSyncFixture(t *testing.T) (*syncFixture, *App) {
	t.Helper()
	phone := mustOpenLocalDocs(t, t.TempDir())
	host := mustOpenLocalDocs(t, t.TempDir())
	if phone.WorkspaceID() == host.WorkspaceID() {
		t.Fatal("the join fixture needs two different workspace ids")
	}
	app := New("")
	app.localDocs = host

	f := newSyncFixtureDriver(t)
	phoneStore := newLocalSyncStore(phone, false)
	hostStore := newLocalSyncStore(host, true)
	f.peers[0] = &syncPeer{
		name: "phone", svc: phone, store: phoneStore,
		engine: localsync.New(phoneStore, phone.WorkspaceID(), phone.DeviceID()),
	}
	f.peers[1] = &syncPeer{
		name: "host", svc: host, store: hostStore,
		engine: &appSyncEngine{app: app, deviceID: "phone-device"},
	}
	return f, app
}

// adoptWorkspaceID gives a freshly opened service the workspace identity of
// the peer it pairs with and persists it. The service has no pairing API yet
// (M5), so the test reaches its document state under the service lock.
func adoptWorkspaceID(t *testing.T, svc *localDocsService, id string) {
	t.Helper()
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.workspace.WorkspaceID == id {
		return
	}
	svc.workspace.WorkspaceID = id
	if err := svc.store.SaveWorkspace(svc.workspace); err != nil {
		t.Fatalf("persist adopted workspace id %q: %v", id, err)
	}
}

// sync runs one full exchange in each direction, each to quiescence.
func (f *syncFixture) sync() {
	f.t.Helper()
	f.exchange(0, 1)
	f.exchange(1, 0)
}

// exchange makes requester hello responder, then services pulls and pushes
// until the queue drains. Driver state is per exchange so the two directions
// cannot confuse each other's acks.
func (f *syncFixture) exchange(requester, responder int) {
	f.t.Helper()
	f.queue = nil
	f.steps = 0
	f.planned = false
	f.pending = make(map[string]bool)
	f.awaiting = make(map[string]bool)
	f.pushed = make(map[string]pushedSnapshot)
	f.resend = make(map[string]int)
	f.attempts = make(map[string]int)
	f.deferred = nil
	f.planRequester = requester

	hello, err := f.peers[requester].engine.HelloMessage()
	if err != nil {
		f.t.Fatalf("%s hello: %v", f.peers[requester].name, err)
	}
	f.enqueue(responder, hello)
	f.pump()
}

func (f *syncFixture) enqueue(to int, msg localsync.Message) {
	f.queue = append(f.queue, syncFrame{to: to, msg: msg})
	// Chunk order is enforced by the reassembler, so chunks are never
	// duplicated. Every other frame is delivered twice in faulty mode.
	if f.faulty && msg.Type != localsync.TypeChunk {
		f.queue = append(f.queue, syncFrame{to: to, msg: msg})
	}
}

func (f *syncFixture) pump() {
	for len(f.queue) > 0 {
		f.steps++
		if f.steps > f.maxSteps {
			f.t.Fatalf("sync did not quiesce after %d steps (%d frames queued)", f.maxSteps, len(f.queue))
		}
		index := 0
		if f.faulty {
			index = f.rng.Intn(len(f.queue))
		}
		frame := f.queue[index]
		f.queue = append(f.queue[:index], f.queue[index+1:]...)

		out, err := f.peers[frame.to].engine.Handle(frame.msg)
		if err != nil {
			f.t.Fatalf("%s handle %s: %v", f.peers[frame.to].name, frame.msg.Type, err)
		}
		handled := frame.msg
		if frame.msg.Type == localsync.TypeChunk {
			// Track the transfer at the driver level so a chunked response is
			// serviced like the message it reassembles into.
			f.chunks++
			var chunk localsync.Chunk
			if err := frame.msg.Decode(&chunk); err != nil {
				f.t.Fatalf("decode chunk: %v", err)
			}
			payload, complete, err := f.reassemblers[frame.to].Add(chunk)
			if err != nil {
				f.t.Fatalf("%s reassemble chunk: %v", f.peers[frame.to].name, err)
			}
			if complete {
				var inner localsync.Message
				if err := json.Unmarshal(payload, &inner); err != nil {
					f.t.Fatalf("decode reassembled message: %v", err)
				}
				handled = inner
			}
		}
		for _, msg := range out {
			f.enqueue(1-frame.to, msg)
		}
		f.after(frame.to, handled, out)
		if len(f.queue) == 0 && len(f.deferred) > 0 {
			f.startNextDoc()
		}
	}
}

// after runs the driver's half of the protocol: a plan schedules pulls and
// pushes, a pull response pushes what the responder lacks, and an ack either
// completes a snapshot handshake or releases a re-pull.
func (f *syncFixture) after(peer int, msg localsync.Message, out []localsync.Message) {
	switch msg.Type {
	case localsync.TypePlan:
		if f.planned {
			return
		}
		f.planned = true
		var plan localsync.Plan
		if err := msg.Decode(&plan); err != nil {
			f.t.Fatalf("decode plan: %v", err)
		}
		f.startExchange(peer, plan)
	case localsync.TypeOps:
		var ops localsync.Ops
		if err := msg.Decode(&ops); err != nil {
			f.t.Fatalf("decode ops: %v", err)
		}
		f.finishPull(peer, ops.Doc)
	case localsync.TypeSnapshot:
		var snap localsync.Snapshot
		if err := msg.Decode(&snap); err != nil {
			f.t.Fatalf("decode snapshot: %v", err)
		}
		f.finishSnapshot(peer, snap, out)
	case localsync.TypeAck:
		var ack localsync.Ack
		if err := msg.Decode(&ack); err != nil {
			f.t.Fatalf("decode ack: %v", err)
		}
		f.finishAck(peer, ack)
	}
}

// startExchange queues the plan and starts its first document. Documents are
// driven one at a time to quiescence, in plan order: the engine lists the
// workspace first, so its chat metadata rows reach the peer before the chat
// documents that depend on them.
func (f *syncFixture) startExchange(requester int, plan localsync.Plan) {
	f.planRequester = requester
	f.deferred = append(f.deferred[:0], plan.Docs...)
	f.startNextDoc()
}

// startNextDoc starts the first document that still exists on either side.
// A document can disappear between the hello and its turn (a chat deleted by
// the workspace exchange), and there is nothing left to move.
func (f *syncFixture) startNextDoc() {
	requester, responder := f.planRequester, 1-f.planRequester
	for len(f.deferred) > 0 {
		pd := f.deferred[0]
		f.deferred = f.deferred[1:]
		if !f.hasDoc(requester, pd.Doc) && !f.hasDoc(responder, pd.Doc) {
			continue
		}
		if f.hasDoc(responder, pd.Doc) {
			f.pull(requester, pd.Doc)
			return
		}
		if !f.pushOps(requester, responder, pd.Doc) {
			f.sendSnapshot(requester, responder, pd.Doc, false)
		}
		return
	}
}

func (f *syncFixture) hasDoc(peer int, docID string) bool {
	ids, err := f.peers[peer].store.Docs()
	if err != nil {
		f.t.Fatalf("%s list documents: %v", f.peers[peer].name, err)
	}
	for _, id := range ids {
		if id == docID {
			return true
		}
	}
	return false
}

// missingSyncDoc reports whether a document is absent or out of sync scope
// for a peer. The driver treats that as an empty version vector.
func missingSyncDoc(err error) bool {
	return errors.Is(err, localsync.ErrDocNotFound) ||
		errors.Is(err, ErrSyncUnknownDocument) ||
		errors.Is(err, ErrSyncDeletedDocument)
}

func (f *syncFixture) pull(requester int, docID string) {
	vv := doc.VV{}
	if _, current, err := f.peers[requester].store.Snapshot(docID); err == nil {
		vv = current
	} else if !missingSyncDoc(err) {
		f.t.Fatalf("%s snapshot %s: %v", f.peers[requester].name, docID, err)
	}
	msg, err := localsync.NewMessage(localsync.TypePull, localsync.Pull{
		Doc: docID, VV: vv, MaxBytes: f.pullMaxBytes,
	})
	if err != nil {
		f.t.Fatalf("build pull for %s: %v", docID, err)
	}
	f.pending[frameKey(requester, docID)] = true
	f.enqueue(1-requester, msg)
}

func (f *syncFixture) finishPull(peer int, docID string) {
	key := frameKey(peer, docID)
	if !f.pending[key] {
		return
	}
	delete(f.pending, key)
	f.pushOps(peer, 1-peer, docID)
}

func (f *syncFixture) finishSnapshot(peer int, snap localsync.Snapshot, out []localsync.Message) {
	key := frameKey(peer, snap.Doc)
	if !f.pending[key] {
		return
	}
	delete(f.pending, key)

	var ack *localsync.Ack
	for _, msg := range out {
		if msg.Type != localsync.TypeAck {
			continue
		}
		var decoded localsync.Ack
		if err := msg.Decode(&decoded); err != nil {
			f.t.Fatalf("decode ack for %s: %v", snap.Doc, err)
		}
		ack = &decoded
	}
	if ack == nil {
		f.t.Fatalf("snapshot for %s produced no ack", snap.Doc)
	}

	sender := 1 - peer
	if snap.VV.Covers(ack.VV) {
		f.pushOps(peer, sender, snap.Doc)
		return
	}

	f.attempts[key]++
	if f.attempts[key] > f.maxAttempts {
		f.t.Fatalf("snapshot handshake for %s did not settle after %d attempts", snap.Doc, f.maxAttempts)
	}
	ops, complete := f.opsSince(peer, sender, snap.Doc)
	if !complete {
		// The receiver's log was compacted, so its complete snapshot is the
		// only delta it can offer. Pull again once the sender has merged it.
		f.sendSnapshot(peer, sender, snap.Doc, true)
		return
	}
	if len(ops) == 0 {
		// A duplicate of an older snapshot can arrive after the sender has
		// already merged the receiver's ops. The rejection is stale; pull
		// again for a snapshot that covers the current vector.
		f.pull(peer, snap.Doc)
		return
	}
	f.sendOps(sender, snap.Doc, ops)
	f.awaiting[key] = true
}

func (f *syncFixture) finishAck(peer int, ack localsync.Ack) {
	key := frameKey(peer, ack.Doc)
	if f.awaiting[key] {
		delete(f.awaiting, key)
		f.pull(peer, ack.Doc)
		return
	}
	if pushed, ok := f.pushed[key]; ok {
		delete(f.pushed, key)
		if pushed.vv.Covers(ack.VV) {
			if pushed.thenPull {
				f.pull(peer, ack.Doc)
			}
			return
		}
		ops, complete := f.opsSince(pushed.to, peer, ack.Doc)
		if complete && len(ops) > 0 {
			// The receiver of the snapshot has ops the sender lacks. Push
			// them, then have the sender produce a fresh snapshot.
			f.sendOps(peer, ack.Doc, ops)
			f.resend[frameKey(pushed.to, ack.Doc)] = peer
			return
		}
		if !complete {
			// The receiver's log was compacted, so its complete snapshot is
			// the only delta it can offer. Send it, then pull a merged one.
			f.sendSnapshot(pushed.to, peer, ack.Doc, true)
			return
		}
		// A stale duplicate can arrive after the receiver already merged the
		// sender's ops; it has nothing to push. Pull a fresh snapshot that
		// covers its current vector.
		f.pull(peer, ack.Doc)
		return
	}
	if sender, ok := f.resend[key]; ok {
		delete(f.resend, key)
		f.sendSnapshot(sender, peer, ack.Doc, false)
	}
}

func (f *syncFixture) opsSince(from, to int, docID string) ([]doc.Op, bool) {
	peerVV := doc.VV{}
	if _, current, err := f.peers[to].store.Snapshot(docID); err == nil {
		peerVV = current
	} else if !missingSyncDoc(err) {
		f.t.Fatalf("%s snapshot %s: %v", f.peers[to].name, docID, err)
	}
	ops, complete, err := f.peers[from].store.OpsSince(docID, peerVV)
	if err != nil {
		f.t.Fatalf("%s ops since %s: %v", f.peers[from].name, docID, err)
	}
	return ops, complete
}

func (f *syncFixture) pushOps(from, to int, docID string) bool {
	ops, complete := f.opsSince(from, to, docID)
	if !complete || len(ops) == 0 {
		return false
	}
	f.sendOps(to, docID, ops)
	return true
}

func (f *syncFixture) sendOps(to int, docID string, ops []doc.Op) {
	msg, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: docID, Ops: ops})
	if err != nil {
		f.t.Fatalf("build push for %s: %v", docID, err)
	}
	f.enqueue(to, msg)
}

func (f *syncFixture) sendSnapshot(from, to int, docID string, thenPull bool) {
	data, vv, err := f.peers[from].store.Snapshot(docID)
	if err != nil {
		f.t.Fatalf("%s snapshot %s: %v", f.peers[from].name, docID, err)
	}
	// Mirror what a pull response carries: whether the sender's log can still
	// serve the ops the receiver lacks.
	senderComplete := false
	receiverVV := doc.VV{}
	if _, current, err := f.peers[to].store.Snapshot(docID); err == nil {
		receiverVV = current
	} else if !missingSyncDoc(err) {
		f.t.Fatalf("%s snapshot %s: %v", f.peers[to].name, docID, err)
	}
	if _, complete, err := f.peers[from].store.OpsSince(docID, receiverVV); err == nil {
		senderComplete = complete
	} else if !missingSyncDoc(err) {
		f.t.Fatalf("%s ops since %s: %v", f.peers[from].name, docID, err)
	}
	msg, err := localsync.NewMessage(localsync.TypeSnapshot, localsync.Snapshot{
		Doc: docID, VV: vv, Data: data, SenderComplete: senderComplete,
	})
	if err != nil {
		f.t.Fatalf("build snapshot for %s: %v", docID, err)
	}
	f.pushed[frameKey(from, docID)] = pushedSnapshot{to: to, vv: vv, thenPull: thenPull}
	f.enqueue(to, msg)
}

func frameKey(peer int, docID string) string {
	return fmt.Sprintf("%d|%s", peer, docID)
}

func appendChatText(t *testing.T, svc *localDocsService, chatID, itemID string, kind ChatKind, text string) {
	t.Helper()
	if _, err := svc.AppendChatItem(chatID, ChatItem{
		DocID: itemID, Kind: kind, Text: text, Time: time.Now(),
	}); err != nil {
		t.Fatalf("AppendChatItem(%s, %s): %v", chatID, itemID, err)
	}
}

func chatTextCounts(t *testing.T, svc *localDocsService, chatID string) map[string]int {
	t.Helper()
	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems(%s): %v", chatID, err)
	}
	counts := make(map[string]int, len(items))
	for _, item := range items {
		counts[item.Text]++
	}
	return counts
}

func assertNoDuplicateTextChunks(t *testing.T, svc *localDocsService, chatID string) {
	t.Helper()
	svc.mu.Lock()
	defer svc.mu.Unlock()
	chat := svc.chats[chatID]
	if chat == nil {
		t.Fatalf("chat %s is not loaded", chatID)
	}
	for itemID, item := range chat.Items {
		seen := make(map[string]bool, len(item.Text))
		for _, chunk := range item.Text {
			key := fmt.Sprintf("%s/%d", chunk.Device, chunk.Seq)
			if seen[key] {
				t.Fatalf("chat %s item %s has duplicate text chunk %s", chatID, itemID, key)
			}
			seen[key] = true
		}
	}
}

type syncState struct {
	Projects []Project
	Chats    []Chat
	Items    map[string][]string
}

func snapshotSyncState(t *testing.T, svc *localDocsService, chatIDs ...string) syncState {
	t.Helper()
	state := syncState{
		Projects: normalizedSyncProjects(svc.ProjectList()),
		Chats:    svc.ChatList(),
		Items:    make(map[string][]string, len(chatIDs)),
	}
	for _, chatID := range chatIDs {
		items, err := svc.LoadChatItems(chatID)
		if err != nil {
			t.Fatalf("LoadChatItems(%s): %v", chatID, err)
		}
		texts := make([]string, len(items))
		for i, item := range items {
			texts[i] = item.Text
		}
		state.Items[chatID] = texts
	}
	return state
}

// TestSyncConvergenceFirstSync covers the first sync between an empty peer
// and a peer with history, then a reply and a rename written offline on the
// second peer.
func TestSyncConvergenceFirstSync(t *testing.T) {
	f := newSyncFixture(t)
	a, b := f.peers[0], f.peers[1]

	const projectID = "1a2b3c4d"
	const chatID = "9f8e7d6c"
	writeLocalProjects(t, a.svc, []Project{{
		ID: projectID, Name: "jijm", Path: "/Users/apple115/Develop/jijm", Created: 1762764000,
	}})
	writeLocalChats(t, a.svc, []Chat{{
		ID: chatID, Title: "local first", ProjectID: projectID,
		Model: "opus", Effort: "high", Mode: "dontAsk",
		Created: 1762764001, Updated: 1762764001000,
	}})
	appendChatText(t, a.svc, chatID, "1111111111111111", ChatUser, "hello from a")

	f.sync()

	assertSyncWorkspaceConverged(t, a.svc, b.svc)
	assertSyncChatItemsEqual(t, a.svc, b.svc, chatID)
	if got := b.svc.ChatList(); len(got) != 1 || got[0].Title != "local first" ||
		got[0].ProjectID != projectID || got[0].Model != "opus" || got[0].Effort != "high" {
		t.Fatalf("B chats after the first sync = %+v", got)
	}
	if got := chatTextCounts(t, b.svc, chatID); !reflect.DeepEqual(got, map[string]int{"hello from a": 1}) {
		t.Fatalf("B item texts after the first sync = %v", got)
	}

	// B replies and renames while offline.
	bProjects := normalizedSyncProjects(b.svc.ProjectList())
	bProjects[0].Name = "renamed on b"
	writeLocalProjects(t, b.svc, bProjects)
	appendChatText(t, b.svc, chatID, "2222222222222222", ChatAssistant, "reply from b")

	f.sync()

	assertSyncWorkspaceConverged(t, a.svc, b.svc)
	assertSyncChatItemsEqual(t, a.svc, b.svc, chatID)
	if got := a.svc.ProjectList(); len(got) != 1 || got[0].Name != "renamed on b" {
		t.Fatalf("A projects after the offline rename = %+v", got)
	}
	want := map[string]int{"hello from a": 1, "reply from b": 1}
	for _, peer := range []*localDocsService{a.svc, b.svc} {
		if got := chatTextCounts(t, peer, chatID); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s item texts after the reply = %v, want %v", peer.DeviceID(), got, want)
		}
	}
	assertSyncVVsEqual(t, a, b)
}

// TestSyncConvergenceOfflineWrites covers both peers writing projects, chats
// and messages before they ever connect, then converging in one exchange.
func TestSyncConvergenceOfflineWrites(t *testing.T) {
	f := newSyncFixture(t)
	a, b := f.peers[0], f.peers[1]

	writeLocalProjects(t, a.svc, []Project{{
		ID: "1a2b3c4d", Name: "alpha", Path: "/alpha", Created: 1762764000,
	}})
	writeLocalChats(t, a.svc, []Chat{{
		ID: "aaaaaaaa", Title: "alpha chat", ProjectID: "1a2b3c4d",
		Created: 1762764001, Updated: 1762764001000,
	}})
	appendChatText(t, a.svc, "aaaaaaaa", "aaaaaaaaaaaaaaaa", ChatUser, "offline from a")

	writeLocalProjects(t, b.svc, []Project{{
		ID: "5e6f7a8b", Name: "beta", Path: "/beta", Created: 1762764010,
	}})
	writeLocalChats(t, b.svc, []Chat{{
		ID: "bbbbbbbb", Title: "beta chat", ProjectID: "5e6f7a8b",
		Created: 1762764011, Updated: 1762764011000,
	}})
	appendChatText(t, b.svc, "bbbbbbbb", "bbbbbbbbbbbbbbbb", ChatUser, "offline from b")

	f.sync()

	assertSyncWorkspaceConverged(t, a.svc, b.svc)
	if got := len(a.svc.ProjectList()); got != 2 {
		t.Fatalf("A has %d projects after the offline writes, want 2", got)
	}
	if got := len(a.svc.ChatList()); got != 2 {
		t.Fatalf("A has %d chats after the offline writes, want 2", got)
	}
	for _, chatID := range []string{"aaaaaaaa", "bbbbbbbb"} {
		assertSyncChatItemsEqual(t, a.svc, b.svc, chatID)
		assertNoDuplicateTextChunks(t, a.svc, chatID)
		assertNoDuplicateTextChunks(t, b.svc, chatID)
	}
	if got := chatTextCounts(t, a.svc, "aaaaaaaa"); !reflect.DeepEqual(got, map[string]int{"offline from a": 1}) {
		t.Fatalf("A chat aaaaaaaa texts = %v", got)
	}
	if got := chatTextCounts(t, b.svc, "bbbbbbbb"); !reflect.DeepEqual(got, map[string]int{"offline from b": 1}) {
		t.Fatalf("B chat bbbbbbbb texts = %v", got)
	}
	assertSyncVVsEqual(t, a, b)
}

// TestSyncConvergenceDuplicateAndShuffledFrames delivers every frame twice
// and in a shuffled but causally valid order. The state must converge, no
// text chunk may be duplicated, and replaying the faulty exchange must not
// change the converged state.
func TestSyncConvergenceDuplicateAndShuffledFrames(t *testing.T) {
	f := newSyncFixture(t)
	a, b := f.peers[0], f.peers[1]

	const projectID = "1a2b3c4d"
	const chatID = "9f8e7d6c"
	writeLocalProjects(t, a.svc, []Project{{
		ID: projectID, Name: "shared", Path: "/shared", Created: 1762764000,
	}})
	writeLocalChats(t, a.svc, []Chat{{
		ID: chatID, Title: "shared chat", ProjectID: projectID,
		Created: 1762764001, Updated: 1762764001000,
	}})
	appendChatText(t, a.svc, chatID, "1111111111111111", ChatUser, "hello")
	f.sync()

	// Both sides write offline, including conflicting renames and replies in
	// the same chat, so duplicate application has real work to undo.
	aProjects := normalizedSyncProjects(a.svc.ProjectList())
	aProjects[0].Name = "renamed by a"
	writeLocalProjects(t, a.svc, aProjects)
	appendChatText(t, a.svc, chatID, "2222222222222222", ChatUser, "offline a")

	bProjects := normalizedSyncProjects(b.svc.ProjectList())
	bProjects[0].Name = "renamed by b"
	writeLocalProjects(t, b.svc, bProjects)
	appendChatText(t, b.svc, chatID, "3333333333333333", ChatAssistant, "offline b")

	f.faulty = true
	f.sync()

	assertSyncWorkspaceConverged(t, a.svc, b.svc)
	assertSyncChatItemsEqual(t, a.svc, b.svc, chatID)
	want := map[string]int{"hello": 1, "offline a": 1, "offline b": 1}
	for _, peer := range []*localDocsService{a.svc, b.svc} {
		if got := chatTextCounts(t, peer, chatID); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s item texts after the faulty sync = %v, want %v", peer.DeviceID(), got, want)
		}
		assertNoDuplicateTextChunks(t, peer, chatID)
	}

	before := snapshotSyncState(t, a.svc, chatID)
	f.sync() // still faulty: every frame is duplicated and reordered again
	after := snapshotSyncState(t, a.svc, chatID)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("a repeated faulty sync changed the state:\n before %+v\n after  %+v", before, after)
	}
	assertSyncWorkspaceConverged(t, a.svc, b.svc)
	assertSyncVVsEqual(t, a, b)
}

// TestSyncConvergenceAfterCompaction drops one side's applied ops, syncs an
// empty peer from the remaining snapshot, then writes offline on the other
// side and checks the rejection handshake still converges without losing the
// compacted history.
func TestSyncConvergenceAfterCompaction(t *testing.T) {
	f := newSyncFixture(t)
	a, b := f.peers[0], f.peers[1]

	const projectID = "1a2b3c4d"
	const chatID = "9f8e7d6c"
	writeLocalProjects(t, a.svc, []Project{{
		ID: projectID, Name: "history", Path: "/history", Created: 1762764000,
	}})
	writeLocalChats(t, a.svc, []Chat{{
		ID: chatID, Title: "compacted", ProjectID: projectID,
		Created: 1762764001, Updated: 1762764001000,
	}})
	appendChatText(t, a.svc, chatID, "1111111111111111", ChatUser, "before compaction")

	compactLocalDocForTest(t, a.svc, "workspace")
	compactLocalDocForTest(t, a.svc, "chat-"+chatID)
	if _, complete := mustSyncOpsSince(t, a.svc, "workspace", doc.VV{}); complete {
		t.Fatal("A's workspace op log was not compacted")
	}
	if _, complete := mustSyncOpsSince(t, a.svc, "chat-"+chatID, doc.VV{}); complete {
		t.Fatal("A's chat op log was not compacted")
	}

	f.sync()

	assertSyncWorkspaceConverged(t, a.svc, b.svc)
	assertSyncChatItemsEqual(t, a.svc, b.svc, chatID)
	if got := chatTextCounts(t, b.svc, chatID); !reflect.DeepEqual(got, map[string]int{"before compaction": 1}) {
		t.Fatalf("B did not materialize the compacted history: %v", got)
	}

	// B writes offline. A's compacted snapshot no longer covers B's vector,
	// so the snapshot rejection handshake must run.
	bProjects := normalizedSyncProjects(b.svc.ProjectList())
	bProjects[0].Name = "renamed after compaction"
	writeLocalProjects(t, b.svc, bProjects)
	appendChatText(t, b.svc, chatID, "2222222222222222", ChatAssistant, "after compaction")

	f.sync()

	assertSyncWorkspaceConverged(t, a.svc, b.svc)
	assertSyncChatItemsEqual(t, a.svc, b.svc, chatID)
	want := map[string]int{"before compaction": 1, "after compaction": 1}
	for _, peer := range []*localDocsService{a.svc, b.svc} {
		if got := chatTextCounts(t, peer, chatID); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s item texts after the compaction handshake = %v, want %v", peer.DeviceID(), got, want)
		}
	}
	if got := a.svc.ProjectList(); len(got) != 1 || got[0].Name != "renamed after compaction" {
		t.Fatalf("A projects after the compaction handshake = %+v", got)
	}
	assertSyncVVsEqual(t, a, b)
}

// TestSyncConvergenceRejectsWorkspaceAndSchemaMismatch checks that the engine
// refuses a foreign workspace or schema before touching either document.
func TestSyncConvergenceRejectsWorkspaceAndSchemaMismatch(t *testing.T) {
	f := newSyncFixture(t)
	a, b := f.peers[0], f.peers[1]
	writeLocalProjects(t, a.svc, []Project{{
		ID: "1a2b3c4d", Name: "p", Path: "/p", Created: 1762764000,
	}})

	snapshotPath := filepath.Join(b.dir, "workspace.snapshot.json")
	beforeFile, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatalf("read B workspace snapshot: %v", err)
	}
	_, beforeVV, err := b.store.Snapshot("workspace")
	if err != nil {
		t.Fatalf("snapshot B workspace: %v", err)
	}
	beforeProjects := b.svc.ProjectList()

	hello, err := a.engine.HelloMessage()
	if err != nil {
		t.Fatalf("A hello: %v", err)
	}
	var envelope localsync.Hello
	if err := hello.Decode(&envelope); err != nil {
		t.Fatalf("decode A hello: %v", err)
	}

	foreign := envelope
	foreign.WorkspaceID = "ffffffffffffffff"
	msg, err := localsync.NewMessage(localsync.TypeHello, foreign)
	if err != nil {
		t.Fatalf("build foreign hello: %v", err)
	}
	if _, err := b.engine.Handle(msg); err == nil {
		t.Fatal("a hello from another workspace was accepted")
	} else {
		var target *localsync.WorkspaceError
		if !errors.As(err, &target) {
			t.Fatalf("workspace mismatch error = %v, want *localsync.WorkspaceError", err)
		}
	}

	newer := envelope
	newer.Schema = doc.Schema + 1
	msg, err = localsync.NewMessage(localsync.TypeHello, newer)
	if err != nil {
		t.Fatalf("build newer-schema hello: %v", err)
	}
	if _, err := b.engine.Handle(msg); err == nil {
		t.Fatal("a hello with a newer schema was accepted")
	} else {
		var target *localsync.SchemaError
		if !errors.As(err, &target) {
			t.Fatalf("schema mismatch error = %v, want *localsync.SchemaError", err)
		}
	}

	_, afterVV, err := b.store.Snapshot("workspace")
	if err != nil {
		t.Fatalf("snapshot B workspace after rejection: %v", err)
	}
	if !reflect.DeepEqual(afterVV, beforeVV) {
		t.Fatalf("rejected hello changed B's workspace vv: %v -> %v", beforeVV, afterVV)
	}
	if got := b.svc.ProjectList(); !reflect.DeepEqual(got, beforeProjects) {
		t.Fatalf("rejected hello changed B's projects: %+v -> %+v", beforeProjects, got)
	}
	afterFile, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatalf("read B workspace snapshot after rejection: %v", err)
	}
	if !bytes.Equal(afterFile, beforeFile) {
		t.Fatal("rejected hello rewrote B's on-disk workspace snapshot")
	}
}

// TestSyncStoreAdapterDocsList pins the adapter's announcement scope: the
// workspace first, then non-deleted chat documents that have a live workspace
// row and can be snapshotted. An orphan document without a row is not
// announced; the workspace row is what authorizes a chat document.
func TestSyncStoreAdapterDocsList(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const (
		keptChat   = "aaaaaaaa"
		orphanChat = "bbbbbbbb"
		goneChat   = "cccccccc"
	)
	writeLocalChats(t, svc, []Chat{
		{ID: keptChat, Title: "kept", Created: 1762764000, Updated: 1762764000000},
		{ID: goneChat, Title: "gone", Created: 1762764001, Updated: 1762764001000},
	})
	appendChatText(t, svc, keptChat, "1111111111111111", ChatUser, "kept")
	// An orphan document written before its workspace row existed.
	appendChatText(t, svc, orphanChat, "2222222222222222", ChatUser, "orphan")
	writeLocalChats(t, svc, []Chat{
		{ID: keptChat, Title: "kept", Created: 1762764000, Updated: 1762764000000},
	})

	store := newLocalSyncStore(svc, false)
	ids, err := store.Docs()
	if err != nil {
		t.Fatalf("Docs: %v", err)
	}
	want := []string{"workspace", "chat-" + keptChat}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("Docs = %v, want %v", ids, want)
	}
}

// assertSyncVVsEqual asserts that every announced document has the same
// version vector on both peers. Equal projections alone can hide an op that
// only one side still holds.
func assertSyncVVsEqual(t *testing.T, a, b *syncPeer) {
	t.Helper()
	ids := make(map[string]bool)
	for _, peer := range []*syncPeer{a, b} {
		list, err := peer.store.Docs()
		if err != nil {
			t.Fatalf("%s list documents: %v", peer.name, err)
		}
		for _, id := range list {
			ids[id] = true
		}
	}
	for id := range ids {
		_, vvA, err := a.store.Snapshot(id)
		if err != nil {
			t.Fatalf("%s snapshot %s: %v", a.name, id, err)
		}
		_, vvB, err := b.store.Snapshot(id)
		if err != nil {
			t.Fatalf("%s snapshot %s: %v", b.name, id, err)
		}
		if !reflect.DeepEqual(vvA, vvB) {
			t.Fatalf("%s version vectors diverged: %v vs %v", id, vvA, vvB)
		}
	}
}

// TestSyncConvergenceChunkedPull drives a response through sync.chunk with a
// small pull cap. The driver must reassemble the inner message so the final
// ack is routed like an unchunked response.
func TestSyncConvergenceChunkedPull(t *testing.T) {
	f := newSyncFixture(t)
	a, b := f.peers[0], f.peers[1]

	const projectID = "1a2b3c4d"
	const chatID = "9f8e7d6c"
	writeLocalProjects(t, a.svc, []Project{{
		ID: projectID, Name: "chunked", Path: "/chunked", Created: 1762764000,
	}})
	writeLocalChats(t, a.svc, []Chat{{
		ID: chatID, Title: "chunked", ProjectID: projectID,
		Created: 1762764001, Updated: 1762764001000,
	}})
	appendChatText(t, a.svc, chatID, "1111111111111111", ChatUser,
		strings.Repeat("chunked response ", 40))

	// B also writes offline, so routing the final ack of a chunked response
	// back into a push of B's own ops is required for convergence.
	writeLocalProjects(t, b.svc, []Project{{
		ID: "5e6f7a8b", Name: "offline", Path: "/offline", Created: 1762764002,
	}})
	appendChatText(t, b.svc, chatID, "2222222222222222", ChatAssistant, "offline from b")

	f.pullMaxBytes = 64
	f.sync()

	assertSyncWorkspaceConverged(t, a.svc, b.svc)
	assertSyncChatItemsEqual(t, a.svc, b.svc, chatID)
	assertSyncVVsEqual(t, a, b)
	if f.chunks == 0 {
		t.Fatal("the exchange never exercised sync.chunk")
	}
	want := map[string]int{
		strings.Repeat("chunked response ", 40): 1,
		"offline from b":                        1,
	}
	for _, peer := range []*localDocsService{a.svc, b.svc} {
		if got := chatTextCounts(t, peer, chatID); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s item texts after the chunked pull = %v, want %v", peer.DeviceID(), got, want)
		}
	}
	if got := len(b.svc.ProjectList()); got != 2 {
		t.Fatalf("B has %d projects after the chunked pull, want 2", got)
	}
}

// TestSyncConvergenceFaultyAfterCompaction compacts both peers after a
// converged sync, then writes on one side and replays every frame twice in a
// shuffled order. One-sided divergence must still settle through the snapshot
// rejection handshake.
func TestSyncConvergenceFaultyAfterCompaction(t *testing.T) {
	f := newSyncFixture(t)
	a, b := f.peers[0], f.peers[1]

	const projectID = "1a2b3c4d"
	const chatID = "9f8e7d6c"
	writeLocalProjects(t, a.svc, []Project{{
		ID: projectID, Name: "compacted", Path: "/compacted", Created: 1762764000,
	}})
	writeLocalChats(t, a.svc, []Chat{{
		ID: chatID, Title: "compacted", ProjectID: projectID,
		Created: 1762764001, Updated: 1762764001000,
	}})
	appendChatText(t, a.svc, chatID, "1111111111111111", ChatUser, "before")
	f.sync()
	assertSyncVVsEqual(t, a, b)

	compactLocalDocForTest(t, a.svc, "workspace")
	compactLocalDocForTest(t, a.svc, "chat-"+chatID)
	compactLocalDocForTest(t, b.svc, "workspace")
	compactLocalDocForTest(t, b.svc, "chat-"+chatID)

	aProjects := normalizedSyncProjects(a.svc.ProjectList())
	aProjects[0].Name = "after compaction"
	writeLocalProjects(t, a.svc, aProjects)
	appendChatText(t, a.svc, chatID, "2222222222222222", ChatAssistant, "after")

	f.faulty = true
	f.sync()

	assertSyncWorkspaceConverged(t, a.svc, b.svc)
	assertSyncChatItemsEqual(t, a.svc, b.svc, chatID)
	assertSyncVVsEqual(t, a, b)
	want := map[string]int{"before": 1, "after": 1}
	for _, peer := range []*localDocsService{a.svc, b.svc} {
		if got := chatTextCounts(t, peer, chatID); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s item texts after the faulty compaction sync = %v, want %v",
				peer.DeviceID(), got, want)
		}
	}
}

// TestSyncFixtureStaleSnapshotRejectionRecovers drives finishAck's recovery
// path directly: a snapshot sent outside a pull is rejected by a receiver
// whose log was cleared by a newer snapshot import, so it has no ops to push.
// The driver must send the receiver's snapshot back instead of failing.
func TestSyncFixtureStaleSnapshotRejectionRecovers(t *testing.T) {
	f := newSyncFixture(t)
	a, b := f.peers[0], f.peers[1]

	writeLocalProjects(t, a.svc, []Project{{
		ID: "1a2b3c4d", Name: "stale", Path: "/stale", Created: 1762764000,
	}})
	f.sync()

	staleData, staleVV, err := a.store.Snapshot("workspace")
	if err != nil {
		t.Fatalf("capture stale snapshot: %v", err)
	}
	projects := normalizedSyncProjects(a.svc.ProjectList())
	projects[0].Name = "newer"
	writeLocalProjects(t, a.svc, projects)
	newerData, newerVV, err := a.store.Snapshot("workspace")
	if err != nil {
		t.Fatalf("capture newer snapshot: %v", err)
	}
	// B imports the newer snapshot, which clears its log: its vector is ahead
	// of the stale snapshot but it has no ops to serve the sender.
	if err := b.store.ImportSnapshot("workspace", newerData); err != nil {
		t.Fatalf("import newer snapshot on B: %v", err)
	}
	if !reflect.DeepEqual(b.svc.workspace.VV, newerVV) {
		t.Fatalf("B vv = %v, want %v", b.svc.workspace.VV, newerVV)
	}

	f.pending = make(map[string]bool)
	f.awaiting = make(map[string]bool)
	f.pushed = make(map[string]pushedSnapshot)
	f.resend = make(map[string]int)
	f.attempts = make(map[string]int)

	msg, err := localsync.NewMessage(localsync.TypeSnapshot, localsync.Snapshot{
		Doc: "workspace", VV: staleVV, Data: staleData, SenderComplete: true,
	})
	if err != nil {
		t.Fatalf("build stale snapshot: %v", err)
	}
	f.pushed[frameKey(0, "workspace")] = pushedSnapshot{to: 1, vv: staleVV}
	f.enqueue(1, msg)
	f.pump()

	assertSyncWorkspaceConverged(t, a.svc, b.svc)
	assertSyncVVsEqual(t, a, b)
}
