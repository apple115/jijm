package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"jijm/internal/board"
)

func TestPaperStateBoardDocAndUndoLocalFirst(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "settings.json"))
	t.Setenv("JIJM_DOCS", filepath.Join(dir, "docs"))
	t.Setenv("JIJM_LOCAL_SOCKET", filepath.Join(dir, "none.sock"))

	a, tt, _, _, posted := agentChangesFixture(t)
	_ = posted
	chat := a.active()
	if chat == nil {
		t.Fatal("expected active test chat")
	}

	a.openChatTools(inspectorPaper)
	if !a.git.open || a.inspector.tab != inspectorPaper || !a.chatToolsVisible() {
		t.Fatalf("expected paper panel visible: open=%v tab=%v visible=%v", a.git.open, a.inspector.tab, a.chatToolsVisible())
	}
	tt.Frame()
	if _, ok := tt.Find("paper panel"); !ok {
		t.Fatalf("paper panel missing from rendered tree")
	}

	// Create a board page, add a node, add a red stroke, hit-test eraser, undo/redo.
	a.paperCreatePage(board.PageBoard)
	page := a.paper.activePage()
	if page == nil || page.Kind != board.PageBoard {
		t.Fatalf("expected board page, got %+v", page)
	}
	a.paperAddNode(page.ID, "Sync Engine", "Local-first", board.ToneBlue, 100, 100)
	if hit := paperHitNode(a.paper.activePage(), 150, 130); hit == nil || hit.Title != "Sync Engine" {
		t.Fatalf("expected node hit, got %+v", hit)
	}

	st := board.InkStroke{
		ID: "0011223344556677", Author: board.ActorHuman, Tool: board.ToolPen,
		Color: "#C4342F", Width: 3, CreatedMS: time.Now().UnixMilli(),
		Points: [][3]float32{{80, 80, 0.8}, {320, 80, 0.8}, {320, 210, 0.8}, {80, 210, 0.8}},
	}
	st.Bounds = board.ComputeBounds(st.Points)
	stCopy := st
	a.applyPaperOps(
		[]board.BoardOp{{OpID: "ink-1", Kind: board.OpInkAdd, PageID: page.ID, Stroke: &stCopy}},
		[]board.BoardOp{{OpID: "un-1", Kind: board.OpInkDelete, PageID: page.ID, StrokeID: st.ID}},
	)
	if hit := paperHitStroke(a.paper.activePage(), 200, 80, 8, nil); hit == nil || hit.ID != st.ID {
		t.Fatalf("expected stroke hit on top segment, got %+v", hit)
	}

	a.paperUndo()
	if len(a.paper.activePage().Strokes) != 0 {
		t.Fatalf("expected stroke removed after undo")
	}
	a.paperRedo()
	if len(a.paper.activePage().Strokes) != 1 {
		t.Fatalf("expected stroke restored after redo")
	}

	// Ask Agent button ONLY fills composer draft (never sends or injects prompts).
	a.askAgentAboutPaper()
	if !strings.Contains(a.draft, page.ID) || !strings.Contains(chat.draft, page.ID) {
		t.Fatalf("expected askAgentAboutPaper to fill composer draft with page id %s, got %q", page.ID, a.draft)
	}

	// Wait for background local-first save and verify file on disk.
	a.paper.saveWG.Wait()
	deckPath := filepath.Join(dir, "docs", "boards", chat.meta.ID+".json")
	if _, err := os.Stat(deckPath); err != nil {
		t.Fatalf("expected local board deck persisted at %s: %v", deckPath, err)
	}
}

func TestPaperDocAskInteraction(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "settings.json"))
	t.Setenv("JIJM_DOCS", filepath.Join(dir, "docs"))
	t.Setenv("JIJM_LOCAL_SOCKET", filepath.Join(dir, "none.sock"))

	a, tt, _, _, _ := agentChangesFixture(t)
	a.openChatTools(inspectorPaper)
	a.paperCreatePage(board.PageDoc)
	page := a.paper.activePage()
	a.applyPaperOps([]board.BoardOp{{
		OpID: "ask-blk", Kind: board.OpDocUpsertBlock, PageID: page.ID,
		Block: &board.DocBlock{
			ID: "abcd1234", Kind: board.BlockAsk, Prompt: "纸面归属？",
			Options: []board.AskOption{{Value: "chat", Label: "当前对话"}},
		},
	}}, nil)
	a.paperAnswerAsk(page.ID, "abcd1234", "chat")
	tt.Frame()
	got := a.paper.activePage()
	var found bool
	for _, b := range got.Doc.Blocks {
		if b.ID == "abcd1234" {
			found = true
			if b.Answer == nil || b.Answer.Choice != "chat" || b.Answer.By != board.ActorHuman {
				t.Fatalf("unexpected ask answer: %+v", b.Answer)
			}
		}
	}
	if !found {
		t.Fatalf("ask block not found")
	}
	a.paper.saveWG.Wait()
}

func TestPaperBoardPointerDragDrawsStroke(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "settings.json"))
	t.Setenv("JIJM_DOCS", filepath.Join(dir, "docs"))
	t.Setenv("JIJM_LOCAL_SOCKET", filepath.Join(dir, "none.sock"))

	a, tt, _, _, _ := agentChangesFixture(t)
	a.openChatTools(inspectorPaper)
	a.paperCreatePage(board.PageBoard)
	a.paper.tool = paperToolPen
	a.paper.rev++
	tt.Frame()

	rect, ok := tt.Find("paper board canvas")
	if !ok {
		t.Fatalf("paper board canvas not found")
	}
	if rect.W < 100 || rect.H < 100 {
		t.Fatalf("paper board canvas collapsed: %+v", rect)
	}
	p0 := ui.Point{X: rect.X + 40, Y: rect.Y + 40}
	p1 := ui.Point{X: rect.X + 80, Y: rect.Y + 55}
	p2 := ui.Point{X: rect.X + 130, Y: rect.Y + 85}
	p3 := ui.Point{X: rect.X + 170, Y: rect.Y + 120}
	tt.Press(p0, 0)
	tt.MoveTo(p1)
	tt.MoveTo(p2)
	tt.MoveTo(p3)
	tt.Release(p3)
	tt.Frame()

	page := a.paper.activePage()
	if page == nil || len(page.Strokes) != 1 {
		t.Fatalf("expected 1 drawn stroke after pointer drag, got %+v", page)
	}
	if len(page.Strokes[0].Points) < 2 {
		t.Fatalf("expected multi-point stroke, got %d points", len(page.Strokes[0].Points))
	}
	a.paper.saveWG.Wait()
	if a.paper.draftStroke != nil {
		t.Fatalf("expected draftStroke cleared after release")
	}
}

func TestPaperEraserContinuousSwipeAndGroupedUndo(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "settings.json"))
	t.Setenv("JIJM_DOCS", filepath.Join(dir, "docs"))
	t.Setenv("JIJM_LOCAL_SOCKET", filepath.Join(dir, "none.sock"))

	a, tt, _, _, _ := agentChangesFixture(t)
	a.openChatTools(inspectorPaper)
	a.paperCreatePage(board.PageBoard)
	page := a.paper.activePage()

	s1 := board.InkStroke{
		ID: "1111111111111111", Author: board.ActorHuman, Tool: board.ToolPen, Color: "#C4342F", Width: 3,
		Points: [][3]float32{{60, 40, 0.7}, {60, 140, 0.7}},
	}
	s2 := board.InkStroke{
		ID: "2222222222222222", Author: board.ActorHuman, Tool: board.ToolPen, Color: "#2D5B8E", Width: 3,
		Points: [][3]float32{{140, 40, 0.7}, {140, 140, 0.7}},
	}
	s3 := board.InkStroke{
		ID: "3333333333333333", Author: board.ActorHuman, Tool: board.ToolPen, Color: "#217A50", Width: 3,
		Points: [][3]float32{{220, 40, 0.7}, {220, 140, 0.7}},
	}
	a.applyPaperOps([]board.BoardOp{
		{OpID: "s1", Kind: board.OpInkAdd, PageID: page.ID, Stroke: &s1},
		{OpID: "s2", Kind: board.OpInkAdd, PageID: page.ID, Stroke: &s2},
		{OpID: "s3", Kind: board.OpInkAdd, PageID: page.ID, Stroke: &s3},
	}, nil)

	a.paper.tool = paperToolEraser
	a.paper.rev++
	tt.Frame()

	rect, ok := tt.Find("paper board canvas")
	if !ok {
		t.Fatalf("paper board canvas not found")
	}
	// Swipe straight across all 3 vertical strokes in a single press-move-release gesture.
	tt.Press(ui.Point{X: rect.X + 20, Y: rect.Y + 90}, 0)
	tt.MoveTo(ui.Point{X: rect.X + 260, Y: rect.Y + 90})
	tt.Release(ui.Point{X: rect.X + 260, Y: rect.Y + 90})
	tt.Frame()

	if n := len(a.paper.activePage().Strokes); n != 0 {
		t.Fatalf("expected all 3 strokes erased in one swipe, got %d remaining", n)
	}
	// A single undo restores the entire swipe!
	a.paperUndo()
	if n := len(a.paper.activePage().Strokes); n != 3 {
		t.Fatalf("expected single undo to restore all 3 strokes, got %d", n)
	}
	a.paper.saveWG.Wait()
}

func TestPaperOfflineOutboxPersistence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "settings.json"))
	t.Setenv("JIJM_DOCS", filepath.Join(dir, "docs"))
	t.Setenv("JIJM_LOCAL_SOCKET", filepath.Join(dir, "offline.sock"))
	// paperSocketPath prefers JIJM_BOARD_SOCKET over JIJM_LOCAL_SOCKET, and
	// developer shells export it pointing at the real host — without this the
	// "offline" flush below would sync to the live host and clear the outbox.
	t.Setenv("JIJM_BOARD_SOCKET", filepath.Join(dir, "offline.sock"))

	a, _, _, _, posted := agentChangesFixture(t)
	chat := a.active()
	a.paperCreatePage(board.PageBoard)
	a.paper.saveWG.Wait()
	for {
		select {
		case fn := <-posted:
			fn()
		default:
			goto drained
		}
	}
drained:

	outbox := a.paperOutboxPath(chat.meta.ID)
	ops := loadPaperOutbox(outbox)
	if len(ops) == 0 {
		t.Fatalf("expected pending offline ops persisted in %s", outbox)
	}
	if a.paper.pendingOutbox != len(ops) {
		t.Fatalf("expected pendingOutbox=%d, got %d", len(ops), a.paper.pendingOutbox)
	}
	if !strings.Contains(a.paper.status, "待同步") {
		t.Fatalf("expected pending sync status while offline, got %q", a.paper.status)
	}
}

func TestPaperSketchStrokeDiffAppliesPortableInk(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "settings.json"))
	t.Setenv("JIJM_DOCS", filepath.Join(dir, "docs"))
	t.Setenv("JIJM_LOCAL_SOCKET", filepath.Join(dir, "offline.sock"))

	a, _, _, _, _ := agentChangesFixture(t)
	a.paperCreatePage(board.PageBoard)
	added := `[{"id":"abcdef0123456789","author":"human","tool":"pen","color":"#C4342F","width":3,"created_ms":1700000000000,"points":[[10,20,0.85],[60,70,0.9]],"bounds":{"x":10,"y":20,"w":50,"h":50}}]`
	a.applySketchStrokeDiff(added, "[]")
	a.paper.saveWG.Wait()

	page := a.paper.activePage()
	if len(page.Strokes) != 1 || page.Strokes[0].ID != "abcdef0123456789" {
		t.Fatalf("expected PencilKit stroke synced to deck, got %+v", page.Strokes)
	}
	a.applySketchStrokeDiff("[]", `["abcdef0123456789"]`)
	a.paper.saveWG.Wait()
	if len(a.paper.activePage().Strokes) != 0 {
		t.Fatalf("expected erased PencilKit stroke removed from deck")
	}
}

func TestIossketchNeverSetsSelfAsPKCanvasDelegate(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "iosnative", "iossketch", "swift", "Sources", "Iossketch", "Iossketch.swift"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, line := range strings.Split(src, "\n") {
		if strings.TrimSpace(line) == "delegate = self" {
			t.Fatal("Iossketch.swift must not set PKCanvasView.delegate = self (causes infinite recursion in _canvasViewWillBeginDrawing:)")
		}
	}
	if !strings.Contains(src, "CanvasDelegateProxy") {
		t.Fatal("Iossketch.swift must use a separate PKCanvasViewDelegate proxy object")
	}
}
