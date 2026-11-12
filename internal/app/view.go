package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// View is the window's only view. It speaks in layout and icons: text is
// data (a run's name, an address, a path, terminal output), never prose.
// It draws only; side effects live in hc callbacks and Window.Update.
func (a *App) View(c *ui.Context) {
	a.applyTheme(c)
	a.noteRenderedChat()
	// Deletions confirmed earlier leave once their sidecar closed and the
	// row has been visible long enough; this frame must already draw the
	// list without them.
	a.tickDeletingChats(time.Now())
	a.drainNotices(c)
	// Cmd+V normally reaches the focused composer's OnPaste. With the focus
	// elsewhere the Edit menu's Paste is disabled, so a copied picture went
	// nowhere. A window shortcut keeps the command enabled and lands it on
	// the composer; a focused input still takes the command first, so text
	// paste is untouched.
	c.OnShortcut(ui.Cmd, ui.KeyV, a.pasteClipboardImageKey)
	// Cmd+F opens the conversation's find bar, wherever the focus is.
	c.OnShortcut(ui.Cmd, ui.KeyF, a.openChatSearch)
	// Cmd+K hands the keyboard to the sidebar filter, and Cmd+N starts a
	// conversation in the active chat's project from wherever the focus is.
	// A waiting approval keeps Cmd+N as its deny key. Neither chord is
	// claimed by an editor, a prompt, or the inspector.
	c.OnShortcut(ui.Cmd, ui.KeyK, func() { a.sidebarView().filterFocus = true })
	c.OnShortcut(ui.Cmd, ui.KeyN, a.newChatOrDeny)
	// The older chord keeps working for anyone used to it.
	c.OnShortcut(ui.Cmd|ui.Shift, ui.KeyN, a.newChat)
	// A waiting prompt gets direct keys, so answering it never requires
	// scrolling the transcript or fighting the composer for Enter.
	a.pendingPromptShortcuts(c)
	width, height := c.Size()
	a.constrainSidebar(width)
	ui.Split(c, &a.sidebarWidth, func() { a.sidebar(c) }, func() { a.chatArea(c) }).Fill()
	a.templatesView(c)
	a.projectsView(c)
	a.pathPickerView(c)
	a.settingsView(c)
	a.mobilePairingView(c, width, height)
	a.renameView(c)
	a.confirmDeleteView(c)
	a.workerSendView(c)
	a.imagePreviewView(c)
}

// drainNotices shows queued outcomes once, after the frame that queued
// them. Toasts are the only chrome with sentences: they report a failure.
func (a *App) drainNotices(c *ui.Context) {
	for _, n := range a.notices {
		if n.isErr {
			c.AddToast(ui.Toast{Title: n.text, Type: "error"})
			continue
		}
		c.Toast(n.text)
	}
	a.notices = a.notices[:0]
}

func (a *App) sidebar(c *ui.Context) {
	t := c.Theme()
	ui.Themed(c, sidebarAppearance(t)).Fill().BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Children(func() {
		a.windowCell(c)
		a.sidebarFilterPane(c)
		// One scroll owns the whole list: projects, chats, runs and machines
		// follow each other in normal flow, as the artboard lays the sidebar
		// out. The project pane now carries its own section header.
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Label("sidebar scroll").Children(func() {
			ui.Column(c).FillWidth().Padding(0, 0, 8, 0).Children(func() {
				a.projectChatsPane(c)
				a.runsPane(c)
				a.machinesPane(c)
			})
		})
		a.updatePane(c)
		a.connPane(c)
	})
}

// windowCell is the sidebar's first row, at the window's top edge: the
// traffic lights float over its left end and the wordmark follows them.
// The whole cell drags the window. There is no bottom border, so the
// sidebar reads as one surface under the title bar.
func (a *App) windowCell(c *ui.Context) {
	t := c.Theme()
	// Keep clear of the window controls. In full screen they hide and
	// TitleBar is zero; the wordmark then takes the plain inset.
	bar := c.TitleBar()
	left := bar.Left + 10
	if bar == (ui.TitleBar{}) {
		left = 16
	}
	ui.Row(c).Label("window cell").Height(bandHeight).Padding(0, 10, 0, left).
		Shrink(0).AlignItems(ui.Center).DragWindow().Children(func() {
		ui.Text(c, "jijm").Label("wordmark").FontSize(13).FontWeight(600).TextColor(t.Text)
		ui.Spacer(c)
		// The one always-present way to start a conversation. Cmd+N carries
		// the same action; newChatForProject hands the composer the keyboard
		// once the row exists. The button also anchors the host picker a
		// projectless new chat opens when remote hosts are paired.
		a.newChatButton(c)
	})
}

func (a *App) runsPane(c *ui.Context) {
	t := c.Theme()
	state := a.sidebarView()
	all := sidebarRuns(a.filteredRuns())
	// The section starts folded. A search forces the matching runs into
	// view without overwriting the person's own fold choice.
	forced := cleanName(a.sidebarFilter) != ""
	open := forced || state.runsOpen
	runs := all
	if !open {
		runs = nil
	}
	a.runsShown = runs
	a.selectedShownIdx = -1
	blocked := 0
	for i := range all {
		if open && all[i].ID == a.selectedRun {
			a.selectedShownIdx = i
		}
		if all[i].Status == "blocked" {
			blocked++
		}
	}
	countTip := fmt.Sprintf("共 %d 个运行", len(all))
	if blocked > 0 {
		countTip += fmt.Sprintf("，阻塞 %d 个", blocked)
	}
	foldTip := "点击展开运行"
	if open {
		foldTip = "点击折叠运行"
	}
	a.sidebarSectionHeader(c, "runs section", "运行", sbSectionRuns, len(all), countTip,
		func() {
			if blocked == 0 {
				return
			}
			// The second number is a warning count, not another total: the
			// blocked glyph is what keeps "4 1" from reading as forty-one.
			// It stays in the one ink, not an orange warning triangle.
			sidebarStaticGlyph(c, sbBlocked, 10, 10, t.TextMuted, "", "")
			ui.Text(c, fmt.Sprint(blocked)).FontSize(11).TextColor(t.TextMuted).Font("monospace").
				Label("blocked runs count").Tooltip("阻塞中的运行")
		}, nil, func() { state.runsOpen = !state.runsOpen }, foldTip)
	if !open {
		state.clampNav()
		return
	}
	if len(runs) == 0 {
		label, text := "no runs", "暂无运行"
		if cleanName(a.sidebarFilter) != "" {
			label, text = "no matching runs", "无匹配运行"
		}
		ui.Text(c, text).Label(label).FontSize(12).TextColor(t.TextMuted).Padding(4, 16, 8, 16).Shrink(0)
		state.clampNav()
		return
	}
	for i := range runs {
		state.nav = append(state.nav, sidebarNavItem{runID: runs[i].ID})
	}
	state.clampNav()
	// The list is exactly its content: the sidebar scroll above owns
	// overflow, so runs never scroll inside the scrolling sidebar. Its own
	// choice is off: the rows paint the one shared selection look below.
	a.runsList.Selected = nil
	list := ui.List(c, &a.runsList, len(runs)).Label("sidebar runs").FillWidth().
		Height(float32(len(runs)) * sidebarRowHeight)
	list.Rows(func(row ui.ListRow) {
		a.runRow(row.Context, runs[row.Index])
	})
	if list.Changed() {
		a.chooseSelectedRun()
	}
}

func (a *App) runRow(c *ui.Context, r Run) {
	t := c.Theme()
	state := a.sidebarView()
	selected := r.ID == a.selectedRun
	navCursor := state.navAt(sidebarNavItem{runID: r.ID})
	_, weight := sidebarRowLook(t, selected, false)
	var status sidebarGlyphLayers
	statusFade := true
	b := ui.ButtonBase(c).FillWidth().Height(sidebarRowHeight).Padding(1, 16).Radius(6).
		Gap(8).AlignItems(ui.Center).Label("run row " + r.Title()).Tooltip(statusTip(r)).
		Children(func() {
			if r.Status == "working" {
				sidebarWorkingGlyph(c, sbWorking, sidebarIconCell, sidebarIconCell,
					t.TextMuted, "run icon "+r.ID, statusTip(r), "row:"+r.ID)
				statusFade = false
			} else if frames, show := sidebarRunStatusMark(r); show {
				status = sidebarGlyph(c, frames, sidebarIconCell, sidebarIconCell,
					t.TextMuted, "run icon "+r.ID, statusTip(r))
			} else {
				// A finished or idle run reports nothing; the empty cell keeps
				// the title aligned with rows that do have something to say.
				ui.Box(c).Width(sidebarIconCell).Height(sidebarIconCell).Shrink(0).
					Label("run status " + r.ID)
			}
			ui.Column(c).Gap(0).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, r.Title()).FontSize(12).FontWeight(weight).TextColor(t.Text).
						SingleLine().Grow(1).MinWidth(0)
					if r.Terminal != "" {
						terminalChip(c, r.Terminal)
					}
				})
				if r.Cwd != "" {
					ui.Text(c, r.Cwd).FontSize(10).TextColor(t.TextMuted).
						Font("monospace").SingleLine().Tooltip(r.Cwd)
				}
			})
			if p, mismatch := a.projectMismatch(r); mismatch {
				ui.Icon(c, sbError.rest).FontSize(11).TextColor(t.TextMuted).
					Tooltip("不属于项目 " + p.Name)
			}
		})
	if statusFade {
		status.fade(b, "run-status", b.Hovered())
	}
	bg, _ := sidebarRowLook(t, selected, b.Hovered())
	if bg != ui.Transparent {
		b.Background(bg)
	}
	if navCursor {
		b.BorderWidth(0.5).BorderColor(t.Accent)
	}
	if b.Clicked() {
		a.revealRunInChat(r.ID)
	}
}

func (a *App) machinesPane(c *ui.Context) {
	t := c.Theme()
	a.sidebarSectionHeader(c, "machines section", "机器", sbSectionMachines, len(a.machines),
		fmt.Sprintf("共 %d 台机器", len(a.machines)), nil, nil, nil, "")
	if len(a.machines) == 0 {
		// An empty section says why: a dead heading leaves the person
		// guessing whether hc is down or nothing was ever configured.
		ui.Row(c).Gap(8).Padding(2, 16, 6, 16).Shrink(0).Children(func() {
			reason := a.machinesEmptyReason()
			ui.Text(c, "没有机器").Label("没有机器").FontSize(12).TextColor(t.TextMuted)
			ui.Text(c, reason).Label(reason).FontSize(11).
				TextColor(t.TextMuted).SingleLine()
		})
		return
	}
	// Same as runs: size to content, and let the sidebar scroll overflow.
	list := ui.List(c, &a.machinesList, len(a.machines)).Label("sidebar machines").FillWidth().
		Height(float32(len(a.machines)) * sidebarRowHeight)
	list.Rows(func(row ui.ListRow) {
		a.machineRow(row.Context, a.machines[row.Index])
	})
}

// machineRow is one machine. The whole row opens its template dialog, so
// a click always has a result, connected or not; the status dot and the
// state word say why an unavailable machine cannot be reached.
func (a *App) machineRow(c *ui.Context, m Machine) {
	t := c.Theme()
	frames, size := sbSectionMachines, float32(14)
	if m.Local {
		frames, size = sbPlugIcon, 12
	}
	row := ui.Row(c).FillWidth().Height(sidebarRowHeight).AlignItems(ui.Center)
	var b ui.Element
	var mark sidebarGlyphLayers
	row.Children(func() {
		b = ui.ButtonBase(c).Grow(1).MinWidth(0).Height(sidebarRowHeight).Padding(0, 16).
			Radius(6).Gap(8).Label("machine " + m.Name).Tooltip(machineTip(m)).
			Children(func() {
				mark = sidebarGlyph(c, frames, size, sidebarIconCell, t.TextMuted,
					"machine icon "+m.Name, machineStateLabel(m.State))
				ui.Text(c, m.Name).FontSize(12).SingleLine().MinWidth(0).Grow(1)
				if a.sidebarWidth >= defaultSidebarWidth {
					ui.Text(c, machineStateLabel(m.State)).FontSize(10).
						TextColor(machineColor(t, m)).SingleLine().Tooltip(machineTip(m))
				}
				issue, color, tip := a.machineTemplateButton(t, m)
				ui.Box(c).Width(sidebarIconCell).Height(sidebarIconCell).Shrink(0).Center().
					Label("templates " + m.Name).Tooltip(tip).Children(func() {
					ui.Icon(c, issue).FontSize(12).TextColor(color)
				})
				ui.Icon(c, iconDot).FontSize(6).TextColor(machineColor(t, m)).Tooltip(machineTip(m))
			})
	})
	mark.fade(b, "machine-mark", b.Hovered())
	if b.Hovered() {
		row.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.openTemplates(machineTemplateKey(m))
	}
}

func (a *App) machinesEmptyReason() string {
	if a.hc == nil || !a.conn.Connected() {
		return "hc 未连接"
	}
	return "尚未配置机器"
}

func (a *App) connPane(c *ui.Context) {
	t := c.Theme()
	label, color, hint := a.connStatus(t)
	tip := label
	if hint != "" {
		tip += "\n" + hint
	}
	b := ui.ButtonBase(c).FillWidth().Padding(8, 14).Gap(8).Label("hc status").Tooltip(tip).Children(func() {
		if a.conn.RPC == hc.Connecting || a.conn.Events == hc.Connecting {
			a.spinner(c, "conn", color)
		} else if a.conn.Connected() {
			ui.Icon(c, sbPlugIcon.rest).FontSize(12).TextColor(color)
		} else {
			ui.Icon(c, sbPlugOffIcon.rest).FontSize(12).TextColor(color)
		}
		ui.Spacer(c)
		ui.Icon(c, iconDot).FontSize(5).TextColor(color)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() && hint != "" {
		a.notify(label+"："+hint, true)
	}
}

func (a *App) connStatus(t *ui.Theme) (label string, color ui.Color, hint string) {
	label, hint = a.connHint()
	switch {
	case a.conn.Connected():
		color = t.TextMuted
	case a.conn.Err != nil:
		color = t.Danger
	default:
		color = t.Warning
	}
	return label, color, hint
}

// connHint is the connection's meaning for the plug's tooltip and toast.
func (a *App) connHint() (label, hint string) {
	if a.conn.Connected() {
		return "hc", ""
	}
	if errors.Is(a.conn.Err, hc.ErrHCPath) {
		if a.hcResolveErr != nil {
			return "hc", a.hcResolveErr.Error()
		}
		return "hc", "未安装 hc；安装 herdr-core 后重启 jijm"
	}
	if a.conn.Err != nil {
		return "hc", a.conn.Err.Error()
	}
	return "hc", "在终端运行 hc server start"
}

func (a *App) chatArea(c *ui.Context) {
	t := c.Theme()
	// The question cards below re-mark this frame when a free-text field
	// holds the keyboard under an input method. Shortcuts read the last
	// frame's answer, so it must start clear.
	if chat := a.active(); chat != nil {
		chat.composer.questionComposing = false
	}
	ui.Column(c).Fill().Children(func() {
		a.topBar(c)
		ui.Row(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Label("chat pane").Grow(1).MinWidth(0).FillHeight().Clip().Children(func() {
				// Rows and keys are one memoized pass (chat_rows.go), reused
				// until the active chat's items change, and the keys belong to
				// this frame: the List asks Key again while it lays out and
				// while it looks for its anchor, and those lookups must see
				// the rows drawn here, not a later chat event's.
				rows, keys := a.activeChatRowsAndKeys()
				anchors := a.chatNavigationAnchors(rows)
				a.chatList.Key = func(i int) any { return keys[i] }
				if a.chatSearch.open {
					a.chatSearchBar(c, rows)
				}
				if len(rows) == 0 {
					// The empty state is not a list child: a List's children
					// start under its rows, so the guidance would hang from the
					// top of the pane. A filling wrapper centers it in the space
					// the conversation will occupy.
					ui.Column(c).Label("chat messages").Grow(1).FillWidth().MinHeight(0).
						Center().Gap(10).Children(func() {
						ui.Icon(c, iconChat).FontSize(28).TextColor(t.TextMuted).Label("empty chat")
						ui.Text(c, "输入消息开始，或用 / 查看命令").FontSize(12).
							TextColor(t.TextMuted)
					})
				} else {
					ui.List(c.Key("chat-messages:"+a.activeChatID), &a.chatList, len(rows), func(i int) {
						ui.Column(c).FillWidth().MaxWidth(chatContentWidth).Margin(0, ui.Auto).Children(func() {
							row := rows[i]
							if len(row.tools) > 0 {
								a.toolGroup(c, row)
								return
							}
							item := row.item
							switch item.Kind {
							case ChatUser:
								a.userMessage(c, item)
							case ChatAssistant:
								a.assistantMessage(c, item)
							case ChatTool:
								a.toolMessage(c, item)
							case ChatNotice:
								a.noticeMessage(c, item)
							case ChatPermission:
								a.permissionMessage(c, item)
							case ChatRun:
								if r, ok := a.runByID(item.RunID); ok {
									a.runCard(c, r)
								}
							}
						})
					}).Label("chat messages").Grow(1).FillWidth().
						Padding(18, chatMessagePadding, 8, chatMessagePadding).Gap(chatMessageGap).Children(func() {
						a.chatNavigationView(c, anchors)
					})
				}
				a.pendingPromptStrip(c)
				a.outboxStrip(c)
				a.composer(c)
				a.shellEntry(c)
				a.shellDrawerView(c)
			})
			if a.git.open {
				a.inspectorDivider(c)
				a.inspectorView(c)
			}
		})
	})
	a.newWorkerView(c)
}

// topBar is the window's own title bar: one 52px toolbar over the chat
// and inspector columns, with the native traffic lights floating over
// the sidebar beside it. Empty toolbar room drags the window; the
// buttons inside keep their clicks.
func (a *App) topBar(c *ui.Context) {
	t := c.Theme()
	bar := ui.Row(c).Label("window toolbar").Height(bandHeight).Shrink(0).FillWidth().AlignItems(ui.Stretch).
		Background(raisedSurface(t)).DragWindow()
	// The bottom hairline is painted, not laid out: as a border it would
	// make the zones half a pixel shorter than the band.
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		var path ui.Path
		path.MoveTo(r.X, r.Y+r.H-0.25).LineTo(r.X+r.W, r.Y+r.H-0.25)
		p.StrokePath(&path, 0.5, t.Border)
	})
	bar.Children(func() {
		a.chatHeader(c)
		if a.git.open {
			a.toolbarDivider(c)
			a.inspectorTabs(c)
		}
	})
}

// toolbarDivider is the toolbar's cell over the inspector divider: the
// same six pixels and the same hairline, so the two columns read as one
// line from the window's top to its bottom.
func (a *App) toolbarDivider(c *ui.Context) {
	t := c.Theme()
	ui.Box(c).Width(inspectorDividerWidth).Shrink(0).Center().Children(func() {
		hairline(c, t.Border, true)
	})
}

// chatHeader is the toolbar's chat zone: the orchestrator's state, the
// active chat, and the actions that belong to both columns. The toolbar
// owns the bottom hairline; the zone only fills its share of the band.
func (a *App) chatHeader(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Label("chat header").Gap(8).Padding(0, 20).Grow(1).MinWidth(0).AlignItems(ui.Center).
		Children(func() {
			a.orchIcon(c)
			chat := a.active()
			if chat != nil {
				ui.Text(c, chat.meta.Title).FontSize(13).FontWeight(600).TextColor(t.Text).
					SingleLine().Grow(1).Tooltip(chat.meta.Title)
			} else {
				ui.Spacer(c)
			}
			inspectorColor := t.TextMuted
			if a.git.open {
				inspectorColor = t.Accent
			}
			// The inspector also holds the Browser, which needs no hc; Git and
			// Files show their own error or empty state when it is absent.
			iconButtonTinted(c, iconPanelRight, "toggle inspector", "右侧检查器", inspectorColor,
				false, a.toggleGitPanel)
			restartTip := "重启编排器"
			if a.orch != nil {
				restartTip = "强制重启编排器"
			}
			iconButton(c, iconRefresh, "restart orchestrator", restartTip,
				a.runCtx == nil, a.forceRestartOrchestrator)
			iconButton(c, iconGear, "settings", "设置", false, a.openSettings)
			iconButton(c, iconPlus, "new worker", "新建 worker", a.hc == nil, a.openNewWorker)
		})
}

// assistantMessage is the orchestrator's Markdown. It is data, so it is
// the one place long prose is allowed. Pictures the reply names are drawn
// under the text as bounded thumbnails (chat_images.go).
func (a *App) assistantMessage(c *ui.Context, item ChatItem) {
	origin := a.messageFileOrigin(item)
	dirs, remote := []string{origin.target.root}, origin.target.on != "" || origin.err != ""
	ui.Row(c).Children(func() {
		ui.Column(c).Grow(1).MaxWidth(chatContentWidth).Gap(8).Children(func() {
			a.chatMarkdownFor(c, item.Text, origin)
			a.assistantFileRows(c, item)
			a.assistantImages(c, item.Text, dirs, remote)
		})
	})
}

// toolMessage is one Bash call as a single line: status glyph, tool,
// command. The result is the tooltip, not a wall of output. A picture the
// call names hangs under the row.
func (a *App) toolMessage(c *ui.Context, item ChatItem) {
	t := c.Theme()
	ui.Column(c).Gap(4).Children(func() {
		ui.Row(c).Gap(6).Padding(1, 0).AlignItems(ui.Center).Children(func() {
			switch {
			case !item.ToolDone && item.ToolUnknown:
				// A replayed call with no recorded result never finishes;
				// show an unknown state instead of an endless spinner.
				ui.Icon(c, iconDot).FontSize(6).TextColor(t.TextMuted).Tooltip("状态未知")
			case !item.ToolDone:
				a.spinner(c, "tool:"+item.ID, t.TextMuted)
			case item.ToolOK:
				ui.Icon(c, iconCheck).FontSize(11).TextColor(t.TextMuted)
			default:
				ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Danger)
			}
			ui.Icon(c, iconTerminal).FontSize(10).TextColor(t.TextMuted)
			ui.Text(c, item.ToolName).FontSize(12).TextColor(t.TextMuted).SingleLine()
			cmd := ui.Text(c, item.ToolDetail).FontSize(12).Font("monospace").
				TextColor(t.TextMuted).SingleLine().Grow(1)
			if item.ToolSummary != "" {
				cmd.Tooltip(item.ToolSummary)
			}
		})
		a.toolImage(c, item)
	})
}

// toolGroup folds a run of consecutive tool calls into one header row: the
// group's state, its tool count, and the last command. Opening it shows
// each call in the toolMessage style.
func (a *App) toolGroup(c *ui.Context, row chatRow) {
	tools := row.tools
	t := c.Theme()
	key := tools[0].ID
	open := a.toolGroups[key]

	last := tools[len(tools)-1]
	running, failed, unknown := chatToolGroupCounts(tools)
	failureTip := chatToolGroupFailureTip(tools)
	parts := ui.CollapsibleBase(c.Key("tools:"+key), &open)
	parts.Trigger.FillWidth().Gap(6).Padding(1, 0).AlignItems(ui.Center).
		Label("tool group " + strconv.Itoa(len(tools)) + " " + last.ToolDetail).
		Children(func() {
			// The one disclosure glyph turns rather than swapping, so the
			// header reads the same open and closed.
			ui.Icon(c, iconDown).FontSize(11).TextColor(t.TextMuted).Shrink(0).
				Rotate(chatDisclosureAngle(open)).Label("tool group disclosure")
			switch {
			case failed > 0:
				ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Danger).Tooltip(failureTip)
				ui.Text(c, chatToolGroupFailureLabel(failed)).FontSize(11).
					TextColor(t.Danger).SingleLine().Tooltip(failureTip)
			case running > 0:
				a.spinner(c, "tools:"+key, t.TextMuted)
			case unknown > 0:
				ui.Icon(c, iconDot).FontSize(6).TextColor(t.TextMuted).Tooltip("状态未知")
			default:
				ui.Icon(c, iconCheck).FontSize(11).TextColor(t.TextMuted)
			}
			ui.Icon(c, iconTerminal).FontSize(10).TextColor(t.TextMuted)
			ui.Text(c, strconv.Itoa(len(tools))).FontSize(12).
				TextColor(t.TextMuted).SingleLine()
			ui.Text(c, last.ToolDetail).FontSize(12).Font("monospace").
				TextColor(t.TextMuted).SingleLine().Grow(1).Tooltip(last.ToolDetail)
			if at := tools[0].Time; !at.IsZero() {
				ui.Text(c, chatHeaderAge(at, time.Now())).FontSize(11).
					TextColor(t.TextMuted).SingleLine().Shrink(0).Tooltip(chatAgeTip(at))
			}
		})
	if parts.Trigger.Changed() {
		a.toolGroups[key] = open
	}
	parts.Panel(func() {
		ui.Column(c).Gap(2).Padding(2, 0, 0, 0).Children(func() {
			for _, tool := range tools {
				a.toolMessage(c, tool)
			}
		})
	})
}

// noticeMessage is the rare system sentence: an error the person must
// act on. It stays a row in the conversation, not a transient toast,
// because it explains why the chat stopped.
func (a *App) noticeMessage(c *ui.Context, item ChatItem) {
	t := c.Theme()
	color := t.TextMuted
	if item.IsErr {
		color = t.Danger
	}
	ui.Row(c).Gap(6).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconAlert).FontSize(11).TextColor(color)
		ui.Text(c, item.Text).FontSize(12).TextColor(color).
			Selectable().MaxWidth(640)
		switch item.Action {
		case chatActionNewSession:
			iconButton(c, iconPlus, "new session", "开始新会话（清除旧会话 id）",
				false, a.startNewSession)
		case chatActionOpenLog:
			iconButton(c, iconFolder, "open logs", "打开 sidecar 日志",
				false, a.openOrchestratorLog)
		}
	})
}

// userMessage is the person's side of the chat: their pictures and words,
// right aligned. It is data, not chrome, so the text stays text.
func (a *App) userMessage(c *ui.Context, item ChatItem) {
	t := c.Theme()
	ui.Row(c).Children(func() {
		ui.Spacer(c)
		ui.Column(c).Gap(6).AlignItems(ui.End).Padding(10, 14).Radius(12).
			Background(t.Surface).MaxWidth(520).Children(func() {
			if len(item.Images) > 0 {
				ui.ScrollHorizontal(c).Gap(6).Children(func() {
					for i := range item.Images {
						img := &item.Images[i]
						a.messageImageThumb(c, img).Tooltip(img.Name)
					}
				})
			}
			if item.Text != "" {
				ui.Text(c, item.Text).Font(a.fontFamily(fontBody)).FontSize(13).Selectable().TextColor(t.Text)
			}
			if label, tip := a.userMessageExecLabel(item); label != "" {
				// A remote chat's row state is the host's execution state:
				// compact and muted, with the failure detail in the tooltip.
				stateRow := ui.Row(c).Gap(4).AlignItems(ui.Center).
					Label("message state " + item.ID)
				stateRow.Tooltip(tip)
				stateRow.Children(func() {
					ui.Text(c, label).FontSize(12).TextColor(t.TextMuted).SingleLine()
				})
			}
			if item.Undelivered {
				// The row stays so the message is not lost; the mark says
				// the sidecar never accepted this turn, and the action sends
				// the same text and pictures again.
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
						Label("undelivered message")
					ui.Text(c, "未送达").FontSize(12).TextColor(t.Warning).
						Tooltip("未被编排器接收，可重发")
					resend := ui.ButtonBase(c.Key("resend "+item.ID)).KeepFocus().
						Padding(2, 6).Radius(4).Label("resend message").
						Tooltip("重新发送这条消息及其图片")
					resend.Children(func() { ui.Text(c, "重发").FontSize(12).TextColor(t.Accent) })
					if resend.Hovered() {
						resend.Background(t.SurfaceHover)
					}
					if resend.Clicked() {
						a.resendUndelivered(a.active(), item)
					}
				})
			}
		})
	})
}

// runCard is the inline card for one run. It updates in place as status
// events arrive rather than appending a message per event
// (docs/architecture.md 10.1).
func (a *App) runCard(c *ui.Context, r Run) {
	t := c.Theme()
	open := a.openCards[r.ID]
	if open == nil {
		closed := false
		open = &closed
		a.openCards[r.ID] = open
	}

	// A blocked or failed run is the card that asks for a person: it gets
	// the raised surface and shows what it waits for, not just a row. A
	// lost or removed worker is a failure too: it collapses to a red glyph
	// unless it keeps the card and its status message.
	attention := r.Status == "blocked" || r.Status == "error" ||
		r.Status == "lost" || r.Status == "removed"
	card := ui.Column(c)
	if attention {
		card.Padding(10, 12).Radius(10).Gap(4).
			Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border)
	} else {
		card.Padding(8, 0).Gap(4).
			BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border)
	}
	card.Children(func() {
		parts := ui.CollapsibleBase(c.Key("card:"+r.ID), open)
		parts.Trigger.Gap(8).Label("run card " + r.Title()).Children(func() {
			a.statusIcon(c, r, "card:"+r.ID)
			title := ui.Text(c, r.Title()).SingleLine().Grow(1)
			if attention {
				title.FontSize(13).FontWeight(600)
			} else {
				title.FontSize(12)
			}
			ui.Spacer(c)
			runAgeLabel(c, r, time.Now())
			if p, mismatch := a.projectMismatch(r); mismatch {
				ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).
					Tooltip("不属于项目 " + p.Name)
			}
			if r.Terminal != "" {
				terminalChip(c, r.Terminal)
			}
		})
		if parts.Trigger.Changed() {
			a.selectRun(r.ID)
			delete(a.readKeys, r.ID)
			if *open {
				a.readLater(r.Terminal, readLines(r))
			}
		}
		// Closed, the attention card keeps the reason and the path in view;
		// open, runFacts already draws both.
		if attention && !*open {
			if r.Cwd != "" {
				ui.Row(c).Gap(6).Children(func() {
					ui.Icon(c, iconFolder).FontSize(10).TextColor(t.TextMuted)
					ui.Text(c, r.Cwd).FontSize(12).Font("monospace").
						TextColor(t.TextMuted).SingleLine()
				})
			}
			if detail := runDetail(r); detail != "" {
				ui.Text(c, detail).FontSize(12).TextColor(t.Warning)
			}
		}
		parts.Panel(func() {
			ui.Column(c).Gap(4).Padding(4, 0, 0, 0).Children(func() {
				a.runFacts(c, r)
				a.outputPane(c, r)
				a.runActions(c, r)
			})
		})
	})
}

// runFacts is the card's metadata as glyph + value rows, never a sentence.
func (a *App) runFacts(c *ui.Context, r Run) {
	t := c.Theme()
	if r.Cwd != "" {
		ui.Row(c).Gap(6).Children(func() {
			ui.Icon(c, iconFolder).FontSize(10).TextColor(t.TextMuted)
			ui.Text(c, r.Cwd).FontSize(12).TextColor(t.TextMuted).SingleLine()
		})
	}
	if r.Progress != nil {
		ui.Progress(c, float64(*r.Progress)/100).Width(120)
	}
	if detail := runDetail(r); detail != "" {
		ui.Row(c).Gap(6).Children(func() {
			ui.Icon(c, statusIcon(r)).FontSize(10).TextColor(statusColor(t, r.Status))
			ui.Text(c, detail).FontSize(12).TextColor(t.TextMuted)
		})
	}
}

// outputPane is the terminal.read projection: the only large text in the
// UI, because it is the worker's actual output.
func (a *App) outputPane(c *ui.Context, r Run) {
	t := c.Theme()
	out := a.outputs[r.Terminal]
	if out == nil {
		return
	}
	ui.Column(c).FillWidth().Padding(8).Gap(4).Radius(6).
		Background(t.Surface).Children(func() {
		warn := out.Why != "" || !out.Complete
		if out.Loading || warn || out.Err != "" {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if out.Loading {
					a.spinner(c, "read:"+r.ID, t.TextMuted)
				}
				if out.Why != "" {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
						Tooltip("仅当前屏幕：" + out.Why)
				} else if !out.Complete {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).Tooltip("输出可能不完整")
				}
				if out.Err != "" {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Danger)
					ui.Text(c, out.Err).FontSize(12).TextColor(t.Danger)
				}
				ui.Spacer(c)
			})
		}
		if out.Text != "" && out.Err == "" {
			// A read-only text area lays out only the paragraphs in view,
			// so a long screen does not cost a full layout each frame.
			ui.TextArea(c, &out.Text).ReadOnly(true).Lines(3, 12).BorderWidth(0).Padding(0).Background(ui.Transparent).
				Font("monospace").FontSize(12).TextColor(t.Text)
		}
	})
}

// runActions is the card's person controls. They act on this run, not on
// whatever the sidebar has selected, and each one reconciles after it
// finishes (worker_actions.go).
func (a *App) runActions(c *ui.Context, r Run) {
	a.runActionRow(c, r)
}

// pendingPromptShortcuts binds the keyboard to the active chat's waiting
// prompt: Cmd+Y allows the oldest approval and Cmd+Enter submits the oldest
// question once it is ready. Cmd+N denies only while an approval waits; the
// window's own binding starts a conversation otherwise. Each press answers
// exactly one card, and none fire while an input method composes into a
// question's free-text field.
func (a *App) pendingPromptShortcuts(c *ui.Context) {
	c.OnShortcut(ui.Cmd, ui.KeyY, func() { a.answerPendingPermission(true) })
	c.OnShortcut(ui.Cmd, ui.KeyEnter, a.submitPendingQuestion)
}

// pendingPromptKey lets the focused composer answer a waiting prompt with
// the same keys as the window shortcuts. The text editor claims Cmd+Y for
// redo before the window does, so OnTextKey must intercept it while an
// approval waits; with no prompt the key keeps its editor meaning.
func (a *App) pendingPromptKey(chat *chatState, k ui.TextKey) bool {
	if k.Mods != ui.Cmd {
		return false
	}
	switch k.Key {
	case ui.KeyY, ui.KeyN:
		if _, ok := firstPendingPermission(chat); !ok {
			return false
		}
		a.answerPendingPermission(k.Key == ui.KeyY)
		return true
	case ui.KeyEnter:
		if _, ok := firstPendingQuestion(chat); !ok {
			return false
		}
		a.submitPendingQuestion()
		return true
	}
	return false
}

// pendingPromptStrip keeps the active chat's oldest waiting prompt directly
// above the composer: the tool or question, one line of what it will do, and
// the same decision the card offers. A prompt can therefore be answered
// without scrolling back through the transcript.
func (a *App) pendingPromptStrip(c *ui.Context) {
	chat := a.active()
	item, ok := firstPendingPrompt(chat)
	if !ok {
		return
	}
	t := c.Theme()
	question := len(item.Questions) > 0
	summary := permissionInputSummary(item.ToolDetail)
	tip := item.ToolDetail
	if question {
		summary = promptQuestionSummary(item)
		tip = promptQuestionText(item)
	}
	ui.Row(c).Label("pending prompt").Width(a.chatColumnWidth(c)).
		Margin(0, ui.Auto, 6, ui.Auto).Padding(7, 10).Radius(10).Gap(8).Shrink(0).
		AlignItems(ui.Center).Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Warning).
		Children(func() {
			icon := iconLock
			label := item.ToolName
			if question {
				icon, label = iconHelp, "Claude 提问"
			}
			ui.Icon(c, icon).FontSize(12).Shrink(0).TextColor(t.Warning).Tooltip("等待你回答")
			ui.Text(c, label).FontSize(12).Shrink(0).TextColor(t.TextMuted).SingleLine()
			if summary != "" {
				ui.Text(c, summary).FontSize(12).Grow(1).MinWidth(0).TextColor(t.Text).SingleLine().
					Tooltip(tip)
			} else {
				ui.Spacer(c)
			}
			if question {
				ready := item.questionReady()
				submit := ui.ButtonBase(c.Key("pending question submit "+item.ID)).KeepFocus().
					Padding(3, 8).Radius(6).Label("pending question submit").
					Tooltip("把这些回答发给 Claude（⌘↵）")
				submit.Disabled(!ready)
				submit.Children(func() { ui.Text(c, "提交").FontSize(12).TextColor(t.Accent) })
				if submit.Hovered() && ready {
					submit.Background(t.SurfaceHover)
				}
				if ready && submit.Clicked() {
					a.submitQuestionAnswer(chat, item)
				}
				return
			}
			allow := ui.ButtonBase(c.Key("pending permission allow "+item.ID)).KeepFocus().
				Padding(3, 8).Radius(6).Label("pending permission allow").
				Tooltip("仅允许这一次调用（⌘Y）")
			allow.Children(func() { ui.Text(c, "允许").FontSize(12).TextColor(t.Accent) })
			if allow.Hovered() {
				allow.Background(t.SurfaceHover)
			}
			if allow.Clicked() {
				a.decidePermission(chat, item, true)
			}
			deny := ui.ButtonBase(c.Key("pending permission deny "+item.ID)).KeepFocus().
				Padding(3, 8).Radius(6).Label("pending permission deny").
				Tooltip("拒绝这次调用，Claude 会收到拒绝原因（⌘N）")
			deny.Children(func() { ui.Text(c, "拒绝").FontSize(12).TextColor(t.Danger) })
			if deny.Hovered() {
				deny.Background(t.SurfaceHover)
			}
			if deny.Clicked() {
				a.decidePermission(chat, item, false)
			}
		})
}

// promptQuestionSummary is the strip's one line for a question card.
func promptQuestionSummary(item ChatItem) string {
	if len(item.Questions) == 0 {
		return ""
	}
	return truncate(strings.Join(strings.Fields(item.Questions[0].Question), " "), 120)
}

// promptQuestionText is the strip's tooltip: every question the card waits
// on, one per line.
func promptQuestionText(item ChatItem) string {
	lines := make([]string, 0, len(item.Questions))
	for _, q := range item.Questions {
		if text := strings.TrimSpace(q.Question); text != "" {
			lines = append(lines, text)
		}
	}
	return strings.Join(lines, "\n")
}

// outboxStrip is the one quiet line about turns that have not left yet. It
// sits above the composer instead of inside the action row: at a narrow pane
// the action row has no room for a sentence, and a squeezed chip used to
// overlap the model and effort controls.
func (a *App) outboxStrip(c *ui.Context) {
	label, tip := chatOutboxStatus(a.active())
	if label == "" {
		return
	}
	t := c.Theme()
	ui.Row(c).Label("composer outbox").Width(a.chatColumnWidth(c)).
		Margin(0, ui.Auto, 4, ui.Auto).Shrink(0).Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(t.TextMuted).SingleLine().Tooltip(tip)
	})
}

// composer sends to the orchestrator: Enter sends, Shift+Enter breaks the
// line (docs/architecture.md 10.1). Attachments, text and actions share one
// surface; the command palette floats above it.
func (a *App) composer(c *ui.Context) {
	t := c.Theme()
	chat := a.active()
	box := ui.Column(c).Label("composer").Width(a.chatColumnWidth(c)).
		Margin(0, ui.Auto).Padding(8).Radius(12).Shrink(0).
		Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border)
	box.Children(func() {
		// Selected pictures sit above the input as removable thumbnails.
		a.draftImageView(c)
		ui.Row(c).Padding(0, 4).Children(func() {
			in := ui.TextArea(c, &a.draft).Lines(1, 6).MinHeight(36).Grow(1).
				Padding(6, 4).BorderWidth(0).Background(ui.Transparent).FontSize(13).
				Placeholder("输入消息，Enter 发送，Shift+Enter 换行").Label("message").AutoFocus()
			if chat != nil {
				focusComposer(in, &chat.composer, a.draft)
				a.browserPickComposer(in, chat)
			}
			// Closing the find bar returns the keyboard here, where a
			// person goes back to typing their turn.
			if a.chatSearch.restoreComposer || a.shell.restoreComposer {
				in.Focus()
				a.chatSearch.restoreComposer = false
				a.shell.restoreComposer = false
			}
			// A paste carrying a picture attaches it instead of typing it.
			// OnPaste is the hook Cmd+V reaches on every platform: macOS's
			// Edit menu takes Cmd+V as an edit command before OnTextKey or
			// the window sees it. Text that comes with no picture goes on
			// to the normal paste path.
			in.OnPaste(a.pasteDraftImage)
			composing := in.Composing()
			in.OnTextKey(func(k ui.TextKey) bool {
				if composing && k.Mods == 0 {
					switch k.Key {
					case ui.KeyEnter, ui.KeyTab, ui.KeyEscape, ui.KeyUp, ui.KeyDown:
						return true
					}
				}
				if a.pendingPromptKey(chat, k) {
					return true
				}
				if a.composerKey(chat, k) {
					return true
				}
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					a.send(k.Text())
					return true
				}
				return false
			})
			a.composerDiscoveryView(c, chat, in, box)
		})
		ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
			a.composerModelView(c, chat, box)
			a.composerEffortView(c, chat, box)
			a.composerPermissionView(c, chat, box)
			ui.Spacer(c)
			if a.orchWorking {
				ready, tip := a.composerStopReady(chat)
				iconButton(c, iconStop, "stop", tip, !ready, a.stopOrchestrator)
			}
			// The button and Enter share one readiness answer: a chat
			// without a sidecar can still deliver when a run context can
			// start one, and neither control pretends otherwise.
			ready, note := a.composerSendReady(chat)
			tip := "发送"
			if note != "" {
				tip = "发送（" + note + "）"
			}
			if !ready {
				// A disabled button's own tooltip stays hidden, so this
				// quiet glyph carries the reason the send cannot leave.
				ui.Icon(c, iconLock).FontSize(10).TextColor(t.TextMuted).
					Label("send unavailable").Tooltip(tip)
			}
			primaryIconButton(c, iconSend, "send", tip,
				!ready || (strings.TrimSpace(a.draft) == "" && len(a.draftImages) == 0),
				func() { a.send(a.draft) })
		})
	})
}

// orchIcon draws the orchestrator's state: a lock or question when the
// active chat waits for an answer, a spinner while it starts or works, a
// warning when it cannot talk, a quiet dot when it is ready. A host-bound
// chat has no local sidecar; its glyph follows the chat's own host status.
func (a *App) orchIcon(c *ui.Context) {
	t := c.Theme()
	if item, ok := firstPendingPrompt(a.active()); ok {
		// A waiting prompt outranks the working spinner: the turn cannot
		// move until a person answers, so the header must say that.
		icon := iconLock
		if len(item.Questions) > 0 {
			icon = iconHelp
		}
		ui.Icon(c, icon).FontSize(12).TextColor(t.Warning).
			Label("orch needs you").Tooltip("等待你回答")
		return
	}
	switch {
	case a.chatIsRemote(a.active()):
		health := a.remoteChatHealth()
		switch {
		case health.Online():
			ui.Icon(c, iconDot).FontSize(7).TextColor(t.Success).
				Label("orch host online").Tooltip("host 已连接")
		case health.Connecting():
			a.spinner(c, "orch", t.TextMuted).
				Label("orch host connecting").Tooltip(health.Tip())
		default:
			ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).
				Label("orch host offline").Tooltip(health.Tip())
		}
	case a.orchStarting:
		a.spinner(c, "orch", t.TextMuted)
	case a.orch == nil && a.orchErr != "":
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Tooltip(a.orchErr)
	case a.orch == nil:
		// A chat at rest has no sidecar yet; sending starts it, so only a
		// failed start is a warning.
		ui.Icon(c, iconDot).FontSize(7).TextColor(t.TextMuted).
			Label("orch idle").Tooltip("编排器未启动")
	case a.orchWorking:
		a.spinner(c, "orch", t.Accent)
	default:
		ui.Icon(c, iconDot).FontSize(7).TextColor(t.Success).Tooltip("编排器已就绪")
	}
}

// statusIcon draws the run's state as an icon: a turning loader while it
// works, a lock/question/key while it waits for a person, and a check or
// alert when it is over.
func (a *App) statusIcon(c *ui.Context, r Run, key string) {
	a.statusIconWith(c, r, key, statusColor(c.Theme(), r.Status))
}

func (a *App) statusIconWith(c *ui.Context, r Run, key string, color ui.Color) {
	if r.Status == "working" {
		ic := ui.Icon(c, sbWorking.rest).FontSize(13).TextColor(color)
		if !c.Preferences().ReduceMotion {
			ic.Rotate(ic.Loop(key, sidebarWorkingPeriod, ui.Linear) * 360)
		}
		return
	}
	ui.Icon(c, statusIcon(r)).FontSize(13).TextColor(color).Tooltip(statusTip(r))
}

func (a *App) spinner(c *ui.Context, key string, color ui.Color) ui.Element {
	ic := ui.Icon(c, iconLoader).FontSize(13).TextColor(color)
	if !c.Preferences().ReduceMotion {
		ic.Rotate(ic.Loop(key, time.Second, ui.Linear) * 360)
	}
	return ic
}

// terminalChip is a run's address as a quiet mono pill, so the title keeps
// the row and the terminal reads as metadata.
func terminalChip(c *ui.Context, text string) {
	t := c.Theme()
	ui.Text(c, text).FontSize(11).Font("monospace").TextColor(t.TextMuted).
		Padding(3, 5).Radius(4).Background(raisedSurface(t)).
		BorderWidth(0.5).BorderColor(t.Border).SingleLine().Shrink(0)
}

func iconButton(c *ui.Context, ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Tooltip(tip).
		Disabled(disabled).Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(t.TextMuted)
	})
	if disabled {
		b.Opacity(0.35)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
	return b
}

// primaryIconButton is the composer's one filled action. A tinted glyph
// disappears among the other controls; a filled square shows where a turn
// leaves from.
func primaryIconButton(c *ui.Context, ic *ui.SVG, label, tip string, disabled bool, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Width(26).Height(26).Radius(7).Label(label).Tooltip(tip).
		Disabled(disabled).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(t.AccentText)
	})
	if disabled {
		b.Opacity(0.35)
	} else {
		b.Background(t.Accent)
		if b.Hovered() {
			b.Background(t.AccentHover)
		}
	}
	if b.Clicked() {
		fn()
	}
}

// statusIcon returns the glyph for a run's state, without drawing it. The
// state word stays in the tooltip; a blocked run is the same roadblock
// whichever kind of answer it waits for.
func statusIcon(r Run) *ui.SVG {
	return sidebarRunStatusIcon(r).rest
}

// runStatusLabel is what the sidebar says for a run's state. The wire
// word stays in the tooltip, where a report can still name it.
func runStatusLabel(status string) string {
	switch status {
	case "working":
		return "运行中"
	case "blocked":
		return "阻塞"
	case "done":
		return "已完成"
	case "error":
		return "错误"
	case "lost":
		return "已丢失"
	case "removed":
		return "已移除"
	case "unknown", "":
		return "未知"
	default:
		return "未知"
	}
}

// statusKindLabel names why a blocked run waits, in the same vocabulary.
func statusKindLabel(kind string) string {
	switch kind {
	case "permission":
		return "需要批准"
	case "question":
		return "需要回答"
	case "auth":
		return "需要登录"
	default:
		return kind
	}
}

// statusTip is the icon's meaning for the pointer and assistive
// technology; it is not drawn. The Chinese state leads and the original
// words follow, so the sidebar never shows bare protocol names.
func statusTip(r Run) string {
	status := runStatusLabel(r.Status)
	if r.Status != "" {
		status += "（" + r.Status + "）"
	}
	parts := []string{status}
	if r.StatusKind != "" {
		kind := statusKindLabel(r.StatusKind)
		if kind != r.StatusKind {
			kind += "（" + r.StatusKind + "）"
		}
		parts = append(parts, kind)
	}
	if r.StatusMsg != "" {
		parts = append(parts, r.StatusMsg)
	}
	return strings.Join(parts, "\n")
}

// runDetail is the one piece of status that never fits an icon: what a
// blocked worker waits for, or why an error, lost or removed worker is
// dead, in the program's own words.
func runDetail(r Run) string {
	switch r.Status {
	case "blocked", "error", "lost", "removed":
	default:
		return ""
	}
	if r.StatusMsg != "" {
		return r.StatusMsg
	}
	return r.StatusTitle
}

// statusColor only expresses the state's meaning: working, blocked, done,
// error, unknown (docs/architecture.md 10.1).
func statusColor(t *ui.Theme, status string) ui.Color {
	switch status {
	case "working":
		return t.Accent
	case "blocked":
		return t.Warning
	case "done":
		return t.TextMuted
	case "error", "lost", "removed":
		return t.Danger
	default:
		return t.TextMuted
	}
}

func machineColor(t *ui.Theme, m Machine) ui.Color {
	switch m.State {
	case "connected":
		return t.TextMuted
	case "connecting":
		return t.Warning
	case "needs_login", "unreachable":
		return t.Danger
	default:
		return t.TextMuted
	}
}

// machineUnavailableHint explains, in one line, why a row cannot do work.
func machineUnavailableHint(m Machine) string {
	switch m.State {
	case "connected":
		return ""
	case "connecting":
		return "正在连接该机器"
	case "needs_login":
		return "远端 hc 需要登录；在远端运行 hc login"
	case "unreachable":
		return "无法连接该机器；检查网络和 hc server"
	case "disconnected", "unknown", "":
		if m.Local {
			return "hc 未连接；在终端运行 hc server start"
		}
		return "尚未连接该机器"
	default:
		return ""
	}
}

func machineTip(m Machine) string {
	state := machineStateLabel(m.State)
	if m.State != "" {
		state += "（" + m.State + "）"
	}
	parts := []string{state}
	if m.Host != "" && m.Host != m.Name {
		parts = append(parts, m.Host)
	}
	if m.Version != "" {
		parts = append(parts, m.Version)
	}
	if hint := machineUnavailableHint(m); hint != "" {
		parts = append(parts, hint)
	}
	if m.Why != "" {
		parts = append(parts, m.Why)
	}
	return strings.Join(parts, "\n")
}
