package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/board"
	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/remote"
)

func (a *App) localBoardStore() *board.Store {
	docs := core.LocalDocsDir()
	if docs == "" {
		return nil
	}
	cache := guiCacheDir()
	if cache == "" {
		cache = filepath.Join(docs, "cache")
	}
	return board.OpenStore(docs, cache)
}

func (a *App) paperSocketPath() string {
	if p := strings.TrimSpace(os.Getenv("JIJM_BOARD_SOCKET")); p != "" {
		return p
	}
	return core.LocalSocketPath()
}

func (a *App) paperOutboxPath(chatID string) string {
	docs := core.LocalDocsDir()
	if docs == "" || !board.ValidChatID(chatID) {
		return ""
	}
	return filepath.Join(docs, "boards", chatID+".outbox.json")
}

func loadPaperOutbox(path string) []board.BoardOp {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var ops []board.BoardOp
	if json.Unmarshal(raw, &ops) != nil {
		return nil
	}
	return ops
}

func savePaperOutbox(path string, ops []board.BoardOp) error {
	if path == "" {
		return nil
	}
	if len(ops) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	raw, err := json.Marshal(ops)
	if err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(path, raw, fileutil.AtomicWriteOptions{Perm: 0o600, DirPerm: 0o700})
}

func (a *App) paperRemoteClient() core.PairedClient {
	c := a.active()
	if c != nil && c.meta.HostID != "" {
		if link := a.remoteChatLinkForHost(c.meta.HostID); link != nil {
			if cli := link.storedClient(); cli != nil {
				return cli
			}
		}
	}
	if link := a.remoteChatLink(); link != nil {
		return link.storedClient()
	}
	return nil
}

func (a *App) ensurePaperLoaded() {
	a.paper.ensureDefaults()
	c := a.active()
	if c == nil || c.meta.ID == "" {
		return
	}
	chatID := c.meta.ID
	if (a.paper.loaded || a.paper.loading) && a.paper.chatID == chatID {
		return
	}
	a.paper.chatID = chatID
	a.paper.loaded = false
	a.paper.loading = true
	a.paper.err = ""
	a.paper.status = "读取本地纸面…"
	a.paper.undo = nil
	a.paper.redo = nil
	a.paper.selectedNodeID = ""
	a.paper.draftStroke = nil
	a.paper.rev++

	// Local-first: read local deck & pending outbox immediately, then flush outbox + pull remote.
	store := a.localBoardStore()
	sock := a.paperSocketPath()
	outboxPath := a.paperOutboxPath(chatID)
	pairedCli := a.paperRemoteClient()

	go func() {
		a.paper.saveMu.Lock()
		defer a.paper.saveMu.Unlock()

		pending := loadPaperOutbox(outboxPath)
		if store != nil {
			if got, err := store.Get(chatID, 0); err == nil && got.Deck != nil {
				deck := *got.Deck
				a.submit(func() {
					if a.paper.chatID != chatID {
						return
					}
					a.paper.deck = deck
					a.paper.loaded = true
					a.paper.loading = false
					a.paper.pendingOutbox = len(pending)
					if len(pending) > 0 {
						a.paper.status = fmt.Sprintf("本地已保存 · 待同步 (%d)", len(pending))
					} else {
						a.paper.status = "本地已保存"
					}
					a.paper.rev++
					a.syncSketchCanvasFromActivePage()
				})
			}
		}

		// Try flushing outbox & pulling authoritative deck via live local socket or paired remote host.
		var remoteDeck *board.Deck
		synced := false
		applyAndGet := func(ctx context.Context, cli core.PairedClient) bool {
			if len(pending) > 0 {
				var ar board.ApplyResult
				if err := cli.Call(ctx, "board.apply", map[string]any{
					"chat_id": chatID,
					"actor":   board.ActorHuman,
					"ops":     pending,
				}, &ar); err != nil {
					return false
				}
				pending = nil
				_ = savePaperOutbox(outboxPath, nil)
			}
			var got board.GetResult
			if err := cli.Call(ctx, "board.get", map[string]any{"chat_id": chatID}, &got); err != nil {
				return false
			}
			if got.Deck != nil {
				d := *got.Deck
				remoteDeck = &d
			}
			return true
		}

		if pairedCli != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			synced = applyAndGet(ctx, pairedCli)
			cancel()
		}
		if !synced && sock != "" {
			if _, err := os.Stat(sock); err == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				tr := remote.NewLocalTransport(sock)
				if cli, err := tr.OpenClient(ctx, remote.ClientConfig{DeviceID: "gui-paper", DeviceName: "jijm paper"}); err == nil {
					synced = applyAndGet(ctx, cli)
					_ = cli.Close()
				}
				_ = tr.Close()
				cancel()
			}
		}

		a.submit(func() {
			if a.paper.chatID != chatID {
				return
			}
			if remoteDeck != nil && remoteDeck.Revision >= a.paper.deck.Revision {
				a.paper.deck = *remoteDeck
			}
			if !a.paper.loaded {
				a.paper.deck = board.NewDeck(chatID)
				a.paper.loaded = true
			}
			a.paper.loading = false
			a.paper.offline = !synced
			a.paper.pendingOutbox = len(pending)
			if synced {
				a.paper.status = "已同步"
			} else if len(pending) > 0 {
				a.paper.status = fmt.Sprintf("本地已保存 · 待同步 (%d)", len(pending))
			} else {
				a.paper.status = "本地离线"
			}
			a.paper.rev++
			a.syncSketchCanvasFromActivePage()
		})
	}()
}

func (a *App) refreshPaper() {
	a.paper.loaded = false
	a.ensurePaperLoaded()
}

func (a *App) applyPaperOps(ops []board.BoardOp, undoOps []board.BoardOp) {
	if len(ops) == 0 {
		return
	}
	a.paper.ensureDefaults()
	c := a.active()
	if c == nil || c.meta.ID == "" {
		return
	}
	chatID := c.meta.ID
	if a.paper.chatID != chatID {
		a.paper.chatID = chatID
		a.paper.deck = board.NewDeck(chatID)
	}
	nowMS := time.Now().UnixMilli()
	res, err := board.Apply(&a.paper.deck, board.ActorHuman, ops, nowMS)
	if err != nil {
		a.paper.err = err.Error()
		a.paper.rev++
		a.publishUI()
		return
	}
	a.paper.err = ""
	a.paper.loaded = true
	a.paper.status = "保存中…"
	if len(undoOps) > 0 {
		a.paper.pushUndo(ops, undoOps)
	}
	a.paper.rev++
	a.publishUI()

	store := a.localBoardStore()
	sock := a.paperSocketPath()
	outboxPath := a.paperOutboxPath(chatID)
	pairedCli := a.paperRemoteClient()
	opsCopy := append([]board.BoardOp(nil), res.AppliedOps...)

	a.paper.saveWG.Add(1)
	go func() {
		defer a.paper.saveWG.Done()
		a.paper.saveMu.Lock()
		defer a.paper.saveMu.Unlock()

		// 1) Always persist locally first so offline edits/Pencil strokes can never be lost.
		if store != nil {
			if _, err := store.Apply(chatID, board.ActorHuman, opsCopy); err != nil {
				a.submit(func() {
					if a.paper.chatID != chatID {
						return
					}
					a.paper.err = err.Error()
					a.paper.status = "保存失败"
					a.paper.rev++
				})
				return
			}
		}

		// 2) Append to outbox, then try flushing immediately to paired host or local host socket.
		pending := append(loadPaperOutbox(outboxPath), opsCopy...)
		synced := false
		flushWith := func(ctx context.Context, cli core.PairedClient) bool {
			var rr board.ApplyResult
			if err := cli.Call(ctx, "board.apply", map[string]any{
				"chat_id": chatID,
				"actor":   board.ActorHuman,
				"ops":     pending,
			}, &rr); err != nil {
				return false
			}
			pending = nil
			return true
		}

		if pairedCli != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			synced = flushWith(ctx, pairedCli)
			cancel()
		}
		if !synced && sock != "" {
			if _, err := os.Stat(sock); err == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				tr := remote.NewLocalTransport(sock)
				if cli, err := tr.OpenClient(ctx, remote.ClientConfig{DeviceID: "gui-paper", DeviceName: "jijm paper"}); err == nil {
					synced = flushWith(ctx, cli)
					_ = cli.Close()
				}
				_ = tr.Close()
				cancel()
			}
		}

		_ = savePaperOutbox(outboxPath, pending)
		a.submit(func() {
			if a.paper.chatID != chatID {
				return
			}
			a.paper.offline = !synced
			a.paper.pendingOutbox = len(pending)
			if synced {
				a.paper.status = "已同步"
			} else if len(pending) > 0 {
				a.paper.status = fmt.Sprintf("本地已保存 · 待同步 (%d)", len(pending))
			} else {
				a.paper.status = "本地已保存"
			}
			a.paper.rev++
		})
	}()
}

func (a *App) paperUndo() {
	if len(a.paper.undo) == 0 {
		return
	}
	last := a.paper.undo[len(a.paper.undo)-1]
	a.paper.undo = a.paper.undo[:len(a.paper.undo)-1]
	fresh := make([]board.BoardOp, len(last.undo))
	for i, op := range last.undo {
		op.OpID = "undo-" + board.NewID(6)
		fresh[i] = op
	}
	a.paper.redo = append(a.paper.redo, last)
	a.applyPaperOps(fresh, nil)
}

func (a *App) paperRedo() {
	if len(a.paper.redo) == 0 {
		return
	}
	last := a.paper.redo[len(a.paper.redo)-1]
	a.paper.redo = a.paper.redo[:len(a.paper.redo)-1]
	fresh := make([]board.BoardOp, len(last.do))
	for i, op := range last.do {
		op.OpID = "redo-" + board.NewID(6)
		fresh[i] = op
	}
	a.paper.undo = append(a.paper.undo, last)
	a.applyPaperOps(fresh, nil)
}

func (a *App) paperCreatePage(kind board.PageKind) {
	id := board.NewID(4)
	title := "架构画板"
	ops := []board.BoardOp{}
	if kind == board.PageDoc {
		title = "评审文档"
		ops = append(ops,
			board.BoardOp{OpID: "pg-" + board.NewID(6), Kind: board.OpPageCreate, PageID: id, PageKind: board.PageDoc, Title: title},
			board.BoardOp{OpID: "pg-" + board.NewID(6), Kind: board.OpPageSetActive, PageID: id},
			board.BoardOp{OpID: "bl-" + board.NewID(6), Kind: board.OpDocUpsertBlock, PageID: id, Block: &board.DocBlock{
				ID: board.NewID(4), Kind: board.BlockHeading, Level: 1, Text: title,
			}},
			board.BoardOp{OpID: "bl-" + board.NewID(6), Kind: board.OpDocUpsertBlock, PageID: id, Block: &board.DocBlock{
				ID: board.NewID(4), Kind: board.BlockParagraph, Text: "在右侧直接写方案、点选决策卡，或切画笔在段落上红笔圈注。Agent 可通过 Skill / MCP 按需读写。",
			}},
		)
	} else {
		ops = append(ops,
			board.BoardOp{OpID: "pg-" + board.NewID(6), Kind: board.OpPageCreate, PageID: id, PageKind: board.PageBoard, Title: title},
			board.BoardOp{OpID: "pg-" + board.NewID(6), Kind: board.OpPageSetActive, PageID: id},
			board.BoardOp{OpID: "nd-" + board.NewID(6), Kind: board.OpBoardUpsertN, PageID: id, Node: &board.BoardNode{
				ID: board.NewID(4), Kind: board.NodeCard, X: 48, Y: 56, W: 220, H: 92,
				Kicker: "CORE", Title: "jijm-host", Body: "Local-first 单写者", Tone: board.ToneBlue, Author: board.ActorHuman,
			}},
		)
	}
	a.applyPaperOps(ops, nil)
}

func (a *App) paperSelectPage(pageID string) {
	if a.paper.deck.ActivePageID == pageID {
		return
	}
	a.paper.selectedNodeID = ""
	a.applyPaperOps([]board.BoardOp{{
		OpID: "act-" + board.NewID(6), Kind: board.OpPageSetActive, PageID: pageID,
	}}, nil)
	a.syncSketchCanvasFromActivePage()
}

func (a *App) paperAddNode(pageID, title, body string, tone board.Tone, x, y float64) {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "新节点"
	}
	nid := board.NewID(4)
	doOp := board.BoardOp{
		OpID: "nd-" + board.NewID(6), Kind: board.OpBoardUpsertN, PageID: pageID,
		Node: &board.BoardNode{
			ID: nid, Kind: board.NodeCard, X: x, Y: y, W: 210, H: 92,
			Title: title, Body: strings.TrimSpace(body), Tone: tone, Author: board.ActorHuman,
		},
	}
	undoOp := board.BoardOp{OpID: "undo-" + board.NewID(6), Kind: board.OpBoardDeleteN, PageID: pageID, NodeID: nid}
	a.paper.selectedNodeID = nid
	a.applyPaperOps([]board.BoardOp{doOp}, []board.BoardOp{undoOp})
}

func (a *App) paperAnswerAsk(pageID, blockID, choice string) {
	doOp := board.BoardOp{
		OpID: "ask-" + board.NewID(6), Kind: board.OpDocAnswerAsk, PageID: pageID, BlockID: blockID,
		AskAnswer: &board.AskAnswer{Choice: choice, By: board.ActorHuman},
		AskState:  board.AskSubmitted,
	}
	a.applyPaperOps([]board.BoardOp{doOp}, nil)
}

func (a *App) paperAddComment(pageID, blockID, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	kind := board.AnchorPoint
	if blockID != "" {
		kind = board.AnchorBlock
	}
	op := board.BoardOp{
		OpID: "cm-" + board.NewID(6), Kind: board.OpCommentAdd, PageID: pageID,
		Comment: &board.CommentThread{
			ID: board.NewID(4), AnchorKind: kind, AnchorID: blockID, Status: board.CommentOpen,
			Messages: []board.CommentMessage{{ID: board.NewID(4), Author: board.ActorHuman, Text: text}},
		},
	}
	a.paper.commentDraft = ""
	a.paper.commentOpen = false
	a.applyPaperOps([]board.BoardOp{op}, nil)
}

func (a *App) paperClearHumanStrokes(page *board.Page) {
	if page == nil || len(page.Strokes) == 0 {
		return
	}
	var doOps, undoOps []board.BoardOp
	for _, st := range page.Strokes {
		stCopy := st
		doOps = append(doOps, board.BoardOp{OpID: "clr-" + board.NewID(6), Kind: board.OpInkDelete, PageID: page.ID, StrokeID: st.ID})
		undoOps = append(undoOps, board.BoardOp{OpID: "rst-" + board.NewID(6), Kind: board.OpInkAdd, PageID: page.ID, Stroke: &stCopy})
	}
	a.applyPaperOps(doOps, undoOps)
}

func (a *App) askAgentAboutPaper() {
	page := a.paper.activePage()
	prompt := paperPromptText(page)
	a.draft = prompt
	if c := a.active(); c != nil {
		c.draft = prompt
	}
	a.publishUI()
}

func (a *App) syncSketchCanvasFromActivePage() {
	cv := a.mobileSketch.canvas
	if cv == nil {
		return
	}
	page := a.paper.activePage()
	if page == nil {
		return
	}
	raw, err := json.Marshal(page.Strokes)
	if err != nil {
		return
	}
	_ = cv.LoadRemoteStrokesJSON(raw)
}

func (a *App) applySketchStrokeDiff(addedJSON, deletedIDsJSON string) {
	page := a.paper.activePage()
	if page == nil {
		a.paperCreatePage(board.PageBoard)
		page = a.paper.activePage()
		if page == nil {
			return
		}
	}
	var added []board.InkStroke
	var deleted []string
	if addedJSON != "" {
		_ = json.Unmarshal([]byte(addedJSON), &added)
	}
	if deletedIDsJSON != "" {
		_ = json.Unmarshal([]byte(deletedIDsJSON), &deleted)
	}
	var ops []board.BoardOp
	for _, st := range added {
		stCopy := st
		stCopy.Author = board.ActorHuman
		if !board.ValidHexColor(stCopy.Color) {
			stCopy.Color = "#C4342F"
		}
		if !board.ValidStrokeWidth(stCopy.Width) {
			stCopy.Width = 3
		}
		ops = append(ops, board.BoardOp{
			OpID: "pk-" + board.NewID(6), Kind: board.OpInkAdd, PageID: page.ID, Stroke: &stCopy,
		})
	}
	for _, id := range deleted {
		if id == "" {
			continue
		}
		ops = append(ops, board.BoardOp{
			OpID: "pkd-" + board.NewID(6), Kind: board.OpInkDelete, PageID: page.ID, StrokeID: id,
		})
	}
	if len(ops) > 0 {
		a.applyPaperOps(ops, nil)
	}
}
