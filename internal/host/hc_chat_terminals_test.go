package host

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"jijm/internal/hc"
)

type fakeChatTermHC struct {
	mu      sync.Mutex
	nextID  int
	terms   map[string]hc.Terminal
	killed  []string
	removed []string
}

func newFakeChatTermHC() *fakeChatTermHC {
	return &fakeChatTermHC{terms: make(map[string]hc.Terminal)}
}

func (f *fakeChatTermHC) List(context.Context) (hc.ListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]hc.Terminal, 0, len(f.terms))
	for _, t := range f.terms {
		out = append(out, t)
	}
	return hc.ListResult{Terminals: out}, nil
}

func (f *fakeChatTermHC) ListByLabels(ctx context.Context, labels map[string]string) (hc.ListResult, error) {
	result, err := f.List(ctx)
	if err != nil {
		return result, err
	}
	out := make([]hc.Terminal, 0, len(result.Terminals))
	for _, term := range result.Terminals {
		matched := true
		for key, want := range labels {
			if term.Labels[key] != want {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, term)
		}
	}
	result.Terminals = out
	return result, nil
}

func (f *fakeChatTermHC) Run(_ context.Context, spec hc.RunSpec) (hc.RunResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	addr := fmt.Sprintf("t%d", f.nextID)
	if spec.On != "" {
		addr = spec.On + "/" + addr
	}
	labels := make(map[string]string, len(spec.Labels))
	for k, v := range spec.Labels {
		labels[k] = v
	}
	f.terms[addr] = hc.Terminal{
		Address: addr,
		Cwd:     spec.Cwd,
		State:   "live",
		Labels:  labels,
	}
	name := spec.Name
	return hc.RunResult{Address: addr, Name: &name}, nil
}

func (f *fakeChatTermHC) Kill(_ context.Context, address string) (hc.Terminal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.killed = append(f.killed, address)
	t := f.terms[address]
	t.State = "exited"
	f.terms[address] = t
	return t, nil
}

func (f *fakeChatTermHC) Rm(_ context.Context, address string) (hc.RemoveResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, address)
	delete(f.terms, address)
	return hc.RemoveResult{}, nil
}

func TestHCChatTerminalsLifecycle(t *testing.T) {
	client := newFakeChatTermHC()
	backend := NewHCChatTerminals(HCChatTerminalsConfig{
		HC: func() ChatTerminalsHC { return client },
		Resolve: func(chatID, hintProjectID string) (ChatTerminalTarget, error) {
			if chatID == "chat-a" {
				return ChatTerminalTarget{On: "box", Cwd: "/srv/app"}, nil
			}
			return ChatTerminalTarget{Cwd: "/tmp"}, nil
		},
	})

	ctx := context.Background()
	t1, err := backend.CreateChatTerminal(ctx, "chat-a", CreateChatTerminalReq{})
	if err != nil {
		t.Fatalf("create t1: %v", err)
	}
	if t1.Name != "Terminal 1" || t1.ChatID != "chat-a" || t1.Cwd != "/srv/app" {
		t.Fatalf("unexpected t1: %+v", t1)
	}
	if !backend.HasAddress(t1.Address) {
		t.Fatalf("expected HasAddress(%s) true", t1.Address)
	}

	t2, err := backend.CreateChatTerminal(ctx, "chat-a", CreateChatTerminalReq{})
	if err != nil {
		t.Fatalf("create t2: %v", err)
	}
	if t2.Name != "Terminal 2" {
		t.Fatalf("expected Terminal 2, got %s", t2.Name)
	}

	other, err := backend.CreateChatTerminal(ctx, "chat-b", CreateChatTerminalReq{})
	if err != nil {
		t.Fatalf("create other: %v", err)
	}

	listA, err := backend.ListChatTerminals(ctx, "chat-a")
	if err != nil || len(listA) != 2 {
		t.Fatalf("list chat-a: len=%d err=%v", len(listA), err)
	}

	// Cross-chat close must be refused.
	if err := backend.CloseChatTerminal(ctx, "chat-b", t1.Address); !errors.Is(err, ErrTerminalUnavailable) {
		t.Fatalf("expected ErrTerminalUnavailable on cross-chat close, got %v", err)
	}

	// Close one terminal in chat-a.
	if err := backend.CloseChatTerminal(ctx, "chat-a", t1.Address); err != nil {
		t.Fatalf("close t1: %v", err)
	}
	listA, err = backend.ListChatTerminals(ctx, "chat-a")
	if err != nil || len(listA) != 1 || listA[0].Address != t2.Address {
		t.Fatalf("after closing t1: %+v err=%v", listA, err)
	}

	// CloseAll on chat-a leaves chat-b untouched.
	if err := backend.CloseChatTerminals(ctx, "chat-a"); err != nil {
		t.Fatalf("close all chat-a: %v", err)
	}
	listA, err = backend.ListChatTerminals(ctx, "chat-a")
	if err != nil || len(listA) != 0 {
		t.Fatalf("expected chat-a empty, got %+v err=%v", listA, err)
	}
	listB, err := backend.ListChatTerminals(ctx, "chat-b")
	if err != nil || len(listB) != 1 || listB[0].Address != other.Address {
		t.Fatalf("expected chat-b intact, got %+v err=%v", listB, err)
	}
}
