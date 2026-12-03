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
		WorkspaceID: "ws1",
		DeviceID:    "dev1",
		Store:       f.store,
		Delivery:    f.delivery,
		Memory:      f.memory,
		Dispatch:    dispatch,
		Async:       func(fn func()) { go fn() },
		Now:         func() time.Time { return time.Unix(1000, 0) },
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
		WorkspaceID: "ws1", Store: store, Delivery: delivery, Dispatch: false,
		Async: func(fn func()) { go fn() },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.SubmitID("m1", "survive the restart", ptr(target("p1", "botA"))); err != nil {
		t.Fatal(err)
	}

	second, err := Open(Config{
		WorkspaceID: "ws1", Store: store, Delivery: delivery, Dispatch: true,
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

func ptr[T any](value T) *T { return &value }
