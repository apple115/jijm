package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// The project bot's conversation reads as a chat with a person, not as a
// transcript: incoming words sit in a neutral bubble on the left, the
// person's own turns in an accent bubble on the right, and tool calls,
// worker events and run cards stay centered log rows between them. These
// sizes are the bot page's own; every other chat keeps the shared rhythm.
const (
	botAvatarSize        float32 = 24
	botBubbleRadius      float32 = 14
	botBubbleMaxFraction float32 = 0.68

	// A run of messages from one sender closes up; a new sender opens the
	// conversation again.
	botBubbleGroupGap  float32 = 4
	botBubbleSenderGap float32 = 18
	botSystemGap       float32 = 8
	botSystemMaxFrac   float32 = 0.70
	botComposerRadius  float32 = 18
	botComposerButton  float32 = 30
	// botComposerGap is the air between the field's controls: one step,
	// the same whether the stop control joins the row or not.
	botComposerGap float32 = 8
)

// botRowKind is who speaks on a conversation row. A row folded from tool
// calls, a parked worker event and every other machine card is a system
// row: subordinate log output, never a bubble.
type botRowKind uint8

const (
	botRowIncoming botRowKind = iota + 1
	botRowOutgoing
	botRowSystem
)

func (a *App) botRowKindOf(row chatRow) botRowKind {
	if len(row.tools) > 0 {
		return botRowSystem
	}
	switch row.item.Kind {
	case ChatAssistant:
		if isContextSummary(row.item.Text, a.itemStreaming(row.item)) {
			return botRowSystem
		}
		return botRowIncoming
	case ChatUser:
		if isContextSummary(row.item.Text, false) {
			return botRowSystem
		}
		if _, ok := chatParkedEventOf(row.item.Text); ok {
			return botRowSystem
		}
		return botRowOutgoing
	default:
		return botRowSystem
	}
}

// botRowGap is the space a row keeps below itself. Consecutive bubbles
// from one sender stay close, a new sender starts a group, and system rows
// close up among themselves.
func botRowGap(kind, prev botRowKind) float32 {
	switch {
	case kind == botRowSystem && prev == botRowSystem:
		return botSystemGap
	case kind == prev:
		return botBubbleGroupGap
	default:
		return botBubbleSenderGap
	}
}

// botRowTime is the row's one timestamp, taken from its tool batch when it
// is a folded group.
func botRowTime(row chatRow) time.Time {
	if len(row.tools) > 0 {
		return row.tools[0].Time
	}
	return row.item.Time
}

// botDayLabel names the first row's day the way a chat app does. A row
// with no recorded time draws no capsule, so the transcript never invents
// a day it cannot prove.
func botDayLabel(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	at, now = at.Local(), now.Local()
	ay, am, ad := at.Date()
	ny, nm, nd := now.Date()
	switch {
	case ay == ny && am == nm && ad == nd:
		return "今天"
	case ay == ny:
		yesterday := now.AddDate(0, 0, -1)
		if yy, ym, yd := yesterday.Date(); ay == yy && am == ym && ad == yd {
			return "昨天"
		}
		return at.Format("1月2日")
	default:
		return at.Format("2006年1月2日")
	}
}

func (a *App) botBubbleMaxWidth(c *ui.Context) float32 {
	return a.chatColumnWidth(c) * botBubbleMaxFraction
}

func (a *App) botSystemMaxWidth(c *ui.Context) float32 {
	return a.chatColumnWidth(c) * botSystemMaxFrac
}

// botTranscriptRow is one row of the bot page's list. The day capsule hangs
// above the first row; the row's top padding is the sender gap, so the list
// itself keeps no gap of its own.
func (a *App) botTranscriptRow(c *ui.Context, rows []chatRow, i int) {
	row := rows[i]
	kind := a.botRowKindOf(row)
	gap := float32(0)
	if i > 0 {
		gap = botRowGap(kind, a.botRowKindOf(rows[i-1]))
	}
	col := ui.Column(c).FillWidth().Padding(gap, 0, 0, 0)
	col.Children(func() {
		if i == 0 {
			if label := botDayLabel(botRowTime(row), time.Now()); label != "" {
				a.botDayCapsule(c, label)
			}
		}
		switch kind {
		case botRowIncoming:
			a.botIncomingRow(c, row.item, i == 0 || a.botRowKindOf(rows[i-1]) != botRowIncoming)
		case botRowOutgoing:
			a.botOutgoingRow(c, row.item)
		default:
			a.botSystemRow(c, rows, i)
		}
	})
}

// botDayCapsule is the transcript's centered day pill: the one thing above
// the first message that is neither a bubble nor log output.
func (a *App) botDayCapsule(c *ui.Context, label string) {
	t := c.Theme()
	ui.Row(c).FillWidth().Justify(ui.Center).Padding(0, 0, botBubbleSenderGap, 0).Children(func() {
		ui.Row(c).Label("bot day capsule").Padding(3, 10).Radius(10).
			Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Children(func() {
			ui.Text(c, label).FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).SingleLine()
		})
	})
}

func (a *App) botIncomingRow(c *ui.Context, item ChatItem, first bool) {
	ui.Row(c).FillWidth().AlignItems(ui.Start).Children(func() {
		a.botIncomingBubble(c, item)
	})
}

func (a *App) botIncomingBubble(c *ui.Context, item ChatItem) {
	t := c.Theme()
	origin := a.messageFileOrigin(item)
	body := func() {
		if strings.TrimSpace(item.Text) != "" {
			a.chatMarkdownForChatItem(c, item, origin)
		}
		a.assistantImages(c, item, origin, 0)
	}
	bg := ui.Hex("#F9F9F8")
	if t.Dark {
		bg = t.Surface
	}
	ui.Row(c).FillWidth().AlignItems(ui.Start).Children(func() {
		ui.Column(c).MaxWidth(a.botBubbleMaxWidth(c)).Shrink(1).Children(func() {
			ui.Column(c).Label("bot bubble incoming "+item.ID).
				Padding(8, 11).Radius(10).Background(bg).
				BorderWidth(0.5).BorderColor(t.Border.Mix(t.Background, 0.5)).
				Gap(6).Children(body)
			botBubbleTime(c, item, t.TextMuted)
		})
	})
}

func (a *App) botOutgoingRow(c *ui.Context, item ChatItem) {
	t := c.Theme()
	ui.Row(c).FillWidth().Justify(ui.End).Gap(8).AlignItems(ui.Start).Children(func() {
		ui.Column(c).AlignItems(ui.End).MaxWidth(a.botBubbleMaxWidth(c)).Children(func() {
			bubble := ui.Column(c).Label("bot bubble outgoing "+item.ID).
				Padding(8, 11).Radius(10).Background(t.Accent).Gap(6)
			bubble.Children(func() {
				if item.Text != "" {
					ui.Text(c, item.Text).Font(a.fontFamily(fontBody)).FontSize(textSize(textBody, 0)).
						FontWeight(400).Selectable().TextColor(t.AccentText)
				}
				if len(item.Images) > 0 {
					ui.ScrollHorizontal(c).Gap(6).Children(func() {
						for i := range item.Images {
							a.userMessageImage(c, item, i).Tooltip(item.Images[i].Name)
						}
					})
				}
			})
			if !item.Time.IsZero() {
				ui.Text(c, item.Time.Local().Format("15:04")).Label("bot time " + item.ID).
					FontSize(textSize(textInterface, -2)).TextColor(jui.InkTertiaryColor(t)).
					SingleLine().Shrink(0).Tooltip(chatAgeTip(item.Time))
			}
			a.userMessageStateRows(c, item, ui.End)
		})
	})
}

// botBubbleTime is the timestamp inside the bubble's bottom corner. A row
// without a recorded time draws nothing, as the transcript always has.
func botBubbleTime(c *ui.Context, item ChatItem, color ui.Color) {
	if item.Time.IsZero() {
		return
	}
	ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
		ui.Text(c, item.Time.Local().Format("15:04")).FontSize(textSize(textInterface, -2)).
			TextColor(color).SingleLine().Shrink(0).Tooltip(chatAgeTip(item.Time)).
			Label("bot time " + item.ID)
	})
}

// botSystemRow centers one machine row. Tool calls and worker events are
// quiet capsules; a permission card, a run card or a failure keeps its own
// card and only shares the centered, narrower column.
func (a *App) botSystemRow(c *ui.Context, rows []chatRow, i int) {
	row := rows[i]
	if len(row.tools) > 0 {
		a.botToolGroup(c, row)
		return
	}
	item := row.item
	switch item.Kind {
	case ChatAssistant:
		a.botSystemCapsule(c, "bot system row "+item.ID, func() { a.contextSummaryRow(c, item) })
	case ChatTool:
		a.botToolCall(c, item)
	case ChatRun:
		if r, ok := a.runByID(item.RunID); ok {
			a.botSystemCard(c, "bot system row "+item.ID, func() { a.runCardBody(c, r) })
		}
	case ChatPermission:
		a.botSystemCard(c, "bot system row "+item.ID, func() { a.permissionMessage(c, item) })
	case ChatNotice:
		a.botSystemCapsule(c, "bot system row "+item.ID, func() { a.noticeMessage(c, item) })
	case ChatUser:
		if isContextSummary(item.Text, false) {
			a.botSystemCapsule(c, "bot system row "+item.ID, func() { a.contextSummaryRow(c, item) })
			return
		}
		if ev, ok := chatParkedEventOf(item.Text); ok {
			a.botSystemCapsule(c, "bot system row "+item.ID, func() {
				a.parkedEventRowBody(c, item, ev, textSize(textInterface, -1))
			})
		}
	}
}

func (a *App) botToolGroup(c *ui.Context, row chatRow) {
	tools := row.tools
	key := tools[0].ID
	if _, failed, _ := chatToolGroupCounts(tools); failed > 0 {
		a.botSystemCard(c, "bot system row "+key, func() {
			a.toolFailureRow(c, key, tools, "tool group failure "+key)
		})
		return
	}
	a.botSystemCapsule(c, "bot system row "+key, func() {
		a.toolGroupBody(c, row, textSize(textInterface, -1))
	})
}

func (a *App) botToolCall(c *ui.Context, item ChatItem) {
	if item.ToolDone && !item.ToolOK {
		a.botSystemCard(c, "bot system row "+item.ID, func() {
			a.toolFailureRow(c, item.ID, []ChatItem{item}, "tool failure "+item.ID)
		})
		return
	}
	a.botSystemCapsule(c, "bot system row "+item.ID, func() {
		a.toolFoldRow(c, item, textSize(textInterface, -1))
	})
}

func (a *App) botSystemCapsule(c *ui.Context, label string, fn func()) {
	t := c.Theme()
	ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
		ui.Column(c).Label(label).MaxWidth(a.botSystemMaxWidth(c)).Padding(3, 10).Radius(10).
			Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Children(fn)
	})
}

func (a *App) botSystemCard(c *ui.Context, label string, fn func()) {
	ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
		ui.Column(c).Label(label).MaxWidth(a.botSystemMaxWidth(c)).Children(fn)
	})
}

// botHeaderAvatar lives in bot_avatar_ui.go: the header's 26 DIP circular
// bot mark, which is also the one place the picture changes.

// botComposer is the bot page's own composer: one rounded field with an
// attach control, the input and a circular send button, and one quiet
// capability line under it. The action neither wraps nor swaps the
// conversation for a second toolbar.
func (a *App) botComposer(c *ui.Context) {
	t := c.Theme()
	chat := a.active()
	box := ui.Column(c).Label("composer").Width(a.chatColumnWidth(c)).
		Margin(a.chatColumnMargin(c, jui.ComposerBottomInset)...).Shrink(0)
	box.Children(func() {
		a.draftImageView(c)
		// The field and its round controls share one middle line: the input
		// centres its own single line, so a control that sat on the bottom
		// edge would hang below the text it belongs to.
		container := ui.Row(c).Label("bot composer container").FillWidth().Padding(6).
			Radius(botComposerRadius).Background(t.Surface).
			BorderWidth(0.5).BorderColor(t.Border).Gap(botComposerGap).AlignItems(ui.Center)
		container.Children(func() {
			attach := ui.ButtonBase(c).Size(botComposerButton, botComposerButton).
				Radius(botComposerButton / 2).Center().Label("bot composer attach").
				Tooltip("添加图片")
			attach.Children(func() {
				ui.Icon(c, jui.IconPaperclip).FontSize(15).TextColor(t.TextMuted)
			})
			if attach.Hovered() {
				attach.Background(t.SurfaceHover)
			}
			if attach.Clicked() {
				a.pickImages()
			}
			a.composerInput(c, chat, box, 36)
			if a.orchWorking || a.remoteChatWorking(chat) {
				ready, tip := a.composerStopReady(chat)
				workbenchStopButton(c, tip, !ready, a.stopOrchestrator)
			}
			a.botComposerSendButton(c, chat)
		})
	})
}

// botComposerSendButton is the one filled action. An empty draft leaves a
// quiet circle where the arrow would otherwise be; readiness still decides
// whether the turn can leave.
func (a *App) botComposerSendButton(c *ui.Context, chat *chatState) {
	t := c.Theme()
	empty := strings.TrimSpace(a.draft) == "" && len(a.draftImages) == 0
	ready, note := a.composerSendReady(chat)
	enabled := ready && !empty
	tip := "发送"
	if note != "" {
		tip = "发送（" + note + "）"
	}
	b := ui.ButtonBase(c).Size(botComposerButton, botComposerButton).
		Radius(botComposerButton / 2).Center().Label("bot composer send").Tooltip(tip).
		Disabled(!enabled)
	b.Children(func() {
		color := t.TextMuted
		if enabled {
			color = t.AccentText
		}
		if !enabled {
			color = t.Background
		}
		ui.Icon(c, jui.IconSend).FontSize(12).TextColor(color)
	})
	if !enabled {
		b.Background(t.Text)
	} else {
		b.Background(t.Accent)
		if b.Hovered() {
			b.Background(t.AccentHover)
		}
	}
	if enabled && b.Clicked() {
		a.send(a.draft)
	}
}

// botLaunchRow is the bot page's one row of launch actions above the
// composer: the project's terminal presets, a plain terminal when it has
// none, and the worker form. It sits on the conversation column's edge, so
// it reads as part of the composer block.
func (a *App) botLaunchRow(c *ui.Context, chat *chatState) {
	if chat == nil {
		return
	}
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	project, ok := a.projectByID(projectID)
	if !ok {
		return
	}
	t := c.Theme()
	ui.Row(c).Label("bot launch row").Width(a.chatColumnWidth(c)).
		Margin(a.chatColumnMargin(c, 6)...).Shrink(0).Gap(6).AlignItems(ui.Center).
		Children(func() {
			ui.Text(c, "Launch").FontSize(textSize(textInterface, -1)).
				TextColor(inkTertiaryColor(t)).Shrink(0)
			presets := a.terminalPresets()
			if len(presets) > 4 {
				presets = presets[:4]
			}
			for i := range presets {
				preset := presets[i]
				a.botLaunchChip(c, "bot launch preset "+preset.Name, preset.Name, jui.IconTerminal,
					preset.ResolveCommand(project.HostID), func() {
						a.newProjectTerminal(project, &preset)
					})
			}
			if len(presets) == 0 {
				a.botLaunchChip(c, "bot launch terminal", "New terminal", iconTerminal,
					"Open a terminal in the project", func() {
						a.newProjectTerminal(project, nil)
					})
			}
			a.botLaunchChip(c, "bot launch worker", "New worker", iconPlus,
				"Start a new worker", a.openNewWorker)
		})
}

// botLaunchChip is one launch action: a quiet pill with an icon and a word.
func (a *App) botLaunchChip(c *ui.Context, label, text string, glyph *ui.SVG, tip string, onClick func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Height(24).Radius(999).Padding(0, 9).Gap(5).
		Label(label).Tooltip(tip).AlignItems(ui.Center).
		BorderWidth(0.5).BorderColor(t.Border).Background(jui.RaisedSurface(t)).
		Children(func() {
			ui.Icon(c, glyph).FontSize(11).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, text).FontSize(textSize(textInterface, -1.5)).TextColor(t.Text).SingleLine()
		})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		onClick()
	}
}
