package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"jijm/internal/git"
)

type chatFileDiffRequest struct {
	workspace      bool
	patch          string
	added, deleted int
}

type chatFileDiffData struct {
	patch          git.FileDiff
	added, deleted int
	counted        bool
}

func fetchChatFileDiff(ctx context.Context, client filesRPC, req filesRequest) filesData {
	data := filesData{file: req.file, diff: &chatFileDiffData{}}
	d := data.diff
	if !req.diff.workspace {
		d.patch = git.FileDiff{Path: req.file, Work: git.Diff{Text: req.diff.patch}}
		d.added, d.deleted, d.counted = req.diff.added, req.diff.deleted, true
		return data
	}
	runner := hcGitRunner{exec: client, timeout: gitExecTimeout}
	file := req.file
	changes, err := chatFileWorkspaceChanges(ctx, runner, req.target.on, file)
	// A relative chat link can be joined against a repository container
	// while it names a path inside a repository below it. Resolve only when
	// git could not see the exact file, and only once.
	if chatFileFallbackAllowed(req) && (err != nil || (!changes.Counted && changes.Diff.Work.Note == "no workspace diff")) {
		if filesPathMissing(ctx, client, req.target, file) {
			if fb := fetchChatFileFallback(ctx, client, req); fb != nil {
				switch len(fb.hits) {
				case 0:
					data.err = chatFileNoMatch(fb)
					return data
				case 1:
					file = fb.hits[0].Path
					data.file = file
					data.notice = chatFileMatchedNotice(fb, req.target.root)
					changes, err = chatFileWorkspaceChanges(ctx, runner, req.target.on, file)
				default:
					// Several candidates must not pick one for the person.
					data.fallback = fb
					return data
				}
			}
		}
	}
	if err != nil {
		data.err = err.Error()
		return data
	}
	d.patch, d.added, d.deleted, d.counted = changes.Diff, changes.Added, changes.Deleted, changes.Counted
	return data
}

// chatFileWorkspaceChanges reads one file's workspace diff, finding its
// repository from the file's directory.
func chatFileWorkspaceChanges(ctx context.Context, runner hcGitRunner, on, file string) (git.FileChanges, error) {
	root, err := runner.Exec(ctx, on, filepath.Dir(file), []string{"git", "rev-parse", "--show-toplevel"})
	if err == nil && (root.Code != 0 || root.Truncated || root.TimedOut) {
		err = errors.New(strings.TrimSpace(root.Stderr))
		if err.Error() == "" {
			err = errors.New("无法读取 Git 仓库")
		}
	}
	if err != nil {
		return git.FileChanges{}, err
	}
	cwd := strings.TrimSuffix(root.Stdout, "\n")
	path, relErr := filepath.Rel(cwd, file)
	if relErr != nil || !filepath.IsAbs(cwd) || !filesInside(cwd, file) {
		return git.FileChanges{}, errors.New("文件不属于此 Git 仓库")
	}
	return git.New(runner, on, cwd).FileChanges(ctx, path)
}

func (a *App) chatFileDiffView(c *ui.Context) {
	t := c.Theme()
	data, req := a.files.data.diff, a.files.req
	if data == nil || req.diff == nil {
		return
	}
	scope := "本次工具改动；逐次操作累计"
	ic := iconChatDiff
	if req.diff.workspace {
		scope, ic = "当前工作区差异：暂存区 + 未暂存 + 未跟踪", iconGit
	}
	ui.Row(c).Gap(6).Padding(6, 10).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, ic).FontSize(13).Label("chat diff scope").Tooltip(scope)
		if data.counted {
			ui.Text(c, fmt.Sprintf("+%d", data.added)).FontSize(textSize(textInterface, 0)).TextColor(t.Success).Tooltip(scope)
			ui.Text(c, fmt.Sprintf("-%d", data.deleted)).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).Tooltip(scope)
		}
		ui.Spacer(c)
		iconButton(c, iconFile, "chat diff open file", "打开文件", false, func() {
			next := req
			next.diff = nil
			a.beginFilesNavigation(next)
		})
	})
	// Cache native DiffState per request; selection and scroll survive frames.
	box := ui.Column(c).Key(req.seq).Grow(1).FillWidth()
	sections := ui.Local(box, "chat diff sections", func() []gitDiffSection {
		if !req.diff.workspace && strings.HasPrefix(req.diff.patch, "*** Begin Patch\n") {
			return []gitDiffSection{{raw: req.diff.patch}}
		}
		if !req.diff.workspace {
			return appendGitDiffSections(nil, "", req.file, data.patch.Work)
		}
		s, _ := buildGitDiffSections(data.patch)
		return s
	})
	box.Children(func() {
		for i := range *sections {
			s := &(*sections)[i]
			if s.label != "" {
				ui.Text(c, s.label).SingleLine().FontSize(textSize(textInterface, 0)).Padding(3, 10).Tooltip(scope)
			}
			if s.truncated {
				ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).Tooltip("diff 输出已截断；统计来自独立 numstat")
			}
			if s.state != nil {
				editor.DiffView(c, s.state).Grow(1).FillWidth()
			} else if s.raw != "" {
				ui.TextArea(c, &s.raw).ReadOnly(true).Grow(1).FillWidth().Font("monospace").FontSize(textSize(textCode, 0)).Label("chat patch")
			} else {
				ui.Icon(c, iconFile).FontSize(16).TextColor(t.TextMuted).Tooltip(s.note)
			}
		}
	})
}
