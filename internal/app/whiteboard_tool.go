package app

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"jijm/internal/host"
)

type whiteboardToolRuntime struct {
	Submit   func(func())
	Terminal whiteboardTerminalRuntime
}

type whiteboardTerminalRuntime struct {
	Open      func(*terminalItem)
	FullView  func(*terminalItem)
	NewShell  func()
	ApplyFont func(terminalScreen, *terminalFontState)
}

type whiteboardGitTarget struct {
	ProjectID string
	On        string
	Cwd       string
	Repo      string
	Host      host.Git
	Ref       host.ProjectRef
}

func newWhiteboardGitTarget(g host.Git, ref host.ProjectRef, on, cwd, repo string) (whiteboardGitTarget, bool) {
	cwd, repo = strings.TrimSpace(cwd), strings.TrimSpace(repo)
	if g == nil || (cwd == "" && repo == "") {
		return whiteboardGitTarget{}, false
	}
	return whiteboardGitTarget{
		ProjectID: strings.TrimSpace(ref.ProjectID),
		On:        on, Cwd: cwd, Repo: repo, Host: g, Ref: ref,
	}, true
}

func (t whiteboardGitTarget) identity() string {
	return "git:" + t.ProjectID + ":" + t.On + ":" + t.Cwd + ":" + t.Repo
}

func (t whiteboardGitTarget) display() string {
	where := t.Repo
	if where == "" {
		where = t.Cwd
	}
	if t.On != "" {
		return t.On + ":" + where
	}
	return where
}

type whiteboardFilesTarget struct {
	ProjectID string
	On        string
	Root      string
	Path      string
	Rel       string
	Line      int
	Files     host.Files
	Ref       host.ProjectRef
}

func newWhiteboardFilesTarget(files host.Files, ref host.ProjectRef, on, root, path string, line int) (whiteboardFilesTarget, bool) {
	root, path = strings.TrimSpace(root), strings.TrimSpace(path)
	if files == nil || root == "" || path == "" {
		return whiteboardFilesTarget{}, false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	path = filepath.Clean(path)
	rel, ok := filesHostRel(root, path)
	if !ok || rel == "" {
		return whiteboardFilesTarget{}, false
	}
	if line < 0 {
		line = 0
	}
	return whiteboardFilesTarget{
		ProjectID: strings.TrimSpace(ref.ProjectID),
		On:        on, Root: filepath.Clean(root), Path: path, Rel: rel,
		Line: line, Files: files, Ref: ref,
	}, true
}

func splitWhiteboardPathLine(raw string) (string, int) {
	raw = strings.TrimSpace(raw)
	i := strings.LastIndex(raw, ":")
	if i <= 0 {
		return raw, 0
	}
	line, err := strconv.Atoi(raw[i+1:])
	if err != nil || line < 1 {
		return raw, 0
	}
	return raw[:i], line
}

func whiteboardFilesTargetFromInput(files host.Files, ref host.ProjectRef, on, root, input string) (whiteboardFilesTarget, bool) {
	path, line := splitWhiteboardPathLine(input)
	return newWhiteboardFilesTarget(files, ref, on, root, path, line)
}

func (t whiteboardFilesTarget) identity() string {
	return "files:" + t.ProjectID + ":" + t.On + ":" + t.Root + ":" + t.Rel
}

func (t whiteboardFilesTarget) display() string {
	where := t.Path
	if where == "" {
		where = t.Rel
	}
	if t.Line > 0 {
		where += ":" + strconv.Itoa(t.Line)
	}
	if t.On != "" {
		return t.On + ":" + where
	}
	return where
}

type whiteboardTerminalTarget struct {
	ProjectID string
	Item      *terminalItem
	Identity  string
	Display   string
}

func newWhiteboardTerminalTarget(item *terminalItem) (whiteboardTerminalTarget, bool) {
	if item == nil {
		return whiteboardTerminalTarget{}, false
	}
	id := item.hcName
	if id == "" {
		id = item.name
	}
	if id == "" {
		id = item.address
	}
	if id == "" {
		return whiteboardTerminalTarget{}, false
	}
	host := item.host
	if item.jijmHost != "" {
		host = item.jijmHost
	}
	display := item.name
	if machine := item.machineLabel(); machine != "" {
		display += " · " + machine
	}
	if cwd := strings.TrimSpace(item.cwd); cwd != "" {
		display += " · " + cwd
	}
	projectID := strings.TrimSpace(item.projectID)
	return whiteboardTerminalTarget{
		ProjectID: projectID, Item: item,
		Identity: "term:" + projectID + ":" + host + ":" + id, Display: display,
	}, true
}

type whiteboardTools struct {
	runtime whiteboardToolRuntime
	git     map[string]*whiteboardGitTool
	files   map[string]*whiteboardFilesTool
	term    map[string]*whiteboardTerminalTool
}

func newWhiteboardTools(runtime whiteboardToolRuntime) whiteboardTools {
	return whiteboardTools{runtime: runtime}
}

func (t *whiteboardTools) openGit(target whiteboardGitTarget) (whiteboardTool, bool) {
	if target.Host == nil {
		return whiteboardTool{}, false
	}
	key := target.identity()
	if t.git == nil {
		t.git = make(map[string]*whiteboardGitTool)
	}
	state := t.git[key]
	if state == nil {
		state = &whiteboardGitTool{historyTab: true}
		t.git[key] = state
	}
	state.changesFirst = false
	state.open(target, t.runtime.Submit)
	return whiteboardTool{Kind: whiteboardToolGit, Target: key, Title: target.display()}, true
}

func (t *whiteboardTools) openGitChanges(target whiteboardGitTarget) (whiteboardTool, bool) {
	tool, ok := t.openGit(target)
	if !ok {
		return whiteboardTool{}, false
	}
	state := t.git[tool.Target]
	if state == nil {
		return whiteboardTool{}, false
	}
	state.changesFirst = true
	state.historyTab = false
	state.selectedCommit = ""
	state.selectedEntry = ""
	if len(state.entries) > 0 {
		state.selectEntry(state.entries[0].Path)
	}
	return tool, true
}

func (t *whiteboardTools) openFiles(target whiteboardFilesTarget) (whiteboardTool, bool) {
	if target.Files == nil {
		return whiteboardTool{}, false
	}
	key := target.identity()
	if t.files == nil {
		t.files = make(map[string]*whiteboardFilesTool)
	}
	state := t.files[key]
	if state == nil {
		state = &whiteboardFilesTool{}
		t.files[key] = state
	}
	state.open(target, t.runtime.Submit)
	return whiteboardTool{Kind: whiteboardToolFiles, Target: key, Title: target.display()}, true
}

func (t *whiteboardTools) openTerminal(target whiteboardTerminalTarget) (whiteboardTool, bool) {
	if target.Item == nil || target.Identity == "" {
		return whiteboardTool{}, false
	}
	if t.term == nil {
		t.term = make(map[string]*whiteboardTerminalTool)
	}
	state := t.term[target.Identity]
	if state == nil {
		state = &whiteboardTerminalTool{}
		t.term[target.Identity] = state
	}
	state.open(target, t.runtime.Terminal)
	return whiteboardTool{Kind: whiteboardToolTerminal, Target: target.Identity, Title: target.Display}, true
}

func (t *whiteboardTools) close(tool whiteboardTool) {
	switch tool.Kind {
	case whiteboardToolGit:
		if state := t.git[tool.Target]; state != nil {
			state.close()
			delete(t.git, tool.Target)
		}
	case whiteboardToolFiles:
		if state := t.files[tool.Target]; state != nil {
			state.close()
			delete(t.files, tool.Target)
		}
	case whiteboardToolTerminal:
		if state := t.term[tool.Target]; state != nil {
			state.close()
			delete(t.term, tool.Target)
		}
	}
}

func (t *whiteboardTools) closeAll(tools []whiteboardTool) {
	for _, tool := range tools {
		t.close(tool)
	}
}

func (t *whiteboardTools) view(c *ui.Context, tool whiteboardTool) {
	switch tool.Kind {
	case whiteboardToolGit:
		if state := t.git[tool.Target]; state != nil {
			state.view(c)
			return
		}
	case whiteboardToolFiles:
		if state := t.files[tool.Target]; state != nil {
			state.view(c)
			return
		}
	case whiteboardToolTerminal:
		if state := t.term[tool.Target]; state != nil {
			state.view(c, t.runtime.Terminal)
			return
		}
	}
	whiteboardToolUnavailable(c)
}

func whiteboardToolUnavailable(c *ui.Context) {
	ui.Row(c).FillWidth().Padding(12).Children(func() {
		ui.Text(c, "工具状态不可用，请重新打开").FontSize(textSize(textInterface, 0)).
			TextColor(c.Theme().TextMuted).SingleLine()
	})
}

func whiteboardToolSubmit(submit func(func()), fn func()) {
	if submit == nil {
		fn()
		return
	}
	submit(fn)
}

func whiteboardToolRun(submit func(func()), work func()) {
	if submit == nil {
		work()
		return
	}
	go work()
}

func whiteboardToolAction(c *ui.Context, ic *ui.SVG, label, tip string, fn func()) {
	b := ui.ButtonBase(c).Height(22).Padding(0, 6).Radius(5).Gap(4).
		Label(label).Tooltip(tip).Shrink(0)
	if b.Hovered() {
		b.Background(c.Theme().SurfaceHover)
	}
	b.Children(func() {
		ui.Icon(c, ic).FontSize(11).TextColor(c.Theme().TextMuted).Shrink(0)
		ui.Text(c, tip).FontSize(textSize(textInterface, -1)).TextColor(c.Theme().TextMuted).SingleLine()
	})
	if b.Clicked() && fn != nil {
		fn()
	}
}
