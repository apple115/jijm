package app

import (
	"fmt"
	"math"
	"strings"
	"sync"

	"jijm/internal/board"
)

type paperTool uint8

const (
	paperToolSelect paperTool = iota
	paperToolPen
	paperToolHighlighter
	paperToolEraser
)

type paperColorSwatch struct {
	name string
	hex  string
}

var paperPalette = []paperColorSwatch{
	{"石墨", "#1B1B18"},
	{"朱红", "#C4342F"},
	{"钴蓝", "#2D5B8E"},
	{"松绿", "#217A50"},
	{"琥珀", "#96600B"},
}

var paperWidths = []float64{1.5, 3, 6}

type paperUndoEntry struct {
	do   []board.BoardOp
	undo []board.BoardOp
}

type paperState struct {
	chatID         string
	deck           board.Deck
	loaded         bool
	loading        bool
	syncing        bool
	offline        bool
	pendingOutbox  int
	status         string
	err            string
	expanded       bool
	pencilOnly     bool
	pencilOnlyInit bool
	phoneRedPen    bool
	ipadFocus      bool
	ipadChatDrawer bool
	colorExpanded  bool

	tool  paperTool
	color string
	width float64

	// Local-only viewport state; never synced across devices.
	zoom float64
	panX float64
	panY float64

	undo []paperUndoEntry
	redo []paperUndoEntry

	draftStroke    *board.InkStroke
	altDrawing     bool
	erasing        bool
	eraseLastX     float64
	eraseLastY     float64
	erasedSet      map[string]bool
	erasedBatch    []board.InkStroke
	selectedNodeID string
	dragNodeID     string
	dragOffX       float64
	dragOffY       float64
	dragOrigNode   *board.BoardNode

	newNodeOpen  bool
	newNodeTitle string
	newNodeBody  string
	newNodeTone  board.Tone

	commentOpen    bool
	commentBlockID string
	commentDraft   string

	saveMu sync.Mutex
	saveWG sync.WaitGroup

	rev uint64
}

func (p *paperState) ensureDefaults() {
	if p.color == "" {
		p.color = "#C4342F"
	}
	if p.width == 0 {
		p.width = 3
	}
	if p.zoom <= 0 {
		p.zoom = 1
	}
	if p.newNodeTone == "" {
		p.newNodeTone = board.ToneBlue
	}
	if !p.pencilOnlyInit {
		p.pencilOnlyInit = true
		p.pencilOnly = true
	}
}

func (p *paperState) activePage() *board.Page {
	if len(p.deck.Pages) == 0 {
		return nil
	}
	if p.deck.ActivePageID != "" {
		for i := range p.deck.Pages {
			if p.deck.Pages[i].ID == p.deck.ActivePageID {
				return &p.deck.Pages[i]
			}
		}
	}
	return &p.deck.Pages[0]
}

func (p *paperState) pushUndo(do, undo []board.BoardOp) {
	if len(do) == 0 || len(undo) == 0 {
		return
	}
	p.undo = append(p.undo, paperUndoEntry{do: do, undo: undo})
	if len(p.undo) > 64 {
		p.undo = append([]paperUndoEntry(nil), p.undo[len(p.undo)-64:]...)
	}
	p.redo = nil
}

func paperHitNode(page *board.Page, x, y float64) *board.BoardNode {
	if page == nil || page.Board == nil {
		return nil
	}
	for i := len(page.Board.Nodes) - 1; i >= 0; i-- {
		n := &page.Board.Nodes[i]
		if x >= n.X && x <= n.X+n.W && y >= n.Y && y <= n.Y+n.H {
			return n
		}
	}
	return nil
}

func paperHitStroke(page *board.Page, x, y, tol float64, skip map[string]bool) *board.InkStroke {
	if page == nil {
		return nil
	}
	for i := len(page.Strokes) - 1; i >= 0; i-- {
		st := &page.Strokes[i]
		if skip[st.ID] {
			continue
		}
		b := st.Bounds
		if x < b.X-tol || x > b.X+b.W+tol || y < b.Y-tol || y > b.Y+b.H+tol {
			continue
		}
		if len(st.Points) == 1 {
			if math.Hypot(x-float64(st.Points[0][0]), y-float64(st.Points[0][1])) <= tol+st.Width {
				return st
			}
			continue
		}
		for j := 1; j < len(st.Points); j++ {
			if pointSegDist(x, y,
				float64(st.Points[j-1][0]), float64(st.Points[j-1][1]),
				float64(st.Points[j][0]), float64(st.Points[j][1]),
			) <= tol+st.Width*0.6 {
				return st
			}
		}
	}
	return nil
}

func (p *paperState) eraseSweep(page *board.Page, x0, y0, x1, y1, tol float64) bool {
	if page == nil {
		return false
	}
	if p.erasedSet == nil {
		p.erasedSet = map[string]bool{}
	}
	dist := math.Hypot(x1-x0, y1-y0)
	steps := int(math.Ceil(dist / 6))
	if steps < 1 {
		steps = 1
	}
	changed := false
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		x := x0 + (x1-x0)*t
		y := y0 + (y1-y0)*t
		for {
			hit := paperHitStroke(page, x, y, tol, p.erasedSet)
			if hit == nil || hit.Author != board.ActorHuman {
				break
			}
			p.erasedSet[hit.ID] = true
			p.erasedBatch = append(p.erasedBatch, *hit)
			changed = true
		}
	}
	return changed
}

func pointSegDist(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	lenSq := dx*dx + dy*dy
	if lenSq <= 0.0001 {
		return math.Hypot(px-ax, py-ay)
	}
	t := ((px-ax)*dx + (py-ay)*dy) / lenSq
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return math.Hypot(px-(ax+t*dx), py-(ay+t*dy))
}

func paperPromptText(page *board.Page) string {
	if page == nil {
		return "请读取当前对话纸面的最新内容和批注。"
	}
	kind := "画板"
	if page.Kind == board.PageDoc {
		kind = "文档"
	}
	return fmt.Sprintf("请读取当前%s「%s」（page_id: %s）的最新改动和红笔圈注。", kind, strings.TrimSpace(page.Title), page.ID)
}

func paperMCPSnippet() string {
	return `{
  "mcpServers": {
    "jijm_board": {
      "command": "jijm-host",
      "args": ["board-mcp"]
    }
  }
}`
}

func paperSkillPathHint() string {
	return "skills/jijm-board/SKILL.md"
}
