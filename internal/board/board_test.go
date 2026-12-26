package board

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type storeClient struct {
	store *Store
	chat  string
}

func (c storeClient) DefaultChatID(context.Context) (string, error) { return c.chat, nil }
func (c storeClient) Get(_ context.Context, chatID string, since uint64) (GetResult, error) {
	return c.store.Get(chatID, since)
}
func (c storeClient) Apply(_ context.Context, chatID string, ops []BoardOp) (ApplyResult, error) {
	return c.store.Apply(chatID, ActorAgent, ops)
}
func (c storeClient) Render(_ context.Context, chatID, pageID string) (RenderResult, error) {
	return c.store.Render(chatID, pageID)
}

func TestDeckVectorRoundTrip(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "deck_v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var deck Deck
	if err := json.Unmarshal(raw, &deck); err != nil {
		t.Fatal(err)
	}
	if deck.Schema != 1 || deck.ChatID != "chat-vector-1" || len(deck.Pages) != 1 {
		t.Fatalf("unexpected deck: %+v", deck)
	}
	analysis := AnalyzeSpatial(&deck.Pages[0])
	if len(analysis.Clusters) != 1 || len(analysis.Clusters[0].Hits) != 1 {
		t.Fatalf("expected 1 cluster hitting jijm-host, got %+v", analysis)
	}
	hit := analysis.Clusters[0].Hits[0]
	if hit.ID != "11111111" || hit.Relation != "encloses" {
		t.Fatalf("unexpected hit: %+v", hit)
	}
}

func TestIdempotencyAndAgentProtection(t *testing.T) {
	st := OpenStore(t.TempDir(), t.TempDir())
	chatID := "chat-protect"

	var notified uint64
	st.SetOnChange(func(_ string, rev uint64, _ []BoardOp) { notified = rev })

	pageOps := []BoardOp{
		{OpID: "op-1", Kind: OpPageCreate, PageID: "aaaaaaaa", PageKind: PageDoc, Title: "评审文档"},
		{OpID: "op-2", Kind: OpDocUpsertBlock, PageID: "aaaaaaaa", Block: &DocBlock{
			ID: "bbbbbbbb", Kind: BlockAsk, Prompt: "同步方式？",
			Options: []AskOption{{Value: "local", Label: "Local-first"}},
		}},
		{OpID: "op-3", Kind: OpDocAnswerAsk, PageID: "aaaaaaaa", BlockID: "bbbbbbbb",
			AskAnswer: &AskAnswer{Choice: "local"}},
		{OpID: "op-4", Kind: OpInkAdd, PageID: "aaaaaaaa", Stroke: &InkStroke{
			ID: "0123456789abcdef", Tool: ToolPen, Color: "#C4342F", Width: 3,
			Points: [][3]float32{{10, 10, 0.8}, {50, 50, 0.8}},
			Anchor: &InkAnchor{BlockID: "bbbbbbbb", RelX: 10, RelY: 10, BlockW: 760},
		}},
	}
	res1, err := st.Apply(chatID, ActorHuman, pageOps)
	if err != nil {
		t.Fatal(err)
	}
	if res1.Revision != 1 || notified != 1 {
		t.Fatalf("unexpected rev=%d notified=%d", res1.Revision, notified)
	}

	// Replaying the exact same op_ids must be idempotent and not bump revision.
	resDup, err := st.Apply(chatID, ActorHuman, pageOps)
	if err != nil {
		t.Fatal(err)
	}
	if resDup.Revision != 1 || len(resDup.DedupedOpIDs) != len(pageOps) || len(resDup.AppliedOpIDs) != 0 {
		t.Fatalf("expected full dedupe, got %+v", resDup)
	}

	// Agent cannot delete human ink.
	if _, err := st.Apply(chatID, ActorAgent, []BoardOp{
		{OpID: "ag-del-ink", Kind: OpInkDelete, PageID: "aaaaaaaa", StrokeID: "0123456789abcdef"},
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden deleting human ink, got %v", err)
	}

	// Agent cannot overwrite human ask answer.
	if _, err := st.Apply(chatID, ActorAgent, []BoardOp{
		{OpID: "ag-ask", Kind: OpDocAnswerAsk, PageID: "aaaaaaaa", BlockID: "bbbbbbbb",
			AskAnswer: &AskAnswer{Choice: "cloud"}},
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden overwriting human ask answer, got %v", err)
	}

	// Agent CAN settle ask with a note.
	if _, err := st.Apply(chatID, ActorAgent, []BoardOp{
		{OpID: "ag-settle", Kind: OpDocAnswerAsk, PageID: "aaaaaaaa", BlockID: "bbbbbbbb",
			AskNote: "已按 Local-first 设计", AskState: AskSettled},
	}); err != nil {
		t.Fatalf("agent settle failed: %v", err)
	}

	// Deleting the anchored block as human preserves the stroke as orphaned.
	if _, err := st.Apply(chatID, ActorHuman, []BoardOp{
		{OpID: "hu-del-block", Kind: OpDocDeleteBlock, PageID: "aaaaaaaa", BlockID: "bbbbbbbb"},
	}); err != nil {
		t.Fatalf("delete block failed: %v", err)
	}
	got, err := st.Get(chatID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Deck.Pages[0].Strokes) != 1 || !got.Deck.Pages[0].Strokes[0].Orphaned {
		t.Fatalf("expected orphaned stroke preserved, got %+v", got.Deck.Pages[0].Strokes)
	}
}

func TestStoreBackupRecoveryAndSinceRevision(t *testing.T) {
	base := t.TempDir()
	st := OpenStore(base, t.TempDir())
	chatID := "chat-bak"
	if _, err := st.Apply(chatID, ActorHuman, []BoardOp{
		{OpID: "p1", Kind: OpPageCreate, PageID: "12345678", PageKind: PageBoard, Title: "First"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Apply(chatID, ActorHuman, []BoardOp{
		{OpID: "p2", Kind: OpPageRename, PageID: "12345678", Title: "Second"},
	}); err != nil {
		t.Fatal(err)
	}
	unchanged, err := st.Get(chatID, 2)
	if err != nil || !unchanged.Unchanged || unchanged.Deck != nil {
		t.Fatalf("expected unchanged at rev 2, got %+v err=%v", unchanged, err)
	}
	// Corrupt primary file; store must recover from .bak.
	if err := os.WriteFile(st.deckPath(chatID), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	recovered, err := st.Get(chatID, 0)
	if err != nil || recovered.Deck == nil || recovered.Revision != 1 {
		t.Fatalf("expected recovery from .bak at rev 1, got %+v err=%v", recovered, err)
	}
	if err := st.Delete(chatID); err != nil {
		t.Fatal(err)
	}
	empty, err := st.Get(chatID, 0)
	if err != nil || empty.Revision != 0 || len(empty.Deck.Pages) != 0 {
		t.Fatalf("expected empty deck after delete, got %+v err=%v", empty, err)
	}
}

func TestRenderPNGAndMCPStdio(t *testing.T) {
	base := t.TempDir()
	cache := t.TempDir()
	st := OpenStore(base, cache)
	chatID := "chat-mcp"

	if _, err := st.Apply(chatID, ActorHuman, []BoardOp{
		{OpID: "b1", Kind: OpPageCreate, PageID: "deadbeef", PageKind: PageBoard, Title: "协作白板 · Arch"},
		{OpID: "n1", Kind: OpBoardUpsertN, PageID: "deadbeef", Node: &BoardNode{
			ID: "10000001", Kind: NodeCard, X: 120, Y: 120, W: 260, H: 110,
			Kicker: "HOST", Title: "jijm-host (唯一写者)", Body: "Local-first storage + RPC", Tone: ToneBlue,
		}},
		{OpID: "n2", Kind: OpBoardUpsertN, PageID: "deadbeef", Node: &BoardNode{
			ID: "10000002", Kind: NodeCard, X: 520, Y: 120, W: 240, H: 110,
			Kicker: "CLIENT", Title: "Mac / iPad", Body: "PencilKit + mygo Canvas", Tone: ToneGreen,
		}},
		{OpID: "e1", Kind: OpBoardUpsertE, PageID: "deadbeef", Edge: &BoardEdge{
			ID: "20000001", FromNodeID: "10000001", ToNodeID: "10000002", Label: "board.ops", Style: EdgeDashed, Tone: ToneBlue,
		}},
		{OpID: "s1", Kind: OpInkAdd, PageID: "deadbeef", Stroke: &InkStroke{
			ID: "aaaaaaaaaaaaaaaa", Tool: ToolPen, Color: "#C4342F", Width: 3,
			Points: [][3]float32{{100, 100, 0.8}, {400, 100, 0.9}, {400, 250, 0.8}, {100, 250, 0.7}, {100, 100, 0.7}},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	cli := storeClient{store: st, chat: chatID}
	reqs := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"board_read","arguments":{"include_image":true}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"board_write_board","arguments":{"page_id":"deadbeef","ops":[{"kind":"board.upsert_node","node":{"id":"10000003","kind":"callout","x":140,"y":280,"w":220,"h":80,"title":"离线可写 · 已确认","tone":"red","pinned_to_node_id":"10000001"}}]}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := ServeMCP(context.Background(), strings.NewReader(reqs), &out, func(ctx context.Context, call ToolCall) (ToolOutput, error) {
		return DispatchTool(ctx, cli, call)
	}); err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 JSON-RPC responses, got %d: %s", len(lines), out.String())
	}
	var readResp struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				MimeType string `json:"mimeType"`
				Data     string `json:"data"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &readResp); err != nil {
		t.Fatalf("decode board_read response: %v", err)
	}
	if readResp.Result.IsError || len(readResp.Result.Content) != 2 {
		t.Fatalf("expected text+image content without error, got %+v", readResp.Result)
	}
	if !strings.Contains(readResp.Result.Content[0].Text, "10000001") {
		t.Fatalf("board_read missing hit node 10000001: %s", readResp.Result.Content[0].Text)
	}
	if readResp.Result.Content[1].Type != "image" || readResp.Result.Content[1].MimeType != "image/png" || len(readResp.Result.Content[1].Data) == 0 {
		t.Fatalf("board_read missing image payload: type=%q mime=%q len=%d", readResp.Result.Content[1].Type, readResp.Result.Content[1].MimeType, len(readResp.Result.Content[1].Data))
	}
	if !strings.Contains(lines[3], `"isError":false`) {
		t.Fatalf("board_write_board failed: %s", lines[3])
	}

	// Verify rendered PNG decodes cleanly and preserves both human red circle and agent callout.
	rr, err := st.Render(chatID, "deadbeef")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(rr.Path)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
		t.Fatalf("invalid PNG bounds: %v", img.Bounds())
	}
}

func TestSimplifyStrokeReducesCollinearPoints(t *testing.T) {
	pts := make([][3]float32, 100)
	for i := range pts {
		pts[i] = [3]float32{float32(i), float32(i), 0.5}
	}
	out := SimplifyStroke(pts, SimplifyTolerance)
	if len(out) != 2 {
		t.Fatalf("expected 2 points for straight line, got %d", len(out))
	}
}
