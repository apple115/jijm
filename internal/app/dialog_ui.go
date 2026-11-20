package app

import "github.com/egoist/mygo/ui"

// Dialog widths: a confirmation asks one question and never needs the room
// of a list, a form holds labeled fields in one column, and a content
// dialog holds a list or a document. Keeping the three apart stops every
// modal from taking the widest one.
const (
	dialogWidthConfirm float32 = 420
	dialogWidthForm    float32 = 450
	dialogWidthContent float32 = 640

	// dialogWidthDefault stays the width dialogPanel's callers had, so the
	// existing signature keeps its behavior until its call site moves to a
	// preset.
	dialogWidthDefault float32 = 740
)

// Keep the native dialog's dismissal and focus handling, with room for two panes.
func dialogPanel(c *ui.Context, open *bool, label string, height float32, body func(width, height float32)) {
	dialogPanelWidth(c, open, label, dialogWidthDefault, height, body)
}

// dialogScrim is the one dimming layer: the paper itself, one step darker,
// rather than a grey veil over it. 12% ink keeps the conversation readable
// behind the modal, which is the point of a native sheet.
func dialogScrim(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.RGBA(0, 0, 0, 0.45)
	}
	return ui.RGBA(31, 30, 28, 0.12)
}

// dialogPanelWidth is dialogPanel with the dialog's maximum width chosen
// from one of the presets above. The width and the height still shrink to
// the window, so a preset never opens a dialog bigger than the screen.
func dialogPanelWidth(c *ui.Context, open *bool, label string, maxWidth, maxHeight float32, body func(width, height float32)) {
	ui.DialogBase(c, open, func(back, panel ui.Element) {
		w, h := c.Size()
		width, height := min(maxWidth, w-32), min(maxHeight, h-32)
		back.Background(dialogScrim(c.Theme()))
		// One card of paper on the dimmed page: white, a 12 DIP corner and
		// the hairline. No shadow is spread — at this contrast the rule is
		// what separates the dialog from the page behind it.
		panel.Width(width).Height(height).Padding(20).Gap(12).
			Radius(12).Background(raisedSurface(c.Theme())).Label(label).
			BorderWidth(0.5).BorderColor(c.Theme().Border)
		body(width-40, height-40)
	})
}

func dialogRule(c *ui.Context) {
	hairline(c, c.Theme().Border, false)
}

func dialogBody(c *ui.Context, width float32, body func()) {
	ui.Column(c).Width(width - 40).Gap(12).Children(body)
}

// dialogHeader is the one title row every modal shares: a quiet glyph and
// the dialog's name, then what it acts on and the close control. The name
// is visible text as well as the accessible name, so a dialog never shows
// an icon where its title belongs.
func dialogHeader(c *ui.Context, glyph *ui.SVG, label, machine, closeLabel string, close func()) {
	t := c.Theme()
	ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Icon(c, glyph).FontSize(17).TextColor(t.TextMuted)
		ui.Text(c, label).FontSize(textSize(textInterface, 3)).FontWeight(600).TextColor(t.Text).SingleLine().Shrink(0)
		if machine != "" {
			ui.Icon(c, iconServer).FontSize(12).TextColor(t.TextMuted).Tooltip("host")
			ui.Text(c, machine).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().MinWidth(0).Grow(1).Tooltip(machine)
		} else {
			ui.Spacer(c)
		}
		iconButton(c, iconEsc, closeLabel, "关闭", false, close)
	})
	dialogRule(c)
}

// actionKind is how a labeled dialog action reads: neutral for cancel, the
// accent for the one action that goes forward, danger for one that cannot
// be undone.
type actionKind int

const (
	actionNeutral actionKind = iota
	actionPrimary
	actionDanger
)

// actionButton is a labeled dialog action. A filled accent or danger
// button names its work in words instead of a lone glyph; the label keeps
// the stable accessible name tests and assistive technology use.
func actionButton(c *ui.Context, kind actionKind, text, label, tip string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(5, 12).Radius(6).Label(label).Tooltip(tip).Disabled(disabled)
	b.Children(func() {
		ui.Text(c, text).FontSize(textSize(textInterface, 1)).SingleLine()
	})
	switch kind {
	case actionPrimary:
		b.TextColor(t.AccentText).Background(t.Accent)
		if disabled {
			b.Opacity(0.4)
		} else if b.Hovered() {
			b.Background(t.AccentHover)
		}
	case actionDanger:
		b.TextColor(ui.Hex("#ffffff")).Background(t.Danger)
		if disabled {
			b.Opacity(0.4)
		} else if b.Hovered() {
			b.Background(t.Danger.Mix(t.Text, 0.15))
		}
	}
	if b.Clicked() && !disabled {
		fn()
	}
	return b
}

// dialogFooterHeight is the modal's one foot: the composer's own rhythm,
// so a dialog's action row reads as the same band as the input below the
// conversation. A dialog that is short keeps the row's order and rule but
// lets it hug its buttons, because a squeezed form is worse than a tight
// foot.
const dialogFooterHeight float32 = 52

// dialogActions is the one foot every modal shares: the dismissal key on the
// left, muted and never a button, and the actions on the right. The rule
// above them is the row's own top border, so no extra gap is spent on it.
func dialogActions(c *ui.Context, hint string, actions func()) {
	dialogActionsHeight(c, hint, dialogFooterHeight, actions)
}

// dialogActionsHeight is the same foot at a chosen height. A caller with a
// short dialog passes less so the form above it never loses a field.
func dialogActionsHeight(c *ui.Context, hint string, height float32, actions func()) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(height).MinHeight(0).AlignItems(ui.Center).
		BorderWidth(0.5, 0, 0, 0).BorderColor(t.Border).Children(func() {
		if hint != "" {
			ui.Text(c, hint).FontSize(textSize(textInterface, -1)).
				TextColor(inkTertiaryColor(t)).SingleLine()
		}
		ui.Spacer(c)
		ui.Row(c).Gap(6).Justify(ui.End).Children(actions)
	})
}

// destructiveFooter is the shared confirmation: a neutral 取消 that takes
// the initial focus, then the filled danger action. A reason, shown above,
// says why the action is unavailable instead of letting prose predict it.
func destructiveFooter(c *ui.Context, cancelLabel, actionText, actionLabel, actionTip, reason string, disabled bool, cancel, confirm func()) {
	if reason != "" {
		ui.Text(c, reason).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().Danger).FillWidth()
	}
	dialogActions(c, "esc 关闭", func() {
		actionButton(c, actionNeutral, "取消", cancelLabel, "取消并关闭", false, cancel).AutoFocus()
		actionButton(c, actionDanger, actionText, actionLabel, actionTip, disabled, confirm)
	})
}

func dialogActionsAuto(c *ui.Context, hint string, actions func()) {
	t := c.Theme()
	ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
		if hint != "" {
			ui.Text(c, hint).FontSize(textSize(textInterface, -1)).
				TextColor(inkTertiaryColor(t)).SingleLine()
		}
		ui.Spacer(c)
		ui.Row(c).Gap(6).Justify(ui.End).Children(actions)
	})
}

func destructiveFooterAuto(c *ui.Context, cancelLabel, actionText, actionLabel, actionTip, reason string, disabled bool, cancel, confirm func()) {
	if reason != "" {
		ui.Text(c, reason).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().Danger).FillWidth()
	}
	dialogRule(c)
	dialogActionsAuto(c, "esc 关闭", func() {
		actionButton(c, actionNeutral, "取消", cancelLabel, "取消并关闭", false, cancel).AutoFocus()
		actionButton(c, actionDanger, actionText, actionLabel, actionTip, disabled, confirm)
	})
}
