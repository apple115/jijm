package app

import (
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

type archiveUIState struct {
	open  bool
	query string
}

type archiveGroup struct {
	Project Project
	Name    string
	Chats   []*chatState
}

func (a *App) openArchive() {
	a.retractWorkbenchPeek()
	if a.settingsOpen {
		a.closeSettings()
		if a.settingsOpen {
			return
		}
	}
	a.archive.open = true
	a.publishUI()
}

func (a *App) closeArchive() {
	a.archive.open = false
	a.archive.query = ""
	a.publishUI()
}

func (a *App) openArchivedChat(chat *chatState) {
	if chat == nil {
		return
	}
	a.closeArchive()
	a.openChatInWorkbench(chat.meta.ID)
}

func (a *App) restoreArchivedChat(chat *chatState) {
	changed, err := a.setChatArchived(chat, false, time.Now())
	if err != nil {
		a.notify(err.Error(), true)
		a.publishUI()
		return
	}
	if changed && chat != nil {
		title := sidebarChatTitle(chat.meta.Title)
		a.notifyUndo(i18n.Tf("Restored %q", "已恢复「%s」", title), i18n.T("Undo", "撤销"), func() {
			if _, err := a.setChatArchived(chat, true, time.Now()); err != nil {
				a.notify(err.Error(), true)
			}
			a.publishUI()
		})
	}
	a.publishUI()
}

func (a *App) archiveGroups() []archiveGroup {
	chats := a.archivedChats()
	groups := make([]archiveGroup, 0, len(a.projects)+1)
	index := make(map[string]int, len(a.projects))
	for _, p := range a.projects {
		index[p.ID] = len(groups)
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = "未命名项目"
		}
		groups = append(groups, archiveGroup{Project: p, Name: name})
	}
	var loose []*chatState
	for _, chat := range chats {
		if i, ok := index[strings.TrimSpace(chat.meta.ProjectID)]; ok {
			groups[i].Chats = append(groups[i].Chats, chat)
			continue
		}
		loose = append(loose, chat)
	}
	out := groups[:0]
	for _, group := range groups {
		if len(group.Chats) > 0 {
			out = append(out, group)
		}
	}
	if len(loose) > 0 {
		out = append([]archiveGroup{{Name: generalChatName(), Chats: loose}}, out...)
	}
	return out
}

func archiveChatMatches(query, projectName string, chat *chatState) bool {
	if chat == nil {
		return false
	}
	return filterMatch(query, chat.meta.Title, projectName)
}

func (a *App) archiveFrame() {
	hasAny := sel(a, func() bool { return len(a.archivedChats()) > 0 })
	count := sel(a, func() int { return len(a.archivedChats()) })
	groupKeys := selFunc(a, func() []string { return a.archiveGroupKeys() }, slices.Equal)
	noMatches := sel(a, func() bool { return len(a.archiveGroupKeys()) == 0 })
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Label("archive frame").Children(func() {
		a.archiveFrameHeader(count, hasAny)
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Label("archive content").Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(settingsFormMaxWidth), s.Padding(jui.Space20, jui.Space24, jui.Space32, jui.Space24), s.Gap(jui.Space20)).Label("archive body").Children(func() {
				settingsSectionHeader("归档的对话", "归档只是从列表隐藏，不会删除消息；随时可以恢复。")
				ui.Show(hasAny, func() {
					a.archiveSearchField()
					ui.For(groupKeys, func(key string) string { return key }, func(key string) {
						a.archiveGroupSection(key)
					})
					ui.Show(noMatches, func() {
						archiveEmptyCard(jui.IconSearch,
							"没有匹配的归档对话",
							"换个关键词试试，或清空当前筛选条件。",
							"清空搜索",
							func() {
								a.archive.query = ""
								a.syncBindings()
								a.publishUI()
							},
						)
					})
				}, func() {
					archiveEmptyCard(jui.IconArchive,
						"没有归档的对话",
						"从侧边栏菜单归档暂时不用的对话，列表更清爽，历史记录依然保留。",
						"", nil,
					)
				})
			})
		})
	})
}

func archiveProjectName(p Project) string {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = "未命名项目"
	}
	return name
}

func (a *App) archiveGroupKeys() []string {
	chats := a.archivedChats()
	byProject := make(map[string][]*chatState, len(a.projects)+1)
	for _, chat := range chats {
		id := strings.TrimSpace(chat.meta.ProjectID)
		byProject[id] = append(byProject[id], chat)
	}
	known := make(map[string]bool, len(a.projects))
	keys := make([]string, 0, len(a.projects)+1)
	for _, p := range a.projects {
		known[p.ID] = true
		name := archiveProjectName(p)
		for _, chat := range byProject[p.ID] {
			if archiveChatMatches(a.archive.query, name, chat) {
				keys = append(keys, p.ID)
				break
			}
		}
	}
	for _, chat := range chats {
		if known[strings.TrimSpace(chat.meta.ProjectID)] {
			continue
		}
		if archiveChatMatches(a.archive.query, generalChatName(), chat) {
			keys = append([]string{""}, keys...)
			break
		}
	}
	return keys
}

func (a *App) archiveGroupKnown(id string) bool {
	for _, p := range a.projects {
		if p.ID == id {
			return true
		}
	}
	return false
}

func (a *App) archiveGroupName(key string) string {
	if p, ok := a.projectByID(key); ok {
		return archiveProjectName(p)
	}
	return generalChatName()
}

func (a *App) archiveGroupChats(key string) []*chatState {
	name := a.archiveGroupName(key)
	var out []*chatState
	for _, chat := range a.archivedChats() {
		id := strings.TrimSpace(chat.meta.ProjectID)
		if key == "" {
			if a.archiveGroupKnown(id) {
				continue
			}
		} else if id != key {
			continue
		}
		if archiveChatMatches(a.archive.query, name, chat) {
			out = append(out, chat)
		}
	}
	return out
}

func (a *App) archiveGroupSection(key string) {
	chats := selFunc(a, func() []*chatState { return a.archiveGroupChats(key) }, slices.Equal)
	name := sel(a, func() string { return a.archiveGroupName(key) })
	count := sel(a, func() int { return len(a.archiveGroupChats(key)) })
	archiveGroupHeader(key, name, count, jui.ListRowExitMotion())
	ui.For(chats, func(chat *chatState) string { return chat.meta.ID }, func(chat *chatState) {
		a.archiveChatRow(chat, jui.ListRowExitMotion())
	})
}

func (a *App) archiveFrameHeader(count *ui.Memo[int], hasAny *ui.Memo[bool]) {
	ui.Row().Label("archive header").Style(s.Height(jui.BandHeight), s.NoShrink(true), s.Width(s.Fill), s.Gap(jui.Space8), s.Padding(0, jui.Space12), s.Align(s.Center), s.Background(s.Palette.
		Background), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
		jui.IconButton(jui.IconArrowLeft, "close archive", "返回", false, a.closeArchive)
		ui.Icon(jui.IconArchive).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
		ui.Text(i18n.T("Archive", "归档")).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text))
		ui.Show(hasAny, func() {
			ui.Textf("%d", count).Style(s.FontSize(textSize(textCode, -1)), s.Font("monospace"), s.TextColor(s.Palette.
				TextMuted)).Tooltip(func() string { return fmt.Sprintf("%d 个归档会话", count.Get()) })
		})
		ui.Spacer()

		jui.IconButton(jui.IconGear, "open settings from archive", "设置", false, a.openSettings)
	})
}

func (a *App) archiveSearchField() {
	c := ui.Current()
	t := c.Theme()
	hasQuery := sel(a, func() bool { return a.archive.query != "" })
	jui.SearchField(a.bindString(&a.archive.query), jui.SearchFieldOptions{
		Placeholder: "搜索归档的对话",
		Label:       "archive search",
		Height:      30,
		IconSize:    12,
		FontSize:    textSize(textInterface, 0),
		Background:  jui.RaisedSurface(t),
		OnChange: func() {
			a.syncBindings()
			a.publishUI()
		},
		Trailing: func() {
			ui.Show(hasQuery, func() {
				clear := ui.ButtonBase().Style(s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS), s.Hover(s.Background(s.Palette.SurfaceHover))).Label("clear archive search").
					Tooltip("清空搜索").Children(func() {
					ui.Text("清空").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
				})
				clear.OnClick(func() {
					a.archive.query = ""
					a.syncBindings()
					a.publishUI()
				})
			})
		},
	})

}

func archiveGroupHeader(groupKey string, name *ui.Memo[string], count *ui.Memo[int], tr s.Attr) {
	ui.Row().Key("archive-group:"+groupKey).Style(tr).
		Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center), s.Padding(jui.Space4, 0, 0, 0)).
		Label("archive group " + groupKey).Children(func() {
		ui.Text(name).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.
			TextMuted), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
		ui.Textf("%d", count).Style(s.FontSize(textSize(textCode, -1)), s.Font("monospace"), s.TextColor(s.Palette.
			TextMuted))
	})
}

func (a *App) archiveChatRow(chat *chatState, tr s.Attr) {
	title := sel(a, func() string {
		text := sidebarChatTitle(chat.meta.Title)
		if strings.TrimSpace(text) == "" {
			text = "未命名会话"
		}
		return text
	})
	meta := sel(a, func() string {
		projectName := a.archiveGroupName(strings.TrimSpace(chat.meta.ProjectID))
		archivedAt := time.UnixMilli(chat.meta.ArchivedAt)
		return fmt.Sprintf("%s · 归档于 %s", projectName, archivedAt.Local().Format("2006-01-02 15:04"))
	})
	row := ui.Row().Key("archive-row:"+chat.meta.ID).Style(tr).
		Style(s.Width(s.Fill), s.Height(44), s.Gap(jui.Space8), s.Align(s.Center)).
		Label("archive row line " + chat.meta.ID)
	row.Children(func() {
		open := ui.ButtonBase().Style(s.Grow(1), s.MinWidth(0), s.Height(44), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Justify(s.Start), s.Hover(s.Background(s.Palette.SurfaceHover))).Label("archive row " + chat.meta.ID).Tooltip(title).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
				ui.Text(title).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(500), s.TextColor(s.Palette.
					Text), s.SingleLine(true), s.MinWidth(0))
				ui.Text(meta).Label("archive meta "+chat.meta.ID).
					Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0)).Tooltip(meta)
			})
		})
		open.OnClick(func() {
			a.openArchivedChat(chat)
			a.publishUI()
		})
		restore := ui.ButtonBase().Style(s.Height(26), s.Padding(0, jui.Space12), s.Radius(jui.RadiusXS), s.Hover(s.Background(s.Palette.SurfaceHover))).
			Label("archive restore " + chat.meta.ID).Tooltip(i18n.T("Restore this chat", "恢复这个会话")).
			Children(func() {
				ui.Text(i18n.T("Restore", "恢复")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
			})
		restore.OnClick(func() {
			a.restoreArchivedChat(chat)
		})
	})
}

func archiveEmptyCard(icon *ui.SVG, title, subtitle, actionText string, onAction func()) {
	c := ui.Current()
	t := c.Theme()
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(jui.Space32, jui.Space20), s.Radius(jui.RadiusMD),
		s.Background(jui.RaisedSurface(t)), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
		s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8),
	).Children(func() {
		ui.Icon(icon).Style(s.FontSize(22), s.TextColor(s.Palette.TextMuted))
		ui.Text(title).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text))
		if subtitle != "" {
			ui.Text(subtitle).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.TextMuted))
		}
		if actionText != "" && onAction != nil {
			b := ui.ButtonBase().Style(
				s.Margin(4, 0, 0, 0), s.Padding(jui.Space4, jui.Space12), s.Radius(jui.RadiusSM),
				s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			).Label(actionText).Children(func() {
				ui.Text(actionText).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text))
			})
			b.OnClick(onAction)
		}
	})
}

func (a *App) archivePane() ui.Element {
	narrow := a.sidebarWidth < 100
	count := len(a.archivedChats())
	active := sel(a, func() bool { return a.archive.open })
	tip := "归档：查看和恢复归档的会话"
	if count > 0 {
		tip += fmt.Sprintf(" · %d 个", count)
	}
	b := ui.ButtonBase().Style(s.Padding(jui.SpaceTight, jui.Space4), s.Radius(jui.RadiusXS), s.Hover(s.Background(s.Palette.SurfaceHover)), s.When(active, s.Background(s.Palette.Surface))).Label("archive entry").Tooltip(tip)
	b.Children(func() {
		if narrow {
			ui.Icon(jui.IconArchive).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			return
		}
		ui.Text(i18n.T("Archive", "归档")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
	})
	b.OnClick(func() {
		a.openArchive()
	})
	return b
}
