package main

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/screencast"
)

type fakeUnlockController struct {
	mu      sync.Mutex
	inputs  []screencast.Input
	onEnter func()
}

func (f *fakeUnlockController) Send(input screencast.Input) error {
	f.mu.Lock()
	f.inputs = append(f.inputs, input)
	f.mu.Unlock()
	if input.Action == "key" && input.Key == "enter" && f.onEnter != nil {
		f.onEnter()
	}
	return nil
}

func (f *fakeUnlockController) Close() {}

func isolateUnlock(t *testing.T) (*atomic.Bool, *sync.Mutex, *string) {
	t.Helper()
	locked := &atomic.Bool{}
	stored := ""
	var mu sync.Mutex
	oldLocked, oldRead, oldWrite, oldDelete, oldWait := screenLocked, readUnlockPassword, writeUnlockPassword, removeUnlockPassword, screenUnlockWait
	screenUnlockWait = 300 * time.Millisecond
	screenLocked = func() bool { return locked.Load() }
	readUnlockPassword = func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		return stored, nil
	}
	writeUnlockPassword = func(password string) error {
		mu.Lock()
		defer mu.Unlock()
		stored = password
		return nil
	}
	removeUnlockPassword = func() error {
		mu.Lock()
		defer mu.Unlock()
		stored = ""
		return nil
	}
	t.Cleanup(func() {
		screenLocked, readUnlockPassword, writeUnlockPassword, removeUnlockPassword, screenUnlockWait = oldLocked, oldRead, oldWrite, oldDelete, oldWait
	})
	return locked, &mu, &stored
}

func TestManualUnlockRemembersSuccessfulPasswordOnly(t *testing.T) {
	locked, mu, stored := isolateUnlock(t)
	r := &hostRuntime{}
	locked.Store(true)
	if err := (r.wrapScreenController(&fakeUnlockController{})).Send(screencast.Input{Action: "text", Text: "wrong"}); err != nil {
		t.Fatal(err)
	}
	if err := (r.wrapScreenController(&fakeUnlockController{})).Send(screencast.Input{Action: "key", Key: "enter"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	if *stored != "" {
		t.Fatalf("stored %q while still locked", *stored)
	}
	mu.Unlock()

	if err := (r.wrapScreenController(&fakeUnlockController{})).Send(screencast.Input{Action: "text", Text: "secret"}); err != nil {
		t.Fatal(err)
	}
	if err := (r.wrapScreenController(&fakeUnlockController{})).Send(screencast.Input{Action: "key", Key: "enter"}); err != nil {
		t.Fatal(err)
	}
	locked.Store(false)
	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		got := *stored
		mu.Unlock()
		if got == "secret" {
			r.unlock.mu.Lock()
			loaded := r.unlock.loaded
			r.unlock.mu.Unlock()
			if !loaded {
				t.Fatal("remembered password was not cached")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("stored = %q, want secret", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAutoUnlockSendsSavedPasswordAndForgetsInvalidOne(t *testing.T) {
	locked, mu, stored := isolateUnlock(t)
	mu.Lock()
	*stored = "secret"
	mu.Unlock()
	r := &hostRuntime{}
	locked.Store(true)
	controller := &fakeUnlockController{onEnter: func() { locked.Store(false) }}
	r.autoUnlockScreen(controller)
	controller.mu.Lock()
	inputs := append([]screencast.Input(nil), controller.inputs...)
	controller.mu.Unlock()
	if len(inputs) != 2 || inputs[0].Action != "text" || inputs[0].Text != "secret" ||
		inputs[1].Action != "key" || inputs[1].Key != "enter" {
		t.Fatalf("auto unlock inputs = %+v", inputs)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	if *stored != "secret" {
		t.Fatalf("stored = %q after successful auto unlock", *stored)
	}
	mu.Unlock()

	r2 := &hostRuntime{}
	locked.Store(true)
	mu.Lock()
	*stored = "stale"
	mu.Unlock()
	r2.autoUnlockScreen(&fakeUnlockController{})
	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		got := *stored
		mu.Unlock()
		if got == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("stale password was not forgotten: %q", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAutoUnlockSkipsWhenLockedPasswordUnavailable(t *testing.T) {
	locked, _, _ := isolateUnlock(t)
	locked.Store(false)
	oldRead := readUnlockPassword
	readUnlockPassword = func() (string, error) { return "", errors.New("should not read while unlocked") }
	defer func() { readUnlockPassword = oldRead }()
	controller := &fakeUnlockController{}
	(&hostRuntime{}).autoUnlockScreen(controller)
	if len(controller.inputs) != 0 {
		t.Fatalf("unlocked screen received inputs: %+v", controller.inputs)
	}
}
