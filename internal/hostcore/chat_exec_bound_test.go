package hostcore

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/localstore"
)

// seedBoundRuntimeDevice pins one service directory to a fixed device id
// before it opens (the device file localstore reads on open).
func seedBoundRuntimeDevice(t *testing.T, dir, deviceID string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, localstore.DeviceFile), []byte(deviceID), 0o600); err != nil {
		t.Fatalf("seed device file: %v", err)
	}
}

// seedBoundRuntimeWorkspace gives a fresh directory an existing workspace
// identity so the two services below accept each other's snapshots.
func seedBoundRuntimeWorkspace(t *testing.T, dir, workspaceID string) {
	t.Helper()
	store, err := doc.OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore(%q): %v", dir, err)
	}
	if err := store.SaveWorkspace(doc.NewWorkspace(workspaceID, 1762764000000)); err != nil {
		t.Fatalf("seed workspace %q: %v", dir, err)
	}
}

func openBoundRuntimeService(t *testing.T, dir string) *localstore.Service {
	t.Helper()
	svc, err := localstore.OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService(%q): %v", dir, err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func flushBoundRuntime(t *testing.T, svc *localstore.Service) {
	t.Helper()
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
}

// syncBoundRuntimeDoc copies one document from src to dst by snapshot.
func syncBoundRuntimeDoc(t *testing.T, src, dst *localstore.Service, docID string) {
	t.Helper()
	flushBoundRuntime(t, src)
	data, _, err := src.SyncSnapshot(docID)
	if err != nil {
		t.Fatalf("SyncSnapshot(%s): %v", docID, err)
	}
	if err := dst.SyncImportSnapshot(docID, data); err != nil {
		t.Fatalf("SyncImportSnapshot(%s): %v", docID, err)
	}
	flushBoundRuntime(t, dst)
}

// TestChatExecBoundOnlyBoundRuntimeRuns is the runtime half of the
// cross-device claim contract: the same synced item sits in both
// libraries, but only the bound host's ChatRuntime may start a turn for
// it. The other device's runtime sees the document change, pumps, and
// must start nothing.
func TestChatExecBoundOnlyBoundRuntimeRuns(t *testing.T) {
	const (
		idA    = "aaaaaaaaaaaaaaaa"
		idB    = "bbbbbbbbbbbbbbbb"
		chatID = "5a6d2c91"
		text   = "only b runs this"
	)
	dirA, dirB := t.TempDir(), t.TempDir()
	seedBoundRuntimeDevice(t, dirA, idA)
	svcA := openBoundRuntimeService(t, dirA)
	seedBoundRuntimeDevice(t, dirB, idB)
	seedBoundRuntimeWorkspace(t, dirB, svcA.WorkspaceID())
	svcB := openBoundRuntimeService(t, dirB)
	if svcA.DeviceID() != idA || svcB.DeviceID() != idB {
		t.Fatalf("device ids = %q/%q, want %q/%q", svcA.DeviceID(), svcB.DeviceID(), idA, idB)
	}

	if err := svcA.CreateChatRow(core.Chat{
		ID: chatID, Title: "bound chat", HostID: idB,
		Created: 1762764001, Updated: 1762764001000,
	}); err != nil {
		t.Fatalf("CreateChatRow on A: %v", err)
	}
	itemID, err := svcA.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatUser, Text: text, ExecState: "queued", Time: time.UnixMilli(1762764002000),
	})
	if err != nil {
		t.Fatalf("AppendChatItem on A: %v", err)
	}
	// First-sync handshake: B's own workspace ops to A, then A's workspace
	// and chat snapshots to B, so both libraries hold the item.
	flushBoundRuntime(t, svcB)
	bOps, complete, err := svcB.SyncOpsSince(localstore.SyncWorkspaceDoc, doc.VV{})
	if err != nil || !complete {
		t.Fatalf("B workspace ops: complete=%v err=%v", complete, err)
	}
	if err := svcA.SyncApply(localstore.SyncWorkspaceDoc, bOps); err != nil {
		t.Fatalf("apply B workspace ops on A: %v", err)
	}
	syncBoundRuntimeDoc(t, svcA, svcB, localstore.SyncWorkspaceDoc)
	syncBoundRuntimeDoc(t, svcA, svcB, "chat-"+chatID)
	if meta, ok := svcB.ChatMeta(chatID); !ok || meta.HostID != idB {
		t.Fatalf("B chat row = %+v ok=%v, want HostID %q", meta, ok, idB)
	}

	loop := newSessionLoop()
	defer loop.stop()
	var fakes []*fakeRuntimeChat
	var starts []runtimeStart
	oldStart := startRuntimeSession
	startRuntimeSession = func(_ context.Context, start runtimeStart) (chatSession, error) {
		starts = append(starts, start)
		fake := newFakeRuntimeChatForEngine(start.id, "sess-bound")
		fakes = append(fakes, fake)
		return fake, nil
	}
	t.Cleanup(func() { startRuntimeSession = oldStart })

	newRuntime := func(svc *localstore.Service) *ChatRuntime {
		return NewChatRuntime(SessionConfig{
			Docs:     svc,
			Context:  context.Background(),
			Post:     loop.post,
			Cwd:      t.TempDir(),
			Settings: filepath.Join(t.TempDir(), "settings.json"),
			Notice:   func(string, bool) {},
		})
	}

	// The non-bound device starts and receives the document change: its
	// pump must not reach the engine at all.
	rtA := newRuntime(svcA)
	loop.do(t, rtA.Start)
	defer loop.do(t, rtA.Stop)
	loop.do(t, func() { rtA.DocumentsChanged("chat-" + chatID) })
	loop.do(t, func() { rtA.DocumentsChanged("workspace") })
	var startsAfterA int
	loop.do(t, func() { startsAfterA = len(starts) })
	if startsAfterA != 0 {
		t.Fatalf("non-bound runtime started %d engine sessions, want 0", startsAfterA)
	}
	if state, exists, err := svcA.ChatItemExec(chatID, itemID); err != nil || exists && state == "running" {
		t.Fatalf("A exec state = %q exists=%v err=%v, want untouched", state, exists, err)
	}

	// The bound host's runtime claims the item and runs exactly one turn.
	rtB := newRuntime(svcB)
	loop.do(t, rtB.Start)
	defer loop.do(t, rtB.Stop)
	waitRuntime(t, loop, "bound runtime turn done", func() bool {
		state, exists, err := svcB.ChatItemExec(chatID, itemID)
		return err == nil && exists && state == "done"
	})
	var totalStarts int
	var texts []string
	loop.do(t, func() {
		totalStarts = len(starts)
		if len(fakes) > 0 {
			texts = fakes[0].textsSnapshot()
		}
	})
	if totalStarts != 1 {
		t.Fatalf("engine sessions started = %d, want exactly 1 (bound host only)", totalStarts)
	}
	if len(texts) != 1 || texts[0] != text {
		t.Fatalf("engine turns = %v, want [%q]", texts, text)
	}
	// The non-bound library still shows no execution of its own.
	if state, exists, err := svcA.ChatItemExec(chatID, itemID); err != nil || exists && (state == "running" || state == "done") {
		t.Fatalf("A exec state after B ran = %q exists=%v err=%v, want untouched (no local claim)", state, exists, err)
	}
}

// TestChatExecDocChannelDepositRunsOnBoundHost is the desktop send path:
// the GUI deposits its message through the chat doc channel into the
// bound host's own store, which stamps the author with the host's device
// id. The channel's queued mark is the only thing distinguishing that
// deposit from history, and the bound runtime must claim it and run
// exactly one turn — before the fix it was silently never a candidate.
func TestChatExecDocChannelDepositRunsOnBoundHost(t *testing.T) {
	const (
		idB    = "bbbbbbbbbbbbbbbb"
		chatID = "5a6d2c93"
		text   = "desktop deposit"
	)
	dirB := t.TempDir()
	seedBoundRuntimeDevice(t, dirB, idB)
	svcB := openBoundRuntimeService(t, dirB)
	if err := svcB.CreateChatRow(core.Chat{
		ID: chatID, Title: "local chat", HostID: idB,
		Created: 1762764001, Updated: 1762764001000,
	}); err != nil {
		t.Fatalf("CreateChatRow on B: %v", err)
	}

	loop := newSessionLoop()
	defer loop.stop()
	var fakes []*fakeRuntimeChat
	var starts []runtimeStart
	oldStart := startRuntimeSession
	startRuntimeSession = func(_ context.Context, start runtimeStart) (chatSession, error) {
		starts = append(starts, start)
		fake := newFakeRuntimeChatForEngine(start.id, "sess-deposit")
		fakes = append(fakes, fake)
		return fake, nil
	}
	t.Cleanup(func() { startRuntimeSession = oldStart })

	rtB := NewChatRuntime(SessionConfig{
		Docs:     svcB,
		Context:  context.Background(),
		Post:     loop.post,
		Cwd:      t.TempDir(),
		Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice:   func(string, bool) {},
	})
	loop.do(t, rtB.Start)
	defer loop.do(t, rtB.Stop)

	var itemID string
	var depErr error
	loop.do(t, func() {
		itemID, depErr = rtB.AppendChatDocItem(chatID, core.ChatItem{
			Kind: core.ChatUser, Text: text, Time: time.UnixMilli(1762764002000),
		})
	})
	if depErr != nil {
		t.Fatalf("AppendChatDocItem: %v", depErr)
	}
	// The composition root's document-change hook delivers this pump.
	loop.do(t, func() { rtB.DocumentsChanged("chat-" + chatID) })

	waitRuntime(t, loop, "channel deposit turn done", func() bool {
		state, exists, err := svcB.ChatItemExec(chatID, itemID)
		return err == nil && exists && state == "done"
	})
	var totalStarts int
	var texts []string
	loop.do(t, func() {
		totalStarts = len(starts)
		if len(fakes) > 0 {
			texts = fakes[0].textsSnapshot()
		}
	})
	if totalStarts != 1 {
		t.Fatalf("engine sessions started = %d, want exactly 1", totalStarts)
	}
	if len(texts) != 1 || texts[0] != text {
		t.Fatalf("engine turns = %v, want [%q]", texts, text)
	}
}
