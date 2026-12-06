package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// archiveUIState is the 归档 page: whether it replaces the chat area and the
// query narrowing its list. Everything else comes from the chats themselves,
// so a document reconcile updates the page without a copy to keep in sync.
type archiveUIState struct {
	open  bool
	query string
}

// archiveGroup is one project's archived chats. Projectless chats and chats
// whose project document is gone share the last group.
type archiveGroup struct {
	Project Project
	Name    string
	Chats   []*chatState
}

// openArchive shows the 归档 page. It and Settings are pages of the same
// column, so opening one closes the other.
func (a *App) openArchive() {
	a.retractWorkbenchPeek()
	if a.settingsOpen {
		a.closeSettings()
		if a.settingsOpen {
			return
		}
	}
	a.archive.open = true
}

// closeArchive returns to the conversation and forgets the query, so the next
// visit starts from the whole archive.
func (a *App) closeArchive() {
	a.archive.open = false
	a.archive.query = ""
}

// openArchivedChat opens one archived chat without restoring it: the archive
// page is a way in, not an implicit restore.
func (a *App) openArchivedChat(chat *chatState) {
	if chat == nil {
		return
	}
	a.closeArchive()
	a.openChatInWorkbench(chat.meta.ID)
}

// restoreArchivedChat is the page's 恢复 action; the chat returns to its
// project group immediately.
func (a *App) restoreArchivedChat(chat *chatState) {
	if _, err := a.setChatArchived(chat, false, time.Now()); err != nil {
		a.notify(err.Error(), true)
	}
}

// archiveGroups groups the archive by project in the sidebar's project order.
// Chats whose project id does not resolve land in one trailing 未分组 group.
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
		out = append(out, archiveGroup{Name: "未分组", Chats: loose})
	}
	return out
}

// archiveChatMatches is the page's search: the title and the project name,
// with the same word-wise filter the sidebar uses.
func archiveChatMatches(query, projectName string, chat *chatState) bool {
	if chat == nil {
		return false
	}
	return filterMatch(query, chat.meta.Title, projectName)
}

// archiveFrame replaces the chat area while the 归档 page is open, in the
// same geometry as the Settings frame so moving between them keeps its place.
func (a *App) archiveFrame(c *ui.Context) {
	ui.Column(c).FillWidth().FillHeight().Label("archive frame").Children(func() {
		a.archiveFrameHeader(c)
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Label("archive content").Children(func() {
			ui.Column(c).FillWidth().MaxWidth(settingsFormMaxWidth).
				Padding(20, 24, 32, 24).Gap(18).Label("archive body").Children(func() {
				settingsSectionHeader(c, "归档的对话", "归档只是从列表隐藏，不会删除消息；随时可以恢复。")
				if len(a.archivedChats()) == 0 {
					archiveEmptyState(c, "没有归档的对话")
					return
				}
				a.archiveSearchField(c)
				type archiveSection struct {
					key   string
					name  string
					chats []*chatState
				}
				var sections []archiveSection
				var keys []string
				for _, group := range a.archiveGroups() {
					chats := make([]*chatState, 0, len(group.Chats))
					for _, chat := range group.Chats {
						if archiveChatMatches(a.archive.query, group.Name, chat) {
							chats = append(chats, chat)
						}
					}
					if len(chats) == 0 {
						continue
					}
					groupKey := group.Project.ID + ":" + group.Name
					keys = append(keys, "archive-group:"+groupKey)
					for _, chat := range chats {
						keys = append(keys, "archive-row:"+chat.meta.ID)
					}
					sections = append(sections, archiveSection{key: groupKey, name: group.Name, chats: chats})
				}
				tr := a.listExitTransition(c, "archive:"+cleanName(a.archive.query), keys, jui.ListRowExitTransition)
				for _, sec := range sections {
					archiveGroupHeader(c, sec.key, sec.name, len(sec.chats), tr)
					for _, chat := range sec.chats {
						a.archiveChatRow(c, sec.name, chat, tr)
					}
				}
				if len(sections) == 0 {
					archiveEmptyState(c, "没有匹配的归档对话")
				}
			})
		})
	})
}

// archiveFrameHeader is the page's one 36 DIP row: back, the neutral archive
// mark, the title and the count. It matches the Settings header.
func (a *App) archiveFrameHeader(c *ui.Context) {
	t := c.Theme()
	count := len(a.archivedChats())
	ui.Row(c).Label("archive header").Height(jui.BandHeight).Shrink(0).FillWidth().
		Gap(8).Padding(0, 12).AlignItems(ui.Center).Background(t.Background).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		jui.IconButton(c, jui.IconArrowLeft, "close archive", "返回", false, a.closeArchive)
		ui.Icon(c, jui.IconArchive).FontSize(13).TextColor(t.TextMuted)
		ui.Text(c, "归档").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text)
		if count > 0 {
			ui.Text(c, fmt.Sprint(count)).FontSize(textSize(textCode, -1)).Font("monospace").
				TextColor(t.TextMuted).Tooltip(fmt.Sprintf("%d 个归档会话", count))
		}
		ui.Spacer(c)
		// The chat header's settings entry is hidden while this page replaces
		// the chat area, so the page carries the same gear for a one-click
		// switch between the two pages.
		jui.IconButton(c, jui.IconGear, "open settings from archive", "设置", false, a.openSettings)
	})
}

// archiveSearchField is the page's one filter field, drawn like the
// sidebar's: a quiet surface, a search glyph and a word to clear it.
func (a *App) archiveSearchField(c *ui.Context) {
	t := c.Theme()
	row := ui.Row(c).FillWidth().Height(30).Gap(7).Padding(0, 8).Radius(6).
		Background(jui.RaisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border).
		AlignItems(ui.Center).Label("archive search row")
	var in ui.Element
	row.Children(func() {
		ui.Icon(c, jui.IconSearch).FontSize(12).TextColor(t.TextMuted)
		in = ui.TextInput(c, &a.archive.query).Label("archive search").Grow(1).
			BorderWidth(0).Background(ui.Transparent).Padding(2, 0).
			FontSize(textSize(textInterface, 0)).Placeholder("搜索归档的对话")
		if a.archive.query != "" {
			clear := ui.ButtonBase(c).Padding(2, 6).Radius(5).Label("clear archive search").
				Tooltip("清空搜索").Children(func() {
				ui.Text(c, "清空").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
			})
			if clear.Hovered() {
				clear.Background(t.SurfaceHover)
			}
			if clear.Clicked() {
				a.archive.query = ""
			}
		}
	})
	if in.Focused() {
		row.BorderColor(t.Focus)
	}
}

func archiveGroupHeader(c *ui.Context, groupKey, name string, count int, tr ui.ElementTransition) {
	t := c.Theme()
	ui.Row(c).Key("archive-group:"+groupKey).Transition(tr).
		FillWidth().Gap(6).AlignItems(ui.Center).Padding(4, 0, 0, 0).
		Label("archive group " + name).Children(func() {
		ui.Text(c, name).FontSize(textSize(textInterface, 0)).FontWeight(600).
			TextColor(t.TextMuted).SingleLine().MinWidth(0).Grow(1)
		ui.Text(c, fmt.Sprint(count)).FontSize(textSize(textCode, -1)).Font("monospace").
			TextColor(t.TextMuted)
	})
}

// archiveChatRow is one archived conversation: title, project and archive
// time, a click that opens it, and the one 恢复 action. The archived time is
// absolute, matching the sidebar's age tooltip.
func (a *App) archiveChatRow(c *ui.Context, projectName string, chat *chatState, tr ui.ElementTransition) {
	t := c.Theme()
	title := sidebarChatTitle(chat.meta.Title)
	if strings.TrimSpace(title) == "" {
		title = "未命名会话"
	}
	archivedAt := time.UnixMilli(chat.meta.ArchivedAt)
	meta := fmt.Sprintf("%s · 归档于 %s", projectName, archivedAt.Local().Format("2006-01-02 15:04"))
	row := ui.Row(c).Key("archive-row:" + chat.meta.ID).Transition(tr).
		FillWidth().Height(44).Gap(8).AlignItems(ui.Center).
		Label("archive row line " + chat.meta.ID)
	var open ui.Element
	row.Children(func() {
		open = ui.ButtonBase(c).Grow(1).MinWidth(0).Height(44).Padding(0, 8).Radius(6).
			Label("archive row " + chat.meta.ID).Tooltip(title).Justify(ui.Start).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(textSize(textInterface, 1)).FontWeight(500).
					TextColor(t.Text).SingleLine().MinWidth(0)
				ui.Text(c, meta).Label("archive meta " + chat.meta.ID).
					FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
					SingleLine().MinWidth(0).Tooltip(meta)
			})
		})
		if open.Hovered() {
			open.Background(t.SurfaceHover)
		}
		restore := ui.ButtonBase(c).Height(26).Padding(0, 10).Radius(5).
			Label("archive restore " + chat.meta.ID).Tooltip("恢复这个会话").
			Children(func() {
				ui.Text(c, "恢复").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			})
		if restore.Hovered() {
			restore.Background(t.SurfaceHover)
		}
		if restore.Clicked() {
			a.restoreArchivedChat(chat)
		}
	})
	if open.Clicked() {
		a.openArchivedChat(chat)
	}
}

func archiveEmptyState(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(textSize(textInterface, 0)).
		TextColor(c.Theme().TextMuted).Padding(2, 0, 6, 0)
}

// archivePane is the sidebar footer's archive entry: one quiet word at the
// left edge, with the count in its tooltip. The narrow rail keeps just the
// mark.
func (a *App) archivePane(c *ui.Context) ui.Element {
	t := c.Theme()
	narrow := a.sidebarWidth < 100
	count := len(a.archivedChats())
	tip := "归档：查看和恢复归档的会话"
	if count > 0 {
		tip += fmt.Sprintf(" · %d 个", count)
	}
	b := ui.ButtonBase(c).Padding(2, 4).Radius(5).Label("archive entry").Tooltip(tip)
	b.Children(func() {
		if narrow {
			ui.Icon(c, jui.IconArchive).FontSize(12).TextColor(t.TextMuted)
			return
		}
		ui.Text(c, "归档").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
			SingleLine()
	})
	if a.archive.open {
		b.Background(t.Surface)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.openArchive()
	}
	return b
}
