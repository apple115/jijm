package app

import (
	"fmt"
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/board"
	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

var (
	paperBgColor     = s.Hex("#FCFBF8")
	paperCardColor   = s.Hex("#FFFFFF")
	paperDotColor    = s.Hex("#E4E0D8")
	paperBorderColor = s.Hex("#E6E3DB")
	paperTextColor   = s.Hex("#1B1B18")
	paperMutedColor  = s.Hex("#67665F")
	paperRedColor    = s.Hex("#C4342F")
	paperBlueColor   = s.Hex("#2D5B8E")
	paperGreenColor  = s.Hex("#217A50")
	paperAmberColor  = s.Hex("#96600B")
	paperPlumColor   = s.Hex("#7A3E7C")
	paperCodeBgColor = s.Hex("#F4F2EC")
)

func paperToneColors(t board.Tone) (bg, border, accent s.Color) {
	switch t {
	case board.ToneBlue:
		return s.Hex("#F2F6FB"), paperBlueColor, paperBlueColor
	case board.ToneGreen:
		return s.Hex("#F1F8F4"), paperGreenColor, paperGreenColor
	case board.TonePlum:
		return s.Hex("#F7F2F8"), paperPlumColor, paperPlumColor
	case board.ToneAmber:
		return s.Hex("#FCF6EB"), paperAmberColor, paperAmberColor
	case board.ToneRed:
		return s.Hex("#FBF2F1"), paperRedColor, paperRedColor
	default:
		return paperCardColor, paperBorderColor, paperTextColor
	}
}

func (a *App) paperToolsToggle() {
	open := sel(a, func() bool { return a.chatToolsVisible() && a.inspector.tab == inspectorPaper })
	b := ui.ButtonBase().KeepFocus().Label("chat paper toggle").Tooltip(i18n.T("Paper (Doc & Board)", "纸面（文档与画板）")).
		Style(s.Width(24), s.Height(24), s.Padding(0), s.NoShrink(true), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Justify(s.Center),
			s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover))).
		Children(func() {
			ui.DynamicOn(open.Get, func(visible bool) {
				color := s.Palette.TextMuted
				if visible {
					color = s.Palette.Text
				}
				ui.Icon(jui.IconBoard).Style(s.FontSize(13), s.TextColor(color))
			})
		})
	b.OnClick(func() {
		a.setWorkspaceOpen(false)
		if a.chatToolsVisible() && a.inspector.tab == inspectorPaper {
			a.toggleChatTools()
			return
		}
		a.openChatTools(inspectorPaper)
	})
}

func (a *App) paperPanel() {
	a.paper.ensureDefaults()
	rev := sel(a, func() uint64 { return a.paper.rev })
	bodyKey := sel(a, func() string {
		p := a.paper.activePage()
		if p == nil {
			return "empty"
		}
		return string(p.Kind) + ":" + p.ID
	})
	t := ui.Current().Theme()

	ui.Column().Label("paper panel").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Background(paperBgColor), s.Overflow(s.Clip)).
		OnKey(func(ev ui.KeyEvent) bool {
			if ev.Mods == ui.Cmd && ev.Key == ui.KeyZ {
				a.paperUndo()
				return true
			}
			if ev.Mods == (ui.Cmd|ui.Shift) && ev.Key == ui.KeyZ {
				a.paperRedo()
				return true
			}
			if ev.Mods == 0 {
				switch ev.Key {
				case ui.KeyP:
					if a.paper.tool == paperToolPen {
						a.paper.tool = paperToolSelect
					} else {
						a.paper.tool = paperToolPen
					}
					a.paper.rev++
					a.publishUI()
					return true
				case ui.KeyV:
					a.paper.tool = paperToolSelect
					a.paper.rev++
					a.publishUI()
					return true
				case ui.KeyE:
					a.paper.tool = paperToolEraser
					a.paper.rev++
					a.publishUI()
					return true
				}
			}
			return false
		}).
		Children(func() {
			// Chrome (tabs, toolbar, inline forms, doc content) updates on rev.
			ui.DynamicOn(rev.Get, func(uint64) {
				a.paperHeader(t)
				a.paperToolbar()
				if a.paper.err != "" {
					ui.Row().Style(s.Width(s.Fill), s.Padding(6, 12), s.Background(s.Hex("#FBF2F1")), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(paperRedColor.Alpha(0.3))).Children(func() {
						ui.Text(a.paper.err).Style(s.FontSize(11), s.TextColor(paperRedColor), s.Grow(1), s.MinWidth(0))
					})
				}
			})
			// Body is keyed ONLY by page kind+ID so board canvas keeps pointer capture across moves.
			ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
				ui.DynamicOn(bodyKey.Get, func(key string) {
					if key == "empty" {
						a.paperEmptyState()
						return
					}
					if strings.HasPrefix(key, string(board.PageDoc)+":") {
						ui.DynamicOn(rev.Get, func(uint64) {
							if p := a.paper.activePage(); p != nil {
								a.paperDocView(p)
							}
						})
						return
					}
					a.paperBoardView()
				})
			})
		})
}

func (a *App) paperHeader(t *ui.Theme) {
	ui.Row().Label("paper header").DragWindow().Style(
		s.Width(s.Fill), s.Height(36), s.NoShrink(true),
		s.Padding(0, 8, 0, 10), s.Gap(4), s.Align(s.Center),
		s.Background(t.Surface), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(t.Border),
	).Children(func() {
		// Page tabs
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(3), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
			activeID := a.paper.deck.ActivePageID
			for i, p := range a.paper.deck.Pages {
				pg := p
				isActive := pg.ID == activeID || (activeID == "" && i == 0)
				prefix := "◇ "
				if pg.Kind == board.PageDoc {
					prefix = "¶ "
				}
				ui.ButtonBase().KeepFocus().Label("paper tab "+pg.ID).Style(
					s.Height(24), s.Padding(0, 8), s.Radius(jui.RadiusSM), s.Align(s.Center), s.NoShrink(true),
					s.When(isActive, s.Background(paperBgColor), s.BorderWidth(0.5), s.BorderColor(paperBorderColor)),
					s.When(!isActive, s.Background(s.Transparent), s.Hover(s.Background(t.SurfaceHover))),
				).Children(func() {
					col := t.TextMuted
					if isActive {
						col = t.Text
					}
					ui.Text(prefix+pg.Title).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(col), s.SingleLine(true))
				}).OnClick(func() { a.paperSelectPage(pg.ID) })
			}
		})

		paperMiniBtn("+ 文档", "paper new doc", func() { a.paperCreatePage(board.PageDoc) })
		paperMiniBtn("+ 画板", "paper new board", func() { a.paperCreatePage(board.PageBoard) })

		if a.paper.status != "" {
			dotCol := paperGreenColor
			if a.paper.offline {
				dotCol = paperAmberColor
			}
			ui.Row().Style(s.Gap(3), s.Align(s.Center), s.Padding(0, 4), s.NoShrink(true)).Children(func() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dotCol))
				ui.Text(a.paper.status).Style(s.FontSize(10), s.TextColor(t.TextMuted), s.SingleLine(true))
			})
		}

		paperMiniBtn(i18n.T("Ask AI", "问 Agent"), "paper ask agent", a.askAgentAboutPaper)
		expandLabel := "⤢"
		if a.paper.expanded {
			expandLabel = "⤡"
		}
		paperMiniBtn(expandLabel, "paper toggle expand", func() {
			a.paper.expanded = !a.paper.expanded
			a.paper.rev++
			a.publishUI()
		})
		iconButton(jui.IconRefresh, "refresh paper", i18n.T("Refresh", "刷新"), false, a.refreshPaper)
		iconButton(iconClose, "close paper tools", i18n.T("Close panel", "收起面板"), false, a.toggleChatTools)
	})
}

func (a *App) paperToolbar() {
	page := a.paper.activePage()
	if page == nil {
		return
	}
	ui.Row().Label("paper toolbar").Style(
		s.Width(s.Fill), s.Height(34), s.NoShrink(true),
		s.Padding(0, 10), s.Gap(4), s.Align(s.Center),
		s.Background(paperCardColor), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(paperBorderColor),
	).Children(func() {
		paperToolBtn("指针", a.paper.tool == paperToolSelect, "V", func() { a.paper.tool = paperToolSelect; a.paper.rev++; a.publishUI() })
		paperToolBtn("画笔", a.paper.tool == paperToolPen, "P", func() { a.paper.tool = paperToolPen; a.paper.rev++; a.publishUI() })
		paperToolBtn("荧光", a.paper.tool == paperToolHighlighter, "", func() { a.paper.tool = paperToolHighlighter; a.paper.rev++; a.publishUI() })
		paperToolBtn("橡皮", a.paper.tool == paperToolEraser, "E", func() { a.paper.tool = paperToolEraser; a.paper.rev++; a.publishUI() })

		ui.Box().Style(s.Width(1), s.Height(16), s.Background(paperBorderColor), s.Margin(0, 4))

		for _, sw := range paperPalette {
			hex := sw.hex
			selected := a.paper.color == hex
			ui.ButtonBase().KeepFocus().Label("paper color "+sw.name).Tooltip(sw.name).Style(
				s.Width(18), s.Height(18), s.Radius(9), s.Align(s.Center), s.Justify(s.Center),
				s.When(selected, s.BorderWidth(1.5), s.BorderColor(paperTextColor)),
				s.When(!selected, s.BorderWidth(0.5), s.BorderColor(s.Transparent)),
			).Children(func() {
				ui.Box().Style(s.Width(11), s.Height(11), s.Radius(5.5), s.Background(s.Hex(hex)))
			}).OnClick(func() { a.paper.color = hex; a.paper.rev++; a.publishUI() })
		}

		ui.Box().Style(s.Width(1), s.Height(16), s.Background(paperBorderColor), s.Margin(0, 4))

		for _, w := range paperWidths {
			ww := w
			selected := a.paper.width == ww
			label := "细"
			if ww == 3 {
				label = "中"
			} else if ww == 6 {
				label = "粗"
			}
			paperToolBtn(label, selected, "", func() { a.paper.width = ww; a.paper.rev++; a.publishUI() })
		}

		ui.Spacer()
		if page.Kind == board.PageBoard {
			paperMiniBtn("+ 节点", "paper add node", func() {
				a.paper.newNodeOpen = !a.paper.newNodeOpen
				a.paper.rev++
				a.publishUI()
			})
		} else {
			paperMiniBtn("+ 评论", "paper add comment", func() {
				a.paper.commentOpen = !a.paper.commentOpen
				a.paper.commentBlockID = ""
				a.paper.rev++
				a.publishUI()
			})
		}
		paperMiniBtn("撤销", "paper undo", a.paperUndo)
		paperMiniBtn("重做", "paper redo", a.paperRedo)
		if len(page.Strokes) > 0 {
			paperMiniBtn("清墨", "paper clear strokes", func() { a.paperClearHumanStrokes(page) })
		}
	})

	if a.paper.newNodeOpen && page.Kind == board.PageBoard {
		a.paperNewNodeBar(page)
	}
	if a.paper.commentOpen {
		a.paperCommentBar(page)
	}
}

func (a *App) paperNewNodeBar(page *board.Page) {
	titleSig := a.bindString(&a.paper.newNodeTitle)
	bodySig := a.bindString(&a.paper.newNodeBody)
	ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(6), s.Align(s.Center), s.Background(s.Hex("#F6F4EE")), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(paperBorderColor)).Children(func() {
		ui.TextInput(titleSig).Placeholder("节点标题…").Style(s.Width(140), s.Height(26), s.FontSize(12), s.Padding(0, 8), s.Background(paperCardColor), s.BorderWidth(0.5), s.BorderColor(paperBorderColor), s.Radius(jui.RadiusSM))
		ui.TextInput(bodySig).Placeholder("说明（可选）").Style(s.Grow(1), s.MinWidth(0), s.Height(26), s.FontSize(12), s.Padding(0, 8), s.Background(paperCardColor), s.BorderWidth(0.5), s.BorderColor(paperBorderColor), s.Radius(jui.RadiusSM))
		paperMiniBtn("添加", "paper confirm node", func() {
			n := 0
			if page.Board != nil {
				n = len(page.Board.Nodes)
			}
			a.paperAddNode(page.ID, a.paper.newNodeTitle, a.paper.newNodeBody, a.paper.newNodeTone, float64(48+(n%3)*240), float64(64+(n/3)*130))
			a.paper.newNodeTitle = ""
			a.paper.newNodeBody = ""
			a.paper.newNodeOpen = false
			a.paper.rev++
			a.publishUI()
		})
	})
}

func (a *App) paperCommentBar(page *board.Page) {
	sig := a.bindString(&a.paper.commentDraft)
	ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(6), s.Align(s.Center), s.Background(s.Hex("#F6F4EE")), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(paperBorderColor)).Children(func() {
		ui.TextInput(sig).Placeholder("输入批注或评论…").Style(s.Grow(1), s.MinWidth(0), s.Height(26), s.FontSize(12), s.Padding(0, 8), s.Background(paperCardColor), s.BorderWidth(0.5), s.BorderColor(paperBorderColor), s.Radius(jui.RadiusSM))
		paperMiniBtn("提交", "paper confirm comment", func() {
			a.paperAddComment(page.ID, a.paper.commentBlockID, a.paper.commentDraft)
		})
	})
}

func (a *App) paperEmptyState() {
	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(12), s.Background(paperBgColor)).Children(func() {
		ui.Text("当前对话还没有纸面").Style(s.FontSize(14), s.FontWeight(600), s.TextColor(paperTextColor))
		ui.Text("文档页支持 Markdown 与 <ask> 决策卡；画板页支持节点连线与自由手绘。本地优先持久化，零 webview。").Style(s.FontSize(12), s.TextColor(paperMutedColor))
		ui.Row().Style(s.Gap(8)).Children(func() {
			paperActionBtn("新建文档页", paperBlueColor, func() { a.paperCreatePage(board.PageDoc) })
			paperActionBtn("新建画板页", paperRedColor, func() { a.paperCreatePage(board.PageBoard) })
		})
	})
}

func (a *App) paperBoardView() {
	tool := sel(a, func() paperTool { return a.paper.tool })
	canvas := ui.Box().Label("paper board canvas").Focusable().Style(
		s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Background(paperBgColor), s.Overflow(s.Clip),
		s.Cursor(s.CursorDefault),
		s.When(func() bool { return tool.Get() == paperToolPen || tool.Get() == paperToolHighlighter }, s.Cursor(s.CursorCrosshair)),
	)

	canvas.Draw(func(p *ui.Painter, r ui.Rect) {
		page := a.paper.activePage()
		p.Clip(r, 0, func() {
			p.Fill(r, paperBgColor, 0)
			// Dot grid background
			const step float32 = 24
			for y := r.Y + step; y < r.Y+r.H; y += step {
				for x := r.X + step; x < r.X+r.W; x += step {
					p.Fill(ui.Rect{X: x, Y: y, W: 1.5, H: 1.5}, paperDotColor, 0.75)
				}
			}
			if page == nil {
				return
			}

			// Edges
			if page.Board != nil {
				nodeByID := make(map[string]board.BoardNode, len(page.Board.Nodes))
				for _, n := range page.Board.Nodes {
					nodeByID[n.ID] = n
				}
				for _, e := range page.Board.Edges {
					from, ok1 := nodeByID[e.FromNodeID]
					to, ok2 := nodeByID[e.ToNodeID]
					if !ok1 || !ok2 {
						continue
					}
					_, _, col := paperToneColors(e.Tone)
					x1 := r.X + float32(from.X+from.W/2)
					y1 := r.Y + float32(from.Y+from.H/2)
					x2 := r.X + float32(to.X+to.W/2)
					y2 := r.Y + float32(to.Y+to.H/2)
					if e.Style == board.EdgeDashed {
						drawDashedLinePainter(p, x1, y1, x2, y2, 1.5, col)
					} else {
						p.Line(x1, y1, x2, y2, 1.5, col)
					}
					drawArrowPainter(p, x1, y1, x2, y2, 7, col)
					if e.Label != "" {
						l := p.ShapeText(e.Label, s.Of(s.FontSize(10)), 140)
						p.Text(l, (x1+x2)/2+4, (y1+y2)/2-14, paperMutedColor)
					}
				}

				// Nodes
				for _, n := range page.Board.Nodes {
					bg, border, accent := paperToneColors(n.Tone)
					nr := ui.Rect{X: r.X + float32(n.X), Y: r.Y + float32(n.Y), W: float32(n.W), H: float32(n.H)}
					if n.Kind == board.NodeText {
						tl := p.ShapeText(n.Title, s.Of(s.FontSize(13), s.FontWeight(500)), nr.W-8)
						p.Text(tl, nr.X+4, nr.Y+4, accent)
						continue
					}
					p.Fill(nr, bg, 10)
					if n.Kind == board.NodeCallout {
						p.StrokeDashed(nr, border, 10, 1.5)
					} else {
						bw := float32(1)
						if n.ID == a.paper.selectedNodeID {
							bw = 2
						}
						p.Border(nr, border, bw, 10)
					}
					cy := nr.Y + 10
					if n.Kicker != "" {
						kl := p.ShapeText(n.Kicker, s.Of(s.FontSize(9.5), s.FontWeight(600)), nr.W-20)
						p.Text(kl, nr.X+12, cy, accent)
						cy += 14
					}
					if n.Author == board.ActorAgent && n.Kind == board.NodeCallout {
						al := p.ShapeText("Agent 标注", s.Of(s.FontSize(9.5), s.FontWeight(600)), nr.W-20)
						p.Text(al, nr.X+12, cy, paperRedColor)
						cy += 14
					}
					tl := p.ShapeText(n.Title, s.Of(s.FontSize(13), s.FontWeight(600)), nr.W-24)
					p.Text(tl, nr.X+12, cy, paperTextColor)
					cy += 20
					if n.Body != "" {
						bl := p.ShapeText(n.Body, s.Of(s.FontSize(11)), nr.W-24)
						p.Text(bl, nr.X+12, cy, paperMutedColor)
					}
				}
			}

			// Persisted ink strokes (skip strokes being hidden by current eraser sweep).
			for _, st := range page.Strokes {
				if a.paper.erasedSet[st.ID] {
					continue
				}
				paintInkStroke(p, r.X, r.Y, st)
			}
			// Live stroke being drawn
			if a.paper.draftStroke != nil {
				paintInkStroke(p, r.X, r.Y, *a.paper.draftStroke)
			}
		})
	})

	canvas.OnPointer(func(ev ui.PointerEvent) {
		page := a.paper.activePage()
		if page == nil {
			return
		}
		px, py := float64(ev.X), float64(ev.Y)
		drawingMode := a.paper.tool == paperToolPen || a.paper.tool == paperToolHighlighter || (a.paper.tool == paperToolSelect && ev.Mods&ui.Alt != 0)
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			if a.paper.tool == paperToolEraser {
				a.paper.erasing = true
				a.paper.eraseLastX, a.paper.eraseLastY = px, py
				a.paper.erasedSet = map[string]bool{}
				a.paper.erasedBatch = nil
				if a.paper.eraseSweep(page, px, py, px, py, 10) {
					canvas.Repaint()
				}
				return
			}
			if drawingMode {
				tool := board.ToolPen
				if a.paper.tool == paperToolHighlighter {
					tool = board.ToolHighlighter
				}
				pressure := ev.Pressure
				if pressure <= 0 {
					pressure = 0.6
				}
				a.paper.draftStroke = &board.InkStroke{
					ID:        board.NewID(8),
					Author:    board.ActorHuman,
					Tool:      tool,
					Color:     a.paper.color,
					Width:     a.paper.width,
					CreatedMS: time.Now().UnixMilli(),
					Points:    [][3]float32{{ev.X, ev.Y, pressure}},
				}
				a.paper.altDrawing = true
				canvas.Repaint()
				return
			}
			if hit := paperHitNode(page, px, py); hit != nil {
				orig := *hit
				a.paper.selectedNodeID = hit.ID
				a.paper.dragNodeID = hit.ID
				a.paper.dragOffX = px - hit.X
				a.paper.dragOffY = py - hit.Y
				a.paper.dragOrigNode = &orig
				canvas.Repaint()
				return
			}
			if ev.Clicks == 2 {
				a.paper.newNodeOpen = true
				a.paper.rev++
				a.publishUI()
			} else {
				a.paper.selectedNodeID = ""
				canvas.Repaint()
			}

		case ui.PointerMove:
			if a.paper.erasing {
				lx, ly := a.paper.eraseLastX, a.paper.eraseLastY
				a.paper.eraseLastX, a.paper.eraseLastY = px, py
				if a.paper.eraseSweep(page, lx, ly, px, py, 10) {
					canvas.Repaint()
				}
				return
			}
			if a.paper.draftStroke != nil {
				pressure := ev.Pressure
				if pressure <= 0 {
					pressure = 0.6
				}
				pts := a.paper.draftStroke.Points
				if len(pts) < board.MaxPointsPerStroke {
					last := pts[len(pts)-1]
					if math.Hypot(float64(ev.X-last[0]), float64(ev.Y-last[1])) >= 1.0 {
						a.paper.draftStroke.Points = append(pts, [3]float32{ev.X, ev.Y, pressure})
						canvas.Repaint()
					}
				}
				return
			}
			if a.paper.dragNodeID != "" && page.Board != nil {
				for i := range page.Board.Nodes {
					if page.Board.Nodes[i].ID == a.paper.dragNodeID {
						page.Board.Nodes[i].X = max(8, px-a.paper.dragOffX)
						page.Board.Nodes[i].Y = max(8, py-a.paper.dragOffY)
						canvas.Repaint()
						break
					}
				}
			}

		case ui.PointerRelease, ui.PointerCancel:
			if a.paper.erasing {
				batch := a.paper.erasedBatch
				a.paper.erasing = false
				a.paper.erasedSet = nil
				a.paper.erasedBatch = nil
				if len(batch) > 0 {
					doOps := make([]board.BoardOp, 0, len(batch))
					undoOps := make([]board.BoardOp, 0, len(batch))
					for _, st := range batch {
						stCopy := st
						doOps = append(doOps, board.BoardOp{OpID: "er-" + board.NewID(6), Kind: board.OpInkDelete, PageID: page.ID, StrokeID: st.ID})
						undoOps = append(undoOps, board.BoardOp{OpID: "rst-" + board.NewID(6), Kind: board.OpInkAdd, PageID: page.ID, Stroke: &stCopy})
					}
					a.applyPaperOps(doOps, undoOps)
				}
				canvas.Repaint()
				return
			}
			if a.paper.draftStroke != nil {
				st := *a.paper.draftStroke
				a.paper.draftStroke = nil
				a.paper.altDrawing = false
				if len(st.Points) > 0 {
					st.Points = board.SimplifyStroke(st.Points, board.SimplifyTolerance)
					st.Bounds = board.ComputeBounds(st.Points)
					stCopy := st
					a.applyPaperOps(
						[]board.BoardOp{{OpID: "ink-" + board.NewID(6), Kind: board.OpInkAdd, PageID: page.ID, Stroke: &stCopy}},
						[]board.BoardOp{{OpID: "undo-" + board.NewID(6), Kind: board.OpInkDelete, PageID: page.ID, StrokeID: st.ID}},
					)
				}
				canvas.Repaint()
				return
			}
			if a.paper.dragNodeID != "" && page.Board != nil {
				orig := a.paper.dragOrigNode
				id := a.paper.dragNodeID
				a.paper.dragNodeID = ""
				a.paper.dragOrigNode = nil
				for i := range page.Board.Nodes {
					if page.Board.Nodes[i].ID == id {
						moved := page.Board.Nodes[i]
						if orig != nil && (moved.X != orig.X || moved.Y != orig.Y) {
							origCopy := *orig
							movedCopy := moved
							a.applyPaperOps(
								[]board.BoardOp{{OpID: "mv-" + board.NewID(6), Kind: board.OpBoardUpsertN, PageID: page.ID, Node: &movedCopy}},
								[]board.BoardOp{{OpID: "undo-" + board.NewID(6), Kind: board.OpBoardUpsertN, PageID: page.ID, Node: &origCopy}},
							)
						}
						break
					}
				}
				canvas.Repaint()
			}
		}
	})
}

func (a *App) paperDocView(page *board.Page) {
	ui.ScrollView().Label("paper doc scroll").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(16, 20), s.Gap(12), s.Background(paperBgColor)).Children(func() {
		if page.Doc == nil || len(page.Doc.Blocks) == 0 {
			ui.Text("空白文档页").Style(s.FontSize(13), s.TextColor(paperMutedColor))
		} else {
			for _, b := range page.Doc.Blocks {
				blk := b
				a.paperDocBlock(page, blk)
			}
		}

		if len(page.Comments) > 0 {
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(paperBorderColor), s.Margin(8, 0))
			ui.Text(fmt.Sprintf("评论（%d）", len(page.Comments))).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(paperMutedColor))
			for _, cm := range page.Comments {
				th := cm
				bg := paperCardColor
				if th.Status == board.CommentResolved {
					bg = s.Hex("#F4F2EC")
				}
				ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(4), s.Radius(jui.RadiusSM), s.Background(bg), s.BorderWidth(0.5), s.BorderColor(paperBorderColor)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						statusLabel := "进行中"
						if th.Status == board.CommentResolved {
							statusLabel = "已解决"
						}
						ui.Text(statusLabel).Style(s.FontSize(10), s.FontWeight(600), s.TextColor(paperAmberColor))
						ui.Spacer()
						if th.Status != board.CommentResolved {
							paperMiniBtn("解决", "resolve comment "+th.ID, func() {
								a.applyPaperOps([]board.BoardOp{{
									OpID: "res-" + board.NewID(6), Kind: board.OpCommentResolve, PageID: page.ID,
									CommentID: th.ID, CommentStatus: board.CommentResolved,
								}}, nil)
							})
						}
					})
					for _, m := range th.Messages {
						ui.Text(string(m.Author)+": "+m.Text).Style(s.FontSize(12), s.TextColor(paperTextColor))
					}
				})
			}
		}
	})
}

func (a *App) paperDocBlock(page *board.Page, b board.DocBlock) {
	switch b.Kind {
	case board.BlockHeading:
		size := float32(19)
		if b.Level == 2 {
			size = 15.5
		} else if b.Level == 3 {
			size = 13.5
		}
		ui.Text(b.Text).Style(s.FontSize(size), s.FontWeight(700), s.TextColor(paperTextColor), s.Width(s.Fill))
	case board.BlockParagraph:
		ui.Text(b.Text).Style(s.FontSize(13), s.TextColor(paperTextColor), s.Width(s.Fill))
	case board.BlockAlert:
		ui.Box().Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(jui.RadiusSM), s.Background(s.Hex("#FCF6EB")), s.BorderWidth(0.5), s.BorderColor(paperAmberColor.Alpha(0.45))).Children(func() {
			ui.Text(b.Text).Style(s.FontSize(12.5), s.TextColor(paperTextColor), s.Width(s.Fill))
		})
	case board.BlockCode, board.BlockMermaid:
		src := b.Code
		if src == "" {
			src = b.Source
		}
		label := b.Lang
		if b.Kind == board.BlockMermaid {
			label = "mermaid"
		}
		ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(4), s.Radius(jui.RadiusSM), s.Background(paperCodeBgColor), s.BorderWidth(0.5), s.BorderColor(paperBorderColor)).Children(func() {
			if label != "" {
				ui.Text(label).Style(s.FontSize(10), s.Font("monospace"), s.TextColor(paperMutedColor))
			}
			ui.Text(src).Style(s.FontSize(11.5), s.Font("monospace"), s.TextColor(paperTextColor), s.Width(s.Fill))
		})
	case board.BlockList:
		ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(0, 0, 0, 10)).Children(func() {
			for i, it := range b.Items {
				prefix := "• "
				if b.Ordered {
					prefix = fmt.Sprintf("%d. ", i+1)
				}
				ui.Text(prefix+it).Style(s.FontSize(12.5), s.TextColor(paperTextColor), s.Width(s.Fill))
			}
		})
	case board.BlockTable:
		ui.Column().Style(s.Width(s.Fill), s.Radius(jui.RadiusSM), s.BorderWidth(0.5), s.BorderColor(paperBorderColor), s.Background(paperCardColor)).Children(func() {
			if len(b.Headers) > 0 {
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Background(paperCodeBgColor)).Children(func() {
					for _, h := range b.Headers {
						ui.Text(h).Style(s.Grow(1), s.MinWidth(0), s.FontSize(11.5), s.FontWeight(600), s.TextColor(paperTextColor))
					}
				})
			}
			for _, row := range b.Rows {
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(paperBorderColor)).Children(func() {
					for _, cell := range row {
						ui.Text(cell).Style(s.Grow(1), s.MinWidth(0), s.FontSize(11.5), s.TextColor(paperMutedColor))
					}
				})
			}
		})
	case board.BlockAsk:
		ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Gap(8), s.Radius(10), s.Background(paperCardColor), s.BorderWidth(1), s.BorderColor(paperBlueColor.Alpha(0.5))).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				state := string(b.State)
				if state == "" {
					state = string(board.AskOpen)
				}
				ui.Text("决策 · "+strings.ToUpper(state)).Style(s.FontSize(10), s.FontWeight(700), s.TextColor(paperBlueColor))
				ui.Spacer()
				paperMiniBtn("评论", "comment ask "+b.ID, func() {
					a.paper.commentOpen = true
					a.paper.commentBlockID = b.ID
					a.paper.rev++
					a.publishUI()
				})
			})
			ui.Text(b.Prompt).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(paperTextColor), s.Width(s.Fill))
			for _, opt := range b.Options {
				o := opt
				picked := b.Answer != nil && b.Answer.Choice == o.Value
				ui.ButtonBase().KeepFocus().Label("ask option "+b.ID+" "+o.Value).Style(
					s.Width(s.Fill), s.Padding(7, 10), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Gap(6),
					s.When(picked, s.Background(s.Hex("#F1F8F4")), s.BorderWidth(1), s.BorderColor(paperGreenColor)),
					s.When(!picked, s.Background(paperBgColor), s.BorderWidth(0.5), s.BorderColor(paperBorderColor), s.Hover(s.Background(s.Hex("#F4F2EC")))),
				).Children(func() {
					mark := "○"
					col := paperMutedColor
					if picked {
						mark = "●"
						col = paperGreenColor
					}
					ui.Text(mark).Style(s.FontSize(12), s.TextColor(col))
					ui.Text(o.Label).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(paperTextColor), s.Grow(1), s.MinWidth(0))
				}).OnClick(func() {
					a.paperAnswerAsk(page.ID, b.ID, o.Value)
				})
			}
			if b.Note != "" {
				ui.Text("备注: "+b.Note).Style(s.FontSize(11), s.TextColor(paperMutedColor))
			}
		})
	}
}

func (a *App) settingsPaperIntegration() {
	c := ui.Current()
	t := c.Theme()
	ui.Column().Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(8)).Children(func() {
		ui.Text(i18n.T("Optional MCP / Skill integration (off by default — never auto-injected into chats).", "可选 MCP / Skill 接入（默认关闭，不会自动向任何会话注入提示词或工具）。")).
			Style(s.FontSize(12), s.TextColor(settingsTextSecondary(t)))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			paperActionBtn(i18n.T("Copy MCP JSON", "复制 MCP 配置"), paperBlueColor, func() {
				c.WriteClipboard(paperMCPSnippet())
			})
			paperActionBtn(i18n.T("Copy Skill path", "复制 Skill 路径"), paperMutedColor, func() {
				c.WriteClipboard(paperSkillPathHint())
			})
		})
	})
}

func paintInkStroke(p *ui.Painter, ox, oy float32, st board.InkStroke) {
	if len(st.Points) == 0 {
		return
	}
	col := s.Hex(st.Color)
	width := float32(st.Width)
	if st.Tool == board.ToolHighlighter {
		col = col.Alpha(0.35)
		width *= 2.4
	}
	if len(st.Points) == 1 {
		pt := st.Points[0]
		r := max(1.5, width*0.6)
		p.Fill(ui.Rect{X: ox + pt[0] - r, Y: oy + pt[1] - r, W: r * 2, H: r * 2}, col, r)
		return
	}
	pts := make([][2]float32, len(st.Points))
	for i, pt := range st.Points {
		pts[i] = [2]float32{ox + pt[0], oy + pt[1]}
	}
	p.StrokePolyline(pts, width, col)
}

func drawDashedLinePainter(p *ui.Painter, x1, y1, x2, y2, width float32, col s.Color) {
	dx, dy := x2-x1, y2-y1
	length := float32(math.Hypot(float64(dx), float64(dy)))
	if length < 1 {
		return
	}
	ux, uy := dx/length, dy/length
	const dash, gap float32 = 7, 5
	for pos := float32(0); pos < length; pos += dash + gap {
		end := min(pos+dash, length)
		p.Line(x1+ux*pos, y1+uy*pos, x1+ux*end, y1+uy*end, width, col)
	}
}

func drawArrowPainter(p *ui.Painter, x1, y1, x2, y2, size float32, col s.Color) {
	angle := math.Atan2(float64(y2-y1), float64(x2-x1))
	ax1 := x2 - size*float32(math.Cos(angle-0.45))
	ay1 := y2 - size*float32(math.Sin(angle-0.45))
	ax2 := x2 - size*float32(math.Cos(angle+0.45))
	ay2 := y2 - size*float32(math.Sin(angle+0.45))
	p.Line(x2, y2, ax1, ay1, 1.5, col)
	p.Line(x2, y2, ax2, ay2, 1.5, col)
}

func paperMiniBtn(text, label string, onClick func()) {
	ui.ButtonBase().KeepFocus().Label(label).Style(
		s.Height(22), s.Padding(0, 7), s.Radius(jui.RadiusSM), s.Align(s.Center), s.NoShrink(true),
		s.Background(s.Transparent), s.BorderWidth(0.5), s.BorderColor(paperBorderColor),
		s.Hover(s.Background(s.Hex("#EFECE4"))),
	).Children(func() {
		ui.Text(text).Style(s.FontSize(10.5), s.FontWeight(500), s.TextColor(paperTextColor), s.SingleLine(true))
	}).OnClick(onClick)
}

func paperToolBtn(text string, active bool, key string, onClick func()) {
	tip := text
	if key != "" {
		tip = text + " (" + key + ")"
	}
	ui.ButtonBase().KeepFocus().Label("paper tool "+text).Tooltip(tip).Style(
		s.Height(24), s.Padding(0, 7), s.Radius(jui.RadiusSM), s.Align(s.Center), s.NoShrink(true),
		s.When(active, s.Background(paperTextColor)),
		s.When(!active, s.Background(s.Transparent), s.Hover(s.Background(s.Hex("#EFECE4")))),
	).Children(func() {
		col := paperTextColor
		if active {
			col = paperCardColor
		}
		ui.Text(text).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(col), s.SingleLine(true))
	}).OnClick(onClick)
}

func paperActionBtn(text string, col s.Color, onClick func()) {
	ui.ButtonBase().KeepFocus().Label("paper action "+text).Style(
		s.Height(30), s.Padding(0, 12), s.Radius(jui.RadiusSM), s.Align(s.Center),
		s.Background(col), s.Hover(s.Opacity(0.9)),
	).Children(func() {
		ui.Text(text).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(paperCardColor))
	}).OnClick(onClick)
}
