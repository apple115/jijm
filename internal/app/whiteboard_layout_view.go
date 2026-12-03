package app

import "github.com/egoist/mygo/ui"

const (
	whiteboardTopBarHeight     float32 = bandHeight
	whiteboardTopInset         float32 = 12
	whiteboardTopSideWidth     float32 = 96
	whiteboardComposerHeight   float32 = 30
	whiteboardBodyInset        float32 = 16
	whiteboardNarrowInset      float32 = 12
	whiteboardCardGap          float32 = 16
	whiteboardCardRadius       float32 = 16
	whiteboardCardHeaderHeight float32 = 38
	whiteboardToolColumnWidth  float32 = 400
	whiteboardGitChatWidth     float32 = 360
	whiteboardChatCardWidth    float32 = 672
)

type whiteboardContent struct {
	Composer    func(c *ui.Context)
	Sync        func(c *ui.Context)
	Chat        func(c *ui.Context, chatID string)
	Tool        func(c *ui.Context, tool whiteboardTool)
	OnBack      func()
	OnCloseTool func(tool whiteboardTool)
}

func whiteboardView(c *ui.Context, layout *whiteboardLayout, content whiteboardContent) {
	width, _ := c.Size()
	layout.resize(float32(width))
	t := c.Theme()
	ui.Column(c).Fill().Background(whiteboardCanvas(t)).Label("whiteboard").Children(func() {
		whiteboardTopBar(c, content)
		whiteboardBody(c, layout, content)
	})
}

func whiteboardCanvas(t *ui.Theme) ui.Color {
	if t.Dark {
		return t.Background
	}
	return inspectorSurface(t)
}

func whiteboardTopBar(c *ui.Context, content whiteboardContent) {
	ui.Row(c).Label("whiteboard top bar").FillWidth().Height(whiteboardTopBarHeight).Shrink(0).
		Padding(0, whiteboardTopInset).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Width(whiteboardTopSideWidth).Shrink(0)
		ui.Row(c).Grow(1).Justify(ui.Center).Children(func() {
			width, _ := c.Size()
			ui.Row(c).Width(whiteboardComposerWidth(float32(width))).Height(whiteboardComposerHeight).
				Shrink(0).Label("whiteboard composer slot").Children(func() {
				if content.Composer != nil {
					content.Composer(c)
				}
			})
		})
		ui.Row(c).Width(whiteboardTopSideWidth).Shrink(0).Justify(ui.End).AlignItems(ui.Center).
			Children(func() {
				if content.Sync != nil {
					content.Sync(c)
				}
			})
	})
}

func whiteboardComposerWidth(window float32) float32 {
	available := window - 2*(whiteboardTopSideWidth+whiteboardTopInset)
	return max(0, min(whiteboardChatCardWidth, available))
}

func whiteboardBody(c *ui.Context, layout *whiteboardLayout, content whiteboardContent) {
	if layout.narrow() {
		whiteboardNarrowBody(c, layout, content)
		return
	}
	tools := layout.visibleTools()
	if len(tools) == 1 && tools[0].Kind == whiteboardToolGit {
		ui.Row(c).FillWidth().Grow(1).MinHeight(0).Padding(whiteboardBodyInset).
			Gap(whiteboardCardGap).Children(func() {
			whiteboardChatCard(c, layout, content, whiteboardGitChatWidth)
			whiteboardToolCard(c, layout, tools[0], content, true, true)
		})
		return
	}
	chatWidth := whiteboardChatCardWidth
	if len(tools) > 0 {
		width, _ := c.Size()
		available := float32(width) - 2*whiteboardBodyInset - whiteboardCardGap - whiteboardToolColumnWidth
		chatWidth = max(0, min(whiteboardChatCardWidth, available))
	}
	ui.Row(c).FillWidth().Grow(1).MinHeight(0).Padding(whiteboardBodyInset).
		Gap(whiteboardCardGap).Justify(ui.Center).Children(func() {
		whiteboardChatCard(c, layout, content, chatWidth)
		if len(tools) == 0 {
			return
		}
		ui.Column(c).Label("whiteboard tool stack").Width(whiteboardToolColumnWidth).Shrink(0).
			FillHeight().Gap(whiteboardCardGap).Children(func() {
			for _, tool := range tools {
				whiteboardToolCard(c, layout, tool, content, true, false)
			}
		})
	})
}

func whiteboardNarrowBody(c *ui.Context, layout *whiteboardLayout, content whiteboardContent) {
	ui.Row(c).FillWidth().Grow(1).MinHeight(0).Padding(whiteboardNarrowInset).
		Justify(ui.Center).Children(func() {
		if tool, ok := layout.visibleTool(); ok {
			whiteboardToolCard(c, layout, tool, content, false, true)
			return
		}
		width, _ := c.Size()
		whiteboardChatCard(c, layout, content,
			max(0, min(whiteboardChatCardWidth, float32(width)-2*whiteboardNarrowInset)))
	})
}

func whiteboardChatCard(c *ui.Context, layout *whiteboardLayout, content whiteboardContent, width float32) {
	t := c.Theme()
	ui.Column(c).Label("whiteboard chat card").Width(width).Shrink(0).FillHeight().MinHeight(0).
		Clip().Radius(whiteboardCardRadius).Background(raisedSurface(t)).
		BorderWidth(0.5).BorderColor(t.Border).Children(func() {
		whiteboardChatHeader(c, layout, content)
		ui.Column(c).Label("whiteboard chat body").FillWidth().Grow(1).MinHeight(0).Children(func() {
			if content.Chat != nil {
				content.Chat(c, layout.chatID())
			}
		})
	})
}

func whiteboardChatHeader(c *ui.Context, layout *whiteboardLayout, content whiteboardContent) {
	t := c.Theme()
	visit := layout.inVisit()
	ui.Row(c).Label("whiteboard chat header").FillWidth().Height(whiteboardCardHeaderHeight).
		Shrink(0).Padding(0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
		if visit {
			whiteboardBackButton(c, "返回主群", content.OnBack)
		}
		ui.Icon(c, iconChat).FontSize(13).TextColor(t.TextMuted).Shrink(0)
		title := "主群"
		if visit {
			title = "任务对话"
		}
		ui.Text(c, title).FontSize(textSize(textInterface, 0.5)).FontWeight(600).
			TextColor(t.Text).SingleLine().Shrink(0)
		if visit {
			ui.Text(c, "· "+layout.chatID()).Font("monospace").
				FontSize(textSize(textCode, -1.5)).TextColor(t.TextMuted).SingleLine().
				MinWidth(0).Grow(1).Tooltip(layout.chatID())
			return
		}
		ui.Spacer(c)
	})
}

func whiteboardToolCard(c *ui.Context, layout *whiteboardLayout, tool whiteboardTool,
	content whiteboardContent, grow, fillHeight bool) {
	t := c.Theme()
	card := ui.Column(c).Label("whiteboard tool card " + tool.key()).MinHeight(0).
		Clip().Radius(whiteboardCardRadius).Background(raisedSurface(t)).
		BorderWidth(0.5).BorderColor(t.Border)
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
		ui.Icon(c, whiteboardToolIcon(tool.Kind)).FontSize(13).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, tool.commandLabel()).Font("monospace").FontSize(textSize(textCode, 0.5)).
			FontWeight(600).TextColor(t.Text).SingleLine().Shrink(0).Tooltip(tool.headerTip())
		ui.Text(c, "· "+tool.displayTarget()).Font("monospace").FontSize(textSize(textCode, -1.5)).
			TextColor(t.TextMuted).SingleLine().MinWidth(0).Grow(1).Tooltip(tool.headerTip())
		if layout.narrow() {
			whiteboardBackButton(c, "返回群聊", content.OnBack)
		}
		iconButton(c, iconEsc, "whiteboard close "+tool.key(), "关闭", false, func() {
			if content.OnCloseTool != nil {
				content.OnCloseTool(tool)
			}
		})
	})
}

func whiteboardBackButton(c *ui.Context, text string, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Label("whiteboard back").Tooltip(text).Padding(4, 8).Radius(6).Gap(5)
	hovered := b.Hovered()
	if hovered {
		b.Background(t.SurfaceHover)
	}
	color := t.TextMuted
	if hovered {
		color = t.Text
	}
	b.Children(func() {
		ui.Icon(c, iconArrowLeft).FontSize(11).TextColor(color).Shrink(0)
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(color).SingleLine()
	})
	if b.Clicked() && fn != nil {
		fn()
	}
}

func whiteboardToolIcon(kind whiteboardToolKind) *ui.SVG {
	switch kind {
	case whiteboardToolGit:
		return iconGit
	case whiteboardToolTerminal:
		return iconTerminal
	default:
		return iconFolder
	}
}
