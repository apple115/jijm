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

// dialogPanelWidth is dialogPanel with the dialog's maximum width chosen
// from one of the presets above. The width and the height still shrink to
// the window, so a preset never opens a dialog bigger than the screen.
func dialogPanelWidth(c *ui.Context, open *bool, label string, maxWidth, maxHeight float32, body func(width, height float32)) {
	ui.DialogBase(c, open, func(back, panel ui.Element) {
		w, h := c.Size()
		width, height := min(maxWidth, w-32), min(maxHeight, h-32)
		back.Background(ui.RGBA(0, 0, 0, 0.4))
		panel.Width(width).Height(height).Padding(20).Gap(12).
			Radius(12).Background(c.Theme().Background).Label(label).
			BorderWidth(0.5).BorderColor(c.Theme().Border)
		body(width-40, height-40)
	})
}

func dialogRule(c *ui.Context) {
	hairline(c, c.Theme().Border, false)
}

// dialogHeader is the one title row every modal shares: a quiet glyph and
// the dialog's name, then what it acts on and the close control. The name
// is visible text as well as the accessible name, so a dialog never shows
// an icon where its title belongs.
func dialogHeader(c *ui.Context, glyph *ui.SVG, label, machine, closeLabel string, close func()) {
	t := c.Theme()
	ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Icon(c, glyph).FontSize(17).TextColor(t.TextMuted)
		ui.Text(c, label).FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).SingleLine().Shrink(0)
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

// destructiveFooter is the shared confirmation: a neutral 取消 that takes
// the initial focus, then the filled danger action. A reason, shown above,
// says why the action is unavailable instead of letting prose predict it.
func destructiveFooter(c *ui.Context, cancelLabel, actionText, actionLabel, actionTip, reason string, disabled bool, cancel, confirm func()) {
	if reason != "" {
		ui.Text(c, reason).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().Danger).FillWidth()
	}
	ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
		actionButton(c, actionNeutral, "取消", cancelLabel, "取消并关闭", false, cancel).AutoFocus()
		actionButton(c, actionDanger, actionText, actionLabel, actionTip, disabled, confirm)
	})
}
