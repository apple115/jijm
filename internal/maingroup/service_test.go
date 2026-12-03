package maingroup

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// memStore is a durable feed test double. The same store may back a second
// Service, which is how a restart is exercised.
type memStore struct {
	mu    sync.Mutex
	items map[string]Item
	order []string
}

func newMemStore() *memStore { return &memStore{items: make(map[string]Item)} }

func (m *memStore) Load(Context) ([]Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Item, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, m.items[id].Clone())
	}
	return out, nil
}

func (m *memStore) Append(_ Context, item Item) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.items[item.ID]; ok {
		return nil
	}
	m.items[item.ID] = item.Clone()
	m.order = append(m.order, item.ID)
	return nil
}

func (m *memStore) Update(_ Context, item Item) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.items[item.ID]; !ok {
		return fmt.Errorf("missing item %s", item.ID)
	}
	m.items[item.ID] = item.Clone()
	return nil
}

func (m *memStore) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.order)
}

// fakeDelivery blocks per message when a gate is installed. started receives
// every delivery attempt in the order attempts begin.
type fakeDelivery struct {
	mu      sync.Mutex
	calls   []string
	retries []string
	items   map[string]Item
	gates   map[string]chan struct{}
	fail    map[string]error
	started chan string
}

func newFakeDelivery() *fakeDelivery {
	return &fakeDelivery{
		items:   make(map[string]Item),
		gates:   make(map[string]chan struct{}),
		fail:    make(map[string]error),
		started: make(chan string, 32),
	}
}

func (d *fakeDelivery) gate(id string) chan struct{} {
	ch := make(chan struct{})
	d.mu.Lock()
	d.gates[id] = ch
	d.mu.Unlock()
	return ch
}

func (d *fakeDelivery) Deliver(ctx Context, item Item) (Delivery, error) {
	return d.run(ctx, item, false)
}

func (d *fakeDelivery) Retry(ctx Context, item Item) (Delivery, error) {
	return d.run(ctx, item, true)
}

func (d *fakeDelivery) run(ctx Context, item Item, retry bool) (Delivery, error) {
	d.mu.Lock()
	if retry {
		d.retries = append(d.retries, item.ID)
	} else {
		d.calls = append(d.calls, item.ID)
	}
	d.items[item.ID] = item.Clone()
	gate := d.gates[item.ID]
	err := d.fail[item.ID]
	d.mu.Unlock()
	select {
	case d.started <- item.ID:
	default:
	}
	if gate != nil {
		if ctx != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return Delivery{}, ctx.Err()
			}
		} else {
			<-gate
		}
	}
	if err != nil {
		return Delivery{}, err
	}
	return Delivery{
		ChatID:    "chat-" + item.Target.BotID,
		ChatTitle: item.Target.BotName + " chat",
		RowID:     "row-" + item.ID,
	}, nil
}

func (d *fakeDelivery) callList() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.calls...)
}

func (d *fakeDelivery) retryList() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.retries...)
}

func (d *fakeDelivery) delivered(id string) (Item, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	item, ok := d.items[id]
	return item, ok
}

type fakeMemory struct {
	mu    sync.Mutex
	calls []string
	fail  map[string]error
	ids   map[string]string
	gate  chan struct{}
}

func newFakeMemory() *fakeMemory {
	return &fakeMemory{fail: make(map[string]error), ids: make(map[string]string)}
}

func (m *fakeMemory) Remember(ctx Context, item Item, scope string) (string, error) {
	m.mu.Lock()
	m.calls = append(m.calls, item.ID+"|"+scope)
	err := m.fail[item.ID]
	id := m.ids[item.ID]
	gate := m.gate
	m.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if err != nil {
		return "", err
	}
	if id == "" {
		id = "mem-" + item.ID
	}
	return id, nil
}

func (m *fakeMemory) callList() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.calls...)
}

func (m *fakeMemory) setFail(id string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		delete(m.fail, id)
		return
	}
	m.fail[id] = err
}

type fixture struct {
	svc      *Service
	store    *memStore
	delivery *fakeDelivery
	memory   *fakeMemory
	changed  chan struct{}
}

func newFixture(t *testing.T, dispatch bool) *fixture {
	t.Helper()
	f := &fixture{
		store:    newMemStore(),
		delivery: newFakeDelivery(),
		memory:   newFakeMemory(),
		changed:  make(chan struct{}, 1),
	}
	svc, err := Open(Config{
		WorkspaceID: "ws1", ProjectID: "p1", DeviceID: "dev1",
		Store:    f.store,
		Delivery: f.delivery,
		Memory:   f.memory,
		Dispatch: dispatch,
		Async:    func(fn func()) { go fn() },
		Now:      func() time.Time { return time.Unix(1000, 0) },
		OnChange: func() {
			select {
			case f.changed <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f
}

func (f *fixture) waitItem(t *testing.T, id string, pred func(Item) bool) Item {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		if item, ok := f.svc.Item(id); ok && pred(item) {
			return item
		}
		select {
		case <-f.changed:
		case <-deadline:
			item, _ := f.svc.Item(id)
			t.Fatalf("item %s did not reach the expected state; last=%+v", id, item)
		}
	}
}

func (f *fixture) waitStarted(t *testing.T, id string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case got := <-f.delivery.started:
			if got == id {
				return
			}
		case <-deadline:
			t.Fatalf("delivery for %s never started", id)
		}
	}
}

func (f *fixture) waitNoStart(t *testing.T) {
	t.Helper()
	select {
	case got := <-f.delivery.started:
		t.Fatalf("unexpected delivery start: %s", got)
	default:
	}
}

func target(project, bot string) Target {
	return Target{ProjectID: project, BotID: bot, BotName: bot, ProjectName: project}
}

func TestRapidSubmissionsKeepOneOrderPerBotAndIndependentProgress(t *testing.T) {
	f := newFixture(t, true)
	first := f.delivery.gate("m1")
	second := f.delivery.gate("m2")
	other := f.delivery.gate("m3")

	if _, err := f.svc.SubmitID("m1", "first", ptr(target("p1", "botA"))); err != nil {
		t.Fatal(err)
	}
	f.waitStarted(t, "m1")

	// Both later messages are accepted while the first delivery is held.
	if _, err := f.svc.SubmitID("m2", "second", ptr(target("p1", "botA"))); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SubmitID("m3", "other", ptr(target("p1", "botB"))); err != nil {
		t.Fatal(err)
	}
	if got := len(f.svc.Items()); got != 3 {
		t.Fatalf("feed has %d rows, want 3", got)
	}
	// The same Bot's second message must not start while the first is held.
	f.waitNoStart(t)
	// Another Bot is independent and starts immediately.
	f.waitStarted(t, "m3")

	close(first)
	f.waitStarted(t, "m2")
	close(second)
	close(other)
	f.waitItem(t, "m1", func(item Item) bool { return item.State == StateQueued })
	f.waitItem(t, "m2", func(item Item) bool { return item.State == StateQueued })
	f.waitItem(t, "m3", func(item Item) bool { return item.State == StateQueued })

	if got := f.delivery.callList(); strings.Join(got, ",") != "m1,m3,m2" {
		t.Fatalf("delivery start order = %v, want m1,m3,m2", got)
	}
}

func TestOrdinaryTextStaysInTheFeedAndIsNeverDelivered(t *testing.T) {
	f := newFixture(t, true)
	item, err := f.svc.Submit("just a note", nil)
	if err != nil {
		t.Fatal(err)
	}
	if item.State != StateRecorded {
		t.Fatalf("ordinary message state = %q, want %q", item.State, StateRecorded)
	}
	if len(f.delivery.callList()) != 0 {
		t.Fatalf("ordinary text was delivered: %v", f.delivery.callList())
	}
	if source, err := f.svc.Source(item.ID); err != nil || !strings.Contains(source, item.ID) {
		t.Fatalf("source = %q, %v", source, err)
	}
}

func TestMemoryCommitBarrierLetsFollowingTaskReadTheEntry(t *testing.T) {
	f := newFixture(t, true)
	first := f.delivery.gate("m1")
	if _, err := f.svc.SubmitID("m1", "decision: keep the API stable", ptr(target("p1", "botA"))); err != nil {
		t.Fatal(err)
	}
	f.waitStarted(t, "m1")
	if _, err := f.svc.Remember("m1", "project"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SubmitID("m2", "now implement it", ptr(target("p1", "botA"))); err != nil {
		t.Fatal(err)
	}
	f.waitItem(t, "m2", func(item Item) bool { return item.State == StateWaitingMemory })
	close(first)
	f.waitStarted(t, "m2")
	delivered, ok := f.delivery.delivered("m2")
	if !ok {
		t.Fatal("m2 was not delivered")
	}
	if len(delivered.MemoryIDs) != 1 || delivered.MemoryIDs[0] != "mem-m1" {
		t.Fatalf("m2 memory refs = %v, want [mem-m1]", delivered.MemoryIDs)
	}
	if calls := f.memory.callList(); len(calls) != 1 || calls[0] != "m1|project" {
		t.Fatalf("memory calls = %v", calls)
	}
	m1 := f.waitItem(t, "m1", func(item Item) bool { return item.MemoryState == MemoryCommitted })
	if m1.MemoryID != "mem-m1" {
		t.Fatalf("m1 memory id = %q", m1.MemoryID)
	}
}

func TestFailedMemoryWriteBlocksOnlyThatBotsFollowingTask(t *testing.T) {
	f := newFixture(t, true)
	f.memory.setFail("m1", errors.New("disk full"))
	if _, err := f.svc.SubmitID("m1", "remember this", ptr(target("p1", "botA"))); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Remember("m1", "project"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SubmitID("m2", "do the work", ptr(target("p1", "botA"))); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SubmitID("m3", "unrelated", ptr(target("p1", "botB"))); err != nil {
		t.Fatal(err)
	}
	failed := f.waitItem(t, "m2", func(item Item) bool { return item.State == StateError })
	if !strings.Contains(failed.Error, "前置记忆写入失败") || len(failed.Requires) != 1 {
		t.Fatalf("m2 failure = %+v", failed)
	}
	if _, ok := f.delivery.delivered("m2"); ok {
		t.Fatal("a task with a failed memory prerequisite was delivered")
	}
	f.waitItem(t, "m3", func(item Item) bool { return item.State == StateQueued })

	// The same Bot's task succeeds once the memory write succeeds on retry.
	f.memory.setFail("m1", nil)
	if _, err := f.svc.Retry("m2"); err != nil {
		t.Fatal(err)
	}
	f.waitItem(t, "m2", func(item Item) bool { return item.State == StateQueued })
	delivered, _ := f.delivery.delivered("m2")
	if len(delivered.MemoryIDs) != 1 {
		t.Fatalf("retried task memory refs = %v", delivered.MemoryIDs)
	}
	if calls := f.memory.callList(); len(calls) != 2 {
		t.Fatalf("memory calls = %v, want two attempts", calls)
	}
}

func TestRestartAndDuplicateSubmissionDoNotDeliverTwice(t *testing.T) {
	store := newMemStore()
	delivery := newFakeDelivery()
	first, err := Open(Config{
		WorkspaceID: "ws1", ProjectID: "p1", Store: store, Delivery: delivery, Dispatch: false,
		Async: func(fn func()) { go fn() },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.SubmitID("m1", "survive the restart", ptr(target("p1", "botA"))); err != nil {
		t.Fatal(err)
	}

	second, err := Open(Config{
		WorkspaceID: "ws1", ProjectID: "p1", Store: store, Delivery: delivery, Dispatch: true,
		Async:    func(fn func()) { go fn() },
		OnChange: func() {},
	})
	if err != nil {
		t.Fatal(err)
	}
	second.Pump()
	deadline := time.After(2 * time.Second)
	for {
		item, ok := second.Item("m1")
		if ok && item.State == StateQueued {
			break
		}
		select {
		case <-time.After(5 * time.Millisecond):
		case <-deadline:
			t.Fatalf("m1 after restart = %+v", item)
		}
	}
	if len(delivery.callList()) != 1 {
		t.Fatalf("restart delivered %v", delivery.callList())
	}

	// A replay of the same stable id is a read, not a second message.
	again, err := second.SubmitID("m1", "survive the restart", ptr(target("p1", "botA")))
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != "m1" || store.count() != 1 {
		t.Fatalf("duplicate submission created a row: %+v count=%d", again, store.count())
	}
	if len(delivery.callList()) != 1 {
		t.Fatalf("duplicate submission delivered again: %v", delivery.callList())
	}
}

func TestRememberRefusesAMissingSource(t *testing.T) {
	f := newFixture(t, true)
	if _, err := f.svc.Remember("missing", "project"); !errors.Is(err, ErrMessageMissing) {
		t.Fatalf("Remember(missing) error = %v", err)
	}
	if calls := f.memory.callList(); len(calls) != 0 {
		t.Fatalf("memory write ran without a source: %v", calls)
	}
	if _, err := f.svc.Source("missing"); !errors.Is(err, ErrSourceMissing) {
		t.Fatalf("Source(missing) error = %v", err)
	}
}

func TestRetryUsesTheOriginalIdAndCapturedTarget(t *testing.T) {
	f := newFixture(t, true)
	f.delivery.mu.Lock()
	f.delivery.fail["m1"] = errors.New("host offline")
	f.delivery.mu.Unlock()
	original := target("p1", "botA")
	if _, err := f.svc.SubmitID("m1", "do it", &original); err != nil {
		t.Fatal(err)
	}
	original.BotID = "renamed"
	original.ProjectID = "p2"
	failed := f.waitItem(t, "m1", func(item Item) bool { return item.State == StateError })
	if failed.Target.BotID != "botA" || failed.Target.ProjectID != "p1" {
		t.Fatalf("target was reinterpreted: %+v", failed.Target)
	}

	f.delivery.mu.Lock()
	delete(f.delivery.fail, "m1")
	f.delivery.mu.Unlock()
	if _, err := f.svc.Retry("m1"); err != nil {
		t.Fatal(err)
	}
	done := f.waitItem(t, "m1", func(item Item) bool { return item.State == StateQueued })
	if done.ID != "m1" || done.Attempt != 1 {
		t.Fatalf("retried row = %+v", done)
	}
	delivered, _ := f.delivery.delivered("m1")
	if delivered.Target.ProjectID != "p1" || delivered.Target.BotID != "botA" {
		t.Fatalf("retry used a reinterpreted target: %+v", delivered.Target)
	}
	if got := f.delivery.retryList(); len(got) != 0 {
		t.Fatalf("a never-delivered row was retried instead of delivered: %v", got)
	}
}

func TestMarkStateNeverMovesDoneBackwards(t *testing.T) {
	f := newFixture(t, false)
	item, err := f.svc.SubmitID("m1", "hello", ptr(target("p1", "botA")))
	if err != nil {
		t.Fatal(err)
	}
	f.svc.MarkState(item.ID, StateRunning, "", 1)
	f.svc.MarkState(item.ID, StateDone, "", 1)
	f.svc.MarkState(item.ID, StateQueued, "", 1)
	got, _ := f.svc.Item("m1")
	if got.State != StateDone {
		t.Fatalf("state regressed to %q", got.State)
	}
}

func TestFailedMemoryStaysBlockedAcrossRestartAndFollowUpSends(t *testing.T) {
	store := newMemStore()
	delivery := newFakeDelivery()
	memory := newFakeMemory()
	memory.setFail("m1", errors.New("disk full"))
	open := func() *Service {
		svc, err := Open(Config{
			WorkspaceID: "ws1", ProjectID: "p1", DeviceID: "dev1",
			Store: store, Delivery: delivery, Memory: memory, Dispatch: true,
			Async: func(fn func()) { go fn() },
		})
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	first := open()
	if _, err := first.SubmitID("m1", "remember this", ptr(target("p1", "botA"))); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Remember("m1", "project"); err != nil {
		t.Fatal(err)
	}
	if _, err := first.SubmitID("m2", "do the work", ptr(target("p1", "botA"))); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Second)
	for {
		item, ok := first.Item("m2")
		if ok && item.State == StateError {
			if len(item.Requires) != 1 || item.Requires[0] != "m1" {
				t.Fatalf("m2 requires = %v, want [m1]", item.Requires)
			}
			break
		}
		select {
		case <-time.After(5 * time.Millisecond):
		case <-deadline:
			t.Fatalf("m2 never blocked: %+v", item)
		}
	}

	// A restart keeps the failed prerequisite in the durable feed, so a fresh
	// service and further sends stay blocked without any transient outcome.
	second := open()
	second.Pump()
	if _, err := second.SubmitID("m3", "another task", ptr(target("p1", "botA"))); err != nil {
		t.Fatal(err)
	}
	if _, err := second.SubmitID("m4", "a different bot", ptr(target("p1", "botB"))); err != nil {
		t.Fatal(err)
	}
	for {
		item, ok := second.Item("m3")
		if ok && item.State == StateError {
			if len(item.Requires) != 1 || item.Requires[0] != "m1" {
				t.Fatalf("m3 requires = %v, want [m1]", item.Requires)
			}
			break
		}
		select {
		case <-time.After(5 * time.Millisecond):
		case <-deadline:
			t.Fatalf("m3 never blocked after restart: %+v", item)
		}
	}
	for _, id := range []string{"m2", "m3"} {
		if _, ok := delivery.delivered(id); ok {
			t.Fatalf("%s was delivered despite a failed prerequisite", id)
		}
	}
	// The other Bot is independent.
	deadline = time.After(2 * time.Second)
	for {
		item, ok := second.Item("m4")
		if ok && item.State == StateQueued {
			break
		}
		select {
		case <-time.After(5 * time.Millisecond):
		case <-deadline:
			t.Fatalf("m4 did not proceed: %+v", item)
		}
	}

	// Retrying the blocked task re-runs the failed source first. Only after it
	// commits does the task deliver with the durable entry id.
	memory.setFail("m1", nil)
	if _, err := second.Retry("m3"); err != nil {
		t.Fatal(err)
	}
	deadline = time.After(2 * time.Second)
	for {
		item, ok := second.Item("m3")
		if ok && item.State == StateQueued {
			if len(item.MemoryIDs) != 1 || item.MemoryIDs[0] != "mem-m1" {
				t.Fatalf("m3 memory ids = %v", item.MemoryIDs)
			}
			break
		}
		select {
		case <-time.After(5 * time.Millisecond):
		case <-deadline:
			t.Fatalf("m3 did not deliver after retry: %+v", item)
		}
	}
}

func TestConcurrentSubmitIDIsAtomicAndRejectsMismatchedPayload(t *testing.T) {
	f := newFixture(t, false)
	const workers = 32
	var wg sync.WaitGroup
	items := make([]Item, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			items[i], errs[i] = f.svc.SubmitID("same-id", "one body", ptr(target("p1", "botA")))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("worker %d: %v", i, err)
		}
		if items[i].ID != "same-id" {
			t.Fatalf("worker %d got %q", i, items[i].ID)
		}
	}
	if got := f.store.count(); got != 1 {
		t.Fatalf("store has %d rows, want 1", got)
	}
	if _, err := f.svc.SubmitID("same-id", "different body", ptr(target("p1", "botA"))); !errors.Is(err, ErrIDConflict) {
		t.Fatalf("different body error = %v, want ErrIDConflict", err)
	}
	if _, err := f.svc.SubmitID("same-id", "one body", ptr(target("p1", "botB"))); !errors.Is(err, ErrIDConflict) {
		t.Fatalf("different target error = %v, want ErrIDConflict", err)
	}
	if _, err := f.svc.SubmitIDFrom("other-device", "same-id", "one body", ptr(target("p1", "botA"))); !errors.Is(err, ErrIDConflict) {
		t.Fatalf("different sender error = %v, want ErrIDConflict", err)
	}
}

type staleStore struct {
	*memStore
	stale []Item
	once  bool
}

func (s *staleStore) Load(ctx Context) ([]Item, error) {
	if !s.once {
		s.once = true
		return append([]Item(nil), s.stale...), nil
	}
	return s.memStore.Load(ctx)
}

func TestReloadNeverDowngradesNewerLiveState(t *testing.T) {
	store := &staleStore{memStore: newMemStore()}
	svc, err := Open(Config{WorkspaceID: "ws1", ProjectID: "p1", Store: store, Dispatch: false})
	if err != nil {
		t.Fatal(err)
	}
	item, err := svc.SubmitID("m1", "hello", ptr(target("p1", "botA")))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.MarkState(item.ID, StateDone, "", 1); err != nil {
		t.Fatal(err)
	}
	// The next Load returns the row as it looked before MarkState.
	store.stale = []Item{{ID: "m1", Kind: ItemKindUser, Text: "hello", Target: target("p1", "botA"), State: StatePending}}
	if err := svc.Reload(nil); err != nil {
		t.Fatal(err)
	}
	got, ok := svc.Item("m1")
	if !ok || got.State != StateDone {
		t.Fatalf("reload downgraded live state: %+v", got)
	}
}

type failingUpdateStore struct {
	*memStore
	fail bool
}

func (s *failingUpdateStore) Update(ctx Context, item Item) error {
	if s.fail {
		return errors.New("write refused")
	}
	return s.memStore.Update(ctx, item)
}

func TestPersistenceFailureIsReportedInsteadOfMarkedComplete(t *testing.T) {
	store := &failingUpdateStore{memStore: newMemStore()}
	var reported []error
	svc, err := Open(Config{
		WorkspaceID: "ws1", ProjectID: "p1", Store: store, Dispatch: false,
		OnError: func(err error) { reported = append(reported, err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err := svc.SubmitID("m1", "hello", ptr(target("p1", "botA")))
	if err != nil {
		t.Fatal(err)
	}
	store.fail = true
	if err := svc.MarkState(item.ID, StateDone, "", 1); err == nil {
		t.Fatal("MarkState swallowed a persistence failure")
	}
	if len(reported) == 0 {
		t.Fatal("persistence failure was not reported")
	}
	got, _ := svc.Item("m1")
	if got.State == StateDone {
		t.Fatalf("state was marked done despite a failed write: %+v", got)
	}
}

func TestProjectServicesKeepSameNamedBotsAndMessageIDsSeparate(t *testing.T) {
	open := func(projectID string) *Service {
		svc, err := Open(Config{
			WorkspaceID: "ws1", ProjectID: projectID, DeviceID: "dev1",
			Store: newMemStore(), Delivery: newFakeDelivery(), Dispatch: false,
		})
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	one := open("p1")
	two := open("p2")
	if _, err := one.SubmitID("m1", "from project one", ptr(target("p1", "botA"))); err != nil {
		t.Fatal(err)
	}
	if _, err := two.SubmitID("m1", "from project two", ptr(target("p2", "botA"))); err != nil {
		t.Fatal(err)
	}
	itemOne, _ := one.Item("m1")
	itemTwo, _ := two.Item("m1")
	if itemOne.Text != "from project one" || itemTwo.Text != "from project two" {
		t.Fatalf("same id leaked across projects: %+v / %+v", itemOne, itemTwo)
	}
	if _, err := one.SubmitID("foreign", "x", ptr(target("p2", "botA"))); !errors.Is(err, ErrForeignTarget) {
		t.Fatalf("foreign target error = %v, want ErrForeignTarget", err)
	}
	// Plain text belongs to the feed that received it.
	note, err := one.Submit("project one note", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := two.Item(note.ID); ok {
		t.Fatal("a plain message crossed project feeds")
	}
	if _, err := Open(Config{WorkspaceID: "ws1", Store: newMemStore(), Dispatch: false}); !errors.Is(err, ErrProjectRequired) {
		t.Fatalf("Open without project = %v, want ErrProjectRequired", err)
	}
}

func TestImportTakesOnlyVerifiableProjectRows(t *testing.T) {
	f := newFixture(t, false)
	parent := Item{
		ID: "legacy-parent", Kind: ItemKindUser, Text: "project one task",
		Time: time.Unix(100, 0), Target: target("p1", "botA"), State: StateDone,
	}
	imported, err := f.svc.Import(parent)
	if err != nil || !imported {
		t.Fatalf("import parent = %v, %v", imported, err)
	}
	if _, err := f.svc.Import(Item{
		ID: "foreign", Kind: ItemKindUser, Text: "other project",
		Target: target("p2", "botA"),
	}); !errors.Is(err, ErrForeignTarget) {
		t.Fatalf("foreign import = %v, want ErrForeignTarget", err)
	}
	if imported, err := f.svc.Import(Item{
		ID: "unexplained", Kind: ItemKindUser, Text: "no project or parent",
	}); err != nil || imported {
		t.Fatalf("unexplained row imported = %v, %v", imported, err)
	}
	if imported, err := f.svc.Import(Item{
		ID: "orphan-reply", Kind: ItemKindReply, Text: "reply", ReplyTo: "missing",
	}); err != nil || imported {
		t.Fatalf("orphan reply imported = %v, %v", imported, err)
	}
	if imported, err := f.svc.Import(Item{
		ID: "legacy-reply", Kind: ItemKindReply, Text: "answer", ReplyTo: "legacy-parent",
	}); err != nil || !imported {
		t.Fatalf("reply after its parent imported = %v, %v", imported, err)
	}
}

func ptr[T any](value T) *T { return &value }
