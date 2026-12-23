package app

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

type commandPaletteState struct {
	open     bool
	query    string
	selected int
	openedAt time.Time
	decided  bool
	slowOpen bool
}

type commandPaletteItem struct {
	id       string
	category string
	title    string
	subtitle string
	shortcut string
	icon     *ui.SVG
	run      func()
}

// openCommandPalette opens the unified command & quick-jump palette (Cmd+Shift+P).
func (a *App) openCommandPalette() {
	a.retractWorkbenchPeek()
	a.commandPalette.open = true
	a.commandPalette.query = ""
	a.commandPalette.selected = 0
	a.commandPalette.openedAt = time.Now()
	a.commandPalette.decided = false
	a.commandPalette.slowOpen = false
	a.publishUI()
}

// closeCommandPalette dismisses the palette and clears its transient query.
func (a *App) closeCommandPalette() {
	if !a.commandPalette.open {
		return
	}
	a.commandPalette.open = false
	a.commandPalette.query = ""
	a.commandPalette.selected = 0
	a.publishUI()
}

// commandPaletteItems builds the context-aware list of actions and jump targets
// matching the current query.
func (a *App) commandPaletteItems() []commandPaletteItem {
	all := make([]commandPaletteItem, 0, 32)
	chat := a.active()

	// Context-aware primary intents.
	all = append(all, commandPaletteItem{
		id:       "cmd:new-chat",
		category: i18n.T("Action", "指令"),
		title:    i18n.T("New chat", "新建对话"),
		shortcut: "⌘N",
		icon:     jui.IconPlus,
		run:      func() { a.newChat() },
	})
	all = append(all, commandPaletteItem{
		id:       "cmd:toggle-terminal",
		category: i18n.T("Action", "指令"),
		title:    i18n.T("Toggle terminal", "切换终端"),
		shortcut: "⌘J",
		icon:     jui.IconPrompt,
		run:      func() { a.toggleChatTerminalDock() },
	})
	all = append(all, commandPaletteItem{
		id:       "cmd:new-terminal",
		category: i18n.T("Action", "指令"),
		title:    i18n.T("New terminal", "新建终端"),
		shortcut: "⌘T",
		icon:     jui.IconPrompt,
		run:      func() { a.newChatTerminal() },
	})

	if chat != nil {
		all = append(all, commandPaletteItem{
			id:       "cmd:search-chat",
			category: i18n.T("Chat", "对话"),
			title:    i18n.T("Find in current chat", "搜索当前对话"),
			subtitle: sidebarChatTitle(chat.meta.Title),
			shortcut: "⌘F",
			icon:     jui.IconSearch,
			run:      func() { a.openChatSearch() },
		})
		all = append(all, commandPaletteItem{
			id:       "cmd:rename-chat",
			category: i18n.T("Chat", "对话"),
			title:    i18n.T("Rename current chat", "重命名当前对话"),
			subtitle: sidebarChatTitle(chat.meta.Title),
			icon:     jui.IconPencil,
			run:      func() { a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title) },
		})
		if ChatRoleOf(chat.meta) != ChatRoleBot && !chatArchived(chat) {
			all = append(all, commandPaletteItem{
				id:       "cmd:archive-chat",
				category: i18n.T("Chat", "对话"),
				title:    i18n.T("Archive current chat", "归档当前对话"),
				subtitle: i18n.T("Reversible with Undo", "隐藏对话，可随时撤销或恢复"),
				icon:     jui.IconArchive,
				run:      func() { a.archiveChatFromSidebar(chat) },
			})
		}
	}

	sidebarLabel := i18n.T("Collapse sidebar", "折叠侧边栏")
	if a.sidebarCollapsed {
		sidebarLabel = i18n.T("Expand sidebar", "展开侧边栏")
	}
	all = append(all, commandPaletteItem{
		id:       "cmd:toggle-sidebar",
		category: i18n.T("View", "视图"),
		title:    sidebarLabel,
		shortcut: "⌘\\",
		icon:     iconPanelLeftClose,
		run:      func() { a.toggleSidebar() },
	})

	for _, nav := range []struct {
		tab   inspectorTab
		title string
		icon  *ui.SVG
	}{
		{inspectorGit, i18n.T("Go to Git", "切换到 Git"), jui.IconGit},
		{inspectorFiles, i18n.T("Go to Files", "切换到文件"), iconFolder},
		{inspectorAgentChanges, i18n.T("Go to Agent changes", "切换到 Agent 改动"), iconChatDiff},
	} {
		tab := nav.tab
		all = append(all, commandPaletteItem{
			id:       fmt.Sprintf("nav:%d", tab),
			category: i18n.T("Navigate", "导航"),
			title:    nav.title,
			icon:     nav.icon,
			run:      func() { a.openChatTools(tab) },
		})
	}

	archivedCount := len(a.archivedChats())
	archiveSub := ""
	if archivedCount > 0 {
		archiveSub = i18n.Tf("%d archived", "%d 个归档对话", archivedCount)
	}
	all = append(all, commandPaletteItem{
		id:       "cmd:chat",
		category: i18n.T("Navigate", "导航"),
		title:    i18n.T("Back to the conversation", "回到对话"),
		icon:     jui.IconChat,
		run:      func() { a.setWorkbenchPage(pageChat) },
	})
	all = append(all, commandPaletteItem{
		id:       "cmd:archive",
		category: i18n.T("View", "视图"),
		title:    i18n.T("Open Archive", "打开归档"),
		subtitle: archiveSub,
		icon:     jui.IconArchive,
		run:      func() { a.openArchive() },
	})
	all = append(all, commandPaletteItem{
		id:       "cmd:settings",
		category: i18n.T("View", "视图"),
		title:    i18n.T("Open Settings", "打开设置"),
		shortcut: "⌘,",
		icon:     jui.IconGear,
		run:      func() { a.openSettings() },
	})

	// Quick-jump targets: projects and unarchived chats. A standalone bot's
	// storage home is not a place the person works, so it is not a jump.
	for _, p := range a.workProjects() {
		proj := p
		name := strings.TrimSpace(proj.Name)
		if name == "" {
			name = proj.Path
		}
		all = append(all, commandPaletteItem{
			id:       "proj:" + proj.ID,
			category: i18n.T("Project", "项目"),
			title:    name,
			subtitle: proj.Path,
			icon:     iconFolder,
			run:      func() { a.selectSidebarProject(proj.ID) },
		})
	}
	for _, c := range a.chats {
		if chatArchived(c) {
			continue
		}
		ch := c
		title := sidebarChatTitle(ch.meta.Title)
		var sub string
		if p, ok := a.projectByID(ch.meta.ProjectID); ok {
			sub = p.Name
		}
		ic := jui.IconChat
		if ChatRoleOf(ch.meta) == ChatRoleBot {
			ic = jui.IconBot
		}
		all = append(all, commandPaletteItem{
			id:       "chat:" + ch.meta.ID,
			category: i18n.T("Jump", "跳转"),
			title:    title,
			subtitle: sub,
			icon:     ic,
			run:      func() { a.openChatInWorkbench(ch.meta.ID) },
		})
	}

	q := strings.TrimSpace(a.commandPalette.query)
	if q == "" {
		return all
	}
	filtered := make([]commandPaletteItem, 0, len(all))
	for _, it := range all {
		if filterMatch(q, it.category, it.title, it.subtitle, it.shortcut) {
			filtered = append(filtered, it)
		}
	}
	return filtered
}

func (a *App) executeCommandPaletteItem(item commandPaletteItem) {
	a.closeCommandPalette()
	if item.run != nil {
		item.run()
		a.publishUI()
	}
}

func (a *App) commandPaletteView() {
	c := ui.Current()
	t := c.Theme()
	open := a.bindBool(&a.commandPalette.open)
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(s.Background(jui.DialogScrim(t)))
		size := c.Size()
		ui.Dynamic(func() {
			sz := size.Get()
			width := min(float32(560), sz.Width-32)
			maxH := min(float32(440), sz.Height-64)
			if !a.commandPalette.decided {
				a.commandPalette.decided = true
				a.commandPalette.slowOpen = time.Since(a.commandPalette.openedAt) > 280*time.Millisecond
			}
			panelStyle := []s.Attr{}
			if !a.commandPalette.slowOpen {
				panelStyle = append(panelStyle, jui.DialogPanelIn)
			}
			panelStyle = append(panelStyle,
				s.Width(width), s.MaxHeight(maxH), s.Padding(jui.Space12), s.Gap(jui.Space8),
				s.Radius(jui.RadiusMD), s.Background(jui.RaisedSurface(t)),
				s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
			)
			panel.Style(panelStyle...).Label("command palette")

			items := a.commandPaletteItems()
			if a.commandPalette.selected >= len(items) {
				a.commandPalette.selected = max(0, len(items)-1)
			}

			// Search row
			ui.Row().Style(
				s.Width(s.Fill), s.Height(36), s.Padding(0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center),
				s.Radius(jui.RadiusSM), s.Background(s.Palette.Background),
				s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				s.FocusWithin(s.BorderColor(s.Palette.Focus)),
			).Children(func() {
				ui.Icon(jui.IconSearch).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				in := ui.TextInput(a.bindString(&a.commandPalette.query))
				in.OnChange(func() {
					a.commandPalette.selected = 0
					a.syncBindings()
					a.publishUI()
				})
				in.OnTextKey(func(k ui.TextKey) bool {
					if in.Composing() {
						return false
					}
					curItems := a.commandPaletteItems()
					switch k.Key {
					case ui.KeyEscape:
						a.closeCommandPalette()
						return true
					case ui.KeyDown:
						if len(curItems) > 0 {
							a.commandPalette.selected = (a.commandPalette.selected + 1) % len(curItems)
							a.publishUI()
						}
						return true
					case ui.KeyUp:
						if len(curItems) > 0 {
							a.commandPalette.selected = (a.commandPalette.selected - 1 + len(curItems)) % len(curItems)
							a.publishUI()
						}
						return true
					case ui.KeyEnter:
						if len(curItems) > 0 {
							idx := min(max(0, a.commandPalette.selected), len(curItems)-1)
							a.executeCommandPaletteItem(curItems[idx])
						}
						return true
					}
					return false
				})
				in.Placeholder(i18n.T("Type a command or jump to a chat, project…", "输入指令，或搜索对话、项目快速跳转…")).
					Label("command palette input").
					AutoFocus().
					Style(s.Grow(1), s.BorderWidth(0), s.Background(s.Transparent), s.Padding(jui.SpaceTight, 0), s.FontSize(textSize(textInterface, 1)))
				ui.Text("esc").Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
			})

			// Results list
			if len(items) == 0 {
				ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space24, jui.Space12), s.Align(s.Center), s.Gap(jui.Space8)).Children(func() {
					ui.Icon(jui.IconSearch).Style(s.FontSize(18), s.TextColor(s.Palette.TextMuted))
					ui.Text(i18n.T("No matching commands or items", "没有匹配的指令或项目")).
						Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
				})
				return
			}

			ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MaxHeight(maxH-92)).ScrollbarStyle(jui.MenuScrollbar).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight)).Children(func() {
					for idx, it := range items {
						item := it
						isSel := idx == a.commandPalette.selected
						row := ui.ButtonBase().Style(
							s.Width(s.Fill), s.Height(34), s.Padding(0, jui.Space12), s.Gap(jui.Space8), s.Radius(jui.RadiusSM), s.Align(s.Center),
							s.When(isSel, s.Background(s.Palette.SurfaceHover)),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).Label("palette item " + item.id)
						row.Children(func() {
							if item.icon != nil {
								ui.Icon(item.icon).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
							}
							ui.Text(item.category).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
							ui.Text(item.title).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Shrink(1))
							if item.subtitle != "" {
								ui.Text(item.subtitle).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							} else {
								ui.Spacer()
							}
							if item.shortcut != "" {
								ui.Text(item.shortcut).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
							}
						})
						row.OnClick(func() {
							a.executeCommandPaletteItem(item)
						})
					}
				})
			})

			// Footer hint
			ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space4, jui.Space8, 0, jui.Space8), s.Gap(jui.Space12), s.Align(s.Center),
				s.BorderColor(s.Palette.Border), s.BorderWidth(0.5, 0, 0, 0)).Children(func() {
				ui.Text(i18n.T("↑↓ select · Enter run · Esc close", "↑↓ 选择 · Enter 执行 · Esc 关闭")).
					Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(jui.InkTertiaryColor(t)))
				ui.Spacer()
				ui.Textf("%d", len(items)).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(jui.InkTertiaryColor(t)))
			})
		})
	})
}
