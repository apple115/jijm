package app

import (
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/core"
)

type gatedLoadDocService struct {
	localDocsAPI
	gate    chan struct{}
	entered chan struct{}
	calls   atomic.Int32
}

func (g *gatedLoadDocService) LoadChatItems(chatID string) ([]ChatItem, error) {
	g.calls.Add(1)
	select {
	case g.entered <- struct{}{}:
	default:
	}
	<-g.gate
	return g.localDocsAPI.LoadChatItems(chatID)
}

func (g *gatedLoadDocService) LoadChatItemsPage(chatID string, beforeIndex, limit int) (core.ChatItemsPage, error) {
	g.calls.Add(1)
	select {
	case g.entered <- struct{}{}:
	default:
	}
	<-g.gate
	return g.localDocsAPI.LoadChatItemsPage(chatID, beforeIndex, limit)
}

func TestRefreshChatDocProjectionCoalescesWhileInFlight(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	chatID := c.meta.ID
	gated := &gatedLoadDocService{
		localDocsAPI: svc,
		gate:         make(chan struct{}),
		entered:      make(chan struct{}, 8),
	}
	a.localDocs = gated
	ui := newTestUILoop(a)
	t.Cleanup(ui.stop)

	ui.do(t, func() {
		for range 5 {
			a.refreshChatDocProjection(chatID)
		}
	})
	select {
	case <-gated.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first LoadChatItems never started")
	}
	time.Sleep(200 * time.Millisecond)
	if got := gated.calls.Load(); got != 1 {
		t.Fatalf("LoadChatItems calls while first load in flight = %d, want 1 coalesced", got)
	}
	close(gated.gate)
	deadline := time.Now().Add(2 * time.Second)
	for gated.calls.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("coalesced rerun never started, calls = %d", gated.calls.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if got := gated.calls.Load(); got != 2 {
		t.Fatalf("LoadChatItems calls after settle = %d, want 2 (first plus one coalesced rerun)", got)
	}
}
