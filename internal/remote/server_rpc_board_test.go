package remote

import (
	"context"
	"strings"
	"testing"
	"time"

	"jijm/internal/board"
)

type testBoardBackend struct {
	*fakeBackend
	store *board.Store
	chat  string
}

func (b *testBoardBackend) BoardGet(chatID string, since uint64) (board.GetResult, error) {
	return b.store.Get(chatID, since)
}
func (b *testBoardBackend) BoardApply(chatID string, actor board.Actor, ops []board.BoardOp) (board.ApplyResult, error) {
	return b.store.Apply(chatID, actor, ops)
}
func (b *testBoardBackend) BoardRender(chatID, pageID string) (board.RenderResult, error) {
	return b.store.Render(chatID, pageID)
}
func (b *testBoardBackend) BoardDefaultChatID() (string, error) { return b.chat, nil }

func TestBoardRPCLocalAndPushEvent(t *testing.T) {
	store := board.OpenStore(t.TempDir(), t.TempDir())
	backend := &testBoardBackend{fakeBackend: newFakeBackend(), store: store, chat: "chat-rpc-1"}
	srv := New(Config{Version: "test"}, backend, func(fn func()) { fn() })
	store.SetOnChange(srv.PushBoardOps)

	sock := localSocketPath(t)
	if err := srv.StartLocal(sock); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	transport := NewLocalTransport(sock)
	defer transport.Close()
	cli, err := transport.OpenClient(ctx, ClientConfig{DeviceID: "cli-test", DeviceName: "CLI"})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	var def map[string]string
	if err := cli.Call(ctx, "board.default_chat", nil, &def); err != nil {
		t.Fatal(err)
	}
	if def["chat_id"] != "chat-rpc-1" {
		t.Fatalf("unexpected default chat: %+v", def)
	}

	var applied board.ApplyResult
	if err := cli.Call(ctx, "board.apply", map[string]any{
		"chat_id": "chat-rpc-1",
		"actor":   board.ActorHuman,
		"ops": []board.BoardOp{
			{OpID: "op-1", Kind: board.OpPageCreate, PageID: "abcdef01", PageKind: board.PageBoard, Title: "RPC Board"},
			{OpID: "op-2", Kind: board.OpInkAdd, PageID: "abcdef01", Stroke: &board.InkStroke{
				ID: "1122334455667788", Tool: board.ToolPen, Color: "#C4342F", Width: 3,
				Points: [][3]float32{{10, 10, 0.8}, {40, 40, 0.8}},
			}},
		},
	}, &applied); err != nil {
		t.Fatal(err)
	}
	if applied.Revision != 1 {
		t.Fatalf("expected revision 1, got %d", applied.Revision)
	}

	// Verify real-time board.ops push event arrives on the local socket.
	gotBoardOps := false
	for !gotBoardOps {
		select {
		case ev := <-cli.Events():
			if ev.Name == "board.ops" {
				gotBoardOps = true
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for board.ops push event")
		}
	}

	// Verify Agent cannot delete human ink over RPC.
	err = cli.Call(ctx, "board.apply", map[string]any{
		"chat_id": "chat-rpc-1",
		"actor":   board.ActorAgent,
		"ops": []board.BoardOp{
			{OpID: "op-ag", Kind: board.OpInkDelete, PageID: "abcdef01", StrokeID: "1122334455667788"},
		},
	}, &applied)
	if err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("expected forbidden error, got %v", err)
	}

	var rr board.RenderResult
	if err := cli.Call(ctx, "board.render", map[string]any{"chat_id": "chat-rpc-1", "page_id": "abcdef01"}, &rr); err != nil {
		t.Fatal(err)
	}
	if rr.Width <= 0 || rr.Height <= 0 || rr.Path == "" {
		t.Fatalf("unexpected render result: %+v", rr)
	}
}
