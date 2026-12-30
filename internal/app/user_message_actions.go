package app

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func (a *App) userMessageMetaRow(item ChatItem, foldID string, open *ui.Signal[bool], cut ui.Reader[bool], timeText, timeLabel string) {
	hasText := strings.TrimSpace(item.Text) != ""
	ui.Dynamic(func() {
		isOpen := open != nil && open.Get()
		showFold := (foldID != "" || cut != nil) && (isOpen || (cut != nil && cut.Get()))
		showTime := timeText != ""
		showActions := hasText
		if !showFold && !showTime && !showActions {
			return
		}
		ui.Row().Label("user message meta "+foldID).Style(s.Justify(s.End), s.Align(s.Center), s.Gap(jui.Space8), s.Padding(0, jui.Space4, 0, 0)).Children(func() {
			if showActions {
				a.userMessageActions(item, foldID)
			}
			if showFold {
				toggle := ui.ButtonBase().Key("user-fold:"+foldID).Label("toggle user message "+foldID).Style(
					s.Gap(jui.Space4), s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS), s.Align(s.Center),
					s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
				).Tooltip(func() string {
					if isOpen {
						return "收起消息"
					}
					return "展开完整消息"
				})
				toggle.Children(func() {
					label := "展开全文"
					if isOpen {
						label = "收起"
					}
					ui.Text(label).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					ui.Icon(jui.IconDown).Style(s.FontSize(9), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true),
						s.Rotate(func() float32 { return chatDisclosureAngle(isOpen) }))
				})
				toggle.OnClick(func() {
					next := !open.Peek()
					open.Set(next)
					a.toolFoldChanged("msg:"+foldID, toolFoldMessage, next)
					if !next {
						a.holdChatList = true
					}
					a.publishUI()
				})
			}
			if showTime {
				size := textSize(textInterface, -1)
				if timeLabel != "" {
					size = textSize(textInterface, -2)
				}
				el := ui.Text(timeText).Style(
					s.FontSize(size), s.FontFeatures("tnum"),
					s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.SingleLine(true), s.NoShrink(true),
				).Tooltip(chatAgeTip(item.Time))
				if timeLabel != "" {
					el.Label(timeLabel)
				}
			}
		})
	})
}

func (a *App) userMessageActions(item ChatItem, keyID string) {
	c := ui.Current()
	reveal := s.Of(
		s.Align(s.Center), s.Gap(jui.SpaceTight), s.NoShrink(true),
		s.Opacity(0), s.GroupHover(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1)),
		s.When(a.mobileMode, s.Opacity(1)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}),
	)
	ui.Row().Style(reveal).Children(func() {
		a.userMessageActionButton(
			"user-copy:"+keyID,
			"copy user message "+keyID,
			i18n.T("Copy", "复制"),
			jui.IconCopy,
			func() {
				c.WriteClipboard(item.Text)
				c.Toast(i18n.T("Copied", "已复制"))
			},
		)
		a.userMessageActionButton(
			"user-rewrite:"+keyID,
			"rewrite user message "+keyID,
			i18n.T("Edit & resend", "编辑重发"),
			jui.IconPencil,
			func() {
				a.rewriteUserMessage(item)
			},
		)
	})
}

func (a *App) userMessageActionButton(key, label, tip string, glyph *ui.SVG, onClick func()) {
	size, iconSize := float32(22), float32(12)
	if a.mobileMode {
		size, iconSize = 28, 13
	}
	b := ui.ButtonBase().Key(key).Label(label).Tooltip(tip).Style(
		s.Width(size), s.Height(size), s.Radius(jui.RadiusXS),
		s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	b.Children(func() {
		ui.Icon(glyph).Style(
			s.FontSize(iconSize),
			s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }),
			s.Hover(s.TextColor(s.Palette.Text)),
			s.NoShrink(true),
		)
	})
	b.OnClick(onClick)
}

func (a *App) rewriteUserMessage(item ChatItem) {
	c := a.active()
	if c == nil || strings.TrimSpace(item.Text) == "" {
		return
	}
	a.syncBindings()
	if c.btw.open {
		a.closeBtw(c)
	}
	text := item.Text
	current := a.draft
	if current == text {
		c.composer.restoreFocus = true
		c.composer.caretEnd = true
		a.publishUI()
		return
	}
	if !c.composer.hasStashedDraft && (strings.TrimSpace(current) != "" || len(a.draftImages) > 0 || len(a.draftAttachments) > 0) {
		c.composer.stashedDraft = current
		c.composer.stashedImages = append([]ChatImage(nil), a.draftImages...)
		c.composer.stashedAttachments = append([]ChatAttachment(nil), a.draftAttachments...)
		c.composer.hasStashedDraft = true
		a.draftImages = nil
		a.draftImageKeys = nil
		a.draftAttachments = nil
		a.draftAttachmentKeys = nil
		c.images = nil
		c.attachments = nil
	}
	a.draft = text
	c.draft = text
	c.composer.dismissSlash(text)
	c.composer.files.dismiss(text)
	c.composer.restoreFocus = true
	c.composer.caretEnd = true
	if len(item.Images) > 0 || len(item.Attachments) > 0 {
		a.notify(i18n.T("Text loaded (no attachments)", "已填入文字（不含附件）"), false)
	}
	a.publishUI()
}

func (a *App) restoreStashedDraft(c *chatState) {
	if c == nil || !c.composer.hasStashedDraft {
		return
	}
	restored := c.composer.stashedDraft
	images := c.composer.stashedImages
	attachments := c.composer.stashedAttachments
	c.composer.stashedDraft = ""
	c.composer.stashedImages = nil
	c.composer.stashedAttachments = nil
	c.composer.hasStashedDraft = false
	a.draft = restored
	a.draftImages = images
	a.draftImageKeys = nil
	a.draftAttachments = attachments
	a.draftAttachmentKeys = nil
	c.draft = restored
	c.images = images
	c.attachments = attachments
	c.composer.dismissSlash(restored)
	c.composer.files.dismiss(restored)
	c.composer.restoreFocus = true
	c.composer.caretEnd = true
	a.publishUI()
}

func (a *App) dismissStashedDraft(c *chatState) {
	if c == nil || !c.composer.hasStashedDraft {
		return
	}
	c.composer.stashedDraft = ""
	c.composer.stashedImages = nil
	c.composer.stashedAttachments = nil
	c.composer.hasStashedDraft = false
	a.publishUI()
}

func (a *App) restoreStashedDraftAfterSend(c *chatState) {
	if c == nil || !c.composer.hasStashedDraft {
		return
	}
	restored := c.composer.stashedDraft
	images := c.composer.stashedImages
	attachments := c.composer.stashedAttachments
	c.composer.stashedDraft = ""
	c.composer.stashedImages = nil
	c.composer.stashedAttachments = nil
	c.composer.hasStashedDraft = false
	c.draft = restored
	c.images = images
	c.attachments = attachments
	if c == a.active() {
		a.draft = restored
		a.draftImages = images
		a.draftImageKeys = nil
		a.draftAttachments = attachments
		a.draftAttachmentKeys = nil
	}
	c.composer.dismissSlash(restored)
	c.composer.files.dismiss(restored)
	a.publishUI()
}

func (a *App) stashedDraftBanner() {
	show := sel(a, func() bool {
		c := a.active()
		return c != nil && !c.btw.open && c.composer.hasStashedDraft
	})
	ui.Show(show, func() {
		ui.Row().Label("stashed draft banner").Style(
			jui.BannerMotion(),
			s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.Space8),
			s.Padding(jui.Space4, jui.Space8), s.Margin(0, 0, jui.Space4, 0),
			s.Radius(jui.RadiusSM), s.Background(s.Palette.Surface),
			s.BorderWidth(0.5), s.BorderColor(func() s.Color { t := ui.Current().Theme(); return t.Border.Mix(t.Background, 0.4) }),
		).Children(func() {
			ui.Icon(jui.IconPencil).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(i18n.T("Edit & resend", "编辑重发")).Style(
				s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			)
			restore := ui.ButtonBase().Key("restore-stashed-draft").Label("restore stashed draft").Style(
				s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS), s.Align(s.Center),
				s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			)
			restore.Children(func() {
				ui.Text(i18n.T("Restore draft", "恢复草稿")).Style(
					s.FontSize(textSize(textInterface, -1)), s.FontWeight(500), s.TextColor(s.Palette.Accent), s.SingleLine(true),
				)
			})
			restore.OnClick(func() {
				a.restoreStashedDraft(a.active())
			})
			dismiss := ui.ButtonBase().Key("dismiss-stashed-draft").Label("dismiss stashed draft").Tooltip(i18n.T("Discard", "丢弃")).Style(
				s.Width(20), s.Height(20), s.Radius(jui.RadiusXS),
				s.Align(s.Center), s.Justify(s.Center),
				s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			)
			dismiss.Children(func() {
				ui.Icon(jui.IconEsc).Style(s.FontSize(10), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true))
			})
			dismiss.OnClick(func() {
				a.dismissStashedDraft(a.active())
			})
		})
	})
}
