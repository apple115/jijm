package app

import (
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"jijm/internal/host"
	"jijm/internal/maingroup"
)

// whiteboardProjectState is everything the whiteboard keeps per project:
// its layer stack, captured tool adapters, composer draft, mention target and
// scroll anchor. Names may repeat across projects; the map key is the stable
// project ID. The feed itself is the host-backed per-project main group, not
// a filtered workspace-wide list.
type whiteboardProjectState struct {
	id         string
	ready      bool
	layout     whiteboardLayout
	tools      whiteboardTools
	draft      string
	target     maingroup.Target
	scroll     ui.ScrollState
	anchorItem string
}

func (a *App) whiteboardProject() *whiteboardProjectState {
	if a.whiteboard.projects == nil {
		a.whiteboard.projects = make(map[string]*whiteboardProjectState)
	}
	id := a.whiteboardProjectID()
	state := a.whiteboard.projects[id]
	if state == nil {
		state = &whiteboardProjectState{id: id, draft: a.group.drafts[id]}
		a.whiteboard.projects[id] = state
	}
	if !state.ready {
		state.tools = newWhiteboardTools(a.whiteboardToolRuntime())
		state.ready = true
	}
	if state.id != id {
		state.id = id
	}
	return state
}

// whiteboardProjectID is the active project. The whiteboard's own field is
// authoritative: a background chat selection may change selectedProjectID,
// but it must not retarget the project the person is reading.
func (a *App) whiteboardProjectID() string {
	if id := strings.TrimSpace(a.whiteboard.projectID); id != "" {
		if _, ok := a.projectByID(id); ok {
			return id
		}
	}
	if id := strings.TrimSpace(a.selectedProjectID); id != "" {
		if _, ok := a.projectByID(id); ok {
			return id
		}
	}
	if c := a.active(); c != nil {
		if id := strings.TrimSpace(c.meta.ProjectID); id != "" {
			if _, ok := a.projectByID(id); ok {
				return id
			}
		}
	}
	for _, project := range a.projects {
		if id := strings.TrimSpace(project.ID); id != "" {
			return id
		}
	}
	return ""
}

func (a *App) whiteboardCurrentProject() (Project, bool) {
	id := a.whiteboardProjectID()
	if id == "" {
		return Project{}, false
	}
	return a.projectByID(id)
}

// ensureWhiteboardProject installs the first project on a fresh window or
// after the project document finally arrives.
func (a *App) ensureWhiteboardProject() {
	id := a.whiteboardProjectID()
	if id == a.whiteboard.projectID {
		return
	}
	a.whiteboard.projectID = id
	a.selectedProjectID = id
}

// switchWhiteboardProject changes the active project without touching the
// previous project's draft, scroll anchor or captured tools.
func (a *App) switchWhiteboardProject(id string) bool {
	id = strings.TrimSpace(id)
	if id != "" {
		if _, ok := a.projectByID(id); !ok {
			return false
		}
	}
	if id == a.whiteboardProjectID() && id == a.whiteboard.projectID {
		a.whiteboard.projectPicker = false
		return true
	}
	a.whiteboard.projectID = id
	a.selectedProjectID = id
	a.whiteboard.projectPicker = false
	a.whiteboard.palette = whiteboardPaletteState{}
	a.whiteboard.commandError = ""
	a.whiteboard.commandErrorDraft = ""
	a.whiteboard.ignoreChat = ""
	// The feed view, the composer's Bot resolution and the host RPC all read
	// this one project key. Syncing here makes the switch durable before the
	// next frame draws or the next message is accepted.
	a.syncMainGroupProject()
	state := a.whiteboardProject()
	if state.layout.inVisit() {
		if chat := a.chatByID(state.layout.chatID()); chat != nil &&
			strings.TrimSpace(chat.meta.ProjectID) == id {
			a.selectChat(chat.meta.ID)
		} else {
			state.layout.closeVisit()
			state.tools.closeAll(state.layout.openTools())
		}
	}
	if c := a.active(); c != nil && c.meta.ID != state.layout.chatID() {
		if projectID := strings.TrimSpace(c.meta.ProjectID); projectID != "" && projectID != id {
			a.whiteboard.ignoreChat = c.meta.ID
		}
	}
	a.whiteboard.restoreFocus = true
	return true
}

// whiteboardScopedItems is the active project's own host-backed feed. The
// host service is keyed by project, so nothing here filters another project's
// rows: they live in another service (or another GUI snapshot) entirely.
func (a *App) whiteboardScopedItems(projectID string) []maingroup.Item {
	return a.mainGroupItemsFor(projectID)
}

// --- project chip ---------------------------------------------------------

func (a *App) whiteboardProjectChip(c *ui.Context) {
	t := c.Theme()
	project, ok := a.whiteboardCurrentProject()
	label := "选择项目"
	tip := "选择项目"
	if ok {
		label = project.Name
		if strings.TrimSpace(label) == "" {
			label = project.ID
		}
		host := strings.TrimSpace(project.Machine)
		if host == "" {
			host = "本机"
		}
		tip = label + "\n" + host + " · " + project.Path
	}
	b := ui.ButtonBase(c).Height(28).Radius(7).Padding(3, 7).Gap(6).
		AlignItems(ui.Center).Label("whiteboard project").Tooltip(tip).MaxWidth(260)
	b.Children(func() {
		ui.Icon(c, iconProjects).FontSize(12).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, label).FontSize(textSize(textInterface, -0.5)).FontWeight(500).
			TextColor(t.Text).SingleLine().Shrink(1).MinWidth(0)
		ui.Icon(c, iconChevronDown).FontSize(9).TextColor(inkTertiaryColor(t)).Shrink(0)
	})
	if b.Hovered() || a.whiteboard.projectPicker {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		if len(a.projects) == 0 {
			a.openSettingsProjects()
			return
		}
		a.whiteboard.projectPicker = !a.whiteboard.projectPicker
	}
	if len(a.projects) == 0 {
		return
	}
	workbenchPopover(c, b, &a.whiteboard.projectPicker, func() { a.whiteboardProjectPicker(c) })
}

func (a *App) whiteboardProjectPicker(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Width(300).Padding(6).Gap(1).Label("whiteboard project picker").Children(func() {
		for _, project := range a.projects {
			project := project
			selected := project.ID == a.whiteboardProjectID()
			b := ui.ButtonBase(c).Key("whiteboard project "+project.ID).FillWidth().
				Height(40).Radius(7).Padding(4, 8).Gap(8).AlignItems(ui.Center).
				Label("whiteboard project option " + project.ID)
			b.Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					name := strings.TrimSpace(project.Name)
					if name == "" {
						name = project.ID
					}
					ui.Text(c, name).FontSize(textSize(textInterface, -0.5)).TextColor(t.Text).SingleLine()
					detail := strings.TrimSpace(project.Machine)
					if detail == "" {
						detail = "本机"
					}
					if project.Path != "" {
						detail += " · " + project.Path
					}
					ui.Text(c, detail).Font("monospace").FontSize(textSize(textCode, -1.5)).
						TextColor(t.TextMuted).SingleLine().MinWidth(0).Tooltip(project.Path)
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
				a.switchWhiteboardProject(project.ID)
			}
		}
	})
}

// --- project-qualified targets -------------------------------------------

// whiteboardProjectHost resolves the host that owns the project's files and
// Git. In the desktop replica that is the authenticated local host link, not
// an hc connection the GUI may not have. The project id, machine and path are
// captured together so a later switch cannot retarget the tool.
func (a *App) whiteboardProjectHost(project Project) (host.Host, host.ProjectRef, bool) {
	if !a.guiClient {
		local := a.localGitHost()
		if local == nil {
			return nil, host.ProjectRef{}, false
		}
		return local, host.ProjectRef{
			ProjectID: project.ID, Machine: strings.TrimSpace(project.Machine), Cwd: project.Path,
		}, true
	}
	link := a.mainGroupHostLink()
	if link == nil {
		return nil, host.ProjectRef{}, false
	}
	hostID := strings.TrimSpace(project.HostID)
	if hostID == "" {
		hostID = a.localExecutionHostID()
	}
	if hostID == "" {
		hostID = strings.TrimSpace(project.Machine)
	}
	return host.NewRemoteHost(hostID, link, link.Caps()), host.ProjectRef{
		ProjectID: project.ID, Machine: strings.TrimSpace(project.Machine), Cwd: project.Path,
	}, true
}

func (a *App) whiteboardGitTarget() (whiteboardGitTarget, bool) {
	project, ok := a.whiteboardCurrentProject()
	if !ok || strings.TrimSpace(project.Path) == "" {
		return whiteboardGitTarget{}, false
	}
	h, ref, ok := a.whiteboardProjectHost(project)
	if !ok || h.Git() == nil {
		return whiteboardGitTarget{}, false
	}
	on := strings.TrimSpace(project.Machine)
	return newWhiteboardGitTarget(h.Git(), ref, on, project.Path, "")
}

func (a *App) whiteboardFilesBase() (filesTarget, host.Files, host.ProjectRef, bool) {
	project, ok := a.whiteboardCurrentProject()
	if !ok || strings.TrimSpace(project.Path) == "" {
		return filesTarget{}, nil, host.ProjectRef{}, false
	}
	target := filesTarget{
		Key: "project:" + project.ID, On: strings.TrimSpace(project.Machine),
		Root: filepath.Clean(project.Path),
	}
	if a.guiClient {
		h, ref, ok := a.whiteboardProjectHost(project)
		if !ok || h.Files() == nil {
			return filesTarget{}, nil, host.ProjectRef{}, false
		}
		return target, h.Files(), ref, true
	}
	source, ok := a.filesSourceFor(target)
	if !ok {
		return filesTarget{}, nil, host.ProjectRef{}, false
	}
	ref := source.ref
	ref.ProjectID = project.ID
	ref.Cwd = target.Root
	return target, source.files, ref, true
}

func (a *App) resolveWhiteboardFilesInput(input string) (whiteboardFilesTarget, bool) {
	base, files, ref, ok := a.whiteboardFilesBase()
	if !ok {
		return whiteboardFilesTarget{}, false
	}
	return whiteboardFilesTargetFromInput(files, ref, base.On, base.Root, input)
}

func (a *App) whiteboardTerminalTarget() (whiteboardTerminalTarget, bool) {
	projectID := a.whiteboardProjectID()
	a.selectedProjectID = projectID
	var item *terminalItem
	if selected := a.terminals.selected; selected != nil && terminalInProject(selected, projectID) {
		item = selected
	}
	if item == nil {
		for _, candidate := range a.projectTerminalsFor(projectID) {
			if candidate.phase == shellLive || candidate.phase == shellStarting {
				item = candidate
				break
			}
		}
	}
	if item == nil {
		if reusable := a.reusableTerminal(); reusable != nil {
			if pid := strings.TrimSpace(reusable.projectID); pid == "" || pid == projectID {
				item = reusable
			}
		}
	}
	if item == nil {
		item = a.createTerminal(a.terminalDefaultOn())
	}
	if item == nil {
		return whiteboardTerminalTarget{}, false
	}
	prev := a.terminals.selected
	a.terminals.selected = item
	if prev != nil && prev != item {
		a.detachTerminal(prev)
	}
	a.openTerminalStream(item)
	return newWhiteboardTerminalTarget(item)
}

func terminalInProject(item *terminalItem, projectID string) bool {
	if item == nil {
		return false
	}
	return strings.TrimSpace(item.projectID) == strings.TrimSpace(projectID)
}

// --- mentions -------------------------------------------------------------

type whiteboardMentionSpan struct {
	bot   Bot
	start int
	end   int
}

// whiteboardMentionQuery returns the mention being typed at the end of the
// draft. The composer offers only this project's Bots.
func whiteboardMentionQuery(draft string) (start int, query string, ok bool) {
	at := strings.LastIndex(draft, "@")
	if at < 0 {
		return 0, "", false
	}
	if at > 0 {
		before, _ := utf8.DecodeLastRuneInString(draft[:at])
		if !unicode.IsSpace(before) {
			return 0, "", false
		}
	}
	tail := draft[at+1:]
	if strings.ContainsFunc(tail, unicode.IsSpace) {
		return 0, "", false
	}
	return at, tail, true
}

func whiteboardMentionMatches(project Project, draft string) []whiteboardMentionSpan {
	bots := ProjectBots(project)
	var spans []whiteboardMentionSpan
	lower := strings.ToLower(draft)
	for _, bot := range bots {
		name := strings.TrimSpace(bot.Name)
		if name == "" {
			continue
		}
		needle := "@" + strings.ToLower(name)
		for offset := 0; offset <= len(lower)-len(needle); {
			index := strings.Index(lower[offset:], needle)
			if index < 0 {
				break
			}
			start := offset + index
			end := start + len(needle)
			if mentionBoundary(draft, start, end) {
				spans = append(spans, whiteboardMentionSpan{bot: bot, start: start, end: end})
				break
			}
			offset = end
		}
	}
	// A longer name that starts at the same place wins over its prefix.
	kept := spans[:0]
	for _, span := range spans {
		overlapped := false
		for _, other := range spans {
			if other.start == span.start && other.end > span.end {
				overlapped = true
				break
			}
		}
		if !overlapped {
			kept = append(kept, span)
		}
	}
	return kept
}

func mentionBoundary(text string, start, end int) bool {
	if start > 0 {
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		if !unicode.IsSpace(before) && !strings.ContainsRune("，。,.!?;:、（）()[]{}", before) {
			return false
		}
	}
	if end < len(text) {
		after, _ := utf8.DecodeRuneInString(text[end:])
		if !unicode.IsSpace(after) && !strings.ContainsRune("，。,.!?;:、（）()[]{}", after) {
			return false
		}
	}
	return true
}

func (a *App) whiteboardMentionTarget(project Project, draft string) (maingroup.Target, error) {
	spans := whiteboardMentionMatches(project, draft)
	unique := make(map[string]whiteboardMentionSpan)
	for _, span := range spans {
		unique[span.bot.Key()] = span
	}
	if len(unique) == 0 {
		return maingroup.Target{}, nil
	}
	if len(unique) > 1 {
		return maingroup.Target{}, errWhiteboardOneBot
	}
	for _, span := range unique {
		return maingroup.Target{
			ProjectID: project.ID, BotID: span.bot.Key(),
			BotName: span.bot.Name, ProjectName: project.Name,
			HostID: strings.TrimSpace(project.HostID),
		}, nil
	}
	return maingroup.Target{}, nil
}

type whiteboardMentionError string

func (e whiteboardMentionError) Error() string { return string(e) }

const errWhiteboardOneBot = whiteboardMentionError("一次只能指派一个 Bot")
