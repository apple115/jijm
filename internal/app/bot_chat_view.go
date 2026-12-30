package app

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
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

func botComposerTailLabels(onSurface bool) []string {
	if !onSurface {
		return nil
	}
	return []string{"Claude Code", "高"}
}

func botQuietTabKeepsLabel(label string) bool { return strings.TrimSpace(label) != "" }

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
	if a.mobileMode {
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(0, 0, botBubbleSenderGap, 0)).Children(func() {
			ui.Text(label).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		return
	}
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
	origin := a.messageFileOrigin(item)
	body := func() {
		if strings.TrimSpace(item.Text) != "" {
			a.chatMarkdownForChatItem(item, origin)
		}
		a.assistantImages(item, origin, 0)
	}
	if a.mobileMode {
		ui.Column().Label("bot text incoming "+item.ID).Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(body)
		return
	}
	bg := func() s.Color {
		if ui.Current().Theme().Dark {
			return ui.Current().Theme().Surface
		}
		return s.Hex("#FAFAF8")
	}
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Start)).Children(func() {
		ui.Column().Style(s.MaxWidth(func() float32 { return a.botBubbleMaxWidth() }), s.Shrink(1)).Children(func() {
			ui.Column().Label("bot bubble incoming "+item.ID).
				Style(s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusMD), s.Background(bg), s.BorderWidth(0.5), s.BorderColor(func() s.Color { t := ui.Current().Theme(); return t.Border.Mix(t.Background, 0.5) }), s.Gap(jui.Space8)).Children(body)
			botBubbleTime(item, s.Palette.TextMuted)
		})
	})
}

func (a *App) botOutgoingRow(item ChatItem) {
	quiet := a.mobileMode
	ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(jui.Space8), s.Align(s.Start)).Children(func() {
		ui.Column().Style(s.Align(s.End), s.Shrink(1), s.MinWidth(0), s.MaxWidth(func() float32 { return a.botBubbleMaxWidth() })).Children(func() {
			ui.Column().Group().Style(s.Align(s.End), s.Gap(jui.Space4)).Children(func() {
				foldID, open := a.userMessageFold(item)
				var cut ui.Reader[bool]
				bubbleBg := s.Palette.Accent
				bubbleInk := s.Palette.AccentText
				bubbleRadius := jui.RadiusMD
				if quiet {
					bubbleBg = s.Palette.Surface
					bubbleInk = s.Palette.Text
					bubbleRadius = botBubbleRadius
				}
				bubble := ui.Column().Label("bot bubble outgoing "+item.ID).
					Style(s.Padding(jui.Space8, jui.Space12), s.Radius(bubbleRadius), s.Background(bubbleBg), s.Gap(jui.Space8))
				bubble.Children(func() {
					if item.Text != "" {
						cut = a.userMessagePartialText(item, bubbleInk, open)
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
				if !quiet && !item.Time.IsZero() {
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
	if a.mobileMode {
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
			ui.Column().Label(label).Style(s.MaxWidth(func() float32 { return a.botSystemMaxWidth() })).Children(fn)
		})
		return
	}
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
		radius = 26
	}
	container := ui.Column().Label("bot composer container").Style(s.Width(s.Fill), s.Radius(radius), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
	container.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(botComposerGap), s.Align(s.Center), s.Padding(jui.Space8)).Children(func() {
			btn := a.botComposerButtonSize()
			if a.mobileMode {
				a.botComposerPlusButton(btn)
			} else {
				a.botComposerAttachButton(btn, jui.IconImage, "bot composer attach image", "添加图片", a.pickImages)
				a.botComposerAttachButton(btn, jui.IconPaperclip, "bot composer attach file", "添加文件", a.pickAttachments)
			}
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
				if a.mobileMode {
					a.botComposerStopButton(tip, !ready)
				} else {
					workbenchStopButton(tip, !ready, a.stopActiveChatTurn)
				}
			}, func() {
				a.botComposerSendButton(a.active())
			})
		})
		if chat := a.active(); chat != nil {
			controls := ui.Row().Label("bot composer controls").Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center))
			if a.mobileMode {
				controls.Style(s.Padding(jui.SpaceTight, jui.Space12, jui.Space8, jui.Space12))
			} else {
				controls.Style(s.Padding(jui.Space4, jui.Space8, 0, jui.Space8))
			}
			controls.Children(func() {
				a.composerModelView(chat, box)
				a.composerEffortView(chat, box)
			})
		}
	})
}

func (a *App) botComposerAttachButton(btn float32, glyph *ui.SVG, label, tip string, fn func()) {
	b := ui.ButtonBase().Style(s.Width(btn), s.Height(btn), s.Radius(btn/2), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover))).
		Label(label).Tooltip(tip)
	b.Children(func() {
		ui.Icon(glyph).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
	})
	b.OnClick(fn)
}

func (a *App) botComposerPlusButton(btn float32) {
	b := ui.ButtonBase().Style(s.Width(btn), s.Height(btn), s.Radius(btn/2), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover))).
		Label("bot composer plus").Tooltip(i18n.T("Add", "添加"))
	b.Children(func() {
		ui.Icon(jui.IconPlus).Style(s.FontSize(16), s.TextColor(s.Palette.Text))
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		m.Style(jui.MenuStyleForPlacement(ui.Placement{Side: ui.SideTop, Align: s.Start}))
		m.Item(i18n.T("Add image", "添加图片")).Icon(jui.MenuIcon(jui.IconImage)).OnClick(a.pickImages)
		m.Item(i18n.T("Add file", "添加文件")).Icon(jui.MenuIcon(jui.IconPaperclip)).OnClick(a.pickAttachments)
		m.Item(i18n.T("New worker", "启动新 Worker")).Icon(jui.MenuIcon(jui.IconPlus)).OnClick(a.openNewWorker)
	}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Side: ui.SideTop, Align: s.Start}})
}

func (a *App) botComposerStopButton(tip string, disabled bool) {
	b := ui.ButtonBase().Style(
		s.Width(36), s.Height(36), s.Radius(jui.RadiusPill), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Palette.Text), s.Hover(s.Background(s.Palette.TextMuted)),
		s.Disabled(s.Opacity(0.35)),
	).Label("bot composer stop").Tooltip(tip).Disabled(disabled)
	b.Children(func() {
		ui.Icon(jui.IconStop).Style(s.FontSize(12), s.TextColor(s.Palette.Background))
	})
	b.OnClick(func() {
		if !disabled {
			a.stopActiveChatTurn()
		}
	})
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
	if a.mobileMode {
		return
	}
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
				ui.Text("Launch").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true))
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
	chipH := float32(24)
	if a.mobileMode {
		chipH = 32
	}
	b := ui.ButtonBase().Style(s.Height(chipH), s.Radius(jui.RadiusPill), s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center), s.BorderWidth(0.5), s.BorderColor(s.Palette.
		Border), s.Background(func() s.Color { return jui.RaisedSurface(ui.Current().Theme()) }), s.Hover(s.Background(s.Palette.SurfaceHover))).Label(label).Tooltip(tip).
		Children(func() {
			ui.Icon(glyph).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(text).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.Text), s.SingleLine(true))
		})
	b.OnClick(func() {
		onClick()
	})
}
