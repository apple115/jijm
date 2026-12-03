package app

import (
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"jijm/internal/maingroup"
)

// whiteboardFeedHeight sizes a short feed to its content and caps a long one
// at the room the card has. The estimate only decides the card's height; the
// rows themselves are never invented.
func whiteboardFeedHeight(items []maingroup.Item, available float32) float32 {
	total := float32(10)
	for _, item := range items {
		lines := float32(utf8.RuneCountInString(strings.TrimSpace(item.Text)) / 46)
		if lines < 0 {
			lines = 0
		}
		switch item.Kind {
		case maingroup.ItemKindReply:
			total += 76 + lines*20
		case maingroup.ItemKindNotice:
			total += 30
		default:
			total += 50 + lines*20
		}
		total += 16
	}
	return max(120, min(available, total))
}

// whiteboardThreadRow is the project feed's quiet reading rhythm. A user
// turn is a soft fill bubble; a Bot reply is plain text under its avatar.
// Nested card borders are deliberately absent.
func (a *App) whiteboardThreadRow(c *ui.Context, item maingroup.Item) {
	switch item.Kind {
	case maingroup.ItemKindReply:
		a.whiteboardReplyRow(c, item)
	case maingroup.ItemKindNotice:
		a.whiteboardNoticeRow(c, item)
	default:
		a.whiteboardUserRow(c, item)
	}
}

func (a *App) whiteboardUserRow(c *ui.Context, item maingroup.Item) {
	t := c.Theme()
	row := ui.Row(c).FillWidth().Justify(ui.End).Label("group row " + item.ID)
	row.Children(func() {
		ui.Column(c).AlignItems(ui.End).MaxWidth(580).Gap(4).Children(func() {
			if item.Target.Valid() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconBot).FontSize(10).TextColor(t.TextMuted).Shrink(0)
					ui.Text(c, item.Target.Label()).FontSize(textSize(textInterface, -2)).
						TextColor(t.TextMuted).SingleLine().Tooltip("发送给 " + item.Target.Label())
				})
			}
			bubble := ui.Row(c).MinHeight(34).Radius(12).Gap(10).Padding(8, 12).
				AlignItems(ui.Center).Background(t.SurfaceHover).Label("group bubble " + item.ID)
			bubble.Children(func() {
				if item.Text != "" {
					ui.Text(c, item.Text).Font(a.fontFamily(fontBody)).
						FontSize(textSize(textBody, -0.5)).Selectable().TextColor(t.Text).
						Shrink(1).MinWidth(0)
				}
				ui.Spacer(c)
				if !item.Time.IsZero() {
					ui.Text(c, item.Time.Local().Format("15:04")).Font("monospace").
						FontSize(textSize(textCode, -1.5)).TextColor(inkTertiaryColor(t)).
						SingleLine().Shrink(0)
				}
			})
			a.whiteboardStateLine(c, item)
			a.whiteboardMemoryLine(c, item)
		})
	})
	row.ContextMenu(func(m *ui.Menu) { a.mainGroupMenuItems(m, item) })
}

func (a *App) whiteboardReplyRow(c *ui.Context, item maingroup.Item) {
	t := c.Theme()
	parent := a.mainGroupParent(item.ReplyTo)
	ui.Row(c).FillWidth().Justify(ui.Start).Label("group reply " + item.ID).Children(func() {
		ui.Column(c).MaxWidth(640).Gap(6).Children(func() {
			ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
				a.whiteboardAvatar(c, parent)
				name := "Bot"
				if parent.Target.Valid() {
					name = parent.Target.Label()
				}
				ui.Text(c, name).FontSize(textSize(textInterface, -1.5)).
					TextColor(t.TextMuted).SingleLine().Shrink(1).MinWidth(0)
				if !item.Time.IsZero() {
					ui.Text(c, item.Time.Local().Format("15:04")).Font("monospace").
						FontSize(textSize(textCode, -2)).TextColor(inkTertiaryColor(t)).SingleLine()
				}
				if item.State == maingroup.StateDone {
					ui.Text(c, "完成").FontSize(textSize(textInterface, -2)).
						TextColor(t.TextMuted).SingleLine()
				}
			})
			chat := a.chatByID(item.ChatID)
			a.chatMarkdownFor(c, item.Text, a.chatFileOriginFor(chat))
			a.whiteboardLinkRows(c, item)
		})
	})
}

func (a *App) whiteboardAvatar(c *ui.Context, parent maingroup.Item) {
	t := c.Theme()
	ui.Box(c).Size(24, 24).Radius(7).Shrink(0).Background(t.SurfaceHover).
		Center().Label("group reply avatar").Children(func() {
		src, custom := a.botAvatarSource(t, parent.Target.ProjectID, parent.Target.BotID)
		if src != nil {
			if custom {
				ui.Image(c, src).Width(22).Height(22).Fit(ui.Cover).Radius(6)
			} else {
				ui.Image(c, src).Width(18).Height(18).Fit(ui.Contain).Radius(4)
			}
			return
		}
		name := strings.TrimSpace(parent.Target.BotName)
		if name == "" {
			ui.Icon(c, iconBot).FontSize(11).TextColor(t.TextMuted)
			return
		}
		initial := string([]rune(name)[:1])
		ui.Text(c, initial).Font("monospace").FontSize(textSize(textCode, -1.5)).
			TextColor(t.TextMuted).SingleLine()
	})
}

func (a *App) whiteboardStateLine(c *ui.Context, item maingroup.Item) {
	label, color := mainGroupStateLabel(c, item)
	if label == "" {
		return
	}
	ui.Row(c).Gap(5).AlignItems(ui.Center).Justify(ui.End).
		Label("group state " + item.ID).Children(func() {
		switch item.State {
		case maingroup.StateError:
			ui.Icon(c, iconAlert).FontSize(10).TextColor(color).Shrink(0)
		case maingroup.StateRunning, maingroup.StateDelivering, maingroup.StateQueued,
			maingroup.StateWaitingMemory:
			a.spinner(c, "group:"+item.ID, color)
		}
		ui.Text(c, label).FontSize(textSize(textInterface, -1.5)).TextColor(color).SingleLine()
		if item.State == maingroup.StateError || item.State == maingroup.StateInterrupted {
			whiteboardTextAction(c, "group retry "+item.ID, "重试",
				"用原来的消息 ID 重试，不会复制消息", func() { a.retryMainGroup(item.ID) })
		}
	})
}

func (a *App) whiteboardMemoryLine(c *ui.Context, item maingroup.Item) {
	if item.MemoryState == "" {
		return
	}
	t := c.Theme()
	label := mainGroupMemoryLabel(item)
	color := t.TextMuted
	switch item.MemoryState {
	case maingroup.MemoryFailed:
		color = t.Danger
	case maingroup.MemoryPending, maingroup.MemoryWriting:
		color = t.Warning
	case maingroup.MemoryCommitted:
		color = t.TextMuted
	}
	ui.Row(c).Gap(5).AlignItems(ui.Center).Justify(ui.End).
		Label("group memory " + item.ID).Children(func() {
		switch item.MemoryState {
		case maingroup.MemoryPending, maingroup.MemoryWriting:
			a.spinner(c, "group-mem:"+item.ID, color)
		}
		ui.Text(c, label).FontSize(textSize(textInterface, -2)).TextColor(color).SingleLine()
		if item.MemoryState == maingroup.MemoryFailed {
			whiteboardTextAction(c, "group memory retry "+item.ID, "重试",
				"重试这次记忆写入", func() { a.retryMainGroup(item.ID) })
		}
	})
}

func (a *App) whiteboardLinkRows(c *ui.Context, item maingroup.Item) {
	if item.ChatID == "" && len(item.Associations) == 0 {
		return
	}
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
		if item.ChatID != "" {
			title := firstNonEmpty(item.ChatTitle, item.ChatID)
			a.whiteboardSourceLink(c, "group open chat "+item.ChatID, iconChat,
				"打开任务 · "+title, item.ChatID, func() {
					row := item.RowID
					if row != "" {
						row = docRowPrefix + row
					}
					a.openChatRef(chatRefTarget{Chat: item.ChatID, Item: row})
				})
		}
		for _, assoc := range item.Associations {
			if assoc.Kind == whiteboardProjectScopeKind {
				continue
			}
			assoc := assoc
			title := firstNonEmpty(assoc.Title, assoc.ChatID)
			a.whiteboardSourceLink(c, "group assoc "+assoc.ChatID, iconBot,
				"任务 · "+title, assoc.ChatID, func() {
					a.openChatRef(chatRefTarget{Chat: assoc.ChatID, Item: assoc.RowID})
				})
		}
	})
}

// whiteboardSourceLink shows the project switch a cross-project link will
// perform before it opens the task.
func (a *App) whiteboardSourceLink(c *ui.Context, key string, ic *ui.SVG, text, chatID string, fn func()) {
	t := c.Theme()
	tip := text
	if chat := a.chatByID(chatID); chat != nil {
		projectID := strings.TrimSpace(chat.meta.ProjectID)
		if projectID != "" && projectID != a.whiteboardProjectID() {
			name := projectID
			if project, ok := a.projectByID(projectID); ok && strings.TrimSpace(project.Name) != "" {
				name = project.Name
			}
			text += " · 切换到 " + name
			tip = "先切换到项目 " + name + "，再打开这个任务"
		}
	}
	b := ui.ButtonBase(c).Key(key).Padding(1, 2).Radius(5).Gap(4).Shrink(0).
		AlignItems(ui.Center).Label(key).Tooltip(tip)
	b.Children(func() {
		ui.Icon(c, ic).FontSize(10).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, text).FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).
			SingleLine().MaxWidth(340)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
}

func (a *App) whiteboardNoticeRow(c *ui.Context, item maingroup.Item) {
	t := c.Theme()
	color := t.TextMuted
	if item.State == maingroup.StateError {
		color = t.Danger
	}
	ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
		ui.Text(c, item.Text).FontSize(textSize(textInterface, -1.5)).TextColor(color).
			Selectable().MaxWidth(560)
	})
}
