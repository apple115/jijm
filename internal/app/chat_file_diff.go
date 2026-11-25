package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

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
	changes, err := chatFileWorkspaceChanges(ctx, runner, req.target.On, file)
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
					data.notice = chatFileMatchedNotice(fb, req.target.Root)
					changes, err = chatFileWorkspaceChanges(ctx, runner, req.target.On, file)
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
