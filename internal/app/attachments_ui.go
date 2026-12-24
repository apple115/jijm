package app

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func attachmentIcon(mediaType string) *ui.SVG {
	if strings.HasPrefix(strings.ToLower(mediaType), "video/") {
		return jui.IconPlay
	}
	return jui.IconFile
}

// draftAttachmentView is the composer's row of pending non-image files.
func (a *App) draftAttachmentView() {
	a.syncDraftAttachmentKeys()
	keys := selFunc(a, func() []uint64 {
		return append([]uint64(nil), a.draftAttachmentKeys...)
	}, slices.Equal)
	ui.Show(sel(a, func() bool { return len(a.draftAttachmentKeys) > 0 }), func() {
		ui.ScrollView().Style(jui.BannerMotion(), s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Padding(0, jui.Space4, jui.Space8, jui.Space4), s.Gap(jui.Space8)).Key("draft-attachments:" + a.activeChatID).
			Children(func() {
				ui.For(keys, func(k uint64) uint64 { return k }, func(k uint64) {
					a.draftAttachmentChip(k)
				})
			})
	})
}

func (a *App) draftAttachmentChip(key uint64) {
	idx := slices.Index(a.draftAttachmentKeys, key)
	if idx < 0 || idx >= len(a.draftAttachments) {
		return
	}
	att := a.draftAttachments[idx]
	label := fmt.Sprintf("file attachment %d %s", idx+1, att.Name)
	ui.Row().Key(fmt.Sprintf("draft-file:%d", key)).Style(jui.ChipMotion()).
		Style(s.Gap(jui.Space8), s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusSM), s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border), s.Align(s.Center)).Children(func() {
		ui.Icon(attachmentIcon(att.MediaType)).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Column().Style(s.Gap(0), s.MinWidth(0)).Children(func() {
			ui.Text(att.Name).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MaxWidth(170))
			ui.Text(attachmentSizeLabel(att.Size)).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		jui.IconButton(jui.IconEsc, "remove "+label, att.Name, false, func() {
			a.removeDraftAttachment(slices.Index(a.draftAttachmentKeys, key))
			a.publishUI()
		})
	})
}

// userMessageAttachments draws the original files attached to a sent row.
func (a *App) userMessageAttachments(item ChatItem, opacity float32) {
	if len(item.Attachments) == 0 {
		return
	}
	ui.Row().Style(s.Justify(s.End), s.Gap(jui.Space8), s.Padding(jui.Space8, 0, 0, 0), s.Opacity(opacity)).Children(func() {
		for i, att := range item.Attachments {
			a.attachmentCard(item, i, att)
		}
	})
}

func (a *App) attachmentCard(item ChatItem, index int, att ChatAttachment) {
	tip := att.Name + " · " + attachmentSizeLabel(att.Size) + "\n点击用系统应用打开"
	card := ui.ButtonBase().Style(
		s.MaxWidth(280), s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
		s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Label(fmt.Sprintf("file attachment %s %d", att.Name, index)).Tooltip(tip)
	card.Children(func() {
		ui.Icon(attachmentIcon(att.MediaType)).Style(s.FontSize(16), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Column().Style(s.Gap(jui.SpaceTight), s.MinWidth(0)).Children(func() {
			ui.Text(att.Name).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MaxWidth(220))
			ui.Text(attachmentSizeLabel(att.Size)).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		ui.Icon(jui.IconDownload).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
	})
	card.OnClick(func() { a.openChatAttachment(item, index) })
}

// composerAttachButtons adds the generic file picker and image picker to the
// main composer's action row.
func (a *App) composerAttachButtons(disabled bool) {
	ui.Row().Style(s.Gap(jui.SpaceTight), s.Align(s.Center)).Children(func() {
		for _, item := range []struct {
			label string
			tip   string
			icon  *ui.SVG
			click func()
		}{
			{"composer attach image", "添加图片", jui.IconImage, a.pickImages},
			{"composer attach file", "添加文件", jui.IconPaperclip, a.pickAttachments},
		} {
			entry := item
			b := ui.ButtonBase().Style(s.Width(26), s.Height(26), s.Radius(jui.RadiusMD), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover))).
				Label(entry.label).Tooltip(entry.tip).Disabled(disabled)
			b.Children(func() {
				ui.Icon(entry.icon).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
			})
			b.OnClick(func() {
				if !disabled {
					entry.click()
				}
			})
		}
	})
}
