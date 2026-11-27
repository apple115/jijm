package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"jijm/spike/tsnetbridge"
)

func waitStarting(t *testing.T, m *startManager) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m.isStarting() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("start did not enter starting state")
}

func TestStopCancelsInFlightStart(t *testing.T) {
	entered := make(chan struct{})
	m := &startManager{}
	m.startFn = func(ctx context.Context, _ tsnetbridge.NodeConfig) (*tsnetbridge.Node, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}

	result := make(chan int, 1)
	go func() { result <- int(m.start(tsnetbridge.NodeConfig{})) }()
	<-entered
	m.stop()

	select {
	case rc := <-result:
		if rc == 0 {
			t.Fatal("start returned 0 after stop")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("start did not return after stop")
	}
	if m.currentNode() != nil {
		t.Fatal("stopped start published a node")
	}
}

func TestStartWhileStartingReturnsBusy(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	m := &startManager{}
	m.startFn = func(context.Context, tsnetbridge.NodeConfig) (*tsnetbridge.Node, error) {
		calls.Add(1)
		close(entered)
		<-release
		return &tsnetbridge.Node{}, nil
	}

	result := make(chan int, 1)
	go func() { result <- int(m.start(tsnetbridge.NodeConfig{})) }()
	<-entered
	if rc := int(m.start(tsnetbridge.NodeConfig{})); rc != 1 {
		t.Fatalf("second start = %d, want 1 (busy)", rc)
	}
	close(release)
	if rc := <-result; rc != 0 {
		t.Fatalf("first start = %d, want 0", rc)
	}
	if calls.Load() != 1 {
		t.Fatalf("startFn ran %d times, want 1", calls.Load())
	}
}

func TestLoginURLIsAvailableWhileWaitingForAuthorization(t *testing.T) {
	const loginURL = "https://login.tailscale.com/a/example"
	notified := make(chan struct{})
	release := make(chan struct{})
	m := &startManager{}
	m.startFn = func(ctx context.Context, cfg tsnetbridge.NodeConfig) (*tsnetbridge.Node, error) {
		if cfg.OnLoginURL != nil {
			cfg.OnLoginURL(loginURL)
		}
		close(notified)
		<-ctx.Done()
		<-release
		if cfg.OnLoginURL != nil {
			cfg.OnLoginURL(loginURL)
		}
		return nil, ctx.Err()
	}

	result := make(chan int, 1)
	go func() { result <- int(m.start(tsnetbridge.NodeConfig{})) }()
	defer func() {
		m.stop()
		close(release)
		<-result
		if got := m.pendingLoginURL(); got != "" {
			t.Errorf("URL after stopped startup completed = %q, want empty", got)
		}
	}()
	<-notified
	if got := m.pendingLoginURL(); got != loginURL {
		t.Errorf("pending URL = %q, want %q", got, loginURL)
	}
	if m.currentNode() != nil {
		t.Error("node published before authorization")
	}
	m.stop()
	if got := m.pendingLoginURL(); got != "" {
		t.Errorf("URL after stop = %q, want empty", got)
	}
}

func TestNodeContextStaysActiveUntilStop(t *testing.T) {
	var nodeCtx context.Context
	m := &startManager{}
	m.startFn = func(ctx context.Context, _ tsnetbridge.NodeConfig) (*tsnetbridge.Node, error) {
		nodeCtx = ctx
		return &tsnetbridge.Node{}, nil
	}

	if rc := int(m.start(tsnetbridge.NodeConfig{})); rc != 0 {
		t.Fatalf("start = %d, want 0", rc)
	}
	defer m.stop()
	if err := nodeCtx.Err(); err != nil {
		t.Fatalf("context canceled while the node is running: %v", err)
	}
	m.stop()
	if err := nodeCtx.Err(); err != context.Canceled {
		t.Fatalf("context after stop = %v, want context canceled", err)
	}
}

func TestStartPublishesNodeAndStopClearsIt(t *testing.T) {
	m := &startManager{}
	m.startFn = func(context.Context, tsnetbridge.NodeConfig) (*tsnetbridge.Node, error) {
		return &tsnetbridge.Node{}, nil
	}

	if rc := int(m.start(tsnetbridge.NodeConfig{})); rc != 0 {
		t.Fatalf("start = %d, want 0", rc)
	}
	if m.currentNode() == nil {
		t.Fatal("start did not publish node")
	}
	m.stop()
	if m.currentNode() != nil {
		t.Fatal("stop did not clear node")
	}
}
