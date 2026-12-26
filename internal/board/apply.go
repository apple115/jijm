package board

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

func Apply(deck *Deck, actor Actor, ops []BoardOp, nowMS int64) (ApplyResult, error) {
	if deck == nil {
		return ApplyResult{}, fmt.Errorf("%w: nil deck", ErrInvalid)
	}
	if !ValidActor(actor) {
		return ApplyResult{}, fmt.Errorf("%w: invalid actor %q", ErrInvalid, actor)
	}
	if deck.Schema == 0 {
		deck.Schema = SchemaVersion
	}
	if deck.Pages == nil {
		deck.Pages = []Page{}
	}

	rawBefore, err := json.Marshal(deck)
	if err != nil {
		return ApplyResult{}, fmt.Errorf("%w: marshal snapshot: %v", ErrInvalid, err)
	}
	var next Deck
	if err := json.Unmarshal(rawBefore, &next); err != nil {
		return ApplyResult{}, fmt.Errorf("%w: clone snapshot: %v", ErrInvalid, err)
	}

	seen := make(map[string]struct{}, len(next.AppliedOpIDs))
	for _, id := range next.AppliedOpIDs {
		seen[id] = struct{}{}
	}

	res := ApplyResult{ChatID: next.ChatID, Revision: next.Revision}
	for _, op := range ops {
		opID := strings.TrimSpace(op.OpID)
		if opID == "" {
			return ApplyResult{}, fmt.Errorf("%w: op_id is required for %s", ErrInvalid, op.Kind)
		}
		if _, dup := seen[opID]; dup {
			res.DedupedOpIDs = append(res.DedupedOpIDs, opID)
			continue
		}
		if err := applyOne(&next, actor, op, nowMS); err != nil {
			return ApplyResult{}, err
		}
		seen[opID] = struct{}{}
		next.AppliedOpIDs = append(next.AppliedOpIDs, opID)
		if len(next.AppliedOpIDs) > MaxAppliedOpIDs {
			drop := len(next.AppliedOpIDs) - MaxAppliedOpIDs
			for _, old := range next.AppliedOpIDs[:drop] {
				delete(seen, old)
			}
			next.AppliedOpIDs = append([]string(nil), next.AppliedOpIDs[drop:]...)
		}
		res.AppliedOps = append(res.AppliedOps, op)
		res.AppliedOpIDs = append(res.AppliedOpIDs, opID)
	}

	if len(res.AppliedOps) == 0 {
		return res, nil
	}

	for i := range next.Pages {
		raw, err := json.Marshal(next.Pages[i])
		if err != nil {
			return ApplyResult{}, fmt.Errorf("%w: marshal page %s: %v", ErrInvalid, next.Pages[i].ID, err)
		}
		if len(raw) > MaxPageJSONBytes {
			return ApplyResult{}, fmt.Errorf("%w: page %s exceeds %d MiB", ErrLimitExceeded, next.Pages[i].ID, MaxPageJSONBytes>>20)
		}
	}

	next.Revision++
	res.Revision = next.Revision
	*deck = next
	return res, nil
}

func findPage(deck *Deck, pageID string) (int, *Page) {
	for i := range deck.Pages {
		if deck.Pages[i].ID == pageID {
			return i, &deck.Pages[i]
		}
	}
	return -1, nil
}

func applyOne(deck *Deck, actor Actor, op BoardOp, nowMS int64) error {
	switch op.Kind {
	case OpPageCreate:
		return applyPageCreate(deck, op, nowMS)
	case OpPageRename:
		_, p := findPage(deck, op.PageID)
		if p == nil {
			return fmt.Errorf("%w: page %s", ErrNotFound, op.PageID)
		}
		title := strings.TrimSpace(op.Title)
		if title == "" {
			return fmt.Errorf("%w: page title is empty", ErrInvalid)
		}
		p.Title = title
		p.UpdatedMS = nowMS
		return nil
	case OpPageDelete:
		idx, _ := findPage(deck, op.PageID)
		if idx < 0 {
			return fmt.Errorf("%w: page %s", ErrNotFound, op.PageID)
		}
		if actor == ActorAgent {
			for _, st := range deck.Pages[idx].Strokes {
				if st.Author == ActorHuman {
					return fmt.Errorf("%w: agent cannot delete page containing human ink", ErrForbidden)
				}
			}
			if deck.Pages[idx].Doc != nil {
				for _, b := range deck.Pages[idx].Doc.Blocks {
					if b.Answer != nil && b.Answer.By == ActorHuman {
						return fmt.Errorf("%w: agent cannot delete page containing human ask answer", ErrForbidden)
					}
				}
			}
		}
		deletedID := deck.Pages[idx].ID
		deck.Pages = slices.Delete(deck.Pages, idx, idx+1)
		if deck.ActivePageID == deletedID {
			if len(deck.Pages) > 0 {
				deck.ActivePageID = deck.Pages[0].ID
			} else {
				deck.ActivePageID = ""
			}
		}
		return nil
	case OpPageSetActive:
		_, p := findPage(deck, op.PageID)
		if p == nil {
			return fmt.Errorf("%w: page %s", ErrNotFound, op.PageID)
		}
		deck.ActivePageID = p.ID
		return nil

	case OpDocUpsertBlock:
		return applyDocUpsertBlock(deck, actor, op, nowMS)
	case OpDocDeleteBlock:
		return applyDocDeleteBlock(deck, actor, op, nowMS)
	case OpDocAnswerAsk:
		return applyDocAnswerAsk(deck, actor, op, nowMS)

	case OpBoardUpsertN:
		return applyBoardUpsertNode(deck, actor, op, nowMS)
	case OpBoardDeleteN:
		return applyBoardDeleteNode(deck, op, nowMS)
	case OpBoardUpsertE:
		return applyBoardUpsertEdge(deck, op, nowMS)
	case OpBoardDeleteE:
		return applyBoardDeleteEdge(deck, op, nowMS)

	case OpInkAdd:
		return applyInkAdd(deck, actor, op, nowMS)
	case OpInkDelete:
		return applyInkDelete(deck, actor, op, nowMS)

	case OpCommentAdd:
		return applyCommentAdd(deck, actor, op, nowMS)
	case OpCommentReply:
		return applyCommentReply(deck, actor, op, nowMS)
	case OpCommentResolve:
		return applyCommentResolve(deck, op, nowMS)
	default:
		return fmt.Errorf("%w: unknown op kind %q", ErrInvalid, op.Kind)
	}
}

func applyPageCreate(deck *Deck, op BoardOp, nowMS int64) error {
	if len(deck.Pages) >= MaxPages {
		return fmt.Errorf("%w: deck already has %d pages", ErrLimitExceeded, MaxPages)
	}
	id := strings.TrimSpace(op.PageID)
	if id == "" {
		id = NewID(4)
	}
	if !ValidLowerHex(id, 8) {
		return fmt.Errorf("%w: page_id must be 8 lowercase hex chars, got %q", ErrInvalid, id)
	}
	if _, existing := findPage(deck, id); existing != nil {
		return fmt.Errorf("%w: page %s already exists", ErrInvalid, id)
	}
	kind := op.PageKind
	if kind != PageDoc && kind != PageBoard {
		return fmt.Errorf("%w: invalid page_kind %q", ErrInvalid, kind)
	}
	title := strings.TrimSpace(op.Title)
	if title == "" {
		if kind == PageDoc {
			title = "Untitled Doc"
		} else {
			title = "Untitled Board"
		}
	}
	p := Page{
		ID:        id,
		Kind:      kind,
		Title:     title,
		CreatedMS: nowMS,
		UpdatedMS: nowMS,
		Strokes:   []InkStroke{},
		Comments:  []CommentThread{},
	}
	if kind == PageDoc {
		p.Doc = &DocContent{Blocks: []DocBlock{}}
	} else {
		p.Board = &BoardContent{Nodes: []BoardNode{}, Edges: []BoardEdge{}}
	}
	deck.Pages = append(deck.Pages, p)
	if deck.ActivePageID == "" {
		deck.ActivePageID = p.ID
	}
	return nil
}

func requireDocPage(deck *Deck, pageID string) (*Page, error) {
	_, p := findPage(deck, pageID)
	if p == nil {
		return nil, fmt.Errorf("%w: page %s", ErrNotFound, pageID)
	}
	if p.Kind != PageDoc {
		return nil, fmt.Errorf("%w: page %s is not a doc page", ErrInvalid, pageID)
	}
	if p.Doc == nil {
		p.Doc = &DocContent{Blocks: []DocBlock{}}
	}
	return p, nil
}

func requireBoardPage(deck *Deck, pageID string) (*Page, error) {
	_, p := findPage(deck, pageID)
	if p == nil {
		return nil, fmt.Errorf("%w: page %s", ErrNotFound, pageID)
	}
	if p.Kind != PageBoard {
		return nil, fmt.Errorf("%w: page %s is not a board page", ErrInvalid, pageID)
	}
	if p.Board == nil {
		p.Board = &BoardContent{Nodes: []BoardNode{}, Edges: []BoardEdge{}}
	}
	return p, nil
}

func validBlockKind(k BlockKind) bool {
	switch k {
	case BlockHeading, BlockParagraph, BlockList, BlockTable, BlockCode, BlockMermaid, BlockAlert, BlockAsk, BlockSketch:
		return true
	default:
		return false
	}
}

func applyDocUpsertBlock(deck *Deck, actor Actor, op BoardOp, nowMS int64) error {
	p, err := requireDocPage(deck, op.PageID)
	if err != nil {
		return err
	}
	if op.Block == nil {
		return fmt.Errorf("%w: block is required", ErrInvalid)
	}
	b := *op.Block
	if strings.TrimSpace(b.ID) == "" {
		b.ID = NewID(4)
	}
	if !ValidLowerHex(b.ID, 8) {
		return fmt.Errorf("%w: block.id must be 8 lowercase hex chars, got %q", ErrInvalid, b.ID)
	}
	if !validBlockKind(b.Kind) {
		return fmt.Errorf("%w: invalid block kind %q", ErrInvalid, b.Kind)
	}
	if b.Kind == BlockHeading && (b.Level < 1 || b.Level > 3) {
		return fmt.Errorf("%w: heading level must be 1..3", ErrInvalid)
	}
	if b.Kind == BlockAsk && b.State == "" {
		b.State = AskOpen
	}
	for i := range p.Doc.Blocks {
		if p.Doc.Blocks[i].ID == b.ID {
			prev := p.Doc.Blocks[i]
			if actor == ActorAgent && prev.Answer != nil && prev.Answer.By == ActorHuman {
				// Preserve human answer unconditionally; reject attempts to overwrite it.
				if b.Answer != nil && (b.Answer.Choice != prev.Answer.Choice || b.Answer.Text != prev.Answer.Text || b.Answer.By != ActorHuman) {
					return fmt.Errorf("%w: agent cannot overwrite human ask answer on block %s", ErrForbidden, b.ID)
				}
				b.Answer = prev.Answer
				if prev.State == AskSubmitted && b.State == AskOpen {
					b.State = AskSubmitted
				}
			}
			p.Doc.Blocks[i] = b
			p.UpdatedMS = nowMS
			return nil
		}
	}
	if actor == ActorAgent && b.Answer != nil && b.Answer.By == ActorHuman {
		return fmt.Errorf("%w: agent cannot forge human ask answer", ErrForbidden)
	}
	if op.AfterBlockID != "" {
		for i := range p.Doc.Blocks {
			if p.Doc.Blocks[i].ID == op.AfterBlockID {
				p.Doc.Blocks = slices.Insert(p.Doc.Blocks, i+1, b)
				p.UpdatedMS = nowMS
				return nil
			}
		}
	}
	p.Doc.Blocks = append(p.Doc.Blocks, b)
	p.UpdatedMS = nowMS
	return nil
}

func applyDocDeleteBlock(deck *Deck, actor Actor, op BoardOp, nowMS int64) error {
	p, err := requireDocPage(deck, op.PageID)
	if err != nil {
		return err
	}
	for i := range p.Doc.Blocks {
		if p.Doc.Blocks[i].ID == op.BlockID {
			if actor == ActorAgent && p.Doc.Blocks[i].Answer != nil && p.Doc.Blocks[i].Answer.By == ActorHuman {
				return fmt.Errorf("%w: agent cannot delete block %s with human ask answer", ErrForbidden, op.BlockID)
			}
			p.Doc.Blocks = slices.Delete(p.Doc.Blocks, i, i+1)
			for s := range p.Strokes {
				if p.Strokes[s].Anchor != nil && p.Strokes[s].Anchor.BlockID == op.BlockID {
					p.Strokes[s].Orphaned = true
				}
			}
			p.UpdatedMS = nowMS
			return nil
		}
	}
	return fmt.Errorf("%w: block %s", ErrNotFound, op.BlockID)
}

func applyDocAnswerAsk(deck *Deck, actor Actor, op BoardOp, nowMS int64) error {
	p, err := requireDocPage(deck, op.PageID)
	if err != nil {
		return err
	}
	for i := range p.Doc.Blocks {
		b := &p.Doc.Blocks[i]
		if b.ID != op.BlockID {
			continue
		}
		if b.Kind != BlockAsk {
			return fmt.Errorf("%w: block %s is not an ask block", ErrInvalid, op.BlockID)
		}
		if actor == ActorAgent {
			// Agents may only settle or attach a note; never overwrite a human answer.
			if op.AskAnswer != nil {
				if b.Answer != nil && b.Answer.By == ActorHuman {
					return fmt.Errorf("%w: agent cannot overwrite human ask answer on block %s", ErrForbidden, op.BlockID)
				}
				return fmt.Errorf("%w: agent cannot submit ask answer on behalf of human", ErrForbidden)
			}
			if op.AskNote != "" {
				b.Note = op.AskNote
			}
			if op.AskState == AskSettled {
				b.State = AskSettled
			} else if op.AskState != "" && op.AskState != b.State {
				return fmt.Errorf("%w: agent may only set ask state to settled", ErrForbidden)
			}
			p.UpdatedMS = nowMS
			return nil
		}
		if op.AskAnswer != nil {
			ans := *op.AskAnswer
			ans.By = ActorHuman
			ans.UpdatedMS = nowMS
			b.Answer = &ans
			if op.AskState == "" {
				b.State = AskSubmitted
			}
		}
		if op.AskNote != "" {
			b.Note = op.AskNote
		}
		if op.AskState != "" {
			b.State = op.AskState
		}
		p.UpdatedMS = nowMS
		return nil
	}
	return fmt.Errorf("%w: ask block %s", ErrNotFound, op.BlockID)
}

func validNodeKind(k NodeKind) bool {
	switch k {
	case NodeBox, NodeCard, NodeCallout, NodeText:
		return true
	default:
		return false
	}
}

func applyBoardUpsertNode(deck *Deck, actor Actor, op BoardOp, nowMS int64) error {
	p, err := requireBoardPage(deck, op.PageID)
	if err != nil {
		return err
	}
	if op.Node == nil {
		return fmt.Errorf("%w: node is required", ErrInvalid)
	}
	n := *op.Node
	if strings.TrimSpace(n.ID) == "" {
		n.ID = NewID(4)
	}
	if !ValidLowerHex(n.ID, 8) {
		return fmt.Errorf("%w: node.id must be 8 lowercase hex chars, got %q", ErrInvalid, n.ID)
	}
	if n.Kind == "" {
		n.Kind = NodeCard
	}
	if !validNodeKind(n.Kind) {
		return fmt.Errorf("%w: invalid node kind %q", ErrInvalid, n.Kind)
	}
	if !ValidTone(n.Tone) {
		return fmt.Errorf("%w: invalid tone %q", ErrInvalid, n.Tone)
	}
	if n.Tone == "" {
		n.Tone = ToneNeutral
	}
	if n.W <= 0 || n.H <= 0 {
		return fmt.Errorf("%w: node w and h must be > 0", ErrInvalid)
	}
	n.Author = actor
	for i := range p.Board.Nodes {
		if p.Board.Nodes[i].ID == n.ID {
			p.Board.Nodes[i] = n
			p.UpdatedMS = nowMS
			return nil
		}
	}
	p.Board.Nodes = append(p.Board.Nodes, n)
	p.UpdatedMS = nowMS
	return nil
}

func applyBoardDeleteNode(deck *Deck, op BoardOp, nowMS int64) error {
	p, err := requireBoardPage(deck, op.PageID)
	if err != nil {
		return err
	}
	found := false
	for i := range p.Board.Nodes {
		if p.Board.Nodes[i].ID == op.NodeID {
			p.Board.Nodes = slices.Delete(p.Board.Nodes, i, i+1)
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("%w: node %s", ErrNotFound, op.NodeID)
	}
	edges := p.Board.Edges[:0]
	for _, e := range p.Board.Edges {
		if e.FromNodeID == op.NodeID || e.ToNodeID == op.NodeID {
			continue
		}
		edges = append(edges, e)
	}
	p.Board.Edges = edges
	for i := range p.Board.Nodes {
		if p.Board.Nodes[i].PinnedToNodeID == op.NodeID {
			p.Board.Nodes[i].PinnedToNodeID = ""
		}
	}
	p.UpdatedMS = nowMS
	return nil
}

func applyBoardUpsertEdge(deck *Deck, op BoardOp, nowMS int64) error {
	p, err := requireBoardPage(deck, op.PageID)
	if err != nil {
		return err
	}
	if op.Edge == nil {
		return fmt.Errorf("%w: edge is required", ErrInvalid)
	}
	e := *op.Edge
	if strings.TrimSpace(e.ID) == "" {
		e.ID = NewID(4)
	}
	if !ValidLowerHex(e.ID, 8) {
		return fmt.Errorf("%w: edge.id must be 8 lowercase hex chars, got %q", ErrInvalid, e.ID)
	}
	if e.Style == "" {
		e.Style = EdgeSolid
	}
	if e.Style != EdgeSolid && e.Style != EdgeDashed {
		return fmt.Errorf("%w: invalid edge style %q", ErrInvalid, e.Style)
	}
	if !ValidTone(e.Tone) {
		return fmt.Errorf("%w: invalid edge tone %q", ErrInvalid, e.Tone)
	}
	if e.Tone == "" {
		e.Tone = ToneNeutral
	}
	if !hasNode(p.Board, e.FromNodeID) || !hasNode(p.Board, e.ToNodeID) {
		return fmt.Errorf("%w: edge endpoints must reference existing nodes", ErrNotFound)
	}
	for i := range p.Board.Edges {
		if p.Board.Edges[i].ID == e.ID {
			p.Board.Edges[i] = e
			p.UpdatedMS = nowMS
			return nil
		}
	}
	p.Board.Edges = append(p.Board.Edges, e)
	p.UpdatedMS = nowMS
	return nil
}

func applyBoardDeleteEdge(deck *Deck, op BoardOp, nowMS int64) error {
	p, err := requireBoardPage(deck, op.PageID)
	if err != nil {
		return err
	}
	for i := range p.Board.Edges {
		if p.Board.Edges[i].ID == op.EdgeID {
			p.Board.Edges = slices.Delete(p.Board.Edges, i, i+1)
			p.UpdatedMS = nowMS
			return nil
		}
	}
	return fmt.Errorf("%w: edge %s", ErrNotFound, op.EdgeID)
}

func hasNode(b *BoardContent, id string) bool {
	if b == nil {
		return false
	}
	for _, n := range b.Nodes {
		if n.ID == id {
			return true
		}
	}
	return false
}

func applyInkAdd(deck *Deck, actor Actor, op BoardOp, nowMS int64) error {
	_, p := findPage(deck, op.PageID)
	if p == nil {
		return fmt.Errorf("%w: page %s", ErrNotFound, op.PageID)
	}
	if len(p.Strokes) >= MaxStrokesPerPage {
		return fmt.Errorf("%w: page %s already has %d strokes", ErrLimitExceeded, op.PageID, MaxStrokesPerPage)
	}
	if op.Stroke == nil {
		return fmt.Errorf("%w: stroke is required", ErrInvalid)
	}
	st := *op.Stroke
	if strings.TrimSpace(st.ID) == "" {
		st.ID = NewID(8)
	}
	if !ValidLowerHex(st.ID, 16) {
		return fmt.Errorf("%w: stroke.id must be 16 lowercase hex chars, got %q", ErrInvalid, st.ID)
	}
	for _, existing := range p.Strokes {
		if existing.ID == st.ID {
			return nil
		}
	}
	if st.Tool == "" {
		st.Tool = ToolPen
	}
	if st.Tool != ToolPen && st.Tool != ToolHighlighter {
		return fmt.Errorf("%w: invalid ink tool %q", ErrInvalid, st.Tool)
	}
	if !ValidHexColor(st.Color) {
		return fmt.Errorf("%w: invalid stroke color %q", ErrInvalid, st.Color)
	}
	if !ValidStrokeWidth(st.Width) {
		return fmt.Errorf("%w: stroke width must be 1.5, 3, or 6", ErrInvalid)
	}
	if len(st.Points) == 0 {
		return fmt.Errorf("%w: stroke has no points", ErrInvalid)
	}
	if len(st.Points) > MaxPointsPerStroke {
		return fmt.Errorf("%w: stroke has %d points (max %d)", ErrLimitExceeded, len(st.Points), MaxPointsPerStroke)
	}
	st.Author = actor
	if st.CreatedMS == 0 {
		st.CreatedMS = nowMS
	}
	st.Points = SimplifyStroke(st.Points, SimplifyTolerance)
	st.Bounds = ComputeBounds(st.Points)
	p.Strokes = append(p.Strokes, st)
	p.UpdatedMS = nowMS
	return nil
}

func applyInkDelete(deck *Deck, actor Actor, op BoardOp, nowMS int64) error {
	_, p := findPage(deck, op.PageID)
	if p == nil {
		return fmt.Errorf("%w: page %s", ErrNotFound, op.PageID)
	}
	for i := range p.Strokes {
		if p.Strokes[i].ID == op.StrokeID {
			if actor == ActorAgent && p.Strokes[i].Author == ActorHuman {
				return fmt.Errorf("%w: agent cannot delete human ink stroke %s", ErrForbidden, op.StrokeID)
			}
			p.Strokes = slices.Delete(p.Strokes, i, i+1)
			p.UpdatedMS = nowMS
			return nil
		}
	}
	return fmt.Errorf("%w: stroke %s", ErrNotFound, op.StrokeID)
}

func applyCommentAdd(deck *Deck, actor Actor, op BoardOp, nowMS int64) error {
	_, p := findPage(deck, op.PageID)
	if p == nil {
		return fmt.Errorf("%w: page %s", ErrNotFound, op.PageID)
	}
	if op.Comment == nil {
		return fmt.Errorf("%w: comment is required", ErrInvalid)
	}
	th := *op.Comment
	if strings.TrimSpace(th.ID) == "" {
		th.ID = NewID(4)
	}
	if !ValidLowerHex(th.ID, 8) {
		return fmt.Errorf("%w: comment.id must be 8 lowercase hex chars, got %q", ErrInvalid, th.ID)
	}
	if th.AnchorKind != AnchorBlock && th.AnchorKind != AnchorNode && th.AnchorKind != AnchorPoint {
		return fmt.Errorf("%w: invalid comment anchor_kind %q", ErrInvalid, th.AnchorKind)
	}
	if th.Status == "" {
		th.Status = CommentOpen
	}
	msgs := make([]CommentMessage, 0, len(th.Messages))
	for _, m := range th.Messages {
		if strings.TrimSpace(m.Text) == "" {
			continue
		}
		if m.ID == "" {
			m.ID = NewID(4)
		}
		m.Author = actor
		if m.CreatedMS == 0 {
			m.CreatedMS = nowMS
		}
		msgs = append(msgs, m)
	}
	th.Messages = msgs
	p.Comments = append(p.Comments, th)
	p.UpdatedMS = nowMS
	return nil
}

func applyCommentReply(deck *Deck, actor Actor, op BoardOp, nowMS int64) error {
	_, p := findPage(deck, op.PageID)
	if p == nil {
		return fmt.Errorf("%w: page %s", ErrNotFound, op.PageID)
	}
	if op.CommentMessage == nil || strings.TrimSpace(op.CommentMessage.Text) == "" {
		return fmt.Errorf("%w: comment message text is required", ErrInvalid)
	}
	for i := range p.Comments {
		if p.Comments[i].ID == op.CommentID {
			m := *op.CommentMessage
			if m.ID == "" {
				m.ID = NewID(4)
			}
			m.Author = actor
			if m.CreatedMS == 0 {
				m.CreatedMS = nowMS
			}
			p.Comments[i].Messages = append(p.Comments[i].Messages, m)
			p.UpdatedMS = nowMS
			return nil
		}
	}
	return fmt.Errorf("%w: comment %s", ErrNotFound, op.CommentID)
}

func applyCommentResolve(deck *Deck, op BoardOp, nowMS int64) error {
	_, p := findPage(deck, op.PageID)
	if p == nil {
		return fmt.Errorf("%w: page %s", ErrNotFound, op.PageID)
	}
	status := op.CommentStatus
	if status == "" {
		status = CommentResolved
	}
	if status != CommentOpen && status != CommentResolved {
		return fmt.Errorf("%w: invalid comment status %q", ErrInvalid, status)
	}
	for i := range p.Comments {
		if p.Comments[i].ID == op.CommentID {
			p.Comments[i].Status = status
			p.UpdatedMS = nowMS
			return nil
		}
	}
	return fmt.Errorf("%w: comment %s", ErrNotFound, op.CommentID)
}
