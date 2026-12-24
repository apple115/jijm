package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"jijm/internal/remote"
)

// pendingFlushGuard is the per-host in-flight flag for pending flushes:
// it keeps two flush goroutines (doc tombstones + presentations) from
// running for the same host at once. Flush goroutines clear their own
// flag, so the guard carries its own mutex instead of living on the
// UI-loop-only outboxBusy map.
type pendingFlushGuard struct {
	mu   sync.Mutex
	busy map[string]bool
}

// acquire marks key in flight and reports whether the caller won it.
func (g *pendingFlushGuard) acquire(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.busy == nil {
		g.busy = make(map[string]bool)
	}
	if g.busy[key] {
		return false
	}
	g.busy[key] = true
	return true
}

func (g *pendingFlushGuard) release(key string) {
	g.mu.Lock()
	delete(g.busy, key)
	g.mu.Unlock()
}

// This file is the GUI side of the local-first write closing (spec
// 2026-12-24 §5/§7/§11 step 3): a delete must leave a chat.doc_delete
// tombstone on the owning host, and an archive/rename made while that host
// is away must wait in a durable pending queue instead of rolling back.
// Every host write here runs on a background goroutine — never a blocking
// Call on the UI loop — following submitChatPresentation's pattern.

// protocolErrorCode extracts the wire code of a *remote.ProtocolError.
func protocolErrorCode(err error) (string, bool) {
	var protoErr *remote.ProtocolError
	if !errors.As(err, &protoErr) {
		return "", false
	}
	return protoErr.Code, true
}

// hostWriteFailureDropped reports whether a failed host write is settled
// for good: an older host that does not know the method ("unsupported")
// or a host that does not know the chat ("unknown_chat") will never accept
// it, so the pending entry is dropped instead of retried forever. The
// local change stays — that is the pre-existing exemption both
// chat.presentation and chat.doc_delete rely on.
func hostWriteFailureDropped(err error) bool {
	code, ok := protocolErrorCode(err)
	return ok && (code == "unsupported" || code == "unknown_chat")
}

// presentationFailure is what a failed live chat.presentation send should
// do to the optimistic local change.
type presentationFailure int

const (
	// presentationFailurePending queues the change for the next online
	// transition and keeps the local state (transient failures: timeout,
	// connection drop, busy/not_ready, internal, ...).
	presentationFailurePending presentationFailure = iota
	// presentationFailureRollback reverts the local change and tells the
	// person: the host explicitly refused this exact change.
	presentationFailureRollback
	// presentationFailureDrop keeps the local change silently and queues
	// nothing: the host cannot ever take it (unsupported, or a brand-new
	// local draft it does not know yet).
	presentationFailureDrop
)

// classifyPresentationFailure decides the fate of one failed
// chat.presentation call. Only an explicit refusal — bad_request (the
// change itself is invalid) or chat_refused (the host's policy refused
// it) — rolls the local copy back. unsupported always drops;
// unknown_chat drops only for a chat with no rows yet (a local draft the
// host has never seen), matching the exemption submitChatPresentation
// always had, and queues otherwise. Everything else is transient and
// queues for the next online transition.
func classifyPresentationFailure(err error, unknownChatExempt bool) presentationFailure {
	code, ok := protocolErrorCode(err)
	if !ok {
		return presentationFailurePending
	}
	switch code {
	case "unsupported":
		return presentationFailureDrop
	case "unknown_chat":
		if unknownChatExempt {
			return presentationFailureDrop
		}
		return presentationFailurePending
	case "bad_request", "chat_refused":
		return presentationFailureRollback
	default:
		return presentationFailurePending
	}
}

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// queuePendingPresentation persists one presentation change for the next
// online transition. It reports false when there is no projection store
// to hold the queue, so the caller can fall back to its onFail path.
func (a *App) queuePendingPresentation(pending pendingPresentation) bool {
	if a == nil || a.projection == nil {
		return false
	}
	pending.Title = cloneStringPtr(pending.Title)
	pending.Archived = cloneBoolPtr(pending.Archived)
	a.projection.AddPendingPresentation(pending)
	return true
}

// submitDocDelete records the tombstone for a chat whose local row has
// just been deleted and delivers chat.doc_delete to the owning host: the
// local execution host on the desktop, the bound host in mobile mode.
// The chat id lands in the durable pending_doc_deletes queue first, so
// even an offline delete (or a crash with the call in flight) retries on
// the next online transition instead of vanishing with the local row.
func (a *App) submitDocDelete(c *chatState) {
	if c == nil || strings.TrimSpace(c.meta.ID) == "" {
		return
	}
	chatID := c.meta.ID
	var hostID string
	if a.mobileMode {
		hostID = a.chatHostID(c)
	} else {
		hostID = a.localExecutionHostID()
	}
	link := a.remoteChatLinkForHost(hostID)
	if a.projection == nil {
		// No durable queue to fall back on: still try the live call.
		if link != nil && link.State() == remoteChatOnline {
			go callDocDelete(link, chatID)
		}
		return
	}
	a.projection.AddPendingDocDelete(chatID)
	if link != nil && link.State() == remoteChatOnline {
		a.flushPendingHostWrites(hostID, link)
	}
}

func callDocDelete(link *remoteChatLink, chatID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = link.Call(ctx, "chat.doc_delete", map[string]any{"chat_id": chatID}, nil)
}

// flushPendingHostWrites replays the durable pending queues (presentations
// first, then doc-delete tombstones) over one host link that is online.
//
// Triggers: remoteChatLink.postOpen — the per-connection hook that already
// flushes the outbox when a link comes up — and flushOutboxHost, which
// postOpen and every local-host (re)sync funnel through. Both call this
// with the just-opened link. The pendingBusy guard makes duplicate
// triggers harmless: a concurrent flush for the same host returns
// immediately, and a sequential one finds its entries already removed on
// success. Entries the host refuses transiently stay queued for the next
// online transition; a successful call, or unknown_chat/unsupported,
// removes the entry for good.
func (a *App) flushPendingHostWrites(hostID string, link *remoteChatLink) {
	if a == nil || a.projection == nil || link == nil || link.State() != remoteChatOnline {
		return
	}
	if len(a.projection.PendingPresentations()) == 0 && len(a.projection.PendingDocDeletes()) == 0 {
		return
	}
	key := strings.TrimSpace(hostID)
	if key == "" {
		key = strings.TrimSpace(link.record.HostID)
	}
	if key == "" {
		key = fmt.Sprintf("%p", link)
	}
	if !a.pendingFlush.acquire(key) {
		return
	}

	go func() {
		defer a.pendingFlush.release(key)
		a.flushPendingPresentations(link)
		a.flushPendingDocDeletes(link)
	}()
}

func (a *App) flushPendingPresentations(link *remoteChatLink) {
	for _, pending := range a.projection.PendingPresentations() {
		params := map[string]any{"chat_id": pending.ChatID}
		if pending.Title != nil {
			params["title"] = *pending.Title
		}
		if pending.Archived != nil {
			params["archived"] = *pending.Archived
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := link.Call(ctx, "chat.presentation", params, nil)
		cancel()
		if err == nil || hostWriteFailureDropped(err) {
			a.projection.RemovePendingPresentation(pending)
		}
		// Any other failure keeps the entry for the next online
		// transition; entries are independent chats/changes, so the
		// rest of the queue still gets its attempt.
	}
}

func (a *App) flushPendingDocDeletes(link *remoteChatLink) {
	for _, chatID := range a.projection.PendingDocDeletes() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := link.Call(ctx, "chat.doc_delete", map[string]any{"chat_id": chatID}, nil)
		cancel()
		if err == nil || hostWriteFailureDropped(err) {
			a.projection.RemovePendingDocDelete(chatID)
		}
	}
}
