package hostcore

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/doc"
)

func collectFakeTexts(f *fakeRuntimeChat) []string {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.texts...)
}

func TestRestartResumePreToolReplaysOriginalPrompt(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createProjectChat(t, svc, "re500001", "", core.ChatRoleWork)
	cwd := t.TempDir()
	settings := filepath.Join(t.TempDir(), "settings.json")

	// First runtime: simulate an in-flight turn before any tool/assistant progress, then graceful Stop().
	image := core.ChatImage{Name: "health.png", MediaType: "image/png", Data: []byte("\x89PNG\r\n\x1a\nhealth")}
	if err := svc.PutChatBlobs(meta.ID, []core.ChatImage{image}); err != nil {
		t.Fatal(err)
	}
	loop1 := newSessionLoop()
	defer loop1.stop()
	rt1 := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop1.post,
		Cwd: cwd, Settings: settings, Notice: func(string, bool) {},
	})
	loop1.do(t, rt1.Start)
	loop1.do(t, func() {
		c := rt1.chat(meta.ID)
		c.working = true
		c.turn = &runtimeTurn{
			pending: runtimePending{id: "user:1", text: "deploy the app"},
		}
		c.items = []core.ChatItem{{ID: "user:1", Kind: core.ChatUser, Text: "deploy the app"}}
		c.pending = []runtimePending{{id: "user:2", text: "then verify health", images: []core.ChatImage{image}}}
	})
	loop1.do(t, rt1.Stop)

	cpPath := filepath.Join(svc.Dir(), restartResumeFileName)
	if _, err := os.Stat(cpPath); err != nil {
		t.Fatalf("expected restart checkpoint at %s: %v", cpPath, err)
	}

	// Second runtime: Start() must consume checkpoint and automatically run both turns.
	var mu sync.Mutex
	var fake *fakeRuntimeChat
	oldStart := startRuntimeSession
	startRuntimeSession = func(context.Context, runtimeStart) (chatSession, error) {
		f := newFakeRuntimeChat("sess-resume-1")
		mu.Lock()
		fake = f
		mu.Unlock()
		return f, nil
	}
	t.Cleanup(func() { startRuntimeSession = oldStart })

	loop2 := newSessionLoop()
	defer loop2.stop()
	rt2 := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop2.post,
		Cwd: cwd, Settings: settings, Notice: func(string, bool) {},
	})
	loop2.do(t, rt2.Start)
	defer loop2.do(t, rt2.Stop)

	if _, err := os.Stat(cpPath); !os.IsNotExist(err) {
		t.Fatalf("checkpoint should be consumed once on Start(), stat err = %v", err)
	}

	waitRuntime(t, loop2, "resumed pre-tool and queued turns", func() bool {
		mu.Lock()
		f := fake
		mu.Unlock()
		return len(collectFakeTexts(f)) >= 2
	})
	mu.Lock()
	f := fake
	mu.Unlock()
	got := collectFakeTexts(f)
	if got[0] != "deploy the app" || got[1] != "then verify health" {
		t.Fatalf("resumed prompts = %q, want original + queued", got)
	}
	f.mu.Lock()
	images := f.images[1]
	f.mu.Unlock()
	if len(images) != 1 || images[0].MediaType != image.MediaType || string(images[0].Data) != string(image.Data) {
		t.Fatalf("resumed queued attachments = %v, want the original image", images)
	}
}

func TestRestartResumeMidTurnUsesContinuationPrompt(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createProjectChat(t, svc, "re500002", "", core.ChatRoleWork)
	cwd := t.TempDir()
	settings := filepath.Join(t.TempDir(), "settings.json")

	// First runtime: turn already produced a tool call before graceful Stop().
	loop1 := newSessionLoop()
	defer loop1.stop()
	rt1 := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop1.post,
		Cwd: cwd, Settings: settings, Notice: func(string, bool) {},
	})
	loop1.do(t, rt1.Start)
	loop1.do(t, func() {
		c := rt1.chat(meta.ID)
		c.working = true
		c.turn = &runtimeTurn{
			pending: runtimePending{id: "user:1", text: "refactor database schema"},
		}
		c.items = []core.ChatItem{
			{ID: "user:1", Kind: core.ChatUser, Text: "refactor database schema"},
			{ID: "tool:1", Kind: core.ChatTool, ToolName: "Edit", ToolDetail: "schema.go", ToolDone: true, ToolOK: true},
		}
	})
	loop1.do(t, rt1.Stop)

	var mu sync.Mutex
	var fake *fakeRuntimeChat
	oldStart := startRuntimeSession
	startRuntimeSession = func(context.Context, runtimeStart) (chatSession, error) {
		f := newFakeRuntimeChat("sess-resume-2")
		mu.Lock()
		fake = f
		mu.Unlock()
		return f, nil
	}
	t.Cleanup(func() { startRuntimeSession = oldStart })

	loop2 := newSessionLoop()
	defer loop2.stop()
	rt2 := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop2.post,
		Cwd: cwd, Settings: settings, Notice: func(string, bool) {},
	})
	loop2.do(t, rt2.Start)
	defer loop2.do(t, rt2.Stop)

	waitRuntime(t, loop2, "resumed mid-turn continuation", func() bool {
		mu.Lock()
		f := fake
		mu.Unlock()
		return len(collectFakeTexts(f)) >= 1
	})
	mu.Lock()
	f := fake
	mu.Unlock()
	got := collectFakeTexts(f)
	if got[0] != restartResumeContinuationPrompt {
		t.Fatalf("mid-turn resume prompt = %q, want continuation prompt", got[0])
	}
}

func TestRestartResumeRemoteExecItemRetriesAndSettlesDone(t *testing.T) {
	host := openRuntimeService(t)
	phone := openRuntimeService(t)
	meta := createRuntimeChat(t, host, "re500003")
	createRuntimeChat(t, phone, meta.ID)
	cwd := t.TempDir()
	settings := filepath.Join(t.TempDir(), "settings.json")

	// Seed a remote user item authored by the phone and claimed as running on host.
	itemID, err := phone.AppendChatItem(meta.ID, core.ChatItem{Kind: core.ChatUser, Text: "run ios build", ExecState: "queued"})
	if err != nil {
		t.Fatal(err)
	}
	ops, complete, err := phone.SyncOpsSince("chat-"+meta.ID, doc.VV{})
	if err != nil || !complete {
		t.Fatalf("phone SyncOpsSince: complete=%v err=%v", complete, err)
	}
	if err := host.SyncApply("chat-"+meta.ID, ops); err != nil {
		t.Fatalf("host SyncApply: %v", err)
	}
	if _, _, ok, err := host.ClaimChatExec(meta.ID, itemID, 1); err != nil || !ok {
		t.Fatalf("ClaimChatExec ok=%v err=%v", ok, err)
	}

	// Simulate graceful Stop() while this remote exec turn was running with progress.
	loop1 := newSessionLoop()
	defer loop1.stop()
	rt1 := NewChatRuntime(SessionConfig{
		Docs: host, Context: context.Background(), Post: loop1.post,
		Cwd: cwd, Settings: settings, Notice: func(string, bool) {},
	})
	loop1.do(t, func() {
		c := rt1.chat(meta.ID)
		c.working = true
		execTurn := &core.ChatExecTurn{ItemID: itemID, Attempt: 1}
		c.turn = &runtimeTurn{
			pending: runtimePending{id: itemID, text: "run ios build", exec: execTurn, phone: true},
			exec:    execTurn,
		}
		c.items = []core.ChatItem{
			{ID: itemID, DocID: itemID, Kind: core.ChatUser, Text: "run ios build"},
			{ID: "as:1", Kind: core.ChatAssistant, Text: "starting build"},
		}
	})
	loop1.do(t, rt1.Stop)

	var mu sync.Mutex
	var fake *fakeRuntimeChat
	oldStart := startRuntimeSession
	startRuntimeSession = func(context.Context, runtimeStart) (chatSession, error) {
		f := newFakeRuntimeChat("sess-resume-remote")
		mu.Lock()
		fake = f
		mu.Unlock()
		return f, nil
	}
	t.Cleanup(func() { startRuntimeSession = oldStart })

	loop2 := newSessionLoop()
	defer loop2.stop()
	rt2 := NewChatRuntime(SessionConfig{
		Docs: host, Context: context.Background(), Post: loop2.post,
		Cwd: cwd, Settings: settings, Notice: func(string, bool) {},
	})
	loop2.do(t, rt2.Start)
	defer loop2.do(t, rt2.Stop)

	waitRuntime(t, loop2, "remote exec item settled done after restart", func() bool {
		state, exists, err := host.ChatItemExec(meta.ID, itemID)
		return err == nil && exists && state == "done"
	})
	mu.Lock()
	f := fake
	mu.Unlock()
	got := collectFakeTexts(f)
	if len(got) != 1 || got[0] != restartResumeContinuationPrompt {
		t.Fatalf("remote mid-turn resume prompts = %q, want continuation prompt", got)
	}
}

func TestRestartResumeSkipsPendingPermissionAndStaleCheckpoint(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createProjectChat(t, svc, "re500004", "", core.ChatRoleWork)
	cwd := t.TempDir()
	settings := filepath.Join(t.TempDir(), "settings.json")

	// 1) Pending permission must NOT be saved into the restart checkpoint.
	loop1 := newSessionLoop()
	defer loop1.stop()
	rt1 := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop1.post,
		Cwd: cwd, Settings: settings, Notice: func(string, bool) {},
	})
	loop1.do(t, rt1.Start)
	loop1.do(t, func() {
		c := rt1.chat(meta.ID)
		c.working = true
		c.turn = &runtimeTurn{pending: runtimePending{id: "user:1", text: "rm -rf /tmp/x"}}
		c.items = []core.ChatItem{
			{ID: "user:1", Kind: core.ChatUser, Text: "rm -rf /tmp/x"},
			{ID: "perm:1", Kind: core.ChatPermission, PermissionID: 1, PermissionState: "pending"},
		}
	})
	loop1.do(t, rt1.Stop)

	cpPath := filepath.Join(svc.Dir(), restartResumeFileName)
	if _, err := os.Stat(cpPath); !os.IsNotExist(err) {
		t.Fatalf("pending permission chat should not write checkpoint, stat err = %v", err)
	}

	// 2) Stale checkpoint (>15m old) must be discarded without resuming.
	stale := restartResumeCheckpoint{
		SavedAtMS: time.Now().Add(-restartResumeMaxAge - time.Minute).UnixMilli(),
		Chats:     []restartResumeEntry{{ChatID: meta.ID, ActiveItemID: "user:old", ActiveText: "stale prompt"}},
	}
	raw, _ := json.Marshal(stale)
	if err := os.WriteFile(cpPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var fake *fakeRuntimeChat
	oldStart := startRuntimeSession
	startRuntimeSession = func(context.Context, runtimeStart) (chatSession, error) {
		f := newFakeRuntimeChat("sess-stale")
		mu.Lock()
		fake = f
		mu.Unlock()
		return f, nil
	}
	t.Cleanup(func() { startRuntimeSession = oldStart })

	loop2 := newSessionLoop()
	defer loop2.stop()
	rt2 := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop2.post,
		Cwd: cwd, Settings: settings, Notice: func(string, bool) {},
	})
	loop2.do(t, rt2.Start)
	defer loop2.do(t, rt2.Stop)

	if _, err := os.Stat(cpPath); !os.IsNotExist(err) {
		t.Fatalf("stale checkpoint should be removed, stat err = %v", err)
	}
	mu.Lock()
	f := fake
	mu.Unlock()
	got := collectFakeTexts(f)
	if len(got) != 0 {
		t.Fatalf("stale checkpoint resumed unexpectedly: %q", strings.Join(got, ", "))
	}
}
