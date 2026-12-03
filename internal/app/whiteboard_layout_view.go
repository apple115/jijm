package app

import "github.com/egoist/mygo/ui"

const (
	whiteboardTopBarHeight       float32 = 56
	whiteboardTopInset           float32 = 20
	whiteboardTopControlGap      float32 = 12
	whiteboardTopSideMin         float32 = 150
	whiteboardComposerMaxWidth   float32 = 580
	whiteboardComposerHeight     float32 = 38
	whiteboardComposerRadius     float32 = 19
	whiteboardBodyTopInset       float32 = 12
	whiteboardBodySideInset      float32 = 28
	whiteboardBodyBottomInset    float32 = 28
	whiteboardNarrowInset        float32 = 16
	whiteboardCardGap            float32 = 16
	whiteboardCardRadius         float32 = 16
	whiteboardCardHeaderHeight   float32 = 38
	whiteboardChatCardWidth      float32 = 672
	whiteboardReferenceChatWidth float32 = 540
	whiteboardGitChatWidth       float32 = 360
	whiteboardToolColumnWidth    float32 = 448
	whiteboardToolMinHeight      float32 = 220
)

type whiteboardContent struct {
	Leading     func(c *ui.Context)
	Composer    func(c *ui.Context)
	Sync        func(c *ui.Context)
	Chat        func(c *ui.Context, chatID string, fill bool, available float32)
	ChatTitle   func(chatID string) string
	ChatDetail  func(chatID string) string
	Tool        func(c *ui.Context, tool whiteboardTool)
	OnBack      func()
	OnCloseTool func(tool whiteboardTool)
	FullTool    func(tool whiteboardTool)
}

func whiteboardView(c *ui.Context, layout *whiteboardLayout, content whiteboardContent) {
	width, _ := c.Size()
	layout.resize(float32(width))
	t := c.Theme()
	root := ui.Column(c).Fill().Label("whiteboard")
	root.Draw(func(painter *ui.Painter, rect ui.Rect) {
		whiteboardDots(painter, rect, t)
	})
	root.Children(func() {
		whiteboardTopBar(c, content)
		whiteboardBody(c, layout, content)
	})
}

// whiteboardDots is the quiet neutral dot canvas behind the cards.
func whiteboardDots(painter *ui.Painter, rect ui.Rect, t *ui.Theme) {
	dot := t.Border.Mix(t.Background, 0.55)
	step := float32(20)
	for y := rect.Y + 10; y < rect.Y+rect.H; y += step {
		for x := rect.X + 10; x < rect.X+rect.W; x += step {
			painter.Fill(ui.Rect{X: x, Y: y, W: 1.5, H: 1.5}, dot, 0.75)
		}
	}
}

func whiteboardTopBar(c *ui.Context, content whiteboardContent) {
	bar := c.TitleBar()
	width, _ := c.Size()
	composerWidth := whiteboardComposerWidth(float32(width))
	leftLead := whiteboardTopLead(bar)
	ui.Row(c).Label("whiteboard top bar").FillWidth().Height(whiteboardTopBarHeight).Shrink(0).
		Padding(0, whiteboardTopInset).AlignItems(ui.Center).DragWindow().Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
			if leftLead > 0 {
				ui.Box(c).Width(leftLead).Shrink(0)
			}
			if content.Leading != nil {
				content.Leading(c)
			}
		})
		ui.Row(c).Width(composerWidth).Height(whiteboardComposerHeight).Shrink(0).
			Label("whiteboard composer slot").Children(func() {
			if content.Composer != nil {
				content.Composer(c)
			}
		})
		ui.Row(c).Grow(1).MinWidth(0).Justify(ui.End).AlignItems(ui.Center).
			Children(func() {
				if content.Sync != nil {
					content.Sync(c)
				}
			})
	})
}

// whiteboardTopLead keeps the live native controls clear of the project
// control: the leading row already pads by whiteboardTopInset, so the spacer
// adds whatever the traffic lights' live trailing edge leaves beyond it plus
// the 12 DIP gap. A headless tester has no native controls and no lead.
func whiteboardTopLead(bar ui.TitleBar) float32 {
	if bar == (ui.TitleBar{}) {
		return 0
	}
	return max(0, bar.Left+whiteboardTopControlGap-whiteboardTopInset)
}

func whiteboardComposerWidth(window float32) float32 {
	available := window - 2*(whiteboardTopSideMin+whiteboardTopInset)
	return max(240, min(whiteboardComposerMaxWidth, available))
}

func whiteboardBody(c *ui.Context, layout *whiteboardLayout, content whiteboardContent) {
	width, height := c.Size()
	bodyHeight := float32(height) - whiteboardTopBarHeight -
		whiteboardBodyTopInset - whiteboardBodyBottomInset
	bodyHeight = max(120, bodyHeight)
	if layout.narrow() {
		whiteboardNarrowBody(c, layout, content, bodyHeight)
		return
	}
	tools := layout.visibleTools()
	if len(tools) == 1 && tools[0].Kind == whiteboardToolGit {
		ui.Row(c).FillWidth().Grow(1).MinHeight(0).
			Padding(whiteboardBodyTopInset, whiteboardBodySideInset,
				whiteboardBodyBottomInset, whiteboardBodySideInset).
			Gap(whiteboardCardGap).AlignItems(ui.Stretch).Children(func() {
			whiteboardChatCard(c, layout, content, whiteboardGitChatWidth, true, bodyHeight)
			whiteboardToolCard(c, layout, tools[0], content, true, true, bodyHeight)
		})
		return
	}
	if len(tools) == 0 {
		ui.Row(c).FillWidth().Grow(1).MinHeight(0).Justify(ui.Center).AlignItems(ui.Stretch).
			Padding(whiteboardBodyTopInset, whiteboardBodySideInset,
				whiteboardBodyBottomInset, whiteboardBodySideInset).
			Children(func() {
				whiteboardChatCard(c, layout, content,
					min(whiteboardChatCardWidth, float32(width)-2*whiteboardBodySideInset),
					true, bodyHeight)
			})
		return
	}
	available := float32(width) - 2*whiteboardBodySideInset - whiteboardCardGap
	toolWidth := min(whiteboardToolColumnWidth, available)
	chatWidth := min(whiteboardReferenceChatWidth, available-toolWidth)
	if chatWidth < 420 && available > toolWidth {
		// Below the reference pair, share the remaining width instead of
		// squeezing the conversation.
		toolWidth = max(360, available*0.46)
		chatWidth = max(320, available-toolWidth)
	}
	stackMax := min(430, bodyHeight*0.62)
	if len(tools) > 1 {
		stackMax = min(320, bodyHeight*0.46)
	}
	ui.Row(c).FillWidth().Grow(1).MinHeight(0).
		Padding(whiteboardBodyTopInset, whiteboardBodySideInset,
			whiteboardBodyBottomInset, whiteboardBodySideInset).
		Gap(whiteboardCardGap).AlignItems(ui.Start).Justify(ui.Center).Children(func() {
		whiteboardChatCard(c, layout, content, chatWidth, true, bodyHeight)
		ui.Column(c).Label("whiteboard tool stack").Width(toolWidth).Shrink(0).
			Gap(whiteboardCardGap).Children(func() {
			for _, tool := range tools {
				whiteboardToolCard(c, layout, tool, content, true, false, stackMax)
			}
		})
	})
}

func whiteboardNarrowBody(c *ui.Context, layout *whiteboardLayout, content whiteboardContent, bodyHeight float32) {
	width, _ := c.Size()
	ui.Row(c).FillWidth().Grow(1).MinHeight(0).
		Padding(12, whiteboardNarrowInset, 20, whiteboardNarrowInset).
		Justify(ui.Center).AlignItems(ui.Stretch).Children(func() {
		if tool, ok := layout.visibleTool(); ok {
			whiteboardToolCard(c, layout, tool, content, false, true, bodyHeight)
			return
		}
		ui.Row(c).Grow(1).MinWidth(0).Justify(ui.Center).AlignItems(ui.Stretch).
			Children(func() {
				whiteboardChatCard(c, layout, content,
					min(whiteboardChatCardWidth, float32(width)-2*whiteboardNarrowInset),
					true, bodyHeight)
			})
	})
}

func whiteboardChatCard(c *ui.Context, layout *whiteboardLayout, content whiteboardContent,
	width float32, fill bool, maxHeight float32) {
	t := c.Theme()
	card := ui.Column(c).Label("whiteboard chat card").Width(width).Shrink(0).MinHeight(0).
		Clip().Radius(whiteboardCardRadius).Background(t.Surface).
		BorderWidth(0.5).BorderColor(t.Border).Shadow(0, 2, 12, 0, ui.RGBA(24, 24, 27, 0.05))
	if fill {
		card.FillHeight()
	} else {
		card.MaxHeight(max(120, maxHeight))
	}
	card.Children(func() {
		whiteboardChatHeader(c, layout, content)
		body := ui.Column(c).Label("whiteboard chat body").FillWidth().MinHeight(0)
		if fill {
			body.Grow(1)
		}
		body.Children(func() {
			if content.Chat != nil {
				content.Chat(c, layout.chatID(), fill, max(80, maxHeight-whiteboardCardHeaderHeight))
			}
		})
	})
}

func whiteboardChatHeader(c *ui.Context, layout *whiteboardLayout, content whiteboardContent) {
	t := c.Theme()
	visit := layout.inVisit()
	ui.Row(c).Label("whiteboard chat header").FillWidth().Height(whiteboardCardHeaderHeight).
		Shrink(0).Padding(0, 20).Gap(8).AlignItems(ui.Center).Children(func() {
		if visit {
			back := "返回"
			if len(layout.visibleTools()) > 0 {
				back = "返回"
			}
			whiteboardTextAction(c, "whiteboard back", back, "返回主群", content.OnBack)
		}
		title := "主群聊"
		if visit {
			title = "任务对话"
			if content.ChatTitle != nil {
				if label := content.ChatTitle(layout.chatID()); label != "" {
					title = label
				}
			}
		}
		ui.Text(c, title).FontSize(textSize(textInterface, 0.5)).FontWeight(600).
			TextColor(t.Text).SingleLine().Shrink(1).MinWidth(0)
		detail := ""
		if content.ChatDetail != nil {
			detail = content.ChatDetail(layout.chatID())
		}
		if detail != "" {
			ui.Text(c, detail).FontSize(textSize(textInterface, -1.5)).
				TextColor(t.TextMuted).SingleLine().MinWidth(0).Grow(1)
			return
		}
		ui.Spacer(c)
	})
}

func whiteboardToolCard(c *ui.Context, layout *whiteboardLayout, tool whiteboardTool,
	content whiteboardContent, grow, fillHeight bool, maxHeight float32) {
	t := c.Theme()
	card := ui.Column(c).Label("whiteboard tool card "+tool.key()).MinHeight(whiteboardToolMinHeight).
		MaxHeight(max(whiteboardToolMinHeight, maxHeight)).
		Clip().Radius(whiteboardCardRadius).Background(t.Surface).
		BorderWidth(0.5).BorderColor(t.Border).Shadow(0, 2, 12, 0, ui.RGBA(24, 24, 27, 0.05))
	if fillHeight {
		card.FillHeight()
	}
	if grow {
		card.Grow(1)
	} else {
		card.FillWidth()
	}
	card.Children(func() {
		whiteboardToolHeader(c, layout, tool, content)
		ui.Column(c).Label("whiteboard tool body " + tool.key()).FillWidth().Grow(1).MinHeight(0).
			Children(func() {
				if content.Tool != nil {
					content.Tool(c, tool)
				}
			})
	})
}

func whiteboardToolHeader(c *ui.Context, layout *whiteboardLayout, tool whiteboardTool,
	content whiteboardContent) {
	t := c.Theme()
	ui.Row(c).Label("whiteboard tool header "+tool.key()).FillWidth().
		Height(whiteboardCardHeaderHeight).Shrink(0).Padding(0, 14).Gap(8).
		AlignItems(ui.Center).Children(func() {
		ui.Row(c).Padding(1, 6).Radius(5).Background(t.SurfaceHover).Shrink(0).
			Children(func() {
				ui.Text(c, tool.commandLabel()).Font("monospace").FontSize(textSize(textCode, -0.5)).
					TextColor(t.Text).SingleLine().Tooltip(tool.headerTip())
			})
		ui.Text(c, tool.displayTarget()).Font("monospace").FontSize(textSize(textCode, -1.5)).
			TextColor(t.TextMuted).SingleLine().MinWidth(0).Grow(1).Tooltip(tool.headerTip())
		if layout.narrow() {
			whiteboardTextAction(c, "whiteboard back", "返回", "返回群聊", content.OnBack)
		}
		if content.FullTool != nil {
			whiteboardTextAction(c, "whiteboard full "+tool.key(), "完整页",
				"在完整工作台打开", func() { content.FullTool(tool) })
		}
		ui.ButtonBase(c).Key("whiteboard close "+tool.key()).Size(22, 22).Radius(5).Center().
			Label("whiteboard close " + tool.key()).Tooltip("关闭").Children(func() {
			ui.Icon(c, iconEsc).FontSize(10).TextColor(t.TextMuted)
		})
	})
}

func whiteboardTextAction(c *ui.Context, key, text, tip string, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Key(key).Label(key).Tooltip(tip).Padding(2, 4).Radius(5).Shrink(0)
	b.Children(func() {
		ui.Text(c, text).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() && fn != nil {
		fn()
	}
}
