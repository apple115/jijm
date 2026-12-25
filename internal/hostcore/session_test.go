package hostcore

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/engine"
	"jijm/internal/localstore"
	"jijm/internal/model"
	"jijm/internal/remote"
	"jijm/internal/sshlogs"
)

type sessionLoop struct {
	ch   chan func()
	quit chan struct{}
	done chan struct{}
	once sync.Once
}

func newSessionLoop() *sessionLoop {
	l := &sessionLoop{ch: make(chan func(), 128), quit: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(l.done)
		for {
			select {
			case <-l.quit:
				return
			case fn := <-l.ch:
				fn()
			}
		}
	}()
	return l
}

func (l *sessionLoop) post(fn func()) {
	if fn == nil {
		return
	}
	select {
	case l.ch <- fn:
	case <-l.quit:
	}
}

func (l *sessionLoop) do(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	l.post(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("session loop callback did not run")
	}
}

func (l *sessionLoop) stop() {
	l.once.Do(func() { close(l.quit) })
	<-l.done
}

type fakeRuntimeChat struct {
	events     chan engine.Event
	mu         sync.Mutex
	texts      []string
	images     [][]engine.Image
	interrupts int
	closed     bool
	hold       bool
	ended      bool
	failNext   bool
	botRequest *engine.Event
	botReply   bool
	botResults []fakeBotResult
	decisions  []fakeDecision
}

type fakeBotResult struct {
	id      int
	ok      bool
	payload string
	errText string
}

type fakeDecision struct {
	id    int
	allow bool
}

func newFakeRuntimeChat(sessionID string) *fakeRuntimeChat {
	return newFakeRuntimeChatForEngine(engine.Claude, sessionID)
}

func newFakeRuntimeChatForEngine(id engine.ID, sessionID string) *fakeRuntimeChat {
	f := &fakeRuntimeChat{events: make(chan engine.Event, 32)}
	f.events <- engine.Event{Kind: engine.Started, SessionID: sessionID, EngineSession: id != engine.Claude}
	return f
}

func (f *fakeRuntimeChat) Send(ctx context.Context, text string, images ...engine.Image) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	f.texts = append(f.texts, text)
	f.images = append(f.images, images)
	replyID := "as:msg-" + strconv.Itoa(len(f.texts)) + ":0"
	request := f.botRequest
	hold := f.hold
	fail := f.failNext
	f.failNext = false
	f.mu.Unlock()
	if request != nil {
		f.events <- *request
		return nil
	}
	f.events <- engine.Event{Kind: engine.TextFinal, ReplyID: replyID, Text: "reply to " + text}
	if fail {
		f.events <- engine.Event{Kind: engine.Ended, IsError: true, Subtype: "error", Errors: []string{"fake failure"}}
		return nil
	}
	if hold {
		f.mu.Lock()
		f.ended = true
		f.mu.Unlock()
		return nil
	}
	f.events <- engine.Event{Kind: engine.Ended}
	return nil
}

func (f *fakeRuntimeChat) release() {
	f.events <- engine.Event{Kind: engine.Ended}
}

func (f *fakeRuntimeChat) BotResult(requestID int, ok bool, payload json.RawMessage, errText string) error {
	f.mu.Lock()
	f.botResults = append(f.botResults, fakeBotResult{id: requestID, ok: ok, payload: string(payload), errText: errText})
	reply := f.botReply
	f.mu.Unlock()
	if reply {
		f.events <- engine.Event{Kind: engine.TextFinal, ReplyID: "as:msg-bot:0", Text: "bot handled"}
		f.events <- engine.Event{Kind: engine.Ended}
	}
	return nil
}

func (f *fakeRuntimeChat) Interrupt(context.Context) error {
	f.mu.Lock()
	f.interrupts++
	f.mu.Unlock()
	return nil
}

func (f *fakeRuntimeChat) Decide(requestID int, allow bool) error {
	f.mu.Lock()
	f.decisions = append(f.decisions, fakeDecision{id: requestID, allow: allow})
	f.mu.Unlock()
	return nil
}

func (f *fakeRuntimeChat) Answer(int, map[string]string) error { return nil }

func (f *fakeRuntimeChat) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.events)
	}
	return nil
}

func (f *fakeRuntimeChat) sendEvent(ev engine.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	f.events <- ev
}

func (f *fakeRuntimeChat) Events() <-chan engine.Event { return f.events }

func (f *fakeRuntimeChat) textsSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.texts...)
}

func openRuntimeService(t *testing.T) *localstore.Service {
	t.Helper()
	svc, err := localstore.OpenService(t.TempDir())
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func createRuntimeChat(t *testing.T, svc *localstore.Service, id string) core.Chat {
	t.Helper()
	now := time.Now()
	meta := core.Chat{ID: id, Title: "runtime", Created: now.Unix(), Updated: now.UnixMilli(), AutoTitle: true}
	if err := svc.CreateChatRow(meta); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	return meta
}

func createProjectChat(t *testing.T, svc *localstore.Service, chatID, projectID, role string) core.Chat {
	t.Helper()
	now := time.Now()
	meta := core.Chat{ID: chatID, Title: "runtime", ProjectID: projectID, Role: role, Created: now.Unix(), Updated: now.UnixMilli(), AutoTitle: true}
	if err := svc.CreateChatRow(meta); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	return meta
}

type testEngineAdapter struct{}

func (testEngineAdapter) Open(ctx context.Context, id model.EngineID, opts core.EngineOptions) (core.Turn, error) {
	return engine.Open(ctx, id, opts)
}

func (testEngineAdapter) CapabilitiesFor(id model.EngineID) model.EngineCapabilities {
	return engine.CapabilitiesFor(id)
}

func (testEngineAdapter) DiscoverModels(ctx context.Context, id model.EngineID, cwd string) ([]model.EngineModel, error) {
	return engine.DiscoverModels(ctx, id, cwd)
}

func init() {
	engine.SetClaudeStarter(testClaudeStarter{})
	engine.SetNativeFactory(testNativeFactory{})
	SetSyncStoreFactory(testSyncStoreFactory{})
	SetTransportFactory(testTransportFactory{})
	SetServerFactory(testServerFactory{})
	SetFileWriterFactory(func(delay time.Duration) core.AsyncFileWriter {
		return localstore.NewAsyncFileWriter(delay)
	})
}

type testSyncStoreFactory struct{}

func (testSyncStoreFactory) NewSyncStore(docs core.DocService, boundOnly bool) core.SyncStore {
	return localstore.NewSyncStore(docs.(*localstore.Service), boundOnly)
}

func (testSyncStoreFactory) NewClientSyncStore(docs core.DocService, hostID string, beginApply, endApply func()) core.SyncStore {
	return localstore.NewClientSyncStore(docs.(*localstore.Service), hostID, beginApply, endApply)
}

type testClaudeStarter struct{}

func (testClaudeStarter) Start(ctx context.Context, opts core.ClaudeOptions) (core.ClaudeSession, error) {
	return claude.Start(ctx, opts)
}

func (testClaudeStarter) StartBot(ctx context.Context, opts core.ClaudeOptions) (core.ClaudeBotSession, error) {
	return claude.StartBot(ctx, opts)
}

func (testClaudeStarter) LocalModels() []model.ClaudeModelInfo { return claude.LocalModels() }

type testNativeFactory struct{}

func (testNativeFactory) Models(ctx context.Context, id model.EngineID, cwd string) ([]model.ChatModel, error) {
	switch id {
	case model.Codex:
		return chatengine.CodexEngine{}.Models(ctx, cwd)
	case model.Agy:
		return chatengine.AgyEngine{}.Models(ctx, cwd)
	case model.Pi:
		return chatengine.PiEngine{}.Models(ctx, cwd)
	default:
		return nil, model.ErrEngineUnsupported
	}
}

func (testNativeFactory) OpenNativeSession(ctx context.Context, id model.EngineID, path string, opts core.ClaudeOptions, resume, handoff string) (core.NativeSession, error) {
	var native chatengine.Engine
	switch id {
	case model.Agy:
		native = chatengine.AgyEngine{Path: path}
	case model.Codex:
		native = chatengine.CodexEngine{Path: path}
	case model.Pi:
		native = chatengine.PiEngine{Path: path}
	default:
		return nil, model.ErrEngineUnsupported
	}
	return chatengine.OpenNativeSessionEngine(ctx, id, native, opts, resume, handoff)
}

type testSSHLogsAdapter struct{}

func (testSSHLogsAdapter) StartBridge(ctx context.Context, filename, project, chat string, allowed func(context.Context) bool) (string, func(), error) {
	return sshlogs.StartBridge(ctx, filename, project, chat, allowed)
}

func (testSSHLogsAdapter) ListActive(filename, project string) (bool, error) {
	resources, err := sshlogs.List(filename, project)
	if err != nil {
		return false, err
	}
	for _, resource := range resources {
		if resource.Active() {
			return true, nil
		}
	}
	return false, nil
}

func writeSSHResource(t *testing.T, settings, projectID string) {
	t.Helper()
	cfg := map[string]any{
		"projects": map[string]any{
			projectID: map[string]any{
				"srv": sshlogs.Resource{
					SSHTarget: sshlogs.Target{Address: "127.0.0.1:22", User: "root", Fingerprint: "SHA256:" + base64Raw32()},
					Sources:   map[string]sshlogs.Source{"app": {File: "/var/log/app.log"}},
				},
			},
		},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal ssh config: %v", err)
	}
	path := filepath.Join(filepath.Dir(settings), "ssh-logs.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write ssh config: %v", err)
	}
}

func base64Raw32() string {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i + 1)
	}
	return base64.RawStdEncoding.EncodeToString(raw)
}

func swapStartRuntimeSession(fn func(context.Context, runtimeStart) (chatSession, error)) func() {
	runtimeSessionHookMu.Lock()
	old := startRuntimeSession
	startRuntimeSession = fn
	runtimeSessionHookMu.Unlock()
	return func() {
		runtimeSessionHookMu.Lock()
		startRuntimeSession = old
		runtimeSessionHookMu.Unlock()
	}
}

type fakeLog[T any] struct {
	mu    sync.Mutex
	items []T
}

func (l *fakeLog[T]) add(v T) {
	l.mu.Lock()
	l.items = append(l.items, v)
	l.mu.Unlock()
}

func (l *fakeLog[T]) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.items)
}

func (l *fakeLog[T]) at(i int) T {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.items[i]
}

func (l *fakeLog[T]) snapshot() []T {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]T(nil), l.items...)
}

type runtimeStartLog struct {
	mu    sync.Mutex
	items []runtimeStart
}

func (l *runtimeStartLog) add(start runtimeStart) {
	l.mu.Lock()
	l.items = append(l.items, start)
	l.mu.Unlock()
}

func (l *runtimeStartLog) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.items)
}

func (l *runtimeStartLog) at(i int) runtimeStart {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.items[i]
}

func (l *runtimeStartLog) snapshot() []runtimeStart {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]runtimeStart(nil), l.items...)
}

func newFakeSessionRuntime(t *testing.T, svc *localstore.Service, loop *sessionLoop) (*ChatRuntime, *fakeLog[*fakeRuntimeChat], *runtimeStartLog) {
	t.Helper()
	fakes := &fakeLog[*fakeRuntimeChat]{}
	starts := &runtimeStartLog{}
	t.Cleanup(swapStartRuntimeSession(func(_ context.Context, start runtimeStart) (chatSession, error) {
		starts.add(start)
		fake := newFakeRuntimeChatForEngine(start.id, "sess-runtime")
		fakes.add(fake)
		return fake, nil
	}))
	r := NewChatRuntime(SessionConfig{
		Docs:     svc,
		Context:  context.Background(),
		Post:     loop.post,
		Cwd:      t.TempDir(),
		Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice:   func(string, bool) {},
		SSHLogs:  testSSHLogsAdapter{},
	})
	return r, fakes, starts
}

func waitRuntime(t *testing.T, loop *sessionLoop, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var ok bool
		loop.do(t, func() { ok = cond() })
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func stateItems(t *testing.T, r *ChatRuntime, chatID string) []core.ChatItem {
	t.Helper()
	for _, state := range r.ListState() {
		if state.Meta.ID == chatID {
			return state.Items
		}
	}
	return nil
}

func hasAssistant(items []core.ChatItem, text string) bool {
	for _, item := range items {
		if item.Kind == core.ChatAssistant && item.Text == text {
			return true
		}
	}
	return false
}

func TestChatRuntimeInlineSendPersistsAssistantText(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "11111111")
	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, starts := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "hello", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop, "assistant reply", func() bool {
		return hasAssistant(stateItems(t, r, meta.ID), "reply to hello")
	})
	if starts.len() != 1 || starts.at(0).opts.SystemPrompt == "" {
		t.Fatalf("session options = %+v", starts.snapshot())
	}
	if got := fakes.at(0).textsSnapshot(); len(got) != 1 || got[0] != "hello" {
		t.Fatalf("sidecar turns = %v", got)
	}
	items, err := svc.LoadChatItems(meta.ID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	if !hasAssistant(items, "reply to hello") {
		t.Fatalf("assistant text was not persisted: %+v", items)
	}
}

func TestChatRuntimeSendImageBlobRefUsesUploadedBytes(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "11111112")
	raw := []byte("\x89PNG\r\n\x1a\nblob-backed-picture")
	id, err := svc.PutBlob(raw)
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "look at this", "", []remote.ChatImageUpload{{
			BlobID: id, Name: "shot.jpg", MediaType: "image/jpeg",
		}}, nil); err != nil {
			t.Errorf("Send blob ref: %v", err)
		}
	})
	waitRuntime(t, loop, "reply to blob-backed turn", func() bool {
		return hasAssistant(stateItems(t, r, meta.ID), "reply to look at this")
	})
	fake := fakes.at(0)
	fake.mu.Lock()
	got := append([]engine.Image(nil), fake.images[0]...)
	fake.mu.Unlock()
	if len(got) != 1 || got[0].MediaType != "image/jpeg" || string(got[0].Data) != string(raw) {
		t.Fatalf("engine images = %+v, want uploaded blob bytes", got)
	}
	items, err := svc.LoadChatItems(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	var user *core.ChatItem
	for i := range items {
		if items[i].Kind == core.ChatUser {
			user = &items[i]
			break
		}
	}
	if user == nil || len(user.Images) != 1 || user.Images[0].BlobID != id {
		t.Fatalf("stored user item = %+v, want blob ref %s", items, id)
	}
}

func TestChatRuntimeSendImageBlobRefMissingIsRetryable(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "11111113")
	loop := newSessionLoop()
	defer loop.stop()
	r, _, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	missing := strings.Repeat("a", 64)
	var err error
	loop.do(t, func() {
		err = r.Send(meta.ID, "not uploaded yet", "", []remote.ChatImageUpload{{
			BlobID: missing, Name: "shot.jpg", MediaType: "image/jpeg",
		}}, nil)
	})
	if !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("Send with missing blob = %v, want ErrNotReady", err)
	}
	items, loadErr := svc.LoadChatItems(meta.ID)
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	if len(items) != 0 {
		t.Fatalf("missing blob still persisted a row: %+v", items)
	}
}

func TestChatRuntimeSendsQueuedFollowUpsTogether(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "11111111")
	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "first", "", nil, nil); err != nil {
			t.Error(err)
		}
	})
	waitRuntime(t, loop, "first prompt", func() bool {
		return hasAssistant(stateItems(t, r, meta.ID), "reply to first")
	})
	fake := fakes.at(0)
	fake.mu.Lock()
	fake.hold = true
	fake.mu.Unlock()

	loop.do(t, func() {
		if err := r.Send(meta.ID, "running", "", nil, nil); err != nil {
			t.Error(err)
		}
		for i, input := range []string{"follow-up one", "follow-up two", "/review", "after command"} {
			var images []remote.ChatImageUpload
			if i < 2 {
				images = []remote.ChatImageUpload{{Name: "a.png", MediaType: "image/png", Data: []byte("\x89PNG\r\n\x1a\n" + input)}}
			}
			if err := r.Send(meta.ID, input, "", images, nil); err != nil {
				t.Errorf("Send %q: %v", input, err)
			}
		}
	})
	if got := fake.textsSnapshot(); !slices.Equal(got, []string{"first", "running"}) {
		t.Fatalf("engine prompts while busy = %q", got)
	}
	var queued, dispatched remote.ChatSnapshot
	loop.do(t, func() {
		var err error
		queued, err = r.Chat(meta.ID)
		if err != nil {
			t.Error(err)
		}
	})
	fake.release()
	waitRuntime(t, loop, "next prompt", func() bool { return len(fake.textsSnapshot()) == 3 })
	loop.do(t, func() {
		var err error
		dispatched, err = r.Chat(meta.ID)
		if err != nil {
			t.Error(err)
		}
	})
	queuedTexts := func(snapshot remote.ChatSnapshot) []string {
		var texts []string
		for _, item := range snapshot.Items {
			if item.Kind == "user" && item.ExecState == "queued" {
				texts = append(texts, item.Text)
			}
		}
		return texts
	}
	if got, want := queuedTexts(queued), []string{"follow-up one", "follow-up two", "/review", "after command"}; !slices.Equal(got, want) {
		t.Errorf("waiting rows before dispatch = %q, want %q", got, want)
	}
	if got, want := queuedTexts(dispatched), []string{"/review", "after command"}; !slices.Equal(got, want) {
		t.Errorf("waiting rows after dispatch = %q, want %q", got, want)
	}
	if dispatched.Version <= queued.Version {
		t.Errorf("dispatch did not advance the snapshot version: %d to %d", queued.Version, dispatched.Version)
	}
	const batchedPrompt = "follow-up one\n[Attached image 1]\n\nfollow-up two\n[Attached image 2]"
	if got := fake.textsSnapshot()[2]; got != batchedPrompt {
		t.Fatalf("next engine prompt = %q, want both queued follow-ups in order", got)
	}
	fake.mu.Lock()
	images := fake.images[2]
	fake.hold = false
	fake.mu.Unlock()
	if len(images) != 2 || string(images[0].Data) != "\x89PNG\r\n\x1a\nfollow-up one" || string(images[1].Data) != "\x89PNG\r\n\x1a\nfollow-up two" {
		t.Fatalf("batch attachments = %q, want both user images in order", images)
	}
	fake.release()
	waitRuntime(t, loop, "command and following prompt", func() bool {
		return hasAssistant(stateItems(t, r, meta.ID), "reply to after command")
	})
	if got := fake.textsSnapshot()[3:]; !slices.Equal(got, []string{"/review", "after command"}) {
		t.Fatalf("engine prompts after the batch = %q", got)
	}

	items, err := svc.LoadChatItems(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	var userInputs []string
	var lastFollowUpID, replyTo string
	for _, item := range items {
		if item.Kind == core.ChatUser {
			userInputs = append(userInputs, item.Text)
			if item.Text == "follow-up two" {
				lastFollowUpID = item.DocID
			}
		}
		if item.Kind == core.ChatAssistant && item.Text == "reply to "+batchedPrompt {
			replyTo = item.ReplyTo
		}
	}
	if want := []string{"first", "running", "follow-up one", "follow-up two", "/review", "after command"}; !slices.Equal(userInputs, want) {
		t.Fatalf("persisted user inputs = %q, want %q", userInputs, want)
	}
	if lastFollowUpID == "" || replyTo != lastFollowUpID {
		t.Fatalf("batched reply points to %q, want the last follow-up %q", replyTo, lastFollowUpID)
	}
}

func TestChatRuntimeCommandDiscoveryStartsSidecarForEmptyChat(t *testing.T) {
	svc := openRuntimeService(t)
	loop := newSessionLoop()
	defer loop.stop()

	started := make(chan *fakeRuntimeChat, 4)
	t.Cleanup(swapStartRuntimeSession(func(context.Context, runtimeStart) (chatSession, error) {
		fake := newFakeRuntimeChat("sess-runtime")
		started <- fake
		return fake, nil
	}))

	r := NewChatRuntime(SessionConfig{
		Docs:     svc,
		Context:  context.Background(),
		Post:     loop.post,
		Cwd:      t.TempDir(),
		Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice:   func(string, bool) {},
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	var chatID string
	loop.do(t, func() {
		id, err := r.NewChat("")
		if err != nil {
			t.Fatalf("NewChat: %v", err)
		}
		chatID = id
	})

	var loaded bool
	loop.do(t, func() {
		snapshot, err := r.ChatCommandsSnapshot(chatID)
		if err != nil {
			t.Errorf("ChatCommandsSnapshot: %v", err)
			return
		}
		loaded = snapshot.Loaded
	})
	if loaded {
		t.Fatalf("empty chat reported its commands loaded before the sidecar started")
	}

	loop.do(t, func() {
		if err := r.RefreshChatCommands(chatID); err != nil {
			t.Errorf("RefreshChatCommands: %v", err)
		}
	})

	var fake *fakeRuntimeChat
	select {
	case fake = <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("RefreshChatCommands did not start the sidecar for an empty chat")
	}
	fake.events <- engine.Event{Kind: engine.Commands, Commands: []engine.Command{{Name: "review", Description: "review changes"}}}
	fake.events <- engine.Event{Kind: engine.Models, Models: []engine.Model{{Value: "opus", DisplayName: "Opus"}}}

	waitRuntime(t, loop, "host models after command discovery", func() bool {
		settings, err := r.ChatSettings(chatID)
		return err == nil && settings.ModelsLoaded
	})
	var names []string
	loop.do(t, func() {
		snapshot, err := r.ChatCommandsSnapshot(chatID)
		if err != nil {
			t.Errorf("ChatCommandsSnapshot: %v", err)
			return
		}
		if !snapshot.Loaded {
			t.Errorf("commands did not report loaded after discovery")
		}
		for _, command := range snapshot.Commands {
			names = append(names, command.Name)
		}
	})
	if len(names) != 2 || names[0] != "btw" || names[1] != "review" {
		t.Fatalf("commands after discovery = %v", names)
	}
}

type idleCommandRefresherChat struct {
	*fakeRuntimeChat
	refreshCalls int
}

func newIdleCommandRefresherChat() *idleCommandRefresherChat {
	return &idleCommandRefresherChat{fakeRuntimeChat: &fakeRuntimeChat{events: make(chan engine.Event, 8)}}
}

func (f *idleCommandRefresherChat) RefreshCommands() error {
	f.mu.Lock()
	f.refreshCalls++
	f.mu.Unlock()
	f.sendEvent(engine.Event{
		Kind:     engine.Commands,
		Commands: []engine.Command{{Name: "review", Description: "review changes"}},
	})
	return nil
}

func TestChatRuntimeCommandDiscoveryRefreshesIdleSidecar(t *testing.T) {
	svc := openRuntimeService(t)
	loop := newSessionLoop()
	defer loop.stop()

	started := make(chan *idleCommandRefresherChat, 4)
	t.Cleanup(swapStartRuntimeSession(func(context.Context, runtimeStart) (chatSession, error) {
		fake := newIdleCommandRefresherChat()
		started <- fake
		return fake, nil
	}))

	r := NewChatRuntime(SessionConfig{
		Docs:     svc,
		Context:  context.Background(),
		Post:     loop.post,
		Cwd:      t.TempDir(),
		Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice:   func(string, bool) {},
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	var chatID string
	loop.do(t, func() {
		id, err := r.NewChat("")
		if err != nil {
			t.Fatalf("NewChat: %v", err)
		}
		chatID = id
	})
	loop.do(t, func() {
		if err := r.RefreshChatCommands(chatID); err != nil {
			t.Fatalf("RefreshChatCommands: %v", err)
		}
	})

	var fake *idleCommandRefresherChat
	select {
	case fake = <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("RefreshChatCommands did not start the sidecar for an idle chat")
	}
	waitRuntime(t, loop, "idle sidecar commands", func() bool {
		snap, err := r.ChatCommandsSnapshot(chatID)
		return err == nil && snap.Loaded
	})
	var names []string
	loop.do(t, func() {
		snap, err := r.ChatCommandsSnapshot(chatID)
		if err != nil {
			t.Fatalf("ChatCommandsSnapshot: %v", err)
		}
		for _, command := range snap.Commands {
			names = append(names, command.Name)
		}
	})
	if len(names) != 2 || names[0] != "btw" || names[1] != "review" {
		t.Fatalf("commands after idle discovery = %v", names)
	}
	fake.mu.Lock()
	calls := fake.refreshCalls
	fake.mu.Unlock()
	if calls != 1 {
		t.Fatalf("RefreshCommands calls = %d, want 1", calls)
	}
}

type unsupportedCommandRefresherChat struct {
	*fakeRuntimeChat
}

func (f *unsupportedCommandRefresherChat) RefreshCommands() error { return model.ErrEngineUnsupported }

func TestChatRuntimeCommandsUnsupportedEngineLoadsBuiltins(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "eeeeeeee")
	loop := newSessionLoop()
	defer loop.stop()
	r := NewChatRuntime(SessionConfig{
		Docs:     svc,
		Context:  context.Background(),
		Post:     loop.post,
		Cwd:      t.TempDir(),
		Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice:   func(string, bool) {},
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	fake := &unsupportedCommandRefresherChat{fakeRuntimeChat: &fakeRuntimeChat{events: make(chan engine.Event, 8)}}
	loop.do(t, func() {
		c := r.chat(meta.ID)
		c.orch = fake
		c.ready = true
		r.readEvents(c, fake, c.gen)
		if err := r.RefreshChatCommands(meta.ID); err != nil {
			t.Fatalf("RefreshChatCommands: %v", err)
		}
	})
	waitRuntime(t, loop, "unsupported engine commands loaded", func() bool {
		snap, err := r.ChatCommandsSnapshot(meta.ID)
		return err == nil && snap.Loaded && snap.Error == ""
	})
	loop.do(t, func() {
		snap, err := r.ChatCommandsSnapshot(meta.ID)
		if err != nil {
			t.Fatalf("ChatCommandsSnapshot: %v", err)
		}
		if len(snap.Commands) != 1 || snap.Commands[0].Name != "btw" {
			t.Fatalf("commands = %+v", snap.Commands)
		}
	})
}

func TestChatRuntimeRefreshChatCommandsOnLiveIdleSession(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "cccccccc")
	loop := newSessionLoop()
	defer loop.stop()
	r := NewChatRuntime(SessionConfig{
		Docs:     svc,
		Context:  context.Background(),
		Post:     loop.post,
		Cwd:      t.TempDir(),
		Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice:   func(string, bool) {},
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	fake := newIdleCommandRefresherChat()
	loop.do(t, func() {
		c := r.chat(meta.ID)
		c.orch = fake
		c.ready = false
		r.readEvents(c, fake, c.gen)
		if err := r.RefreshChatCommands(meta.ID); err != nil {
			t.Fatalf("RefreshChatCommands: %v", err)
		}
	})
	waitRuntime(t, loop, "idle live session commands", func() bool {
		snap, err := r.ChatCommandsSnapshot(meta.ID)
		return err == nil && snap.Loaded
	})
	fake.mu.Lock()
	calls := fake.refreshCalls
	fake.mu.Unlock()
	if calls != 1 {
		t.Fatalf("RefreshCommands calls = %d, want 1", calls)
	}
}

func TestChatRuntimePhoneItemSendMarksDurableExec(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "22222222")
	itemID, err := svc.AppendChatItem(meta.ID, core.ChatItem{Kind: core.ChatUser, Text: "retry me"})
	if err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	loop := newSessionLoop()
	defer loop.stop()
	r, _, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "retry me", itemID, nil, nil); err != nil {
			t.Fatalf("Send item: %v", err)
		}
	})
	waitRuntime(t, loop, "phone item done", func() bool {
		state, exists, err := svc.ChatItemExec(meta.ID, itemID)
		return err == nil && exists && state == "done"
	})
	waitRuntime(t, loop, "phone reply", func() bool {
		return hasAssistant(stateItems(t, r, meta.ID), "reply to retry me")
	})
}

func TestChatRuntimeSettlesQueuedDocumentTurn(t *testing.T) {
	host := openRuntimeService(t)
	phone := openRuntimeService(t)
	meta := createRuntimeChat(t, host, "33333333")
	createRuntimeChat(t, phone, meta.ID)
	itemID, err := phone.AppendChatItem(meta.ID, core.ChatItem{Kind: core.ChatUser, Text: "from the phone", ExecState: "queued"})
	if err != nil {
		t.Fatalf("phone AppendChatItem: %v", err)
	}
	ops, complete, err := phone.SyncOpsSince("chat-"+meta.ID, doc.VV{})
	if err != nil || !complete {
		t.Fatalf("phone SyncOpsSince: complete=%v err=%v", complete, err)
	}
	if err := host.SyncApply("chat-"+meta.ID, ops); err != nil {
		t.Fatalf("host SyncApply: %v", err)
	}

	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, _ := newFakeSessionRuntime(t, host, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)
	loop.do(t, func() { r.DocumentsChanged("chat-" + meta.ID) })

	waitRuntime(t, loop, "document turn done", func() bool {
		state, exists, err := host.ChatItemExec(meta.ID, itemID)
		return err == nil && exists && state == "done"
	})
	if got := fakes.at(0).textsSnapshot(); len(got) != 1 || got[0] != "from the phone" {
		t.Fatalf("document turn text = %v", got)
	}
	items, err := host.LoadChatItems(meta.ID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	if !hasAssistant(items, "reply to from the phone") {
		t.Fatalf("document assistant reply missing: %+v", items)
	}
}

func TestChatRuntimeWaitsForMissingBlobThenRuns(t *testing.T) {
	host := openRuntimeService(t)
	phone := openRuntimeService(t)
	meta := createRuntimeChat(t, host, "44444444")
	createRuntimeChat(t, phone, meta.ID)
	image := []byte("\x89PNG\r\n\x1a\nruntime blob")
	itemID, err := phone.AppendChatItem(meta.ID, core.ChatItem{
		Kind: core.ChatUser, Text: "with a picture", ExecState: "queued",
		Images: []core.ChatImage{{Name: "a.png", MediaType: "image/png", Data: image}},
	})
	if err != nil {
		t.Fatalf("phone AppendChatItem: %v", err)
	}
	ops, complete, err := phone.SyncOpsSince("chat-"+meta.ID, doc.VV{})
	if err != nil || !complete {
		t.Fatalf("phone SyncOpsSince: complete=%v err=%v", complete, err)
	}
	if err := host.SyncApply("chat-"+meta.ID, ops); err != nil {
		t.Fatalf("host SyncApply: %v", err)
	}

	wanted := make(chan []string, 1)
	loop := newSessionLoop()
	defer loop.stop()
	var fake *fakeRuntimeChat
	t.Cleanup(swapStartRuntimeSession(func(context.Context, runtimeStart) (chatSession, error) {
		fake = newFakeRuntimeChat("sess-blob")
		return fake, nil
	}))
	r := NewChatRuntime(SessionConfig{
		Docs: host, Context: context.Background(), Post: loop.post,
		Cwd: t.TempDir(), Settings: filepath.Join(t.TempDir(), "settings.json"),
		BlobWanted: func(author string, ids []string) { wanted <- ids },
		Notice:     func(string, bool) {},
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)
	loop.do(t, func() { r.DocumentsChanged("chat-" + meta.ID) })

	waitRuntime(t, loop, "waiting blob", func() bool {
		state, _, _ := host.ChatItemExec(meta.ID, itemID)
		return state == "waiting_blob"
	})
	select {
	case ids := <-wanted:
		if len(ids) == 0 {
			t.Fatal("blob wanted carried no ids")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blob wanted was not announced")
	}
	blobID, err := host.PutBlob(image)
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	loop.do(t, func() { r.BlobStored(blobID) })
	waitRuntime(t, loop, "blob turn done", func() bool {
		state, _, _ := host.ChatItemExec(meta.ID, itemID)
		return state == "done"
	})
	if fake == nil || len(fake.textsSnapshot()) != 1 {
		t.Fatalf("blob turn did not reach the sidecar: %+v", fake)
	}
}

func TestChatRuntimeBotEventTurnWaitsForTurnEnd(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createProjectChat(t, svc, "55555555", "", core.ChatRoleBot)
	loop := newSessionLoop()
	defer loop.stop()
	r, _, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	type outcome struct {
		result core.BotTurnResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := r.BotEventTurn(context.Background(), core.BotRunSnapshot{BotChat: meta}, "event batch")
		done <- outcome{result: result, err: err}
	}()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("BotEventTurn: %v", got.err)
		}
		if got.result.Reply != "reply to event batch" || got.result.SessionID != "sess-runtime" {
			t.Fatalf("bot outcome = %+v", got.result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("BotEventTurn never received turn_end")
	}
}

func TestChatRuntimeBotToolAnswersEveryResult(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createProjectChat(t, svc, "66666666", "", core.ChatRoleBot)
	loop := newSessionLoop()
	defer loop.stop()
	var fake *fakeRuntimeChat
	t.Cleanup(swapStartRuntimeSession(func(context.Context, runtimeStart) (chatSession, error) {
		fake = newFakeRuntimeChat("sess-bot-tool")
		fake.botRequest = &engine.Event{Kind: engine.BotRequest, RequestID: 7, Op: "project_board", Args: json.RawMessage(`{"project_id":"p1"}`)}
		fake.botReply = true
		return fake, nil
	}))
	var ops []string
	r := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop.post,
		Cwd: t.TempDir(), Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice: func(string, bool) {},
		BotTool: func(_ context.Context, chatID, op string, args json.RawMessage) (any, error) {
			ops = append(ops, chatID+":"+op+":"+string(args))
			if op == "fail" {
				return nil, errors.New("denied")
			}
			return map[string]any{"ok": true}, nil
		},
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	if _, err := r.BotEventTurn(context.Background(), core.BotRunSnapshot{BotChat: meta}, "one"); err != nil {
		t.Fatalf("first BotEventTurn: %v", err)
	}
	if len(fake.botResults) != 1 || !fake.botResults[0].ok || fake.botResults[0].errText != "" {
		t.Fatalf("first bot results = %+v", fake.botResults)
	}
	if len(ops) != 1 || ops[0] != meta.ID+":project_board:"+`{"project_id":"p1"}` {
		t.Fatalf("bot tool calls = %v", ops)
	}

	fake.mu.Lock()
	fake.botRequest = &engine.Event{Kind: engine.BotRequest, RequestID: 8, Op: "fail", Args: json.RawMessage(`{}`)}
	fake.mu.Unlock()
	if _, err := r.BotEventTurn(context.Background(), core.BotRunSnapshot{BotChat: meta}, "two"); err != nil {
		t.Fatalf("second BotEventTurn: %v", err)
	}
	if len(fake.botResults) != 2 || fake.botResults[1].ok || fake.botResults[1].errText != "denied" {
		t.Fatalf("second bot results = %+v", fake.botResults)
	}
}

func TestChatRuntimeAttachesSSHBridgeForLocalProjectChat(t *testing.T) {
	svc := openRuntimeService(t)
	projectID := "77777777"
	settings := filepath.Join(t.TempDir(), "settings.json")
	if err := svc.UpsertProject(core.Project{ID: projectID, Name: "p", Path: t.TempDir()}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	meta := createProjectChat(t, svc, "88888888", projectID, core.ChatRoleUser)
	writeSSHResource(t, settings, projectID)
	loop := newSessionLoop()
	defer loop.stop()
	r, _, starts := newFakeSessionRuntime(t, svc, loop)
	r.cfg.Settings = settings
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "use ssh", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop, "ssh-backed reply", func() bool {
		return hasAssistant(stateItems(t, r, meta.ID), "reply to use ssh")
	})
	if starts.len() != 1 || starts.at(0).opts.SSHLogsMCPConfig == "" {
		t.Fatalf("start options did not carry the SSH bridge: %+v", starts.snapshot())
	}
}

func TestChatRuntimeDefersSSHRefreshWhileBusy(t *testing.T) {
	svc := openRuntimeService(t)
	projectID := "99999999"
	settings := filepath.Join(t.TempDir(), "settings.json")
	if err := svc.UpsertProject(core.Project{ID: projectID, Name: "p", Path: t.TempDir()}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	meta := createProjectChat(t, svc, "aaaaaaaa", projectID, core.ChatRoleUser)
	loop := newSessionLoop()
	defer loop.stop()
	var mu sync.Mutex
	var fakes []*fakeRuntimeChat
	var starts []runtimeStart
	t.Cleanup(swapStartRuntimeSession(func(_ context.Context, start runtimeStart) (chatSession, error) {
		fake := newFakeRuntimeChat("sess-ssh")
		fake.hold = true
		mu.Lock()
		starts = append(starts, start)
		fakes = append(fakes, fake)
		mu.Unlock()
		return fake, nil
	}))
	counts := func() (int, []runtimeStart, []*fakeRuntimeChat) {
		mu.Lock()
		defer mu.Unlock()
		return len(starts), append([]runtimeStart(nil), starts...), append([]*fakeRuntimeChat(nil), fakes...)
	}
	r := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop.post,
		Cwd: t.TempDir(), Settings: settings, Notice: func(string, bool) {}, SSHLogs: testSSHLogsAdapter{},
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "first", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop, "first turn held", func() bool {
		_, _, held := counts()
		return len(held) == 1 && held[0].ended
	})
	writeSSHResource(t, settings, projectID)
	loop.do(t, func() { r.SSHResourcesChanged(projectID) })
	time.Sleep(20 * time.Millisecond)
	loop.do(t, func() {})
	if n, _, _ := counts(); n != 1 {
		t.Fatalf("busy chat restarted for SSH resources: %d starts", n)
	}
	_, _, held := counts()
	held[0].release()
	waitRuntime(t, loop, "idle session refreshed with SSH", func() bool {
		n, got, _ := counts()
		return n == 2 && got[1].opts.SSHLogsMCPConfig != ""
	})
}

func TestChatRuntimeSendBotWorkQueuesBehindEarlierTurn(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createProjectChat(t, svc, "bbbbbbbb", "", core.ChatRoleWork)
	meta.ArchivedAt = 123
	if err := svc.UpdateChatFields(meta); err != nil {
		t.Fatalf("UpdateChatFields: %v", err)
	}
	loop := newSessionLoop()
	defer loop.stop()
	var mu sync.Mutex
	var fake *fakeRuntimeChat
	t.Cleanup(swapStartRuntimeSession(func(context.Context, runtimeStart) (chatSession, error) {
		created := newFakeRuntimeChat("sess-work")
		created.hold = true
		mu.Lock()
		fake = created
		mu.Unlock()
		return created, nil
	}))
	var ended []struct {
		meta   core.Chat
		itemID string
		state  string
		source string
	}
	r := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop.post,
		Cwd: t.TempDir(), Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice:        func(string, bool) {},
		ChatTurnEnded: func(core.Chat, string, string, string) {},
	})
	r.cfg.ChatTurnEnded = func(m core.Chat, itemID, state, source string) {
		mu.Lock()
		defer mu.Unlock()
		ended = append(ended, struct {
			meta   core.Chat
			itemID string
			state  string
			source string
		}{m, itemID, state, source})
	}
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)
	loop.do(t, func() {
		if err := r.Send(meta.ID, "first", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop, "first turn held", func() bool {
		mu.Lock()
		held := fake
		mu.Unlock()
		return held != nil && held.ended
	})
	var queued bool
	loop.do(t, func() {
		var err error
		queued, err = r.SendBotWork(meta.ID, "bot1", "second", nil)
		if err != nil {
			t.Fatalf("SendBotWork: %v", err)
		}
	})
	if !queued {
		t.Fatal("SendBotWork while a turn runs was not queued")
	}
	waitRuntime(t, loop, "work chat unarchived", func() bool {
		current, _ := svc.ChatMeta(meta.ID)
		return current.ArchivedAt == 0
	})
	mu.Lock()
	held := fake
	mu.Unlock()
	held.mu.Lock()
	held.hold = false
	held.mu.Unlock()
	held.release()
	waitRuntime(t, loop, "bot work turn ended", func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, record := range ended {
			if record.state == "done" && record.source == "bot1" {
				return true
			}
		}
		return false
	})
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, record := range ended {
		if record.state == "done" && record.source == "bot1" && record.itemID != "" && record.meta.ID == meta.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("turn-ended records = %+v", ended)
	}
}

func TestChatRuntimeSendBotWorkRemoteOnlyAppends(t *testing.T) {
	svc := openRuntimeService(t)
	now := time.Now()
	meta := core.Chat{ID: "cccccccc", Title: "runtime", Role: core.ChatRoleWork, HostID: "peer-host", Created: now.Unix(), Updated: now.UnixMilli(), AutoTitle: true}
	if err := svc.CreateChatRow(meta); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	loop := newSessionLoop()
	defer loop.stop()
	r, _, starts := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	var queued bool
	loop.do(t, func() {
		var err error
		queued, err = r.SendBotWork(meta.ID, "bot1", "run on peer", nil)
		if err != nil {
			t.Fatalf("SendBotWork: %v", err)
		}
	})
	if queued {
		t.Fatal("remote-bound work chat reported a local queue")
	}
	waitRuntime(t, loop, "remote row appended", func() bool {
		for _, item := range stateItems(t, r, meta.ID) {
			if item.Kind == core.ChatUser && item.Text == "run on peer" {
				return true
			}
		}
		return false
	})
	if starts.len() != 0 {
		t.Fatalf("remote-bound work chat started a local sidecar: %+v", starts.snapshot())
	}
}

func TestChatRuntimeBotStartFailureClearsPendingWait(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createProjectChat(t, svc, "dddddddd", "", core.ChatRoleBot)
	loop := newSessionLoop()
	defer loop.stop()
	var mu sync.Mutex
	fail := true
	t.Cleanup(swapStartRuntimeSession(func(context.Context, runtimeStart) (chatSession, error) {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			return nil, errors.New("start failed")
		}
		return newFakeRuntimeChat("sess-retry"), nil
	}))
	r := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop.post,
		Cwd: t.TempDir(), Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice: func(string, bool) {},
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	if _, err := r.BotEventTurn(context.Background(), core.BotRunSnapshot{BotChat: meta}, "first"); err == nil {
		t.Fatal("BotEventTurn succeeded after a sidecar start failure")
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	if _, err := r.BotEventTurn(context.Background(), core.BotRunSnapshot{BotChat: meta}, "retry"); err != nil {
		t.Fatalf("retry BotEventTurn: %v", err)
	}
}

func TestChatRuntimeWaitBotToolsAfterCancel(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createProjectChat(t, svc, "eeeeeeee", "", core.ChatRoleBot)
	loop := newSessionLoop()
	defer loop.stop()
	var fake *fakeRuntimeChat
	t.Cleanup(swapStartRuntimeSession(func(context.Context, runtimeStart) (chatSession, error) {
		fake = newFakeRuntimeChat("sess-tool-wait")
		fake.botRequest = &engine.Event{Kind: engine.BotRequest, RequestID: 11, Op: "slow", Args: json.RawMessage(`{}`)}
		fake.botReply = true
		return fake, nil
	}))
	toolStarted := make(chan struct{}, 1)
	r := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop.post,
		Cwd: t.TempDir(), Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice: func(string, bool) {},
		BotTool: func(ctx context.Context, chatID, op string, args json.RawMessage) (any, error) {
			toolStarted <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	done := make(chan error, 1)
	go func() {
		_, err := r.BotEventTurn(context.Background(), core.BotRunSnapshot{BotChat: meta}, "slow")
		done <- err
	}()
	select {
	case <-toolStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("bot tool never started")
	}
	r.CancelBotTools()
	waitCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := r.WaitBotTools(waitCtx); err != nil {
		t.Fatalf("WaitBotTools: %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("BotEventTurn did not finish after tool cancellation")
	}
	if len(fake.botResults) != 1 || fake.botResults[0].ok || fake.botResults[0].errText == "" {
		t.Fatalf("canceled bot result = %+v", fake.botResults)
	}
}

func TestChatRuntimeBotEventTurnCanceledBeforeEnqueueCanRetry(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createProjectChat(t, svc, "ffffffff", "", core.ChatRoleBot)
	loop := newSessionLoop()
	defer loop.stop()
	r, _, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.BotEventTurn(canceled, core.BotRunSnapshot{BotChat: meta}, "gone"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled BotEventTurn err = %v", err)
	}
	result, err := r.BotEventTurn(context.Background(), core.BotRunSnapshot{BotChat: meta}, "retry")
	if err != nil {
		t.Fatalf("retry BotEventTurn: %v", err)
	}
	if strings.TrimSpace(result.Reply) == "" {
		t.Fatal("retry returned no reply")
	}
}

func TestChatRuntimeKeepsTurnOrderWhenSecondMessageArrivesBeforeReply(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createProjectChat(t, svc, "abababab", "", core.ChatRoleUser)
	loop := newSessionLoop()
	defer loop.stop()
	r, _, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		c := r.chat(meta.ID)
		m1ID := r.appendUser(c, "first", nil, nil)
		m2ID := r.appendUser(c, "second", nil, nil)
		c.turn = &runtimeTurn{pending: runtimePending{id: m1ID}}
		r.appendTool(c, "tool-1", "Read", []byte(`{"file_path":"a.go"}`), false)
		r.appendAssistant(c, "as-1", "first reply", false)

		if len(c.items) != 4 {
			t.Fatalf("len(c.items) = %d, want 4: %+v", len(c.items), c.items)
		}
		if c.items[0].DocID != m1ID || c.items[1].Kind != core.ChatTool ||
			c.items[2].Kind != core.ChatAssistant || c.items[3].DocID != m2ID {
			t.Fatalf("live c.items out of turn order: %+v", c.items)
		}

		snap, _, err := r.CaptureChat(meta.ID)
		if err != nil {
			t.Fatalf("CaptureChat: %v", err)
		}
		if len(snap.Items) != 4 || snap.Items[0].ID != m1ID ||
			snap.Items[1].ReplyTo != m1ID || snap.Items[2].ReplyTo != m1ID ||
			snap.Items[3].ID != m2ID {
			t.Fatalf("CaptureChat snapshot items = %+v", snap.Items)
		}
	})
}

func TestChatRuntimeParsesAskUserQuestionPermission(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createProjectChat(t, svc, "cdcdcdcd", "", core.ChatRoleUser)
	loop := newSessionLoop()
	defer loop.stop()
	r, _, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		c := r.chat(meta.ID)
		r.addPermission(c, engine.Event{
			Kind:      engine.PermissionRequest,
			RequestID: 42,
			ToolName:  "AskUserQuestion",
			Data: json.RawMessage(`{
				"questions": [{
					"header": "形式",
					"question": "选哪种提问形式？",
					"multiSelect": false,
					"options": [
						{"label": "直接提问", "description": "一句话"},
						{"label": "选择题", "description": "带选项"}
					]
				}]
			}`),
		})
		if len(c.items) != 1 || len(c.items[0].Questions) != 1 {
			t.Fatalf("items = %+v", c.items)
		}
		if !pendingQuestion(c.items) || pendingPermission(c.items) {
			t.Fatalf("pendingQuestion=%v pendingPermission=%v", pendingQuestion(c.items), pendingPermission(c.items))
		}
		snap, _, err := r.CaptureChat(meta.ID)
		if err != nil {
			t.Fatalf("CaptureChat: %v", err)
		}
		if len(snap.Items) != 1 || len(snap.Items[0].Questions) != 1 {
			t.Fatalf("snap.Items = %+v", snap.Items)
		}
		if snap.Items[0].Questions[0].Question != "选哪种提问形式？" || len(snap.Items[0].Questions[0].Options) != 2 {
			t.Fatalf("projected question = %+v", snap.Items[0].Questions[0])
		}
	})
}

func TestChatRuntimeCreateChatIdempotent(t *testing.T) {
	svc := openRuntimeService(t)
	loop := newSessionLoop()
	defer loop.stop()
	r, _, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		id, err := r.CreateChat(remote.NewChatParams{
			ProjectID: "p1",
			ChatID:    "AB12CD34",
		})
		if err != nil {
			t.Fatalf("CreateChat: %v", err)
		}
		if id != "ab12cd34" {
			t.Fatalf("CreateChat id = %q, want ab12cd34", id)
		}

		id2, err := r.CreateChat(remote.NewChatParams{
			ProjectID: "p1",
			ChatID:    "ab12cd34",
		})
		if err != nil || id2 != "ab12cd34" {
			t.Fatalf("idempotent CreateChat = (%q, %v)", id2, err)
		}

		id3, err := r.CreateChat(remote.NewChatParams{
			ProjectID: "p1",
			ChatID:    "ab12cd34",
			Title:     "Manual title",
		})
		if err != nil || id3 != "ab12cd34" {
			t.Fatalf("CreateChat rename = (%q, %v)", id3, err)
		}
		meta, ok := svc.ChatMeta("ab12cd34")
		if !ok || meta.Title != "Manual title" {
			t.Fatalf("stored chat meta = %+v, found=%v", meta, ok)
		}
	})
}

func TestChatRuntimeCreateChatKeepsClientSettings(t *testing.T) {
	svc := openRuntimeService(t)
	loop := newSessionLoop()
	defer loop.stop()
	r, _, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	str := func(v string) *string { return &v }
	loop.do(t, func() {
		id, err := r.CreateChat(remote.NewChatParams{
			ProjectID: "p1",
			ChatID:    "ab12cd34",
			Settings: &remote.NewChatSettings{
				Engine: str("claude"),
				Model:  str("opus"),
				Effort: str(""),
				Mode:   str("auto"),
			},
		})
		if err != nil {
			t.Fatalf("CreateChat with settings: %v", err)
		}
		meta, ok := svc.ChatMeta(id)
		if !ok {
			t.Fatal("created chat row missing")
		}
		if meta.Engine != "" || meta.Model != "opus" || meta.Effort != "" || meta.Mode != "auto" {
			t.Fatalf("stored chat meta = %+v, want claude/opus/inherit/auto", meta)
		}

		id2, err := r.CreateChat(remote.NewChatParams{ProjectID: "p1", ChatID: "ab12cd35"})
		if err != nil {
			t.Fatalf("CreateChat with defaults: %v", err)
		}
		plain, ok := svc.ChatMeta(id2)
		if !ok {
			t.Fatal("default chat row missing")
		}
		if plain.Engine != core.DefaultChatEngine || plain.Effort != core.DefaultEffort || plain.Model != "" {
			t.Fatalf("default chat meta = %+v, want engine=%q effort=%q empty model", plain, core.DefaultChatEngine, core.DefaultEffort)
		}

		settings, err := r.ChatSettings(id)
		if err != nil {
			t.Fatalf("ChatSettings: %v", err)
		}
		if settings.Model != "opus" || settings.Effort != "" || settings.Mode != "auto" || settings.EffectiveModel != "opus" {
			t.Fatalf("created chat settings = %+v", settings)
		}
	})
}

func TestChatRuntimeTextDeltaStreamingAndFinalize(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "12345678")
	loop := newSessionLoop()
	defer loop.stop()
	r, _, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		c := r.chat(meta.ID)
		userID := r.appendUser(c, "stream please", nil, nil)
		c.turn = &runtimeTurn{pending: runtimePending{id: userID}}
		rev0 := c.rev

		r.applyTextDelta(c, engine.Event{Kind: engine.TextDelta, ReplyID: "as:m1:0", Text: "Hello"})
		r.applyTextDelta(c, engine.Event{Kind: engine.TextDelta, ReplyID: "as:m1:0", Text: " world"})
		if c.rev != rev0+2 {
			t.Fatalf("rev = %d, want %d", c.rev, rev0+2)
		}

		if err := r.SubscribeChat(meta.ID); err != nil {
			t.Fatalf("SubscribeChat: %v", err)
		}
		snap, _, err := r.CaptureChat(meta.ID)
		if err != nil {
			t.Fatalf("CaptureChat: %v", err)
		}
		if len(snap.Items) != 2 || snap.Items[1].ID != "as:m1:0" || snap.Items[1].Text != "Hello world" {
			t.Fatalf("streaming snapshot = %+v", snap.Items)
		}

		persisted, err := svc.LoadChatItems(meta.ID)
		if err != nil {
			t.Fatalf("LoadChatItems: %v", err)
		}
		if len(persisted) != 1 {
			t.Fatalf("persisted items during stream = %+v, want only user row", persisted)
		}

		r.applyText(c, engine.Event{Kind: engine.TextFinal, ReplyID: "as:m1:0", Text: "Hello world!"})
		if len(c.streamItems) != 0 {
			t.Fatalf("streamItems not cleared on final: %+v", c.streamItems)
		}
		persisted, err = svc.LoadChatItems(meta.ID)
		if err != nil || len(persisted) != 2 || persisted[1].Text != "Hello world!" {
			t.Fatalf("persisted items after final = %+v (%v)", persisted, err)
		}

		r.applyTextDelta(c, engine.Event{Kind: engine.TextDelta, ReplyID: "as:m2:0", Text: "partial tail"})
		r.finishTurn(c, engine.Event{Kind: engine.Ended})
		if len(c.streamItems) != 0 {
			t.Fatalf("streamItems left after finishTurn: %+v", c.streamItems)
		}
		persisted, err = svc.LoadChatItems(meta.ID)
		if err != nil || len(persisted) != 3 || persisted[2].Text != "partial tail" {
			t.Fatalf("persisted items after finishTurn = %+v (%v)", persisted, err)
		}
	})
}

type fakeCommandRefresherChat struct {
	*fakeRuntimeChat
	refreshCalls int
}

func (f *fakeCommandRefresherChat) RefreshCommands() error {
	f.mu.Lock()
	f.refreshCalls++
	f.mu.Unlock()
	f.sendEvent(engine.Event{
		Kind:     engine.Commands,
		Commands: []engine.Command{{Name: "lead", Description: "Lead agents"}},
	})
	return nil
}

func TestChatRuntimeRefreshCommandsOnActiveSessionAndScopeCache(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createProjectChat(t, svc, "aaaaaaaa", "proj-1", core.ChatRoleUser)
	other := createProjectChat(t, svc, "bbbbbbbb", "proj-1", core.ChatRoleUser)
	loop := newSessionLoop()
	defer loop.stop()

	var created []*fakeCommandRefresherChat
	t.Cleanup(swapStartRuntimeSession(func(_ context.Context, start runtimeStart) (chatSession, error) {
		f := &fakeCommandRefresherChat{fakeRuntimeChat: newFakeRuntimeChat("sess-cmd")}
		created = append(created, f)
		return f, nil
	}))

	r := NewChatRuntime(SessionConfig{
		Docs:     svc,
		Context:  context.Background(),
		Post:     loop.post,
		Cwd:      t.TempDir(),
		Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice:   func(string, bool) {},
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		c := r.chat(meta.ID)
		sess := &fakeCommandRefresherChat{fakeRuntimeChat: newFakeRuntimeChat("sess-cmd")}
		<-sess.events
		created = append(created, sess)
		c.orch = sess
		c.ready = true
		r.readEvents(c, sess, c.gen)
		if err := r.RefreshChatCommands(meta.ID); err != nil {
			t.Fatalf("RefreshChatCommands: %v", err)
		}
	})
	waitRuntime(t, loop, "running session commands refresh", func() bool {
		snap, err := r.ChatCommandsSnapshot(meta.ID)
		return err == nil && snap.Loaded
	})
	if len(created) == 0 {
		t.Fatal("expected created session")
	}
	created[0].mu.Lock()
	calls := created[0].refreshCalls
	created[0].mu.Unlock()
	if calls != 1 {
		t.Fatalf("RefreshCommands calls = %d, want 1", calls)
	}

	loop.do(t, func() {
		projSnap, err := r.ProjectCommandsSnapshot("proj-1", "claude")
		if err != nil || !projSnap.Loaded || len(projSnap.Commands) != 2 {
			t.Fatalf("ProjectCommandsSnapshot = %+v (%v)", projSnap, err)
		}
		chatSnap, err := r.ChatCommandsSnapshot(other.ID)
		if err != nil || !chatSnap.Loaded || len(chatSnap.Commands) != 2 {
			t.Fatalf("second chat ChatCommandsSnapshot = %+v (%v)", chatSnap, err)
		}
	})
}

func TestChatRuntimeSendAttachmentMaterializesHostFile(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "11111114")
	raw := []byte("%PDF-1.4 fake report bytes")
	id, err := svc.PutBlob(raw)
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "请自己读取这个文件", "", nil, []remote.ChatAttachmentUpload{{
			BlobID: id, Name: "report.pdf", MediaType: "application/pdf", Size: 1,
		}}); err != nil {
			t.Errorf("Send attachment: %v", err)
		}
	})
	waitRuntime(t, loop, "reply to attachment turn", func() bool {
		return fakes.len() > 0 && len(fakes.at(0).textsSnapshot()) == 1
	})
	fake := fakes.at(0)
	prompt := fake.textsSnapshot()[0]
	wantPath := filepath.Join(r.cfg.Cwd, ".jijm", "attachments", meta.ID, id[:12]+"-report.pdf")
	if !strings.HasPrefix(prompt, "请自己读取这个文件") || !strings.Contains(prompt, wantPath) {
		t.Fatalf("engine prompt = %q, want path %s", prompt, wantPath)
	}
	if got, err := os.ReadFile(wantPath); err != nil || string(got) != string(raw) {
		t.Fatalf("materialized file = %q, err %v", got, err)
	}
	items, err := svc.LoadChatItems(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	var user *core.ChatItem
	for i := range items {
		if items[i].Kind == core.ChatUser {
			user = &items[i]
			break
		}
	}
	if user == nil || len(user.Attachments) != 1 || user.Attachments[0].BlobID != id ||
		user.Attachments[0].Name != "report.pdf" || user.Attachments[0].Size != int64(len(raw)) ||
		len(user.Images) != 0 {
		t.Fatalf("stored user item = %+v", user)
	}
}

func TestChatRuntimeSendAttachmentMissingBlobIsRetryable(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "11111115")
	loop := newSessionLoop()
	defer loop.stop()
	r, _, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	missing := strings.Repeat("d", 64)
	var sendErr error
	loop.do(t, func() {
		sendErr = r.Send(meta.ID, "read it", "", nil, []remote.ChatAttachmentUpload{{
			BlobID: missing, Name: "missing.xlsx", MediaType: "application/vnd.ms-excel",
		}})
	})
	if !errors.Is(sendErr, remote.ErrNotReady) {
		t.Fatalf("Send missing attachment = %v, want ErrNotReady", sendErr)
	}
	items, err := svc.LoadChatItems(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Kind == core.ChatUser {
			t.Fatalf("a missing attachment persisted a user row: %+v", item)
		}
	}
}

func TestLoadUserBlobsSplitsImagesAndAttachments(t *testing.T) {
	svc := openRuntimeService(t)
	loop := newSessionLoop()
	defer loop.stop()
	r, _, _ := newFakeSessionRuntime(t, svc, loop)
	imgData := []byte("\x89PNG\r\n\x1a\nimg")
	docData := []byte("%PDF-1.4 doc")
	imgID, _ := svc.PutBlob(imgData)
	docID, _ := svc.PutBlob(docData)
	images, attachments, err := r.loadUserBlobs([]doc.BlobRef{
		{BlobID: imgID, Name: "shot.png", MediaType: "image/png"},
		{BlobID: docID, Name: "report.pdf", MediaType: "application/pdf", Size: int64(len(docData))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 1 || images[0].BlobID != imgID || string(images[0].Data) != string(imgData) {
		t.Fatalf("images = %+v", images)
	}
	if len(attachments) != 1 || attachments[0].BlobID != docID || attachments[0].Name != "report.pdf" ||
		attachments[0].Size != int64(len(docData)) || len(attachments[0].Data) != 0 {
		t.Fatalf("attachments = %+v", attachments)
	}
}

type testTransportFactory struct{}

func (testTransportFactory) Dial(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
	return remote.Dial(ctx, cfg)
}

func (testTransportFactory) ClientConfigFor(spec core.DialSpec) core.ClientConfig {
	return testPairedHostDial(spec).ClientConfig()
}

func (testTransportFactory) DialConfigFor(spec core.DialSpec) core.ClientConfig {
	return testPairedHostDial(spec).DialConfig()
}

func (testTransportFactory) NewLocalTransport(socket string) core.Transport {
	return remote.NewLocalTransport(socket)
}

func (testTransportFactory) RelayDialer(base core.Dialer, spec core.DialSpec) (core.Dialer, bool) {
	relay, ok := testPairedHostDial(spec).RelayConfig()
	if !ok {
		return nil, false
	}
	return remote.RelayFallbackDialer(base, relay), true
}

func (testTransportFactory) NewDirectTransport() core.Transport {
	return remote.NewDirectTransport()
}

func testPairedHostDial(spec core.DialSpec) remote.PairedHostDial {
	return remote.PairedHostDial{
		Local:           spec.Local,
		Socket:          spec.Socket,
		Addrs:           spec.Addrs,
		CertFingerprint: spec.CertFingerprint,
		DeviceID:        spec.DeviceID,
		DeviceName:      spec.DeviceName,
		PSK:             spec.PSK,
		Link:            spec.Link,
		RelayURL:        spec.RelayURL,
		Room:            spec.Room,
		DialTimeout:     spec.DialTimeout,
	}
}

type testServerFactory struct{}

func (testServerFactory) NewServer(cfg core.RemoteConfig, backend core.Backend, post func(func()), sshLogs model.SSHLogsPort) Server {
	return remote.New(cfg, backend, post).WithSSHLogs(sshLogs)
}

func (testServerFactory) NewRelay(cfg core.RelayConfig, logf func(string, ...any)) Relay {
	return remote.NewRelay(cfg, logf)
}
