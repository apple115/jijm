package app

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
	"github.com/egoist/mygo/ui/markdown"

	"jijm/internal/iui"
	jui "jijm/internal/ui"
)

type iuiCtrlKey struct {
	block iui.BlockKey
	path  string
}

type uiBlockViewState struct {
	revs    map[iui.BlockKey]*ui.Signal[uint64]
	floats  map[iuiCtrlKey]*ui.Signal[float64]
	bools   map[iuiCtrlKey]*ui.Signal[bool]
	strings map[iuiCtrlKey]*ui.Signal[string]
	ints    map[iuiCtrlKey]*ui.Signal[int]
	sorts   map[iuiCtrlKey]*ui.Signal[ui.SortOrder]
}

func (a *App) ensureUIBlockViews() *uiBlockViewState {
	if a.uiBlockViews == nil {
		a.uiBlockViews = &uiBlockViewState{
			revs:    make(map[iui.BlockKey]*ui.Signal[uint64]),
			floats:  make(map[iuiCtrlKey]*ui.Signal[float64]),
			bools:   make(map[iuiCtrlKey]*ui.Signal[bool]),
			strings: make(map[iuiCtrlKey]*ui.Signal[string]),
			ints:    make(map[iuiCtrlKey]*ui.Signal[int]),
			sorts:   make(map[iuiCtrlKey]*ui.Signal[ui.SortOrder]),
		}
		a.uiBlocks.viewDrop = a.dropUIBlockViewChat
		a.uiBlocks.viewStop = a.clearUIBlockViews
		a.uiBlocks.draftSync = func(text string) {
			a.bindString(&a.draft).Set(text)
		}
	}
	return a.uiBlockViews
}

func (a *App) uiBlockRevSignal(key iui.BlockKey) *ui.Signal[uint64] {
	vs := a.ensureUIBlockViews()
	sig := vs.revs[key]
	if sig == nil {
		sig = ui.NewSignal(uint64(0))
		vs.revs[key] = sig
	}
	return sig
}

func (a *App) migrateUIBlockViews(chatID, oldItemID, newItemID string) {
	vs := a.uiBlockViews
	if vs == nil {
		return
	}
	migrateMap := func(m map[iui.BlockKey]*ui.Signal[uint64]) {
		var moves []iui.BlockKey
		for k := range m {
			if k.ChatID == chatID && k.ItemID == oldItemID {
				moves = append(moves, k)
			}
		}
		for _, ok := range moves {
			nk := iui.BlockKey{ChatID: chatID, ItemID: newItemID, Ordinal: ok.Ordinal}
			if _, exists := m[nk]; !exists {
				m[nk] = m[ok]
				delete(m, ok)
			}
		}
	}
	migrateMap(vs.revs)
	migrateCtrl := func(moveFn func(old, next iuiCtrlKey), keys []iuiCtrlKey) {
		for _, ok := range keys {
			if ok.block.ChatID == chatID && ok.block.ItemID == oldItemID {
				nk := iuiCtrlKey{block: iui.BlockKey{ChatID: chatID, ItemID: newItemID, Ordinal: ok.block.Ordinal}, path: ok.path}
				moveFn(ok, nk)
			}
		}
	}
	migrateCtrl(func(o, n iuiCtrlKey) {
		if _, exists := vs.floats[n]; !exists {
			vs.floats[n] = vs.floats[o]
			delete(vs.floats, o)
		}
	}, keysOf(vs.floats))
	migrateCtrl(func(o, n iuiCtrlKey) {
		if _, exists := vs.bools[n]; !exists {
			vs.bools[n] = vs.bools[o]
			delete(vs.bools, o)
		}
	}, keysOf(vs.bools))
	migrateCtrl(func(o, n iuiCtrlKey) {
		if _, exists := vs.strings[n]; !exists {
			vs.strings[n] = vs.strings[o]
			delete(vs.strings, o)
		}
	}, keysOf(vs.strings))
	migrateCtrl(func(o, n iuiCtrlKey) {
		if _, exists := vs.ints[n]; !exists {
			vs.ints[n] = vs.ints[o]
			delete(vs.ints, o)
		}
	}, keysOf(vs.ints))
	migrateCtrl(func(o, n iuiCtrlKey) {
		if _, exists := vs.sorts[n]; !exists {
			vs.sorts[n] = vs.sorts[o]
			delete(vs.sorts, o)
		}
	}, keysOf(vs.sorts))
}

func keysOf[V any](m map[iuiCtrlKey]V) []iuiCtrlKey {
	if len(m) == 0 {
		return nil
	}
	out := make([]iuiCtrlKey, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func (a *App) dropUIBlockViewChat(chatID string) {
	vs := a.uiBlockViews
	if vs == nil {
		return
	}
	for k := range vs.revs {
		if k.ChatID == chatID {
			delete(vs.revs, k)
		}
	}
	for k := range vs.floats {
		if k.block.ChatID == chatID {
			delete(vs.floats, k)
		}
	}
	for k := range vs.bools {
		if k.block.ChatID == chatID {
			delete(vs.bools, k)
		}
	}
	for k := range vs.strings {
		if k.block.ChatID == chatID {
			delete(vs.strings, k)
		}
	}
	for k := range vs.ints {
		if k.block.ChatID == chatID {
			delete(vs.ints, k)
		}
	}
	for k := range vs.sorts {
		if k.block.ChatID == chatID {
			delete(vs.sorts, k)
		}
	}
}

func (a *App) clearUIBlockViews() {
	a.uiBlockViews = nil
}

func (a *App) iuiFloatSig(key iui.BlockKey, path string, val float64) *ui.Signal[float64] {
	vs := a.ensureUIBlockViews()
	ck := iuiCtrlKey{block: key, path: path}
	sig := vs.floats[ck]
	if sig == nil {
		sig = ui.NewSignal(val)
		vs.floats[ck] = sig
		return sig
	}
	if sig.Peek() != val {
		sig.Set(val)
	}
	return sig
}

func (a *App) iuiBoolSig(key iui.BlockKey, path string, val bool) *ui.Signal[bool] {
	vs := a.ensureUIBlockViews()
	ck := iuiCtrlKey{block: key, path: path}
	sig := vs.bools[ck]
	if sig == nil {
		sig = ui.NewSignal(val)
		vs.bools[ck] = sig
		return sig
	}
	if sig.Peek() != val {
		sig.Set(val)
	}
	return sig
}

func (a *App) iuiStringSig(key iui.BlockKey, path string, val string) *ui.Signal[string] {
	vs := a.ensureUIBlockViews()
	ck := iuiCtrlKey{block: key, path: path}
	sig := vs.strings[ck]
	if sig == nil {
		sig = ui.NewSignal(val)
		vs.strings[ck] = sig
		return sig
	}
	if sig.Peek() != val {
		sig.Set(val)
	}
	return sig
}

func (a *App) iuiIntSig(key iui.BlockKey, path string, val int) *ui.Signal[int] {
	vs := a.ensureUIBlockViews()
	ck := iuiCtrlKey{block: key, path: path}
	sig := vs.ints[ck]
	if sig == nil {
		sig = ui.NewSignal(val)
		vs.ints[ck] = sig
		return sig
	}
	if sig.Peek() != val {
		sig.Set(val)
	}
	return sig
}

func (a *App) iuiSortSig(key iui.BlockKey, path string) *ui.Signal[ui.SortOrder] {
	vs := a.ensureUIBlockViews()
	ck := iuiCtrlKey{block: key, path: path}
	sig := vs.sorts[ck]
	if sig == nil {
		sig = ui.NewSignal(ui.SortOrder{})
		vs.sorts[ck] = sig
	}
	return sig
}

// chatUIBlockAt renders one ```ui / ```jsx-ui fenced block using the moejs
// sandbox and native mygo/ui + mygo/ui/chart components.
func (a *App) chatUIBlockAt(b *markdown.CodeBlockView, origin chatFileOrigin, itemID string, ordinal int) {
	key := iui.BlockKey{ChatID: origin.ChatID, ItemID: itemID, Ordinal: ordinal}
	rev := a.uiBlockRevSignal(key)
	bump := func() {
		rev.Update(func(n uint64) uint64 { return n + 1 })
	}

	ui.Dynamic(func() {
		rev.Get()
		code := strings.TrimRight(b.Code(), "\n")
		streaming := b.Open()
		snap := a.requestUIBlock(key, origin, code, streaming, bump)
		showSource := a.uiBlockShowingSource(key)
		t := ui.Current().Theme()

		widthAttr := s.MaxWidth(jui.ChatContentWidth)
		if snap.Wide {
			widthAttr = s.Width(s.Fill)
		}

		ui.Column().Key(fmt.Sprintf("iui:%s:%s:%d", key.ChatID, key.ItemID, key.Ordinal)).
			Style(s.Width(s.Fill), widthAttr, s.Gap(jui.Space4)).
			Label("interactive ui block").
			Children(func() {
				// Subtle chrome toolbar following jijm's icon + tooltip language.
				ui.Row().Style(s.Align(s.Center), s.Gap(jui.Space4)).Children(func() {
					ui.Text("ui").Style(s.FontSize(textSize(textInterface, 0)*0.85), s.TextColor(s.Palette.TextMuted)).Unselectable()
					if snap.Streaming {
						ui.Icon(jui.IconDot).Style(s.FontSize(8), s.TextColor(s.Palette.Accent))
					}
					ui.Spacer()
					if snap.Dirty {
						jui.IconButton(jui.IconRefresh, "reset ui state", "重置状态", false, func() {
							a.resetUIBlock(key)
						})
					}
					toggleIcon := jui.IconCode
					toggleTip := "查看源码"
					if showSource {
						toggleIcon = jui.IconEye
						toggleTip = "查看界面"
					}
					jui.IconButton(toggleIcon, "toggle ui source", toggleTip, false, func() {
						a.toggleUIBlockSource(key)
					})
					b.CopyButton()
				})

				switch {
				case showSource:
					markdown.DefaultCodeBlock(b)
				case snap.Tree != nil:
					a.renderIUINode(key, origin, snap.Tree, "0", t)
					if snap.Err != "" {
						ui.Text(snap.Err).Style(s.FontSize(textSize(textInterface, 0)*0.85), s.TextColor(s.Palette.Danger))
					}
				case snap.Streaming || snap.Err == "":
					markdown.DefaultCodeBlock(b)
				default:
					markdown.DefaultCodeBlock(b)
					ui.Text(snap.Err).Style(s.FontSize(textSize(textInterface, 0)*0.85), s.TextColor(s.Palette.Danger))
				}
			})
	})
}

func (a *App) renderIUINode(key iui.BlockKey, origin chatFileOrigin, n *iui.VNode, path string, t *ui.Theme) {
	if n == nil {
		return
	}
	ctrlPath := path
	if n.Key != "" {
		ctrlPath = path + ":k:" + n.Key
	}
	ctrlID := fmt.Sprintf("iui:%s:%s:%d:%s", key.ChatID, key.ItemID, key.Ordinal, ctrlPath)

	switch n.Kind {
	case iui.KindStack:
		gap := iuiGap(n.Gap)
		align := iuiAlign(n.Align)
		var el ui.Element
		if n.Direction == "row" {
			el = ui.Row().Key(ctrlID).Style(s.Width(s.Fill), s.Gap(gap), s.Align(align))
			if n.Wrap {
				el.Style(s.Wrap(true))
			}
		} else {
			el = ui.Column().Key(ctrlID).Style(s.Width(s.Fill), s.Gap(gap), s.Align(align))
		}
		el.Children(func() {
			for i, ch := range n.Children {
				wrapStyle := s.Of(jui.ListItemMotion(i))
				if n.Direction != "row" {
					wrapStyle = s.Of(wrapStyle, s.Width(s.Fill))
				}
				ui.Box().Style(wrapStyle).Children(func() {
					a.renderIUINode(key, origin, ch, fmt.Sprintf("%s.%d", ctrlPath, i), t)
				})
			}
		})

	case iui.KindGrid:
		cols := max(1, min(4, n.Cols))
		ui.Box().Key(ctrlID).Style(
			s.Width(s.Fill),
			s.Columns(s.Repeat(cols, s.Fr(1))),
			s.Align(s.Stretch),
			s.Gap(iuiGap(n.Gap)),
		).Children(func() {
			for i, ch := range n.Children {
				ui.Column().Style(jui.ListItemMotion(i), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
					a.renderIUINode(key, origin, ch, fmt.Sprintf("%s.%d", ctrlPath, i), t)
				})
			}
		})

	case iui.KindCard:
		ui.Column().Key(ctrlID).Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Padding(jui.Space12, jui.Space16),
			s.Gap(iuiGap(n.Gap)),
			s.Radius(jui.RadiusMD),
			s.Background(jui.RaisedSurface(t)),
			s.BorderWidth(0.5),
			s.BorderColor(s.Palette.Border),
		).Children(func() {
			if n.Title != "" || n.Subtitle != "" {
				ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight)).Children(func() {
					if n.Title != "" {
						ui.Text(n.Title).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text))
					}
					if n.Subtitle != "" {
						ui.Text(n.Subtitle).Style(s.FontSize(textSize(textInterface, 0)*0.92), s.TextColor(s.Palette.TextMuted))
					}
				})
			}
			for i, ch := range n.Children {
				ui.Box().Style(jui.ListItemMotion(i), s.Width(s.Fill)).Children(func() {
					a.renderIUINode(key, origin, ch, fmt.Sprintf("%s.%d", ctrlPath, i), t)
				})
			}
		})

	case iui.KindTabs:
		var tabs []*iui.VNode
		for _, ch := range n.Children {
			if ch != nil && ch.Kind == iui.KindTab {
				tabs = append(tabs, ch)
			}
		}
		if len(tabs) == 0 {
			return
		}
		labels := make([]string, len(tabs))
		activeIdx := 0
		for i, tab := range tabs {
			lbl := tab.Title
			if lbl == "" {
				lbl = tab.Label
			}
			if lbl == "" {
				lbl = tab.Value
			}
			labels[i] = lbl
			if n.Value != "" && (tab.Value == n.Value || lbl == n.Value) {
				activeIdx = i
			}
		}
		selIdx := a.iuiIntSig(key, ctrlPath, activeIdx)
		ui.Column().Key(ctrlID).Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
			tc := ui.Tabs(selIdx, labels...)
			tc.OnChange(func() {
				if n.HandlerID == "" {
					return
				}
				idx := selIdx.Peek()
				if idx >= 0 && idx < len(tabs) {
					val := tabs[idx].Value
					if val == "" {
						val = labels[idx]
					}
					a.dispatchUIBlock(key, n.HandlerID, val)
				}
			})
			panels := make([]func(), len(tabs))
			for i, tab := range tabs {
				tabCopy := tab
				idx := i
				panels[i] = func() {
					ui.Column().Style(jui.PageInMotion(), s.Width(s.Fill), s.Gap(iuiGap(tabCopy.Gap))).Children(func() {
						for j, ch := range tabCopy.Children {
							a.renderIUINode(key, origin, ch, fmt.Sprintf("%s.t%d.%d", ctrlPath, idx, j), t)
						}
					})
				}
			}
			ui.TabPanels(selIdx, panels...)
		})

	case iui.KindTab:
		for i, ch := range n.Children {
			a.renderIUINode(key, origin, ch, fmt.Sprintf("%s.%d", ctrlPath, i), t)
		}

	case iui.KindCollapsible:
		initOpen := false
		if n.Open != nil {
			initOpen = *n.Open
		}
		openSig := a.iuiBoolSig(key, ctrlPath, initOpen)
		title := n.Title
		if title == "" {
			title = "详情"
		}
		el := ui.Collapsible(title, openSig, func() {
			ui.Column().Style(jui.AccordionContentMotion(), s.Width(s.Fill), s.Gap(iuiGap(n.Gap)), s.Padding(jui.Space4, 0)).Children(func() {
				for i, ch := range n.Children {
					a.renderIUINode(key, origin, ch, fmt.Sprintf("%s.%d", ctrlPath, i), t)
				}
			})
		}).Key(ctrlID)
		el.OnChange(func() {
			if n.HandlerID != "" {
				a.dispatchUIBlock(key, n.HandlerID, openSig.Peek())
			}
		})

	case iui.KindDivider:
		jui.Hairline(s.Palette.Border, false)

	case iui.KindHeading:
		var delta float32 = 2
		switch n.Level {
		case 1:
			delta = 4
		case 2:
			delta = 2
		case 3:
			delta = 1
		default:
			delta = 0
		}
		ui.Text(n.Text).Key(ctrlID).Style(
			s.Font(a.fontFamily(fontBody)),
			s.FontSize(textSize(textBody, delta)),
			s.FontWeight(600),
			s.TextColor(iuiToneColor(n.Tone, t)),
		)

	case iui.KindText:
		sz := textSize(textBody, 0)
		switch n.Size {
		case "xs":
			sz = textSize(textInterface, -1)
		case "sm":
			sz = textSize(textInterface, 0)
		case "lg":
			sz = textSize(textBody, 2)
		}
		font := a.fontFamily(fontBody)
		if n.Mono {
			font = "monospace"
		}
		ui.Text(n.Text).Key(ctrlID).Style(
			s.Font(font),
			s.FontSize(sz),
			s.TextColor(iuiToneColor(n.Tone, t)),
		)

	case iui.KindBadge:
		fg := iuiToneColor(n.Tone, t)
		bg := fg.Mix(t.Background, 0.90)
		if n.Tone == "default" || n.Tone == "muted" {
			bg = t.SurfaceHover
		}
		ui.Row().Key(ctrlID).Style(
			s.AlignSelf(s.Start),
			s.Align(s.Center),
			s.NoShrink(true),
			s.Padding(jui.Space4, jui.Space8),
			s.Radius(jui.RadiusXS),
			s.Background(bg),
			s.BorderWidth(0.5),
			s.BorderColor(fg.Alpha(0.28)),
		).Children(func() {
			ui.Text(n.Text).Style(s.FontSize(textSize(textInterface, 0)*0.9), s.TextColor(fg), s.NoWrap(true))
		})

	case iui.KindMetric:
		ui.Column().Key(ctrlID).Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Padding(jui.Space12, jui.Space12),
			s.Gap(jui.Space4),
			s.Radius(jui.RadiusSM),
			s.Background(t.Surface),
			s.BorderWidth(0.5),
			s.BorderColor(t.Border),
		).Children(func() {
			if n.Label != "" {
				ui.Text(n.Label).Style(s.FontSize(textSize(textInterface, 0)*0.9), s.TextColor(t.TextMuted), s.SingleLine(true))
			}
			ui.Text(n.Value).Style(
				s.Font("monospace"),
				s.FontSize(textSize(textBody, 4)),
				s.FontWeight(600),
				s.TextColor(iuiToneColor(n.Tone, t)),
				s.SingleLine(true),
			)
			if n.Delta != "" {
				ui.Text(n.Delta).Style(s.FontSize(textSize(textInterface, 0)*0.9), s.TextColor(iuiToneColor(n.Tone, t)), s.SingleLine(true))
			}
		})

	case iui.KindProgress:
		frac := float64(0)
		if n.MaxValue > 0 {
			frac = max(0, min(1, n.NumValue/n.MaxValue))
		}
		ui.Column().Key(ctrlID).Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
			if n.Label != "" {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					ui.Text(n.Label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(t.TextMuted))
					ui.Spacer()
					ui.Text(fmt.Sprintf("%d%%", int(math.Round(frac*100)))).Style(s.Font("monospace"), s.FontSize(textSize(textInterface, 0)*0.9), s.TextColor(t.TextMuted))
				})
			}
			ui.ProgressBar(frac).Style(s.Width(s.Fill))
		})

	case iui.KindMarkdown:
		// Plain options with empty Code map so nested `ui` blocks never recurse.
		fontSize := textSize(textBody, 0)
		o := &markdown.Options{
			Theme: &markdown.Theme{
				Font:     a.fontFamily(fontBody),
				FontSize: fontSize,
				CodeFont: "monospace",
				CodeSize: markdownCodeSize(fontSize),
			},
			Code: map[string]func(*markdown.CodeBlockView){},
		}
		markdown.View(n.Text, o)

	case iui.KindCode:
		ui.Column().Key(ctrlID).Style(
			s.Width(s.Fill),
			s.Padding(jui.Space8, jui.Space12),
			s.Gap(jui.Space4),
			s.Radius(jui.RadiusSM),
			s.Background(t.Surface),
			s.BorderWidth(0.5),
			s.BorderColor(t.Border),
		).Children(func() {
			if n.Lang != "" {
				ui.Text(n.Lang).Style(s.FontSize(textSize(textInterface, 0)*0.82), s.TextColor(t.TextMuted))
			}
			ui.Text(n.Text).Style(s.Font("monospace"), s.FontSize(markdownCodeSize(textSize(textBody, 0))), s.TextColor(t.Text))
		})

	case iui.KindTable:
		a.renderIUITable(key, ctrlID, ctrlPath, n, t)

	case iui.KindChart:
		a.renderIUIChart(ctrlID, n, t)

	case iui.KindButton:
		label := n.Label
		if label == "" {
			label = "操作"
		}
		var btn ui.Element
		switch n.Variant {
		case "primary":
			btn = ui.PrimaryButton(label)
		case "ghost":
			btn = ui.ButtonBase().Style(
				s.Padding(jui.Space4, jui.Space12), s.Radius(jui.RadiusSM),
				s.Hover(s.Background(t.SurfaceHover)),
				s.Pressed(s.Background(t.SurfacePressed)),
				s.Disabled(s.Opacity(0.4)),
			).Children(func() {
				ui.Text(label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(t.Text))
			})
		case "danger":
			btn = ui.ButtonBase().Style(
				s.Padding(jui.Space4, jui.Space12), s.Radius(jui.RadiusSM),
				s.Background(t.Danger.Mix(t.Background, 0.90)),
				s.BorderWidth(0.5), s.BorderColor(t.Danger.Alpha(0.4)),
				s.Hover(s.Background(t.Danger.Mix(t.Background, 0.82))),
				s.Disabled(s.Opacity(0.4)),
			).Children(func() {
				ui.Text(label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(t.Danger))
			})
		default:
			btn = ui.Button(label)
		}
		btn.Key(ctrlID).Style(s.NoShrink(true)).Disabled(n.Disabled).OnClick(func() {
			if n.HandlerID != "" {
				a.dispatchUIBlock(key, n.HandlerID, nil)
			}
		})

	case iui.KindSlider:
		valSig := a.iuiFloatSig(key, ctrlPath, n.NumValue)
		ui.Column().Key(ctrlID).Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				if n.Label != "" {
					ui.Text(n.Label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(t.Text))
				}
				ui.Spacer()
				ui.Text(formatIUINumber(valSig.Get())).Style(s.Font("monospace"), s.FontSize(textSize(textInterface, 0)), s.TextColor(t.TextMuted))
			})
			var slider ui.Element
			if n.Step > 0 {
				slider = ui.StepSlider(valSig, n.Min, n.Max, n.Step)
			} else {
				slider = ui.Slider(valSig, n.Min, n.Max)
			}
			slider.Style(s.Width(s.Fill)).Disabled(n.Disabled).OnChange(func() {
				if n.HandlerID != "" {
					a.dispatchUIBlock(key, n.HandlerID, valSig.Peek())
				}
			})
		})

	case iui.KindToggle:
		boolSig := a.iuiBoolSig(key, ctrlPath, n.Checked)
		ui.Switch(boolSig, n.Label).Key(ctrlID).Disabled(n.Disabled).OnChange(func() {
			if n.HandlerID != "" {
				a.dispatchUIBlock(key, n.HandlerID, boolSig.Peek())
			}
		})

	case iui.KindCheckbox:
		boolSig := a.iuiBoolSig(key, ctrlPath, n.Checked)
		ui.Checkbox(boolSig, n.Label).Key(ctrlID).Disabled(n.Disabled).OnChange(func() {
			if n.HandlerID != "" {
				a.dispatchUIBlock(key, n.HandlerID, boolSig.Peek())
			}
		})

	case iui.KindSegmented:
		if len(n.Options) == 0 {
			return
		}
		labels := make([]string, len(n.Options))
		activeIdx := 0
		for i, opt := range n.Options {
			labels[i] = opt.Label
			if opt.Value == n.Value {
				activeIdx = i
			}
		}
		idxSig := a.iuiIntSig(key, ctrlPath, activeIdx)
		ui.Column().Key(ctrlID).Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
			if n.Label != "" {
				ui.Text(n.Label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(t.TextMuted))
			}
			ui.Segmented(idxSig, labels...).OnChange(func() {
				if n.HandlerID == "" {
					return
				}
				idx := idxSig.Peek()
				if idx >= 0 && idx < len(n.Options) {
					a.dispatchUIBlock(key, n.HandlerID, n.Options[idx].Value)
				}
			})
		})

	case iui.KindSelect:
		if len(n.Options) == 0 {
			return
		}
		values := make([]string, len(n.Options))
		labelMap := make(map[string]string, len(n.Options))
		for i, opt := range n.Options {
			values[i] = opt.Value
			labelMap[opt.Value] = opt.Label
		}
		valSig := a.iuiStringSig(key, ctrlPath, n.Value)
		ui.Column().Key(ctrlID).Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
			if n.Label != "" {
				ui.Text(n.Label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(t.TextMuted))
			}
			ui.SelectNamed(valSig, values, func(v string) string {
				if l, ok := labelMap[v]; ok {
					return l
				}
				return v
			}).Disabled(n.Disabled).OnChange(func() {
				if n.HandlerID != "" {
					a.dispatchUIBlock(key, n.HandlerID, valSig.Peek())
				}
			})
		})

	case iui.KindInput:
		strSig := a.iuiStringSig(key, ctrlPath, n.Value)
		ui.Column().Key(ctrlID).Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
			if n.Label != "" {
				ui.Text(n.Label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(t.TextMuted))
			}
			inp := ui.TextInput(strSig).Placeholder(n.Placeholder)
			inp.OnChange(func() {
				if !inp.Composing() && n.HandlerID != "" {
					a.dispatchUIBlock(key, n.HandlerID, strSig.Peek())
				}
			})
			inp.Style(s.Width(s.Fill), s.FontSize(textSize(textInterface, 0))).Disabled(n.Disabled)
		})
	}
}

func (a *App) renderIUITable(key iui.BlockKey, ctrlID, ctrlPath string, n *iui.VNode, t *ui.Theme) {
	if len(n.Columns) == 0 {
		return
	}
	cols := make([]ui.TableColumn, len(n.Columns))
	for i, c := range n.Columns {
		align := s.Start
		switch c.Align {
		case "center":
			align = s.Center
		case "end":
			align = s.End
		}
		cols[i] = ui.TableColumn{
			Title:    c.Title,
			ID:       c.Key,
			Width:    float32(c.Width),
			Align:    align,
			Sortable: n.Sortable || c.Sortable,
		}
	}
	sortSig := a.iuiSortSig(key, ctrlPath)
	type indexedRow struct {
		id  int
		row map[string]any
	}
	rows := make([]indexedRow, len(n.Rows))
	for i, r := range n.Rows {
		rows[i] = indexedRow{id: i, row: r}
	}
	order := sortSig.Get()
	if order.Column != "" {
		sort.SliceStable(rows, func(i, j int) bool {
			va, vb := rows[i].row[order.Column], rows[j].row[order.Column]
			cmp := compareTableVals(va, vb)
			if order.Descending {
				return cmp > 0
			}
			return cmp < 0
		})
	}

	height := float32(min(360, max(96, 36+len(rows)*30)))
	tb := ui.Table(rows, func(r indexedRow) int { return r.id }, cols, func(r indexedRow, col int) {
		val := r.row[cols[col].ID]
		ui.Text(formatTableCell(val)).Style(s.FontSize(textSize(textInterface, 0)*0.94), s.TextColor(t.Text), s.SingleLine(true))
	})
	tb.RowHeight(30).Sort(sortSig).Key(ctrlID).Style(
		s.Width(s.Fill),
		s.Height(height),
		s.Radius(jui.RadiusSM),
		s.BorderWidth(0.5),
		s.BorderColor(t.Border),
		s.Background(jui.RaisedSurface(t)),
	)
}

func (a *App) renderIUIChart(ctrlID string, n *iui.VNode, t *ui.Theme) {
	if len(n.Data) == 0 || len(n.Series) == 0 {
		return
	}
	labels := make([]string, len(n.Data))
	seriesVals := make([][]float64, len(n.Series))
	var allVals []float64
	for i, d := range n.Data {
		labels[i] = fmt.Sprint(d[n.XKey])
	}
	for si, ser := range n.Series {
		vals := make([]float64, len(n.Data))
		for i, d := range n.Data {
			v := toFloat(d[ser.Key])
			vals[i] = v
			if !math.IsNaN(v) {
				allVals = append(allVals, v)
			}
		}
		seriesVals[si] = vals
	}
	lo, hi := chart.Extent(allVals...)
	if n.ChartType == "bar" || n.ChartType == "area" {
		lo = min(lo, 0)
	}
	if hi <= lo {
		hi = lo + 1
	}
	x := chart.NewBand(labels...).Padding(jui.SpaceNone, jui.SpaceNone)
	y := chart.NewLinear(lo, hi).Nice(4)

	palette := []s.Color{t.Accent, t.Success, t.Warning, t.Danger, t.TextMuted}
	seriesColor := func(si int, tone string) s.Color {
		if tone != "" {
			return iuiToneColor(tone, t)
		}
		return palette[si%len(palette)]
	}

	ui.Column().Key(ctrlID).Style(
		s.Width(s.Fill),
		s.Padding(jui.Space12, jui.Space12),
		s.Gap(jui.Space8),
		s.Radius(jui.RadiusSM),
		s.Background(jui.RaisedSurface(t)),
		s.BorderWidth(0.5),
		s.BorderColor(t.Border),
	).Children(func() {
		if n.Title != "" || len(n.Series) > 1 {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.Space12), s.Wrap(true)).Children(func() {
				if n.Title != "" {
					ui.Text(n.Title).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(t.Text))
				}
				ui.Spacer()
				if len(n.Series) > 1 {
					for si, ser := range n.Series {
						col := seriesColor(si, ser.Tone)
						lbl := ser.Label
						if lbl == "" {
							lbl = ser.Key
						}
						ui.Row().Style(s.Align(s.Center), s.Gap(jui.Space4)).Children(func() {
							ui.Box().Style(s.Width(8), s.Height(8), s.Radius(jui.RadiusXS), s.Background(col))
							ui.Text(lbl).Style(s.FontSize(textSize(textInterface, 0)*0.85), s.TextColor(t.TextMuted), s.SingleLine(true))
						})
					}
				}
			})
		}

		// Keep axis ticks sparse when there are many points.
		bottomTicks := x.Ticks()
		if len(bottomTicks) > 8 {
			step := int(math.Ceil(float64(len(bottomTicks)) / 8))
			sparse := make([]chart.Tick, 0, 8)
			for i := 0; i < len(bottomTicks); i += step {
				sparse = append(sparse, bottomTicks[i])
			}
			bottomTicks = sparse
		}

		chart.Plot(chart.Axes{Left: y.Ticks(4), Bottom: bottomTicks, Gap: 6}, func(area ui.Element) {
			yTicks := y.Ticks(4)
			area.Draw(func(p *ui.Painter, r ui.Rect) {
				gridColor := t.Border.Alpha(0.55)
				for _, tk := range yTicks {
					py := chart.Y(r, tk.At)
					p.Line(r.X, py, r.X+r.W, py, 1, gridColor)
				}
				if n.ChartType == "line" || n.ChartType == "area" {
					xs := make([]float32, len(n.Data))
					for i := range n.Data {
						xs[i] = x.At(i)
					}
					for si, ser := range n.Series {
						col := seriesColor(si, ser.Tone)
						ys := make([]float32, len(seriesVals[si]))
						for i, v := range seriesVals[si] {
							if math.IsNaN(v) {
								ys[i] = float32(math.NaN())
							} else {
								ys[i] = y.At(v)
							}
						}
						if n.ChartType == "area" {
							p.FillPath(chart.Area(r, xs, nil, ys, chart.CurveMonotone), col.Alpha(0.16))
						}
						p.StrokePath(chart.Line(r, xs, ys, chart.CurveMonotone), 2, col)
					}
				}
			})
			if n.ChartType == "bar" {
				ns := len(n.Series)
				for i := range n.Data {
					band := x.Band(i)
					slot := (band.Hi - band.Lo) / float32(ns)
					for si, ser := range n.Series {
						v := seriesVals[si][i]
						if math.IsNaN(v) {
							continue
						}
						sub := chart.Span{Lo: band.Lo + float32(si)*slot, Hi: band.Lo + float32(si+1)*slot}
						if ns > 1 {
							pad := slot * 0.08
							sub.Lo += pad
							sub.Hi -= pad
						}
						chart.Rect(sub, y.Span(0, v)).Style(s.Background(seriesColor(si, ser.Tone)), s.Radius(jui.RadiusXS))
					}
				}
			}
		}).Style(s.Width(s.Fill), s.Height(float32(n.Height)))
	})
}

func iuiGap(tok string) float32 {
	switch tok {
	case "xs":
		return 4
	case "md":
		return 12
	case "lg":
		return 16
	default:
		return 8
	}
}

func iuiAlign(tok string) s.Alignment {
	switch tok {
	case "start":
		return s.Start
	case "center":
		return s.Center
	case "end":
		return s.End
	default:
		return s.Stretch
	}
}

func iuiToneColor(tone string, t *ui.Theme) s.Color {
	switch tone {
	case "muted":
		return t.TextMuted
	case "accent":
		return t.Accent
	case "success":
		return t.Success
	case "warning":
		return t.Warning
	case "danger":
		return t.Danger
	default:
		return t.Text
	}
}

func formatIUINumber(v float64) string {
	rounded := math.Round(v*100) / 100
	if math.Trunc(rounded) == rounded {
		return strconv.FormatInt(int64(rounded), 10)
	}
	return strconv.FormatFloat(rounded, 'f', -1, 64)
}

func formatTableCell(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case float64:
		return formatIUINumber(x)
	case string:
		return x
	default:
		return fmt.Sprint(x)
	}
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return math.NaN()
		}
		return f
	default:
		return math.NaN()
	}
}

func compareTableVals(a, b any) int {
	fa, fb := toFloat(a), toFloat(b)
	if !math.IsNaN(fa) && !math.IsNaN(fb) {
		switch {
		case fa < fb:
			return -1
		case fa > fb:
			return 1
		default:
			return 0
		}
	}
	return slices.Compare([]string{formatTableCell(a)}, []string{formatTableCell(b)})
}
