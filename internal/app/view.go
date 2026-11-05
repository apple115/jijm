package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"jijm/internal/hc"
)

// View is the window's only view. It speaks in layout and icons: text is
// data (a run's name, an address, a path, terminal output), never prose.
// It draws only; side effects live in hc callbacks and Window.Update.
func (a *App) View(c *ui.Context) {
	a.applyTheme(c)
	a.drainNotices(c)
	// Cmd+V normally reaches the focused composer's OnPaste. With the focus
	// elsewhere the Edit menu's Paste is disabled, so a copied picture went
	// nowhere. A window shortcut keeps the command enabled and lands it on
	// the composer; a focused input still takes the command first, so text
	// paste is untouched.
	c.OnShortcut(ui.Cmd, ui.KeyV, a.pasteClipboardImageKey)
	// Cmd+F opens the conversation's find bar, wherever the focus is.
	c.OnShortcut(ui.Cmd, ui.KeyF, a.openChatSearch)
	ui.Split(c, &a.sidebarWidth, func() { a.sidebar(c) }, func() { a.chatArea(c) }).Fill()
	a.templatesView(c)
	a.projectsView(c)
	a.pathPickerView(c)
	a.settingsView(c)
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
	ui.Column(c).Fill().BorderWidth(0, 1, 0, 0).BorderColor(t.Border).Children(func() {
		ui.Row(c).Padding(12, 14, 4, 14).Children(func() {
			ui.Icon(c, iconLogo).FontSize(20).TextColor(t.Accent).Label("jijm")
		})
		a.filterPane(c)
		a.projectPane(c)
		a.chatsPane(c)
		a.runsPane(c)
		a.machinesPane(c)
		a.connPane(c)
	})
}

func (a *App) runsPane(c *ui.Context) {
	t := c.Theme()
	runs := a.filteredRuns()
	a.runsShown = runs
	a.selectedShownIdx = -1
	for i := range runs {
		if runs[i].ID == a.selectedRun {
			a.selectedShownIdx = i
			break
		}
	}
	if len(runs) == 0 {
		ui.Column(c).Grow(1).Center().Children(func() {
			if cleanName(a.sidebarFilter) != "" {
				ui.Icon(c, iconSearch).FontSize(20).TextColor(t.TextMuted).
					Label("no matching runs")
				return
			}
			ui.Icon(c, iconTerminal).FontSize(20).TextColor(t.TextMuted).Label("no runs")
		})
		return
	}
	list := ui.List(c, &a.runsList, len(runs)).Grow(1)
	list.Rows(func(row ui.ListRow) {
		a.runRow(row.Context, runs[row.Index])
	})
	if list.Changed() {
		a.chooseSelectedRun()
	}
}

func (a *App) runRow(c *ui.Context, r Run) {
	t := c.Theme()
	selected := r.ID == a.selectedRun
	titleColor, metaColor := t.Text, t.TextMuted
	if selected {
		// The list paints the chosen row in the accent color; the words
		// and glyphs need the contrasting ink on it.
		titleColor, metaColor = t.AccentText, t.AccentText
	}
	ui.Row(c).Gap(8).Padding(6, 12).Label("run row " + r.Title()).Children(func() {
		a.statusIconWith(c, r, "row:"+r.ID, statusColorOn(t, r.Status, selected))
		ui.Column(c).Gap(1).Grow(1).Children(func() {
			ui.Text(c, r.Title()).FontSize(13).TextColor(titleColor).SingleLine()
			ui.Row(c).Gap(4).Children(func() {
				ui.Text(c, r.Terminal).FontSize(9).TextColor(metaColor).
					Font("monospace").SingleLine()
			})
		})
		if p, mismatch := a.projectMismatch(r); mismatch {
			warnColor := t.Warning
			if selected {
				warnColor = t.AccentText
			}
			ui.Icon(c, iconAlert).FontSize(11).TextColor(warnColor).
				Tooltip("不属于项目 " + p.Name)
		}
	})
}

func (a *App) machinesPane(c *ui.Context) {
	t := c.Theme()
	if len(a.machines) == 0 {
		return
	}
	ui.Column(c).Gap(1).Padding(4, 0, 4, 0).
		BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Children(func() {
		list := ui.List(c, &a.machinesList, len(a.machines)).MaxHeight(128)
		list.Rows(func(row ui.ListRow) {
			m := a.machines[row.Index]
			ic := iconServer
			if m.Local {
				ic = iconMonitor
			}
			ui.Row(row.Context).Gap(8).Padding(4, 12).Label("machine " + m.Name).Children(func() {
				ui.Icon(c, ic).FontSize(11).TextColor(t.TextMuted)
				ui.Text(c, m.Name).FontSize(11).SingleLine()
				issue, color, tip := a.machineTemplateButton(t, m)
				iconButtonTinted(c, issue, "templates "+m.Name, tip, color, false, func() {
					a.openTemplates(machineTemplateKey(m))
				})
				ui.Spacer(c)
				ui.Icon(c, iconDot).FontSize(6).TextColor(machineColor(t, m)).
					Tooltip(machineTip(m))
			})
		})
	})
}

func (a *App) connPane(c *ui.Context) {
	t := c.Theme()
	label, color, hint := a.connStatus(t)
	tip := label
	if hint != "" {
		tip += " · " + hint
	}
	b := ui.ButtonBase(c).FillWidth().Padding(8, 14).Gap(8).Label("hc status").Tooltip(tip).Children(func() {
		if a.conn.RPC == hc.Connecting || a.conn.Events == hc.Connecting {
			a.spinner(c, "conn", color)
		} else if a.conn.Connected() {
			ui.Icon(c, iconPlug).FontSize(12).TextColor(color)
		} else {
			ui.Icon(c, iconPlugOff).FontSize(12).TextColor(color)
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
		color = t.Success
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
	ui.Row(c).Fill().Children(func() {
		ui.Column(c).Grow(1).FillHeight().Children(func() {
			a.chatsBar(c)
			a.chatHeader(c)
			// Rows and keys are one memoized pass (chat_rows.go), reused
			// until the active chat's items change, and the keys belong to
			// this frame: the List asks Key again while it lays out and
			// while it looks for its anchor, and those lookups must see
			// the rows drawn here, not a later chat event's.
			rows, keys := a.activeChatRowsAndKeys()
			a.chatList.Key = func(i int) any { return keys[i] }
			if a.chatSearch.open {
				a.chatSearchBar(c, rows)
			}
			ui.List(c, &a.chatList, len(rows), func(i int) {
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
				case ChatRun:
					if r, ok := a.runByID(item.RunID); ok {
						a.runCard(c, r)
					}
				}
			}).Grow(1).Padding(16, 20).Gap(10).Children(func() {
				// A list builds this while it has no rows: the empty chat.
				ui.Column(c).Fill().Center().Children(func() {
					ui.Icon(c, iconChat).FontSize(28).TextColor(t.TextMuted).Label("empty chat")
				})
			})
			a.composer(c)
		})
		if a.git.open {
			a.inspectorView(c)
		}
	})
	a.newWorkerView(c)
}

func (a *App) chatHeader(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(8).Padding(10, 16).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		// The chat's name is on its tab; the glyph left of the status is
		// enough to say which pane these controls belong to.
		ui.Icon(c, iconChat).FontSize(14).TextColor(t.TextMuted)
		a.orchIcon(c)
		ui.Spacer(c)
		gitColor := t.TextMuted
		if a.git.open {
			gitColor = t.Accent
		}
		// The inspector also holds the Browser, which needs no hc; Git and
		// Files show their own error or empty state when it is absent.
		iconButtonTinted(c, iconGit, "git panel", "Git 面板", gitColor,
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
	dirs, remote := a.chatImageDirs()
	ui.Row(c).Children(func() {
		ui.Column(c).Grow(1).MaxWidth(760).Gap(6).Children(func() {
			markdown.View(c, item.Text, nil)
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
				ui.Icon(c, iconCheck).FontSize(11).TextColor(t.Success)
			default:
				ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Danger)
			}
			ui.Icon(c, iconTerminal).FontSize(10).TextColor(t.TextMuted)
			ui.Text(c, item.ToolName).FontSize(10).TextColor(t.TextMuted).SingleLine()
			cmd := ui.Text(c, item.ToolDetail).FontSize(11).Font("monospace").
				TextColor(t.Text).SingleLine().Grow(1)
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
	running, failed, unknown := row.status.result()
	parts := ui.CollapsibleBase(c.Key("tools:"+key), &open)
	parts.Trigger.FillWidth().Gap(6).Padding(1, 0).AlignItems(ui.Center).
		Label("tool group " + strconv.Itoa(len(tools)) + " " + last.ToolDetail).
		Children(func() {
			switch {
			case failed:
				ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Danger)
			case running:
				a.spinner(c, "tools:"+key, t.TextMuted)
			case unknown:
				ui.Icon(c, iconDot).FontSize(6).TextColor(t.TextMuted).Tooltip("状态未知")
			default:
				ui.Icon(c, iconCheck).FontSize(11).TextColor(t.Success)
			}
			ui.Icon(c, iconTerminal).FontSize(10).TextColor(t.TextMuted)
			ui.Text(c, strconv.Itoa(len(tools))).FontSize(10).
				TextColor(t.TextMuted).SingleLine()
			ui.Text(c, last.ToolDetail).FontSize(10).Font("monospace").
				TextColor(t.TextMuted).SingleLine().Grow(1).Tooltip(last.ToolDetail)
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
		ui.Text(c, item.Text).FontSize(11).TextColor(color).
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
		ui.Column(c).Gap(6).AlignItems(ui.End).Padding(8, 12).Radius(12).
			Background(t.Accent).MaxWidth(560).Children(func() {
			if len(item.Images) > 0 {
				ui.ScrollHorizontal(c).Gap(6).Children(func() {
					for i := range item.Images {
						img := &item.Images[i]
						a.messageImageThumb(c, img).Tooltip(img.Name)
					}
				})
			}
			if item.Text != "" {
				ui.Text(c, item.Text).FontSize(13).Selectable().TextColor(t.AccentText)
			}
			if item.Undelivered {
				// The row stays so the message is not lost; the mark says
				// the sidecar never accepted this turn and it can be sent
				// again.
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
						Label("undelivered message")
					ui.Text(c, "未送达").FontSize(9).TextColor(t.Warning).
						Tooltip("未被编排器接收，可重发")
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

	ui.Column(c).Padding(12).Gap(2).Radius(10).Background(t.Surface).
		BorderWidth(1).BorderColor(t.Border).Children(func() {
		parts := ui.CollapsibleBase(c.Key("card:"+r.ID), open)
		parts.Trigger.Gap(8).Label("run card " + r.Title()).Children(func() {
			a.statusIcon(c, r, "card:"+r.ID)
			ui.Text(c, r.Title()).FontSize(13).Bold().SingleLine()
			ui.Spacer(c)
			if p, mismatch := a.projectMismatch(r); mismatch {
				ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).
					Tooltip("不属于项目 " + p.Name)
			}
			ui.Text(c, r.Terminal).FontSize(9).TextColor(t.TextMuted).
				Font("monospace").SingleLine()
		})
		if parts.Trigger.Changed() {
			a.selectRun(r.ID)
			delete(a.readKeys, r.ID)
			if *open {
				a.readLater(r.Terminal, readLines(r))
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
			ui.Text(c, r.Cwd).FontSize(10).TextColor(t.TextMuted).SingleLine()
		})
	}
	if r.Progress != nil {
		ui.Progress(c, float64(*r.Progress)/100).Width(120)
	}
	if detail := runDetail(r); detail != "" {
		ui.Row(c).Gap(6).Children(func() {
			ui.Icon(c, statusIcon(r)).FontSize(10).TextColor(statusColor(t, r.Status))
			ui.Text(c, detail).FontSize(10).TextColor(t.TextMuted)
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
		Background(t.Background).BorderWidth(1).BorderColor(t.Border).Children(func() {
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
					ui.Text(c, out.Err).FontSize(10).TextColor(t.Danger)
				}
				ui.Spacer(c)
			})
		}
		if out.Text != "" && out.Err == "" {
			// A read-only text area lays out only the paragraphs in view,
			// so a long screen does not cost a full layout each frame.
			ui.TextArea(c, &out.Text).ReadOnly(true).Lines(3, 12).
				Font("monospace").FontSize(11).TextColor(t.Text)
		}
	})
}

// runActions is the card's person controls. They act on this run, not on
// whatever the sidebar has selected, and each one reconciles after it
// finishes (worker_actions.go).
func (a *App) runActions(c *ui.Context, r Run) {
	t := c.Theme()
	ops := a.workerRPC()
	live := r.State == "live" && ops != nil
	busy := a.workerBusy(r.ID)
	ui.Row(c).Gap(4).Padding(2, 0, 0, 0).Children(func() {
		iconButton(c, iconRefresh, "refresh worker screen", "读取屏幕", ops == nil, func() {
			delete(a.readKeys, r.ID)
			a.readLater(r.Terminal, readLines(r))
		})
		iconButton(c, iconSend, "send worker message", "发送消息", !live || busy,
			func() { a.openWorkerSend(r) })
		iconButton(c, iconStop, "interrupt worker", "中断 worker turn", !live || busy,
			func() { a.interruptRun(r) })
		iconButton(c, iconPower, "kill worker", "结束 worker（需确认）", !live || busy,
			func() { a.requestRunKill(r) })
		iconButton(c, iconTrash, "remove worker", "移除 worker（需确认；仅非 live）",
			live || ops == nil || busy, func() { a.requestRunRm(r) })
		if live {
			// A disabled button's own tooltip stays hidden, so this glyph
			// carries the reason rm cannot be clicked yet.
			ui.Icon(c, iconLock).FontSize(10).TextColor(t.TextMuted).
				Label("remove needs kill").Tooltip("worker 运行中，先结束再移除")
		}
		iconButton(c, iconTerminal, "open worker terminal", "打开终端", ops == nil,
			func() { a.openRunTerminal(r) })
		ui.Spacer(c)
		iconButton(c, iconEnter, "enter worker", "Enter", !live || busy,
			func() { a.pressRunKeys(r, "enter") })
		iconButton(c, iconEsc, "escape worker", "Esc", !live || busy,
			func() { a.pressRunKeys(r, "esc") })
	})
	if a.worker.confirm.runID == r.ID {
		a.runConfirmRow(c, r)
	}
	if line, ok := a.workerLine(r.ID); ok {
		a.runActionLine(c, line)
	}
}

// composer sends to the orchestrator: Enter sends, Shift+Enter breaks the
// line (docs/architecture.md 10.1). The glyph on the left says whether
// the chat can take a message and whether a turn is running.
func (a *App) composer(c *ui.Context) {
	t := c.Theme()
	chat := a.active()
	box := ui.Column(c).Label("composer").BorderWidth(1, 0, 0, 0).BorderColor(t.Border)
	box.Children(func() {
		// Selected pictures sit above the input as removable thumbnails.
		a.draftImageView(c)
		ui.Row(c).Gap(8).Padding(10, 16, 12, 16).AlignItems(ui.End).Children(func() {
			a.orchIcon(c)
			a.orchQueueBadge(c)
			in := ui.TextArea(c, &a.draft).Lines(1, 4).Grow(1).Label("message").AutoFocus()
			if chat != nil {
				focusComposer(in, &chat.composer, a.draft)
			}
			// Closing the find bar returns the keyboard here, where a
			// person goes back to typing their turn.
			if a.chatSearch.restoreComposer {
				in.Focus()
				a.chatSearch.restoreComposer = false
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
				if a.composerKey(chat, k) {
					return true
				}
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					a.send(k.Text())
					return true
				}
				return false
			})
			a.composerSlashView(c, chat, in, box)
			iconButton(c, iconImage, "attach image", "添加图片",
				a.orch == nil || a.sending, a.pickImages)
			// A pasteboard picture can also be attached with a click, for
			// when the composer does not hold the keyboard.
			iconButton(c, iconClipboard, "paste image", "粘贴剪贴板图片",
				a.orch == nil || a.sending, a.pasteClipboardImage)
			shellTip := "打开 Shell（自己的终端）"
			if a.shellClient() == nil {
				shellTip = "hc 不可用，无法打开 Shell"
			}
			iconButton(c, iconPrompt, "open shell", shellTip,
				a.shellClient() == nil, a.openShellPanel)
			if a.orchWorking {
				iconButton(c, iconStop, "stop", "中断编排器 turn", a.orchActing, a.stopOrchestrator)
			}
			iconButton(c, iconSend, "send", "发送", a.orch == nil || a.sending ||
				(strings.TrimSpace(a.draft) == "" && len(a.draftImages) == 0),
				func() { a.send(a.draft) })
		})
		a.composerModelView(c, chat, box)
	})
}

// orchIcon draws the orchestrator's state: spinner while it starts or
// works, a warning when it cannot talk, a quiet dot when it is ready.
func (a *App) orchIcon(c *ui.Context) {
	t := c.Theme()
	switch {
	case a.orchStarting:
		a.spinner(c, "orch", t.TextMuted)
	case a.orch == nil:
		tip := a.orchErr
		if tip == "" {
			tip = "Claude 编排器未连接"
		}
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Tooltip(tip)
	case a.orchWorking:
		a.spinner(c, "orch", t.Accent)
	default:
		ui.Icon(c, iconDot).FontSize(7).TextColor(t.Success).Tooltip("claude · ready")
	}
}

// orchQueueBadge shows the sidecar's input queue depth beside the state
// icon. The count is what is still waiting there; a turn the sidecar has
// already picked up is not counted, so the badge falls as turns start.
func (a *App) orchQueueBadge(c *ui.Context) {
	if a.orchQueued <= 0 {
		return
	}
	t := c.Theme()
	ui.Text(c, fmt.Sprintf("+%d", a.orchQueued)).FontSize(9).Font("monospace").
		TextColor(t.TextMuted).
		Tooltip(fmt.Sprintf("sidecar 队列中 %d 条，已送达、等待处理", a.orchQueued))
}

// newWorkerView is the create form. Lexical fields are data entry, so they
// keep short identifiers; everything else is an icon.
func (a *App) newWorkerView(c *ui.Context) {
	ui.Modal(c, &a.newWorkerOpen, func() {
		t := c.Theme()
		f := &a.newWorker
		ui.Icon(c, iconBot).FontSize(18).TextColor(t.Accent).Label("new worker")

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconHash).FontSize(12).TextColor(t.TextMuted).Tooltip("name")
			ui.TextInput(c, &f.Name).Label("name").Grow(1).AutoFocus()
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconBot).FontSize(12).TextColor(t.TextMuted).Tooltip("kind")
			ui.Select(c, &f.Kind, []string{"claude", "codex", "pi"}).Label("kind")
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconServer).FontSize(12).TextColor(t.TextMuted).Tooltip("host")
			// The host comes before the directory, and only a known machine
			// can be chosen, so a path can never be typed against a guess.
			// A new machine starts the directory over.
			if ui.Select(c, &f.On, a.workerMachineOptions()).Label("host").Changed() {
				f.Cwd = ""
			}
		})
		a.pathField(c, pathPickerNewWorkerCwd, "cwd", f.On, &f.Cwd)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconChat).FontSize(12).TextColor(t.TextMuted).Tooltip("task")
			ui.TextArea(c, &f.Task).Lines(2, 6).Label("task").Grow(1)
		})
		ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
			iconButton(c, iconEsc, "cancel", "取消", false, func() { a.newWorkerOpen = false })
			iconButton(c, iconSend, "start", "启动",
				strings.TrimSpace(f.Name) == "" || strings.TrimSpace(f.Task) == "" || a.sending,
				a.startWorker)
		})
	})
}

// statusIcon draws the run's state as an icon: a turning loader while it
// works, a lock/question/key while it waits for a person, and a check or
// alert when it is over.
func (a *App) statusIcon(c *ui.Context, r Run, key string) {
	a.statusIconWith(c, r, key, statusColor(c.Theme(), r.Status))
}

func (a *App) statusIconWith(c *ui.Context, r Run, key string, color ui.Color) {
	if r.Status == "working" {
		a.spinner(c, key, color)
		return
	}
	ui.Icon(c, statusIcon(r)).FontSize(13).TextColor(color).Tooltip(statusTip(r))
}

func (a *App) spinner(c *ui.Context, key string, color ui.Color) {
	ic := ui.Icon(c, iconLoader).FontSize(13).TextColor(color)
	ic.Rotate(ic.Loop(key, time.Second, ui.Linear) * 360)
}

func iconButton(c *ui.Context, ic *ui.SVG, label, tip string, disabled bool, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Tooltip(tip).
		Disabled(disabled).Children(func() {
		ui.Icon(c, ic).FontSize(13)
	})
	if disabled {
		b.Opacity(0.35)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
}

// statusIcon returns the glyph for a run's state, without drawing it.
func statusIcon(r Run) *ui.SVG {
	switch r.Status {
	case "blocked":
		switch r.StatusKind {
		case "permission":
			return iconLock
		case "question":
			return iconHelp
		case "auth":
			return iconKey
		default:
			return iconHelp
		}
	case "done":
		return iconCheck
	case "error", "lost", "removed":
		return iconAlert
	default:
		return iconDot
	}
}

// statusTip is the icon's meaning for the pointer and assistive
// technology; it is not drawn.
func statusTip(r Run) string {
	parts := []string{r.Status}
	if r.StatusKind != "" {
		parts = append(parts, r.StatusKind)
	}
	if r.StatusMsg != "" {
		parts = append(parts, r.StatusMsg)
	}
	return strings.Join(parts, " · ")
}

// runDetail is the one piece of status that never fits an icon: what a
// blocked worker is waiting for, in the program's own words.
func runDetail(r Run) string {
	if r.Status != "blocked" && r.Status != "error" {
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
		return t.Success
	case "error", "lost", "removed":
		return t.Danger
	default:
		return t.TextMuted
	}
}

// statusColorOn keeps the glyph visible on the list's accent selection.
func statusColorOn(t *ui.Theme, status string, selected bool) ui.Color {
	if selected {
		return t.AccentText
	}
	return statusColor(t, status)
}

func machineColor(t *ui.Theme, m Machine) ui.Color {
	switch m.State {
	case "connected":
		return t.Success
	case "connecting":
		return t.Warning
	case "needs_login", "unreachable":
		return t.Danger
	default:
		return t.TextMuted
	}
}

func machineTip(m Machine) string {
	parts := []string{m.State}
	if m.Host != "" && m.Host != m.Name {
		parts = append(parts, m.Host)
	}
	if m.Version != "" {
		parts = append(parts, m.Version)
	}
	if m.Why != "" {
		parts = append(parts, m.Why)
	}
	return strings.Join(parts, " · ")
}
