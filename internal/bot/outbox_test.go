package bot

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestQuietPolicy(t *testing.T) {
	tests := []struct {
		level ProactiveLevel
		class MessageClass
		want  bool
	}{
		{ProactiveQuiet, ClassWaiting, true},
		{ProactiveQuiet, ClassAnomaly, true},
		{ProactiveQuiet, ClassProgress, false},
		{ProactiveQuiet, ClassDone, false},
		{ProactiveQuiet, ClassInfo, false},
		{ProactiveNormal, ClassWaiting, true},
		{ProactiveNormal, ClassAnomaly, true},
		{ProactiveNormal, ClassDone, true},
		{ProactiveNormal, ClassProgress, false},
		{ProactiveActive, ClassProgress, true},
		{ProactiveActive, ClassInfo, true},
		{ProactiveLevel("bogus"), ClassWaiting, true},
		{ProactiveLevel("bogus"), ClassDone, false},
		{ProactiveQuiet, MessageClass("bogus"), false},
	}
	for _, test := range tests {
		if got := ShouldNotify(test.class, test.level); got != test.want {
			t.Errorf("ShouldNotify(%q, %q) = %v, want %v", test.class, test.level, got, test.want)
		}
	}
}

func TestOutboxCoalescesAndQuietPolicyUpdatesBoard(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	var sent []Outbound
	var board []Outbound
	sender := SenderFunc(func(ctx context.Context, msg Outbound) error {
		sent = append(sent, msg)
		return nil
	})
	engine, err := Open(root, nil,
		WithClock(clock),
		WithSender(sender),
		WithBoardSink(func(msg Outbound) { board = append(board, msg) }),
		WithRatePolicy(RatePolicy{}),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Outbox().Enqueue(Outbound{ChatID: "c1", Class: ClassWaiting, Text: "need approval"}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Outbox().Enqueue(Outbound{ChatID: "c1", Class: ClassProgress, Text: "tests running"}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Outbox().Enqueue(Outbound{ChatID: "c1", Class: ClassWaiting, Text: "need approval (updated)"}); err != nil {
		t.Fatal(err)
	}
	if engine.Outbox().Len() != 2 {
		t.Fatalf("queued = %d, want 2", engine.Outbox().Len())
	}
	queued := engine.Outbox().Pending()
	if queued[0].Class != ClassWaiting || queued[0].Text != "need approval (updated)" || queued[0].Merged != 1 {
		t.Fatalf("coalesced waiting = %+v", queued[0])
	}
	if queued[1].Class != ClassProgress || queued[1].Text != "tests running" {
		t.Fatalf("progress = %+v", queued[1])
	}

	// The queue is durable before dispatch.
	reloaded, err := OpenOutbox(root, clock, RatePolicy{})
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Len() != 2 {
		t.Fatalf("reloaded outbox len = %d", reloaded.Len())
	}

	result, err := engine.DispatchOutbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Delivered) != 2 || len(result.Deferred) != 0 {
		t.Fatalf("dispatch result = %+v", result)
	}
	if len(sent) != 1 || sent[0].Class != ClassWaiting || sent[0].Text != "need approval (updated)" {
		t.Fatalf("sent = %+v", sent)
	}
	if len(board) != 1 || board[0].Class != ClassProgress || board[0].Text != "tests running" {
		t.Fatalf("board = %+v", board)
	}
	if !result.Delivered[0].Notify || result.Delivered[1].Notify || !result.Delivered[1].BoardOnly {
		t.Fatalf("delivery flags = %+v", result.Delivered)
	}
	if engine.Outbox().Len() != 0 {
		t.Fatalf("outbox after dispatch = %d", engine.Outbox().Len())
	}
}

func TestOutboxPerChatRateLimitDefersWithoutDropping(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	var sent []Outbound
	sender := SenderFunc(func(ctx context.Context, msg Outbound) error {
		sent = append(sent, msg)
		return nil
	})
	engine, err := Open(root, nil,
		WithClock(clock),
		WithSender(sender),
		WithRatePolicy(RatePolicy{PerChat: 10 * time.Second}),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Outbox().Enqueue(Outbound{ChatID: "c1", Class: ClassWaiting, Text: "first"}); err != nil {
		t.Fatal(err)
	}
	result, err := engine.DispatchOutbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Delivered) != 1 || len(sent) != 1 {
		t.Fatalf("first dispatch = %+v sent=%d", result, len(sent))
	}

	clock.Advance(time.Second)
	if _, err := engine.Outbox().Enqueue(Outbound{ChatID: "c1", Class: ClassWaiting, Text: "second"}); err != nil {
		t.Fatal(err)
	}
	result, err = engine.DispatchOutbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Delivered) != 0 || len(result.Deferred) != 1 {
		t.Fatalf("rate-limited dispatch = %+v", result)
	}
	if len(sent) != 1 || engine.Outbox().Len() != 1 {
		t.Fatalf("sent=%d queued=%d", len(sent), engine.Outbox().Len())
	}

	clock.Advance(9 * time.Second)
	result, err = engine.DispatchOutbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Delivered) != 1 || len(sent) != 2 || sent[1].Text != "second" {
		t.Fatalf("after window dispatch = %+v sent=%+v", result, sent)
	}
	if engine.Outbox().Len() != 0 {
		t.Fatalf("queued after window = %d", engine.Outbox().Len())
	}
}

func TestOutboxGlobalRateLimit(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	var sent []Outbound
	sender := SenderFunc(func(ctx context.Context, msg Outbound) error {
		sent = append(sent, msg)
		return nil
	})
	engine, err := Open(root, nil,
		WithClock(clock),
		WithSender(sender),
		WithRatePolicy(RatePolicy{Global: 5 * time.Second}),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Outbox().Enqueue(Outbound{ChatID: "c1", Class: ClassWaiting, Text: "one"}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Outbox().Enqueue(Outbound{ChatID: "c2", Class: ClassAnomaly, Text: "two"}); err != nil {
		t.Fatal(err)
	}
	result, err := engine.DispatchOutbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Delivered) != 1 || len(result.Deferred) != 1 || len(sent) != 1 {
		t.Fatalf("first global dispatch = %+v sent=%d", result, len(sent))
	}
	clock.Advance(5 * time.Second)
	result, err = engine.DispatchOutbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Delivered) != 1 || len(sent) != 2 || sent[1].ChatID != "c2" {
		t.Fatalf("second global dispatch = %+v sent=%+v", result, sent)
	}
	if engine.Outbox().Len() != 0 {
		t.Fatalf("queued = %d", engine.Outbox().Len())
	}
}

func TestRatePolicyWindow(t *testing.T) {
	clock := newFakeClock(testNow)
	policy := RatePolicy{Window: time.Hour, MaxPerWindow: 2}
	state := RateState{}
	for i := 0; i < 2; i++ {
		allowed, next := policy.Allows(state, "c1", clock.Now())
		if !allowed {
			t.Fatalf("send %d unexpectedly blocked", i)
		}
		state = policy.Record(next, "c1", clock.Now())
		clock.Advance(time.Second)
	}
	if allowed, _ := policy.Allows(state, "c1", clock.Now()); allowed {
		t.Fatal("third send should be blocked by window")
	}
	clock.Advance(time.Hour)
	if allowed, _ := policy.Allows(state, "c1", clock.Now()); !allowed {
		t.Fatal("send should be allowed after window rolls over")
	}
}

func TestSenderFailureKeepsMessageQueued(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	call := 0
	sender := SenderFunc(func(ctx context.Context, msg Outbound) error {
		call++
		if call == 1 {
			return errors.New("transport down")
		}
		return nil
	})
	engine, err := Open(root, nil, WithClock(clock), WithSender(sender), WithRatePolicy(RatePolicy{}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Outbox().Enqueue(Outbound{ChatID: "c1", Class: ClassWaiting, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.DispatchOutbox(context.Background()); err == nil {
		t.Fatal("expected sender error")
	}
	if engine.Outbox().Len() != 1 {
		t.Fatalf("message was dropped: queued=%d", engine.Outbox().Len())
	}
	result, err := engine.DispatchOutbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Delivered) != 1 || engine.Outbox().Len() != 0 {
		t.Fatalf("retry result = %+v queued=%d", result, engine.Outbox().Len())
	}
}
