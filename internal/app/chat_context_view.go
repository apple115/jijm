package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

func (a *App) chatContextButton(c *ui.Context, chat *chatState) {
	if chat == nil || a.chatIsRemote(chat) || ChatRoleOf(chat.meta) == ChatRoleBot {
		return
	}
	state := &chat.contextUsage
	state.load(chat.meta.ID)
	label := "上下文"
	if n := len(state.snapshots); n > 0 {
		snapshot := state.snapshots[n-1]
		label = contextPercent(snapshot.UsedTokens, snapshot.MaxTokens)
	}
	actionButton(c, actionNeutral, label, "chat context", "查看会话上下文", false, func() {
		if a.git.open && a.inspector.tab == inspectorContext {
			a.toggleGitPanel()
			return
		}
		if !a.git.open {
			a.git.open = true
			a.inspector.docked = false
		}
		a.selectInspectorTab(inspectorContext)
	})
}

func (a *App) chatContextView(c *ui.Context) {
	chat := a.active()
	if chat == nil {
		return
	}
	t := c.Theme()
	state := &chat.contextUsage
	state.load(chat.meta.ID)
	ui.Scroll(c).Label("chat context panel").FillWidth().Grow(1).MinHeight(0).Padding(12).Children(func() {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			ui.Text(c, "上下文").FontSize(13).FontWeight(600)
			if a.chatIsRemote(chat) {
				ui.Text(c, "此会话在远端运行").FontSize(11).TextColor(t.TextMuted)
				return
			}
			if len(state.snapshots) == 0 {
				ui.Text(c, "等待 Claude Code 返回上下文用量").FontSize(11).TextColor(t.TextMuted)
				return
			}
			latest := len(state.snapshots) - 1
			index := latest
			options := make([]string, 0, len(state.snapshots))
			for i := latest; i >= 0; i-- {
				snapshot := state.snapshots[i]
				label := fmt.Sprintf("第 %d 轮", snapshot.Round)
				if i == latest {
					label += " · 最新"
				} else if i > 0 && snapshot.MaxTokens == state.snapshots[i-1].MaxTokens {
					delta := snapshot.UsedTokens - state.snapshots[i-1].UsedTokens
					if delta != 0 {
						sign := "+"
						if delta < 0 {
							sign, delta = "−", -delta
						}
						label += " · " + sign + contextTokenLabel(delta)
					}
				}
				options = append(options, label)
				if state.selected == snapshot.ID {
					index = i
				}
			}
			snapshot := state.snapshots[index]
			cache := "缓存 —"
			cacheTip := "Claude Code 未报告最近请求的缓存用量"
			if usage := snapshot.APIUsage; usage != nil {
				cache = "缓存 " + contextPercent(usage.CacheRead, usage.Input+usage.CacheCreation+usage.CacheRead)
				cacheTip = fmt.Sprintf("缓存读取 %d · 新输入 %d · 缓存写入 %d", usage.CacheRead, usage.Input, usage.CacheCreation)
			}
			ui.Row(c).AlignItems(ui.Center).Gap(5).FillWidth().Children(func() {
				ui.Text(c, contextTokenLabel(snapshot.UsedTokens)).FontSize(21).FontWeight(650)
				ui.Text(c, "/ "+contextTokenLabel(snapshot.MaxTokens)).FontSize(11).TextColor(t.TextMuted)
				ui.Spacer(c)
				ui.Text(c, cache).FontSize(11).TextColor(t.TextMuted).Tooltip(cacheTip)
			})
			parts := chatContextTiles(snapshot.ContextUsage)
			ui.Row(c).FillWidth().Height(126).Gap(1).Clip().Radius(5).Children(func() {
				drawContextTiles(c, state, parts, 230, 126, true)
			})
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for start := 0; start < len(parts); start += 3 {
					ui.Row(c).FillWidth().Gap(4).Children(func() {
						for _, part := range parts[start:min(start+3, len(parts))] {
							if part.kind == "free" {
								continue
							}
							legend := ui.ButtonBase(c).MinWidth(0).Shrink(1).Padding(1, 2).
								Tooltip(part.tip).Label("图例 " + part.name)
							legend.Children(func() {
								ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
									ui.Box(c).Width(5).Height(5).Radius(1).Shrink(0).Background(contextTileColor(t, part.tone))
									ui.Text(c, part.name).FontSize(10).SingleLine().TextColor(t.TextMuted)
								})
							})
							if legend.Clicked() {
								state.toggleDetail(part.id)
							}
						}
					})
				}
			})
			ui.Row(c).FillWidth().Gap(5).Children(func() {
				option := options[latest-index]
				if ui.Select(c, &option, options).Label("查看请求轮次").MinWidth(0).Grow(1).Changed() {
					for i, label := range options {
						if option == label {
							state.selected = ""
							if i != 0 {
								state.selected = state.snapshots[latest-i].ID
							}
							break
						}
					}
					state.detail = ""
				}
				actionButton(c, actionNeutral, "本轮变化", "context round change", "相对上一份快照", false, func() {
					state.toggleDetail("change")
				})
			})
			if state.detail == "change" {
				notice := "首个已记录的快照"
				if index > 0 {
					delta := snapshot.UsedTokens - state.snapshots[index-1].UsedTokens
					notice = fmt.Sprintf("较上一轮 %+d tokens", delta)
					if snapshot.MaxTokens != state.snapshots[index-1].MaxTokens {
						notice += " · 窗口大小已变化"
					}
				}
				ui.Text(c, notice).FontSize(11).TextColor(t.TextMuted)
			}
			for _, part := range parts {
				if state.detail == part.id {
					ui.Text(c, part.tip).FontSize(11).TextColor(t.TextMuted)
					break
				}
			}
		})
	})
}

func contextTileColor(t *ui.Theme, tone string) ui.Color {
	switch tone {
	case "purple":
		return ui.Hex("#8a66ce")
	case "blue":
		return ui.Hex("#4089be")
	case "green":
		return ui.Hex("#44977b")
	case "indigo":
		return ui.Hex("#626dc4")
	case "orange":
		return ui.Hex("#c87950")
	case "muted":
		return t.TextMuted
	default:
		return t.Accent
	}
}

func drawContextTiles(c *ui.Context, state *chatContextState, parts []chatContextTile, w, h float32, horizontal bool) {
	if len(parts) == 0 {
		return
	}
	t := c.Theme()
	flex := func(element ui.Element, weight float32) {
		element.Grow(weight).MinWidth(0).MinHeight(0).Shrink(0)
		if horizontal {
			element.Width(0).FillHeight()
		} else {
			element.Height(0).FillWidth()
		}
	}
	if len(parts) == 1 {
		part := parts[0]
		color := contextTileColor(t, part.tone)
		strength := float32(0.15)
		if state.detail == part.id {
			strength = 0.28
		}
		tile := ui.ButtonBase(c).Label("上下文 " + part.name).Tooltip(part.tip).
			Background(t.Background.Mix(color, strength)).Radius(4).Clip()
		flex(tile, 1)
		if w >= 48 && h >= 30 {
			tile.Children(func() {
				ui.Column(c).Padding(4).Children(func() {
					ui.Text(c, part.name).FontSize(10).SingleLine().TextColor(t.TextMuted)
					ui.Text(c, contextTokenLabel(part.tokens)).FontSize(11).SingleLine().FontWeight(600)
				})
			})
		}
		if tile.Clicked() {
			state.toggleDetail(part.id)
		}
		return
	}
	total := 0
	for _, part := range parts {
		total += part.tokens
	}
	first, split := parts[0].tokens, 1
	if parts[len(parts)-1].kind == "free" {
		split = len(parts) - 1
		first = total - parts[split].tokens
	} else {
		for split < len(parts)-1 && first+parts[split].tokens/2 < total/2 {
			first += parts[split].tokens
			split++
		}
	}
	ratio := float32(first) / float32(total)
	draw := func(group []chatContextTile, fraction float32) {
		width, height := w, h
		if horizontal {
			width *= fraction
		} else {
			height *= fraction
		}
		nextHorizontal := width >= height
		var box ui.Element
		if nextHorizontal {
			box = ui.Row(c)
		} else {
			box = ui.Column(c)
		}
		flex(box, fraction)
		box.Gap(1).Clip().Children(func() { drawContextTiles(c, state, group, width, height, nextHorizontal) })
	}
	draw(parts[:split], ratio)
	draw(parts[split:], 1-ratio)
}
