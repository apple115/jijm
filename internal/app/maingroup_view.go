package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"jijm/internal/maingroup"
	"jijm/internal/memory"
)

// ensureMainGroupLoaded switches to the selected project's feed and loads it.
// The page is a normal workbench page; nothing here starts a model turn.
func (a *App) ensureMainGroupLoaded() {
	a.syncMainGroupProject()
	if a.guiClient {
		a.ensureMainGroupRemote()
		return
	}
	if a.group.svc == nil {
		return
	}
	a.group.items = a.group.svc.Items()
	a.pumpMainGroup()
}

func (a *App) workbenchGroupPage(c *ui.Context) {
	a.ensureMainGroupLoaded()
	ui.Column(c).Label("workbench group page").FillWidth().FillHeight().Children(func() {
		a.mainGroupHeader(c)
		a.mainGroupFeed(c)
		a.mainGroupComposer(c)
	})
}

func (a *App) mainGroupProjectName() string {
	if project, ok := a.selectedProject(); ok && strings.TrimSpace(project.Name) != "" {
		return project.Name
	}
	if id := a.group.projectID; id != "" {
		return id
	}
	return "未选择项目"
}

func (a *App) mainGroupHeader(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Label("main group header").Height(52).Shrink(0).FillWidth().
		Gap(8).Padding(0, 16).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconGroup).FontSize(18).TextColor(t.Text).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, "主群组").FontSize(textSize(textInterface, 1)).FontWeight(600).
				TextColor(t.Text).SingleLine()
			projectName := a.mainGroupProjectName()
			subtitle := projectName + " · " + strconv.Itoa(len(a.group.items)) + " 条消息"
			if a.group.projectID == "" {
				subtitle = "先选择项目"
			} else if a.guiClient && a.group.hostDown[a.group.projectID] {
				subtitle = projectName + " · 本机 host 未连接"
			}
			ui.Text(c, subtitle).
				FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).SingleLine()
		})
		if a.group.err != "" {
			ui.Text(c, a.group.err).FontSize(textSize(textInterface, -1)).TextColor(t.Danger).
				SingleLine().Shrink(1).MaxWidth(360).Tooltip(a.group.err)
		}
		iconButton(c, iconRefresh, "refresh main group", "重新读取主群组", false,
			a.onMainGroupDocumentChanged)
	})
}

func (a *App) mainGroupFeed(c *ui.Context) {
	t := c.Theme()
	ui.Scroll(c).Label("main group feed").FillWidth().Grow(1).MinHeight(0).
		Padding(16, 20, 10, 20).Children(func() {
		if len(a.group.items) == 0 {
			ui.Column(c).FillWidth().FillHeight().Center().Gap(8).Children(func() {
				ui.Icon(c, iconGroup).FontSize(28).TextColor(t.TextMuted).Label("empty main group")
				ui.Text(c, "还没有消息。输入内容，或选择一个 Bot 后发送。").
					FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			})
			return
		}
		ui.Column(c).FillWidth().Gap(14).Children(func() {
			for _, item := range a.group.items {
				a.mainGroupRow(c, item)
			}
		})
	})
}

func (a *App) mainGroupRow(c *ui.Context, item maingroup.Item) {
	switch item.Kind {
	case maingroup.ItemKindReply:
		a.mainGroupReplyRow(c, item)
	case maingroup.ItemKindNotice:
		a.mainGroupNoticeRow(c, item)
	default:
		a.mainGroupUserRow(c, item)
	}
}

func (a *App) mainGroupUserRow(c *ui.Context, item maingroup.Item) {
	t := c.Theme()
	row := ui.Row(c).FillWidth().Justify(ui.End).Label("group row " + item.ID)
	row.Children(func() {
		ui.Column(c).AlignItems(ui.End).MaxWidth(680).Gap(4).Children(func() {
			if item.Target.Valid() {
				a.mainGroupTargetRow(c, item)
			}
			ui.Row(c).MinHeight(36).Radius(10).Gap(12).Padding(8, 11).
				AlignItems(ui.Center).Background(inspectorSurface(t)).
				BorderWidth(0.5).BorderColor(t.Border).Children(func() {
				ui.Text(c, item.Text).Font(a.fontFamily(fontBody)).
					FontSize(textSize(textBody, 0)).Selectable().TextColor(t.Text).
					Shrink(1).MinWidth(0)
				ui.Spacer(c)
				if !item.Time.IsZero() {
					ui.Text(c, item.Time.Local().Format("15:04")).Font("monospace").
						FontSize(textSize(textCode, -1)).TextColor(inkTertiaryColor(t)).
						SingleLine().Shrink(0)
				}
			})
			a.mainGroupStateLine(c, item)
			a.mainGroupMemoryLine(c, item)
		})
	})
	row.ContextMenu(func(m *ui.Menu) { a.mainGroupMenuItems(m, item) })
}

func (a *App) mainGroupTargetRow(c *ui.Context, item maingroup.Item) {
	t := c.Theme()
	target := item.Target
	b := ui.ButtonBase(c).Label("group target "+target.Label()).Height(22).Radius(5).
		Padding(1, 8).Gap(5).AlignItems(ui.Center).Tooltip("发送给 " + target.Label())
	b.Children(func() {
		ui.Icon(c, iconBot).FontSize(11).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, target.Label()).FontSize(textSize(textInterface, -2)).
			TextColor(t.TextMuted).SingleLine()
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.openBot(target.ProjectID, target.BotID)
		a.setWorkbenchPage(pageBot)
	}
}

func (a *App) mainGroupStateLine(c *ui.Context, item maingroup.Item) {
	label, color := mainGroupStateLabel(c, item)
	if label == "" {
		return
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).Justify(ui.End).
		Label("group state " + item.ID).Children(func() {
		switch item.State {
		case maingroup.StateError:
			ui.Icon(c, iconAlert).FontSize(11).TextColor(color).Shrink(0)
		case maingroup.StateRunning, maingroup.StateDelivering, maingroup.StateQueued,
			maingroup.StateWaitingMemory:
			a.spinner(c, "group:"+item.ID, color)
		}
		ui.Text(c, label).FontSize(textSize(textInterface, -1)).TextColor(color).SingleLine()
		if item.State == maingroup.StateError || item.State == maingroup.StateInterrupted {
			retry := ui.ButtonBase(c).Key("group-retry:"+item.ID).
				Padding(2, 8).Radius(5).Label("group retry " + item.ID).
				Tooltip("用原来的消息 ID 重试，不会复制消息")
			retry.BorderWidth(0.5).BorderColor(c.Theme().Border)
			retry.Children(func() {
				ui.Icon(c, iconRefresh).FontSize(10).TextColor(c.Theme().Text)
				ui.Text(c, "重试").FontSize(textSize(textInterface, -1)).TextColor(c.Theme().Text)
			})
			if retry.Hovered() {
				retry.Background(c.Theme().SurfaceHover)
			}
			if retry.Clicked() {
				a.retryMainGroup(item.ID)
			}
		}
	})
}

func mainGroupStateLabel(c *ui.Context, item maingroup.Item) (string, ui.Color) {
	t := c.Theme()
	switch item.State {
	case "", maingroup.StateRecorded:
		return "", t.TextMuted
	case maingroup.StatePending:
		return "排队中", t.TextMuted
	case maingroup.StateWaitingMemory:
		return "等待记忆写入", t.Warning
	case maingroup.StateDelivering:
		return "投递中", t.TextMuted
	case maingroup.StateQueued:
		return "等待 Bot", t.TextMuted
	case maingroup.StateRunning:
		return "Bot 运行中", t.Success
	case maingroup.StateDone:
		return "完成", t.TextMuted
	case maingroup.StateError:
		text := "失败"
		if reason := strings.Join(strings.Fields(item.Error), " "); reason != "" {
			text += " · " + reason
		}
		return text, t.Danger
	case maingroup.StateInterrupted:
		return "已中断，可重试", t.Warning
	}
	return item.State, t.TextMuted
}

func (a *App) mainGroupMemoryLine(c *ui.Context, item maingroup.Item) {
	if item.MemoryState == "" {
		return
	}
	t := c.Theme()
	label := mainGroupMemoryLabel(item)
	color := t.TextMuted
	switch item.MemoryState {
	case maingroup.MemoryFailed:
		color = t.Danger
	case maingroup.MemoryPending, maingroup.MemoryWriting:
		color = t.Warning
	case maingroup.MemoryCommitted:
		color = t.TextMuted
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).Justify(ui.End).
		Label("group memory " + item.ID).Children(func() {
		switch item.MemoryState {
		case maingroup.MemoryPending, maingroup.MemoryWriting:
			a.spinner(c, "group-mem:"+item.ID, color)
		}
		ui.Text(c, label).FontSize(textSize(textInterface, -2)).TextColor(color).SingleLine()
		if item.MemoryState == maingroup.MemoryFailed {
			retry := ui.ButtonBase(c).Key("group-mem-retry:"+item.ID).
				Padding(2, 8).Radius(5).Label("group memory retry " + item.ID).
				Tooltip("重试这次记忆写入")
			retry.BorderWidth(0.5).BorderColor(t.Border)
			retry.Children(func() {
				ui.Icon(c, iconRefresh).FontSize(10).TextColor(t.Text)
				ui.Text(c, "重试").FontSize(textSize(textInterface, -1)).TextColor(t.Text)
			})
			if retry.Hovered() {
				retry.Background(t.SurfaceHover)
			}
			if retry.Clicked() {
				a.retryMainGroup(item.ID)
			}
		}
	})
}

func mainGroupMemoryLabel(item maingroup.Item) string {
	scope := mainGroupScopeLabel(item.MemoryScope)
	switch item.MemoryState {
	case maingroup.MemoryPending:
		return "记忆：" + scope + " · 排队中"
	case maingroup.MemoryWriting:
		return "记忆：" + scope + " · 写入中"
	case maingroup.MemoryCommitted:
		label := "记忆：" + scope + " · 已写入"
		if item.MemoryID != "" {
			label += " " + item.MemoryID
		}
		return label
	case maingroup.MemoryFailed:
		label := "记忆：" + scope + " · 写入失败"
		if reason := strings.Join(strings.Fields(item.MemoryError), " "); reason != "" {
			label += " · " + reason
		}
		return label
	}
	return ""
}

func mainGroupScopeLabel(scope string) string {
	switch scope {
	case string(memory.ScopeProjectShared):
		return "项目共享"
	case string(memory.ScopeGlobal):
		return "全局"
	case string(memory.ScopeProject), "bot":
		return "Bot 私有"
	}
	return scope
}

func (a *App) mainGroupReplyRow(c *ui.Context, item maingroup.Item) {
	t := c.Theme()
	parent := a.mainGroupParent(item.ReplyTo)
	ui.Row(c).FillWidth().Justify(ui.Start).Label("group reply " + item.ID).Children(func() {
		ui.Column(c).MaxWidth(760).Gap(5).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				a.mainGroupAvatar(c, parent)
				name := "Bot"
				if parent.Target.Valid() {
					name = parent.Target.Label()
				}
				ui.Text(c, name).FontSize(textSize(textInterface, -1.5)).
					TextColor(t.TextMuted).SingleLine()
				if !item.Time.IsZero() {
					ui.Text(c, item.Time.Local().Format("15:04")).Font("monospace").
						FontSize(textSize(textCode, -2)).TextColor(inkTertiaryColor(t)).SingleLine()
				}
			})
			box := ui.Column(c).FillWidth().Padding(10, 12).Radius(10).
				Background(inspectorSurface(t)).BorderWidth(0.5).BorderColor(t.Border)
			box.Children(func() {
				chat := a.chatByID(item.ChatID)
				a.chatMarkdownFor(c, item.Text, a.chatFileOriginFor(chat))
			})
			a.mainGroupLinkRows(c, item)
		})
	})
}

func (a *App) mainGroupAvatar(c *ui.Context, parent maingroup.Item) {
	t := c.Theme()
	ui.Box(c).Size(20, 20).Radius(6).Shrink(0).Background(t.Surface).
		BorderWidth(0.5).BorderColor(t.Border).Center().Label("group reply avatar").
		Children(func() {
			src, custom := a.botAvatarSource(t, parent.Target.ProjectID, parent.Target.BotID)
			botAvatarGlyph(c, 20, 6, 11, src, custom)
		})
}

func (a *App) mainGroupLinkRows(c *ui.Context, item maingroup.Item) {
	associations := make([]maingroup.Association, 0, len(item.Associations))
	for _, assoc := range item.Associations {
		if assoc.Kind == whiteboardProjectScopeKind {
			continue
		}
		associations = append(associations, assoc)
	}
	if item.ChatID == "" && len(associations) == 0 {
		return
	}
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(6).Children(func() {
		if item.ChatID != "" {
			a.mainGroupLinkChip(c, "group open chat "+item.ChatID, iconChat,
				"打开会话 · "+firstNonEmpty(item.ChatTitle, item.ChatID),
				func() {
					row := item.RowID
					if row != "" {
						row = docRowPrefix + row
					}
					a.openChatRef(chatRefTarget{Chat: item.ChatID, Item: row})
				})
		}
		for _, assoc := range associations {
			assoc := assoc
			title := firstNonEmpty(assoc.Title, assoc.ChatID)
			a.mainGroupLinkChip(c, "group assoc "+assoc.ChatID, iconBot,
				"任务 · "+title, func() {
					a.openChatRef(chatRefTarget{Chat: assoc.ChatID, Item: assoc.RowID})
				})
		}
		ui.Spacer(c)
		ui.Text(c, "关联记录").FontSize(textSize(textInterface, -2)).
			TextColor(inkTertiaryColor(t)).SingleLine()
	})
}

func (a *App) mainGroupLinkChip(c *ui.Context, key string, ic *ui.SVG, label string, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Key(key).Height(24).Radius(6).Padding(2, 9).Gap(6).
		AlignItems(ui.Center).Label(key).Tooltip(label)
	b.BorderWidth(0.5).BorderColor(t.Border).Background(raisedSurface(t))
	b.Children(func() {
		ui.Icon(c, ic).FontSize(11).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, label).FontSize(textSize(textInterface, -1.5)).TextColor(t.Text).
			SingleLine().MaxWidth(280)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
}

func (a *App) mainGroupNoticeRow(c *ui.Context, item maingroup.Item) {
	t := c.Theme()
	color := t.TextMuted
	if item.State == maingroup.StateError {
		color = t.Danger
	}
	ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
		ui.Text(c, item.Text).FontSize(textSize(textInterface, -1)).TextColor(color).
			Selectable().MaxWidth(640)
	})
}

func (a *App) mainGroupParent(id string) maingroup.Item {
	for _, item := range a.group.items {
		if item.ID == id {
			return item
		}
	}
	return maingroup.Item{}
}

// mainGroupComposer records a message without ever waiting for the previous
// one. The send control is disabled only by an empty draft.
func (a *App) mainGroupComposer(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Label("main group composer").FillWidth().Shrink(0).
		Padding(10, 20, 14, 20).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			a.mainGroupTargetChip(c)
			ui.Spacer(c)
			ui.Text(c, "Enter 发送 · Shift+Enter 换行").FontSize(textSize(textInterface, -2)).
				TextColor(inkTertiaryColor(t)).SingleLine()
		})
		box := ui.Row(c).FillWidth().Padding(8, 10).Radius(10).Gap(8).
			AlignItems(ui.Center).Background(raisedSurface(t)).
			BorderWidth(1).BorderColor(t.Border)
		box.Children(func() {
			in := ui.TextArea(c, &a.group.draft).Lines(1, 6).MinHeight(36).Grow(1).
				Padding(composerInputPadY, 0).BorderWidth(0).Background(ui.Transparent).
				FontSize(textSize(textBody, 0)).
				Placeholder("输入消息；选择 Bot 时只发给它，不选只进入主群组").
				PlaceholderColor(inkTertiaryColor(t)).Label("main group message").AutoFocus()
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					a.sendMainGroup()
					return true
				}
				return false
			})
			disabled := strings.TrimSpace(a.group.draft) == ""
			b := ui.ButtonBase(c).Size(26, 26).Radius(13).Center().
				Label("main group send").Tooltip("发送").Disabled(disabled)
			b.Children(func() {
				color := t.Background
				ui.Icon(c, iconSend).FontSize(12).TextColor(color)
			})
			b.Background(t.Text)
			if !disabled && b.Hovered() {
				b.Background(t.AccentHover)
			}
			if !disabled && b.Clicked() {
				a.sendMainGroup()
			}
		})
	})
}

func (a *App) mainGroupTargetChip(c *ui.Context) {
	t := c.Theme()
	label := "选择 Bot"
	if a.group.target.Valid() {
		label = a.group.target.Label()
	}
	b := ui.ButtonBase(c).Label("group target chip").Height(26).Radius(6).
		Padding(2, 9).Gap(6).AlignItems(ui.Center).Tooltip("选择这条消息要发给哪个 Bot")
	b.Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border)
	b.Children(func() {
		ui.Icon(c, iconBot).FontSize(12).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, label).FontSize(textSize(textInterface, -1)).TextColor(t.Text).
			SingleLine().MaxWidth(320)
		ui.Icon(c, iconChevronDown).FontSize(9).TextColor(inkTertiaryColor(t)).Shrink(0)
	})
	if b.Hovered() || a.group.targetUp {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.group.targetUp = !a.group.targetUp
	}
	workbenchPopover(c, b, &a.group.targetUp, func() { a.mainGroupTargetPicker(c) })
	if a.group.target.Valid() {
		clear := ui.ButtonBase(c).Size(20, 20).Radius(5).Center().
			Label("clear group target").Tooltip("取消 Bot 选择，这条消息只进入主群组")
		clear.Children(func() {
			ui.Icon(c, iconEsc).FontSize(10).TextColor(t.TextMuted)
		})
		if clear.Hovered() {
			clear.Background(t.SurfaceHover)
		}
		if clear.Clicked() {
			a.group.target = maingroup.Target{}
		}
	}
}

type mainGroupTargetChoice struct {
	target maingroup.Target
	bot    Bot
}

// mainGroupTargets lists the current project's Bots. A project group never
// offers another project's Bot, even when the display names collide.
func (a *App) mainGroupTargets() []mainGroupTargetChoice {
	var out []mainGroupTargetChoice
	projectID := strings.TrimSpace(a.group.projectID)
	if projectID == "" {
		return out
	}
	project, ok := a.projectByID(projectID)
	if !ok {
		return out
	}
	for _, bot := range ProjectBots(project) {
		key := bot.Key()
		if key == "" {
			continue
		}
		out = append(out, mainGroupTargetChoice{
			bot: bot,
			target: maingroup.Target{
				ProjectID:   projectID,
				BotID:       key,
				BotName:     firstNonEmpty(bot.Name, BotDefaultName),
				ProjectName: project.Name,
				HostID:      strings.TrimSpace(project.HostID),
			},
		})
	}
	return out
}

func (a *App) mainGroupTargetPicker(c *ui.Context) {
	t := c.Theme()
	choices := a.mainGroupTargets()
	ui.Column(c).Width(320).Padding(6).Gap(1).Label("group target picker").Children(func() {
		if len(choices) == 0 {
			ui.Text(c, "还没有 Bot。先在 Bot 页创建或打开一个项目 Bot。").
				FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
				Padding(6, 8).MaxWidth(300)
			return
		}
		for _, choice := range choices {
			choice := choice
			selected := choice.target.Key() == a.group.target.Key()
			b := ui.ButtonBase(c).Key("group-target:"+choice.target.Key()).
				FillWidth().Height(40).Radius(6).Padding(4, 8).Gap(8).
				AlignItems(ui.Center).Label("group target option " + choice.target.Label())
			b.Children(func() {
				ui.Box(c).Size(24, 24).Radius(7).Shrink(0).Background(t.Surface).
					BorderWidth(0.5).BorderColor(t.Border).Center().Children(func() {
					src, custom := a.botAvatarSource(t, choice.target.ProjectID, choice.target.BotID)
					botAvatarGlyph(c, 24, 7, 13, src, custom)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, firstNonEmpty(choice.bot.Name, BotDefaultName)).
						FontSize(textSize(textInterface, -0.5)).TextColor(t.Text).SingleLine()
					ui.Text(c, choice.target.ProjectName+" · "+choice.target.ProjectID).
						FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).SingleLine()
				})
				if selected {
					ui.Icon(c, iconCheck).FontSize(12).TextColor(t.Success).Shrink(0)
				}
			})
			if selected {
				b.Background(sidebarSelectedFill(t))
			} else if b.Hovered() {
				b.Background(t.SurfaceHover)
			}
			if b.Clicked() {
				a.group.target = choice.target
				a.group.targetUp = false
			}
		}
	})
}

// mainGroupMenuItems is the user row's context menu: the explicit scoped
// remember path. It is separate so the row can install it on its element.
func (a *App) mainGroupMenuItems(m *ui.Menu, item maingroup.Item) {
	projectOK, projectWhy := a.mainGroupCanRemember(item, memory.ScopeProject)
	sharedOK, sharedWhy := a.mainGroupCanRemember(item, memory.ScopeProjectShared)
	globalOK, globalWhy := a.mainGroupCanRemember(item, memory.ScopeGlobal)
	if m.Item("记住到 Bot 私有记忆").Icon(iconBotMenu).Disabled(!projectOK).
		Tooltip(projectWhy).Chosen() {
		a.rememberMainGroup(item.ID, string(memory.ScopeProject))
	}
	if m.Item("记住到项目共享记忆").Icon(iconBotMenu).Disabled(!sharedOK).
		Tooltip(sharedWhy).Chosen() {
		a.rememberMainGroup(item.ID, string(memory.ScopeProjectShared))
	}
	if m.Item("记住到全局记忆").Icon(iconBotMenu).Disabled(!globalOK).
		Tooltip(globalWhy).Chosen() {
		a.rememberMainGroup(item.ID, string(memory.ScopeGlobal))
	}
}

// mainGroupRowTime is used by tests and tooltips; it keeps the row's one
// timestamp readable without duplicating the format string.
func mainGroupRowTime(item maingroup.Item) string {
	if item.Time.IsZero() {
		return ""
	}
	return item.Time.Local().Format("2006-01-02 15:04")
}
