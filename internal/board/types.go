package board

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

const (
	SchemaVersion      = 1
	MaxPages           = 16
	MaxStrokesPerPage  = 2000
	MaxPointsPerStroke = 4096
	MaxPageJSONBytes   = 4 << 20
	MaxAppliedOpIDs    = 512
	MaxRenderWidth     = 1600
	DefaultBoardWidth  = 1200
	DefaultBoardHeight = 900
	SimplifyTolerance  = 0.5
)

type Actor string

const (
	ActorHuman Actor = "human"
	ActorAgent Actor = "agent"
)

type PageKind string

const (
	PageDoc   PageKind = "doc"
	PageBoard PageKind = "board"
)

type BlockKind string

const (
	BlockHeading   BlockKind = "heading"
	BlockParagraph BlockKind = "paragraph"
	BlockList      BlockKind = "list"
	BlockTable     BlockKind = "table"
	BlockCode      BlockKind = "code"
	BlockMermaid   BlockKind = "mermaid"
	BlockAlert     BlockKind = "alert"
	BlockAsk       BlockKind = "ask"
	BlockSketch    BlockKind = "sketch"
)

type AskState string

const (
	AskOpen      AskState = "open"
	AskSubmitted AskState = "submitted"
	AskSettled   AskState = "settled"
)

type NodeKind string

const (
	NodeBox     NodeKind = "box"
	NodeCard    NodeKind = "card"
	NodeCallout NodeKind = "callout"
	NodeText    NodeKind = "text"
)

type Tone string

const (
	ToneNeutral Tone = "neutral"
	ToneBlue    Tone = "blue"
	ToneGreen   Tone = "green"
	TonePlum    Tone = "plum"
	ToneAmber   Tone = "amber"
	ToneRed     Tone = "red"
)

type EdgeStyle string

const (
	EdgeSolid  EdgeStyle = "solid"
	EdgeDashed EdgeStyle = "dashed"
)

type InkTool string

const (
	ToolPen         InkTool = "pen"
	ToolHighlighter InkTool = "highlighter"
)

type CommentAnchorKind string

const (
	AnchorBlock CommentAnchorKind = "block"
	AnchorNode  CommentAnchorKind = "node"
	AnchorPoint CommentAnchorKind = "point"
)

type CommentStatus string

const (
	CommentOpen     CommentStatus = "open"
	CommentResolved CommentStatus = "resolved"
)

type OpKind string

const (
	OpPageCreate     OpKind = "page.create"
	OpPageRename     OpKind = "page.rename"
	OpPageDelete     OpKind = "page.delete"
	OpPageSetActive  OpKind = "page.set_active"
	OpDocUpsertBlock OpKind = "doc.upsert_block"
	OpDocDeleteBlock OpKind = "doc.delete_block"
	OpDocAnswerAsk   OpKind = "doc.answer_ask"
	OpBoardUpsertN   OpKind = "board.upsert_node"
	OpBoardDeleteN   OpKind = "board.delete_node"
	OpBoardUpsertE   OpKind = "board.upsert_edge"
	OpBoardDeleteE   OpKind = "board.delete_edge"
	OpInkAdd         OpKind = "ink.add_stroke"
	OpInkDelete      OpKind = "ink.delete_stroke"
	OpCommentAdd     OpKind = "comment.add"
	OpCommentReply   OpKind = "comment.reply"
	OpCommentResolve OpKind = "comment.resolve"
)

var (
	ErrForbidden     = errors.New("board: forbidden")
	ErrInvalid       = errors.New("board: invalid")
	ErrNotFound      = errors.New("board: not found")
	ErrLimitExceeded = errors.New("board: limit exceeded")
)

type Rect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

func (r Rect) Intersects(o Rect) bool {
	return r.X < o.X+o.W && r.X+r.W > o.X && r.Y < o.Y+o.H && r.Y+r.H > o.Y
}

func (r Rect) Contains(o Rect) bool {
	return r.X <= o.X && r.Y <= o.Y && r.X+r.W >= o.X+o.W && r.Y+r.H >= o.Y+o.H
}

func (r Rect) Union(o Rect) Rect {
	if r.W <= 0 && r.H <= 0 {
		return o
	}
	if o.W <= 0 && o.H <= 0 {
		return r
	}
	minX := math.Min(r.X, o.X)
	minY := math.Min(r.Y, o.Y)
	maxX := math.Max(r.X+r.W, o.X+o.W)
	maxY := math.Max(r.Y+r.H, o.Y+o.H)
	return Rect{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
}

type Deck struct {
	Schema       int      `json:"schema"`
	ChatID       string   `json:"chat_id"`
	Revision     uint64   `json:"revision"`
	ActivePageID string   `json:"active_page_id,omitempty"`
	Pages        []Page   `json:"pages"`
	AppliedOpIDs []string `json:"applied_op_ids,omitempty"`
}

type Page struct {
	ID        string          `json:"id"`
	Kind      PageKind        `json:"kind"`
	Title     string          `json:"title"`
	CreatedMS int64           `json:"created_ms"`
	UpdatedMS int64           `json:"updated_ms"`
	Doc       *DocContent     `json:"doc,omitempty"`
	Board     *BoardContent   `json:"board,omitempty"`
	Strokes   []InkStroke     `json:"strokes"`
	Comments  []CommentThread `json:"comments"`
}

type DocContent struct {
	Blocks []DocBlock `json:"blocks"`
}

type DocBlock struct {
	ID        string        `json:"id"`
	Kind      BlockKind     `json:"kind"`
	Level     int           `json:"level,omitempty"`
	Text      string        `json:"text,omitempty"`
	Ordered   bool          `json:"ordered,omitempty"`
	Items     []string      `json:"items,omitempty"`
	Headers   []string      `json:"headers,omitempty"`
	Rows      [][]string    `json:"rows,omitempty"`
	Lang      string        `json:"lang,omitempty"`
	Code      string        `json:"code,omitempty"`
	Source    string        `json:"source,omitempty"`
	AlertKind string        `json:"alert_kind,omitempty"`
	Prompt    string        `json:"prompt,omitempty"`
	Options   []AskOption   `json:"options,omitempty"`
	Recommend string        `json:"recommend,omitempty"`
	Answer    *AskAnswer    `json:"answer,omitempty"`
	Note      string        `json:"note,omitempty"`
	State     AskState      `json:"state,omitempty"`
	Sketch    *BoardContent `json:"sketch,omitempty"`
}

type AskOption struct {
	Value  string `json:"value"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
}

type AskAnswer struct {
	Choice    string `json:"choice,omitempty"`
	Text      string `json:"text,omitempty"`
	By        Actor  `json:"by"`
	UpdatedMS int64  `json:"updated_ms"`
}

type BoardContent struct {
	Nodes []BoardNode `json:"nodes"`
	Edges []BoardEdge `json:"edges"`
}

type BoardNode struct {
	ID             string   `json:"id"`
	Kind           NodeKind `json:"kind"`
	X              float64  `json:"x"`
	Y              float64  `json:"y"`
	W              float64  `json:"w"`
	H              float64  `json:"h"`
	Kicker         string   `json:"kicker,omitempty"`
	Title          string   `json:"title"`
	Body           string   `json:"body,omitempty"`
	Tone           Tone     `json:"tone,omitempty"`
	Author         Actor    `json:"author"`
	PinnedToNodeID string   `json:"pinned_to_node_id,omitempty"`
}

func (n BoardNode) Bounds() Rect {
	return Rect{X: n.X, Y: n.Y, W: n.W, H: n.H}
}

type BoardEdge struct {
	ID         string    `json:"id"`
	FromNodeID string    `json:"from_node_id"`
	ToNodeID   string    `json:"to_node_id"`
	Label      string    `json:"label,omitempty"`
	Style      EdgeStyle `json:"style,omitempty"`
	Tone       Tone      `json:"tone,omitempty"`
}

type InkAnchor struct {
	BlockID string  `json:"block_id"`
	RelX    float64 `json:"rel_x"`
	RelY    float64 `json:"rel_y"`
	BlockW  float64 `json:"block_w"`
}

type InkStroke struct {
	ID        string       `json:"id"`
	Author    Actor        `json:"author"`
	Tool      InkTool      `json:"tool"`
	Color     string       `json:"color"`
	Width     float64      `json:"width"`
	CreatedMS int64        `json:"created_ms"`
	Points    [][3]float32 `json:"points"`
	Bounds    Rect         `json:"bounds"`
	Anchor    *InkAnchor   `json:"anchor,omitempty"`
	Orphaned  bool         `json:"orphaned,omitempty"`
}

type CommentThread struct {
	ID         string            `json:"id"`
	AnchorKind CommentAnchorKind `json:"anchor_kind"`
	AnchorID   string            `json:"anchor_id,omitempty"`
	X          float64           `json:"x,omitempty"`
	Y          float64           `json:"y,omitempty"`
	Quote      string            `json:"quote,omitempty"`
	Status     CommentStatus     `json:"status"`
	Messages   []CommentMessage  `json:"messages"`
}

type CommentMessage struct {
	ID        string `json:"id"`
	Author    Actor  `json:"author"`
	Text      string `json:"text"`
	CreatedMS int64  `json:"created_ms"`
}

type BoardOp struct {
	OpID           string          `json:"op_id"`
	Kind           OpKind          `json:"kind"`
	PageID         string          `json:"page_id,omitempty"`
	PageKind       PageKind        `json:"page_kind,omitempty"`
	Title          string          `json:"title,omitempty"`
	AfterBlockID   string          `json:"after_block_id,omitempty"`
	Block          *DocBlock       `json:"block,omitempty"`
	BlockID        string          `json:"block_id,omitempty"`
	AskAnswer      *AskAnswer      `json:"ask_answer,omitempty"`
	AskState       AskState        `json:"ask_state,omitempty"`
	AskNote        string          `json:"ask_note,omitempty"`
	Node           *BoardNode      `json:"node,omitempty"`
	NodeID         string          `json:"node_id,omitempty"`
	Edge           *BoardEdge      `json:"edge,omitempty"`
	EdgeID         string          `json:"edge_id,omitempty"`
	Stroke         *InkStroke      `json:"stroke,omitempty"`
	StrokeID       string          `json:"stroke_id,omitempty"`
	Comment        *CommentThread  `json:"comment,omitempty"`
	CommentID      string          `json:"comment_id,omitempty"`
	CommentMessage *CommentMessage `json:"comment_message,omitempty"`
	CommentStatus  CommentStatus   `json:"comment_status,omitempty"`
}

type PageSummary struct {
	ID           string   `json:"id"`
	Kind         PageKind `json:"kind"`
	Title        string   `json:"title"`
	UpdatedMS    int64    `json:"updated_ms"`
	StrokeCount  int      `json:"stroke_count"`
	OpenAskCount int      `json:"open_ask_count"`
	OpenComments int      `json:"open_comments"`
}

type ApplyResult struct {
	ChatID       string    `json:"chat_id"`
	Revision     uint64    `json:"revision"`
	AppliedOps   []BoardOp `json:"applied_ops,omitempty"`
	AppliedOpIDs []string  `json:"applied_op_ids,omitempty"`
	DedupedOpIDs []string  `json:"deduped_op_ids,omitempty"`
}

type GetResult struct {
	ChatID    string `json:"chat_id"`
	Revision  uint64 `json:"revision"`
	Unchanged bool   `json:"unchanged,omitempty"`
	Deck      *Deck  `json:"deck,omitempty"`
}

type RenderResult struct {
	ChatID   string `json:"chat_id"`
	PageID   string `json:"page_id"`
	Revision uint64 `json:"revision"`
	Path     string `json:"path"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	BlobID   string `json:"blob_id,omitempty"`
}

type SpatialAnalysis struct {
	Clusters []StrokeCluster `json:"clusters"`
}

type StrokeCluster struct {
	ID        string       `json:"id"`
	Author    Actor        `json:"author"`
	Colors    []string     `json:"colors"`
	StrokeIDs []string     `json:"stroke_ids"`
	Bounds    Rect         `json:"bounds"`
	StartMS   int64        `json:"start_ms"`
	EndMS     int64        `json:"end_ms"`
	Hits      []SpatialHit `json:"hits,omitempty"`
}

type SpatialHit struct {
	Kind     string  `json:"kind"`
	ID       string  `json:"id"`
	Title    string  `json:"title,omitempty"`
	Relation string  `json:"relation"`
	Overlap  float64 `json:"overlap"`
}

func NewDeck(chatID string) Deck {
	return Deck{
		Schema: SchemaVersion,
		ChatID: strings.TrimSpace(chatID),
		Pages:  []Page{},
	}
}

func NewID(bytesLen int) string {
	buf := make([]byte, bytesLen)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Sprintf("board: rand.Read: %v", err))
	}
	return hex.EncodeToString(buf)
}

func ValidLowerHex(s string, wantLen int) bool {
	if len(s) != wantLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func ValidHexColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func ValidChatID(chatID string) bool {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" || len(chatID) > 128 {
		return false
	}
	if strings.ContainsAny(chatID, `/\`) || strings.Contains(chatID, "..") {
		return false
	}
	for i := 0; i < len(chatID); i++ {
		c := chatID[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func ValidStrokeWidth(w float64) bool {
	return w == 1.5 || w == 3 || w == 6
}

func ValidTone(t Tone) bool {
	switch t {
	case "", ToneNeutral, ToneBlue, ToneGreen, TonePlum, ToneAmber, ToneRed:
		return true
	default:
		return false
	}
}

func ValidActor(a Actor) bool {
	return a == ActorHuman || a == ActorAgent
}

func ComputeBounds(points [][3]float32) Rect {
	if len(points) == 0 {
		return Rect{}
	}
	minX, maxX := float64(points[0][0]), float64(points[0][0])
	minY, maxY := float64(points[0][1]), float64(points[0][1])
	for _, p := range points[1:] {
		x, y := float64(p[0]), float64(p[1])
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
	}
	return Rect{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
}

func SimplifyStroke(points [][3]float32, eps float64) [][3]float32 {
	if len(points) <= 2 || eps <= 0 {
		out := make([][3]float32, len(points))
		copy(out, points)
		return out
	}
	keep := make([]bool, len(points))
	keep[0] = true
	keep[len(points)-1] = true
	rdp(points, 0, len(points)-1, eps, keep)
	out := make([][3]float32, 0, len(points))
	for i, k := range keep {
		if k {
			out = append(out, points[i])
		}
	}
	return out
}

func rdp(points [][3]float32, start, end int, eps float64, keep []bool) {
	if end <= start+1 {
		return
	}
	ax, ay := float64(points[start][0]), float64(points[start][1])
	bx, by := float64(points[end][0]), float64(points[end][1])
	dx, dy := bx-ax, by-ay
	denom := math.Hypot(dx, dy)
	maxDist := -1.0
	index := start
	for i := start + 1; i < end; i++ {
		px, py := float64(points[i][0]), float64(points[i][1])
		var dist float64
		if denom == 0 {
			dist = math.Hypot(px-ax, py-ay)
		} else {
			dist = math.Abs(dy*px-dx*py+bx*ay-by*ax) / denom
		}
		if dist > maxDist {
			maxDist = dist
			index = i
		}
	}
	if maxDist > eps {
		keep[index] = true
		rdp(points, start, index, eps, keep)
		rdp(points, index, end, eps, keep)
	}
}

func SummarizePages(deck Deck) []PageSummary {
	out := make([]PageSummary, 0, len(deck.Pages))
	for _, p := range deck.Pages {
		s := PageSummary{
			ID:          p.ID,
			Kind:        p.Kind,
			Title:       p.Title,
			UpdatedMS:   p.UpdatedMS,
			StrokeCount: len(p.Strokes),
		}
		if p.Doc != nil {
			for _, b := range p.Doc.Blocks {
				if b.Kind == BlockAsk && (b.State == "" || b.State == AskOpen) {
					s.OpenAskCount++
				}
			}
		}
		for _, c := range p.Comments {
			if c.Status == "" || c.Status == CommentOpen {
				s.OpenComments++
			}
		}
		out = append(out, s)
	}
	return out
}
