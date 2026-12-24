package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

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
func dialogPanel(open *ui.Signal[bool], label string, height float32, body func(width, height float32)) {
	dialogPanelWidth(open, label, dialogWidthDefault, height, body)
}

// dialogPanelWidth is dialogPanel with the dialog's maximum width chosen
// from one of the presets above. The width and the height still shrink to
// the window, so a preset never opens a dialog bigger than the screen.
func dialogPanelWidth(open *ui.Signal[bool], label string, maxWidth, maxHeight float32, body func(width, height float32)) {
	c := ui.Current()
	t := c.Theme()
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(s.Background(jui.DialogScrim(t)))
		size := c.Size()
		ui.Dynamic(func() {
			sz := size.Get()
			width, height := min(maxWidth, sz.Width-32), min(maxHeight, sz.Height-32)
			// One card of paper on the dimmed page: white, a 12 DIP corner and
			// the hairline. No shadow is spread — at this contrast the rule is
			// what separates the dialog from the page behind it.
			panel.Style(jui.DialogMotion(), s.Width(width), s.Height(height), s.Padding(jui.Space20), s.Gap(jui.Space12),
				s.Radius(jui.RadiusMD), s.Background(jui.RaisedSurface(t)), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border)).Label(label)
			body(width-40, height-40)
		})
	})
}

func dialogBody(width float32, body func()) {
	ui.Column().Style(s.Width(width-40), s.Gap(jui.Space12), s.Align(s.Start)).Children(body)
}

// dialogHeader is the one title row every modal shares: a quiet glyph and
// the dialog's name, then what it acts on and the close control. The name
// is visible text as well as the accessible name, so a dialog never shows
// an icon where its title belongs.
func dialogHeader(glyph *ui.SVG, label, machine, closeLabel string, close func()) {
	ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Icon(glyph).Style(s.FontSize(17), s.TextColor(s.Palette.TextMuted))
		ui.Text(label).Style(s.FontSize(textSize(textInterface, 3)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.NoShrink(true))
		if machine != "" {
			ui.Icon(jui.IconServer).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).Tooltip("host")
			ui.Text(machine).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Tooltip(machine)
		} else {
			ui.Spacer()
		}
		jui.IconButton(jui.IconEsc, closeLabel, "关闭", false, close)
	})
	jui.DialogRule()
}

// actionKind is how a labeled dialog action reads: neutral for cancel, the
// accent for the one action that goes forward, danger for one that cannot
// be undone.
type actionKind int

const (
	actionNeutral actionKind = iota
	actionSoft
	actionPrimary
	actionDanger
)

// actionButton is a labeled dialog action. A filled accent or danger
// button names its work in words instead of a lone glyph; the label keeps
// the stable accessible name tests and assistive technology use.
func actionButton(kind actionKind, text, label, tip string, disabled bool, fn func()) ui.Element {
	b := ui.ButtonBase().Style(
		s.Height(31),
		s.Padding(0, jui.Space12),
		s.Radius(jui.RadiusSM),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Disabled(s.Opacity(0.4)),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Label(label).Disabled(disabled)
	if tip != "" {
		b.Tooltip(tip)
	}
	b.Children(func() {
		ui.Text(text).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(500), s.SingleLine(true))
	})
	switch kind {
	case actionSoft:
		b.Style(s.TextColor(s.Palette.Text), s.Background(s.Palette.SurfaceHover), s.Hover(s.Background(s.Palette.SurfacePressed)))
	case actionPrimary:
		b.Style(s.TextColor(s.Palette.AccentText), s.Background(s.Palette.Accent), s.Hover(s.Background(s.Palette.AccentHover)))
	case actionDanger:
		b.Style(s.TextColor(s.Hex("#ffffff")), s.Background(s.Palette.Danger), s.Hover(s.Background(s.Palette.Danger.Mix(c().Theme().Text, 0.15))))
	}
	b.OnClick(func() {
		if !disabled {
			fn()
		}
	})
	return b
}

func c() *ui.Context { return ui.Current() }

// dialogFooterHeight is the modal's one foot: the composer's own rhythm,
// so a dialog's action row reads as the same band as the input below the
// conversation. A dialog that is short keeps the row's order and rule but
// lets it hug its buttons, because a squeezed form is worse than a tight
// foot.
const dialogFooterHeight float32 = 52

// dialogActions is the one foot every modal shares: the dismissal key on the
// left, muted and never a button, and the actions on the right. The rule
// above them is the row's own top border, so no extra gap is spent on it.
func dialogActions(hint string, actions func()) {
	dialogActionsHeight(hint, dialogFooterHeight, actions)
}

// dialogActionsHeight is the same foot at a chosen height. A caller with a
// short dialog passes less so the form above it never loses a field.
func dialogActionsHeight(hint string, height float32, actions func()) {
	c := ui.Current()
	t := c.Theme()
	ui.Row().Style(s.Width(s.Fill), s.Height(height), s.MinHeight(0), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0.5, 0, 0, 0)).Children(func() {
		if hint != "" {
			ui.Text(hint).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
		}
		ui.Spacer()
		ui.Row().Style(s.Gap(jui.Space8), s.Justify(s.End)).Children(actions)
	})
}

// destructiveFooter is the shared confirmation: a neutral 取消 that takes
// the initial focus, then the filled danger action. A reason, shown above,
// says why the action is unavailable instead of letting prose predict it.
func destructiveFooter(cancelLabel, actionText, actionLabel, actionTip, reason string, disabled bool, cancel, confirm func()) {
	if reason != "" {
		ui.Text(reason).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Width(s.Fill))
	}
	dialogActions("esc 关闭", func() {
		actionButton(actionNeutral, "取消", cancelLabel, "", false, cancel).AutoFocus()
		actionButton(actionDanger, actionText, actionLabel, actionTip, disabled, confirm)
	})
}

func dialogActionsAuto(hint string, actions func()) {
	c := ui.Current()
	t := c.Theme()
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
		if hint != "" {
			ui.Text(hint).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
		}
		ui.Spacer()
		ui.Row().Style(s.Gap(jui.Space8), s.Justify(s.End)).Children(actions)
	})
}

func destructiveFooterAuto(cancelLabel, actionText, actionLabel, actionTip, reason string, disabled bool, cancel, confirm func()) {
	if reason != "" {
		ui.Text(reason).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Width(s.Fill))
	}
	jui.DialogRule()
	dialogActionsAuto("esc 关闭", func() {
		actionButton(actionNeutral, "取消", cancelLabel, "", false, cancel).AutoFocus()
		actionButton(actionDanger, actionText, actionLabel, actionTip, disabled, confirm)
	})
}

func dialogRule() {
	jui.Hairline(s.Palette.Border, false)
}

func managementDialog(open *ui.Signal[bool], label string, body func(width, height float32, panel ui.Element)) {
	jui.ManagementDialog(open, label, body)
}
