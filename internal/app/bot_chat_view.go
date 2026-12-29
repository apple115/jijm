package app

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

const (
	botAvatarSize        float32 = 24
	botBubbleRadius      float32 = 14
	botBubbleMaxFraction float32 = 0.68

	botBubbleGroupGap  float32 = 4
	botBubbleSenderGap float32 = 18
	botSystemGap       float32 = 8
	botSystemMaxFrac   float32 = 0.70
	botComposerRadius  float32 = 18
	botComposerButton  float32 = 30

	botComposerGap float32 = 8
)

type botRowKind uint8

const (
	botRowIncoming botRowKind = iota + 1
	botRowOutgoing
	botRowSystem
)

func (a *App) botRowKindOf(row chatRow) botRowKind {
	if len(row.process) > 0 {
		return botRowSystem
	}
	switch row.item.Kind {
	case ChatAssistant:
		if isContextSummary(row.item.Text, false) {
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

func botRowTime(row chatRow) time.Time {
	if len(row.process) > 0 {
		return row.process[0].Time
	}
	return row.item.Time
}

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

func (a *App) botBubbleMaxWidth() float32 {
	return a.chatColumnWidth() * botBubbleMaxFraction
}

func (a *App) botSystemMaxWidth() float32 {
	return a.chatColumnWidth() * botSystemMaxFrac
}

func (a *App) botTranscriptRow(rows []chatRow, i int) {
	row := rows[i]
	kind := a.botRowKindOf(row)
	gap := float32(0)
	if i > 0 {
		gap = botRowGap(kind, a.botRowKindOf(rows[i-1]))
	}
	col := ui.Column().Style(s.Width(s.Fill), s.Padding(gap, 0, 0, 0))
	col.Children(func() {
		if i == 0 {
			if label := botDayLabel(botRowTime(row), time.Now()); label != "" {
				a.botDayCapsule(label)
			}
		}
		switch kind {
		case botRowIncoming:
			a.botIncomingRow(row.item, i == 0 || a.botRowKindOf(rows[i-1]) != botRowIncoming)
		case botRowOutgoing:
			a.botOutgoingRow(row.item)
		default:
			a.botSystemRow(rows, i)
		}
	})
}

func (a *App) botDayCapsule(label string) {
	ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(0, 0, botBubbleSenderGap, 0)).Children(func() {
		ui.Row().Label("bot day capsule").Style(s.Padding(jui.Space4, jui.Space12), s.Radius(jui.RadiusMD), s.Background(s.Palette.
			Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.
			Border)).Children(func() {
			ui.Text(label).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
	})
}

func (a *App) botIncomingRow(item ChatItem, first bool) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Start)).Children(func() {
		a.botIncomingBubble(item)
	})
}

func (a *App) botIncomingBubble(item ChatItem) {
	c := ui.Current()
	t := c.Theme()
	origin := a.messageFileOrigin(item)
	body := func() {
		if strings.TrimSpace(item.Text) != "" {
			a.chatMarkdownForChatItem(item, origin)
		}
		a.assistantImages(item, origin, 0)
	}
	bg := s.Hex("#FAFAF8")
	if t.Dark {
		bg = s.Palette.Surface
	}
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Start)).Children(func() {
		ui.Column().Style(s.MaxWidth(func() float32 { return a.botBubbleMaxWidth() }), s.Shrink(1)).Children(func() {
			ui.Column().Label("bot bubble incoming "+item.ID).
				Style(s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusMD), s.Background(bg), s.BorderWidth(0.5), s.BorderColor(t.Border.Mix(t.Background, 0.5)), s.Gap(jui.Space8)).Children(body)
			botBubbleTime(item, s.Palette.TextMuted)
		})
	})
}

func (a *App) botOutgoingRow(item ChatItem) {
	ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(jui.Space8), s.Align(s.Start)).Children(func() {
		ui.Column().Style(s.Align(s.End), s.Shrink(1), s.MinWidth(0), s.MaxWidth(func() float32 { return a.botBubbleMaxWidth() })).Children(func() {
			ui.Column().Group().Style(s.Align(s.End), s.Gap(jui.Space4)).Children(func() {
				foldID, open := a.userMessageFold(item)
				var cut ui.Reader[bool]
				bubble := ui.Column().Label("bot bubble outgoing "+item.ID).
					Style(s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusMD), s.Background(s.Palette.Accent), s.Gap(jui.Space8))
				bubble.Children(func() {
					if item.Text != "" {
						cut = a.userMessagePartialText(item, s.Palette.AccentText, open)
					}
					if len(item.Images) > 0 {
						ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Gap(jui.Space8)).Children(func() {
							for i := range item.Images {
								a.userMessageImage(item, i).Tooltip(item.Images[i].Name)
							}
						})
					}
					a.userMessageAttachments(item, 1)
				})
				timeText, timeLabel := "", ""
				if !item.Time.IsZero() {
					timeText = item.Time.Local().Format("15:04")
					timeLabel = "bot time " + item.ID
				}
				a.userMessageMetaRow(item, foldID, open, cut, timeText, timeLabel)
			})
			a.userMessageStateRows(item, s.End)
		})
	})
}

func botBubbleTime(item ChatItem, color s.Color) {
	if item.Time.IsZero() {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
		ui.Text(item.Time.Local().Format("15:04")).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(color), s.SingleLine(true), s.NoShrink(true)).Tooltip(chatAgeTip(item.Time)).
			Label("bot time " + item.ID)
	})
}

func (a *App) botSystemRow(rows []chatRow, i int) {
	row := rows[i]
	if len(row.process) > 0 {
		a.botSystemCard("bot system row "+row.key(), func() {
			a.turnProcessWindowLive(row.key())
		})
		return
	}
	item := row.item
	switch item.Kind {
	case ChatAssistant:
		a.botSystemCapsule("bot system row "+item.ID, func() { a.contextSummaryRow(item) })
	case ChatTool:
		a.botToolCall(item)
	case ChatRun:
		if r, ok := a.runByID(item.RunID); ok {
			a.botSystemCard("bot system row "+item.ID, func() { a.runCardBody(r) })
		}
	case ChatPermission:
		a.botSystemCard("bot system row "+item.ID, func() { a.permissionMessage(item) })
	case ChatNotice:
		if item.IsErr {
			a.botSystemCard("bot system row "+item.ID, func() { a.noticeMessage(item) })
		} else {
			a.botSystemCapsule("bot system row "+item.ID, func() { a.noticeMessage(item) })
		}
	case ChatUser:
		if isContextSummary(item.Text, false) {
			a.botSystemCapsule("bot system row "+item.ID, func() { a.contextSummaryRow(item) })
			return
		}
		if ev, ok := chatParkedEventOf(item.Text); ok {
			a.botSystemCapsule("bot system row "+item.ID, func() {
				a.parkedEventRowBody(item, ev, textSize(textInterface, -1))
			})
		}
	}
}

func (a *App) botToolCall(item ChatItem) {
	if item.ToolDone && !item.ToolOK {
		a.botSystemCard("bot system row "+item.ID, func() {
			a.toolFailureRow(item.ID, []ChatItem{item}, "tool failure "+item.ID)
		})
		return
	}
	a.botSystemCapsule("bot system row "+item.ID, func() {
		a.toolFoldRow(item, textSize(textInterface, -1))
	})
}

func (a *App) botSystemCapsule(label string, fn func()) {
	ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
		ui.Column().Label(label).Style(s.MaxWidth(func() float32 { return a.botSystemMaxWidth() }), s.Padding(jui.Space4, jui.Space12), s.Radius(jui.RadiusMD), s.Background(s.Palette.
			Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.
			Border)).Children(fn)
	})
}

func (a *App) botSystemCard(label string, fn func()) {
	ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
		ui.Column().Label(label).Style(s.MaxWidth(func() float32 { return a.botSystemMaxWidth() })).Children(fn)
	})
}

func (a *App) botComposer() {
	width := sel(a, func() float32 { return a.chatColumnWidth() })
	margin := sel(a, func() s.Edges {
		if a.mobileMode {
			return s.Pad(0, 10, 4, 10)
		}
		m := a.chatColumnMargin(jui.ComposerBottomInset)
		return s.Pad(m[0], m[1], m[2], m[3])
	})
	chatID := sel(a, func() string {
		if chat := a.active(); chat != nil {
			return chat.meta.ID
		}
		return ""
	})
	boxStyle := s.Of(s.NoShrink(true), s.Margin(margin))
	if a.mobileMode {
		boxStyle = s.Of(boxStyle, s.Width(s.Fill))
	} else {
		boxStyle = s.Of(boxStyle, s.Width(width))
	}
	box := ui.Column().Label("composer").Style(boxStyle)
	box.Children(func() {
		ui.DynamicOn(chatID.Get, func(string) {
			a.botComposerBody(box)
		})
	})
}

func (a *App) botComposerButtonSize() float32 {
	if a.mobileMode {
		return 36
	}
	return botComposerButton
}

func (a *App) botComposerBody(box ui.Element) {
	a.stashedDraftBanner()
	a.draftImageView()
	a.draftAttachmentView()

	radius := botComposerRadius
	if a.mobileMode {
		radius = 22
	}
	container := ui.Row().Label("bot composer container").Style(s.Width(s.Fill), s.Padding(jui.Space8), s.Radius(radius), s.Background(s.Palette.
		Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.
		Border), s.Gap(botComposerGap), s.Align(s.Center))
	container.Children(func() {
		btn := a.botComposerButtonSize()
		imageAttach := ui.ButtonBase().Style(s.Width(btn), s.Height(btn), s.Radius(btn/2), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover))).
			Label("bot composer attach image").Tooltip("添加图片")
		imageAttach.Children(func() {
			ui.Icon(jui.IconImage).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
		})
		imageAttach.OnClick(func() {
			a.pickImages()
		})
		fileAttach := ui.ButtonBase().Style(s.Width(btn), s.Height(btn), s.Radius(btn/2), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover))).
			Label("bot composer attach file").Tooltip("添加文件")
		fileAttach.Children(func() {
			ui.Icon(jui.IconPaperclip).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
		})
		fileAttach.OnClick(func() {
			a.pickAttachments()
		})
		fieldMin := float32(36)
		if a.mobileMode {
			fieldMin = 40
		}
		a.composerInput(box, fieldMin, 10)
		working := sel(a, func() bool {
			return a.remoteChatWorking(a.active())
		})
		ui.Show(working, func() {
			chat := a.active()
			ready, tip := a.composerStopReady(chat)
			workbenchStopButton(tip, !ready, a.stopActiveChatTurn)
		})
		a.botComposerSendButton(a.active())
	})
	if chat := a.active(); chat != nil {
		ui.Row().Label("bot composer controls").Style(s.Width(s.Fill), s.Padding(jui.Space4, jui.Space8, 0, jui.Space8), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
			a.composerModelView(chat, box)
			a.composerEffortView(chat, box)
		})
	}
}

type composerSendView struct {
	enabled bool
	tip     string
}

func (a *App) botComposerSendButton(chat *chatState) {
	draft := a.bindString(&a.draft)
	state := sel(a, func() composerSendView {
		empty := strings.TrimSpace(draft.Get()) == "" && len(a.draftImages) == 0 && len(a.draftAttachments) == 0
		ready, note := a.composerSendReady(a.active())
		tip := "发送"
		if note != "" {
			tip = "发送（" + note + "）"
		}
		return composerSendView{enabled: ready && !empty, tip: tip}
	})
	enabled := func() bool { return state.Get().enabled }
	btn := a.botComposerButtonSize()
	b := ui.ButtonBase().Style(s.Width(btn), s.Height(btn), s.Radius(btn/2), s.Align(s.Center), s.Justify(s.Center), s.Background(func() s.Color {
		if enabled() {
			return s.Palette.Accent
		}
		return s.Palette.Text
	}), s.Hover(s.Background(s.Palette.AccentHover))).
		Label("bot composer send").Tooltip(func() string { return state.Get().tip }).
		Disabled(func() bool { return !enabled() })
	b.Children(func() {
		ui.Icon(jui.IconSend).Style(s.FontSize(12), s.TextColor(func() s.Color {
			if !enabled() {
				return s.Palette.Background
			}
			return s.Palette.AccentText
		}))
	})
	b.OnClick(func() {
		if enabled() {
			a.send(a.draft)
		}
	})
}

func (a *App) botLaunchRow(chat *chatState) {
	width := sel(a, func() float32 { return a.chatColumnWidth() })
	margin := sel(a, func() s.Edges {
		m := a.chatColumnMargin(6)
		return s.Pad(m[0], m[1], m[2], m[3])
	})
	chatID := sel(a, func() string {
		if chat := a.active(); chat != nil {
			return chat.meta.ID
		}
		return ""
	})
	ui.Row().Label("bot launch row").Style(s.Width(width), s.NoShrink(true), s.Gap(jui.Space8), s.Align(s.Center), s.Margin(margin)).
		Children(func() {
			ui.DynamicOn(chatID.Get, func(string) {
				c := ui.Current()
				t := c.Theme()
				ui.Text("Launch").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
				chat := a.active()
				if chat == nil {
					return
				}
				projectID := strings.TrimSpace(chat.meta.ProjectID)
				if _, ok := a.projectByID(projectID); !ok {
					return
				}
				a.botLaunchChip("bot launch worker", "New worker", iconPlus,
					"Start a new worker", a.openNewWorker)
			})
		})
}

func (a *App) botLaunchChip(label, text string, glyph *ui.SVG, tip string, onClick func()) {
	c := ui.Current()
	t := c.Theme()
	chipH := float32(24)
	if a.mobileMode {
		chipH = 32
	}
	b := ui.ButtonBase().Style(s.Height(chipH), s.Radius(jui.RadiusPill), s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center), s.BorderWidth(0.5), s.BorderColor(s.Palette.
		Border), s.Background(jui.RaisedSurface(t)), s.Hover(s.Background(s.Palette.SurfaceHover))).Label(label).Tooltip(tip).
		Children(func() {
			ui.Icon(glyph).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(text).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.Text), s.SingleLine(true))
		})
	b.OnClick(func() {
		onClick()
	})
}
