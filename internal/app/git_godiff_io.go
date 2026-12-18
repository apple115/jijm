package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"

	"jijm/internal/git"
	"jijm/internal/host"
	"jijm/internal/platform"
)

const (
	gitFullTextMaxBytes = 512 << 10
	gitFullTextMaxFiles = 40
)

type gitSectionFullText struct {
	oldText string
	newText string
}

func (a *App) filteredGitEntries(entries []git.Entry) []git.Entry {
	q := strings.TrimSpace(strings.ToLower(a.git.fileFilter))
	if q == "" {
		return entries
	}
	out := make([]git.Entry, 0, len(entries))
	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.Path), q) || strings.Contains(strings.ToLower(e.Orig), q) {
			out = append(out, e)
		}
	}
	return out
}

func (a *App) filteredGitCommits(commits []git.Commit) []git.Commit {
	return filterGitCommits(commits, a.git.historyFilter)
}

func filterGitCommits(commits []git.Commit, query string) []git.Commit {
	q := strings.TrimSpace(strings.ToLower(query))
	if q == "" {
		return commits
	}
	out := make([]git.Commit, 0, len(commits))
	for _, cm := range commits {
		if strings.Contains(strings.ToLower(cm.Subject), q) ||
			strings.Contains(strings.ToLower(cm.Short), q) ||
			strings.Contains(strings.ToLower(cm.Author), q) ||
			strings.Contains(strings.ToLower(cm.Refs), q) {
			out = append(out, cm)
		}
	}
	return out
}

func (a *App) submitInlineGitCommit() {
	msg := strings.TrimSpace(a.git.inlineCommitSubject)
	if msg == "" || len(a.stagedGitEntries()) == 0 {
		return
	}
	a.runGitWrite(host.WriteOp{Kind: host.WriteCommit, Message: msg},
		func(ctx context.Context, repo *git.Repo) error {
			return repo.Commit(ctx, msg)
		}, true, func(errText string) {
			if errText == "" {
				a.git.inlineCommitSubject = ""
			}
		})
}

func readGitObjectText(ctx context.Context, repoDir, spec string) (string, bool) {
	if strings.TrimSpace(repoDir) == "" || strings.TrimSpace(spec) == "" {
		return "", false
	}
	out, err := platform.RunCommandOutput(ctx, "git", "-C", repoDir, "show", spec)
	if err != nil || len(out) > gitFullTextMaxBytes || bytes.IndexByte(out, 0) >= 0 {
		return "", false
	}
	return string(out), true
}

func readWorktreeFileText(repoDir, relPath string) (string, bool) {
	if strings.TrimSpace(repoDir) == "" || strings.TrimSpace(relPath) == "" {
		return "", false
	}
	full := filepath.Join(repoDir, filepath.FromSlash(relPath))
	info, err := os.Stat(full)
	if err != nil || info.IsDir() || info.Size() > gitFullTextMaxBytes {
		return "", false
	}
	data, err := os.ReadFile(full)
	if err != nil || len(data) > gitFullTextMaxBytes || bytes.IndexByte(data, 0) >= 0 {
		return "", false
	}
	return string(data), true
}

func resolveGitTopLevel(ctx context.Context, dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	out, err := platform.RunCommandOutput(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel")
	if err == nil {
		if top := strings.TrimSpace(string(out)); top != "" {
			return top
		}
	}
	return dir
}

// loadGitFullSectionTexts reads full Old/New file contents for local diffs so
// editor.DiffState can collapse unchanged lines into clickable expand-up /
// expand-down separators (just like godiff).
func loadGitFullSectionTexts(ctx context.Context, repoDir string, req gitDiffRequest, fd git.FileDiff, d git.Diff) map[string]gitSectionFullText {
	on := strings.TrimSpace(req.on)
	if (on != "" && on != "local") || strings.HasPrefix(req.runID, "remote:") {
		return nil
	}
	repoDir = resolveGitTopLevel(ctx, repoDir)
	if repoDir == "" {
		return nil
	}
	out := make(map[string]gitSectionFullText)
	if req.commit != "" {
		sections, err := buildGitCommitSections(d)
		if err != nil {
			return nil
		}
		loaded := 0
		for _, sec := range sections {
			if sec.state == nil || sec.path == "" || loaded >= gitFullTextMaxFiles {
				continue
			}
			loaded++
			oldText, _ := readGitObjectText(ctx, repoDir, req.commit+"~1:"+sec.path)
			newText, _ := readGitObjectText(ctx, repoDir, req.commit+":"+sec.path)
			if oldText != "" || newText != "" {
				out[sec.label+"\x00"+sec.path] = gitSectionFullText{oldText: oldText, newText: newText}
			}
		}
		return out
	}

	sections, err := buildGitDiffSections(fd)
	if err != nil {
		return nil
	}
	loaded := 0
	for _, sec := range sections {
		if sec.state == nil || sec.path == "" || loaded >= gitFullTextMaxFiles {
			continue
		}
		loaded++
		var oldText, newText string
		var ok bool
		switch {
		case strings.HasPrefix(sec.label, "staged:"):
			oldText, _ = readGitObjectText(ctx, repoDir, "HEAD:"+sec.path)
			newText, ok = readGitObjectText(ctx, repoDir, ":"+sec.path)
			if !ok {
				continue
			}
		case strings.HasPrefix(sec.label, "untracked:") || strings.HasPrefix(sec.label, "new file:"):
			oldText = ""
			newText, ok = readWorktreeFileText(repoDir, sec.path)
			if !ok {
				continue
			}
		default:
			var oldOK bool
			oldText, oldOK = readGitObjectText(ctx, repoDir, ":"+sec.path)
			if !oldOK {
				oldText, _ = readGitObjectText(ctx, repoDir, "HEAD:"+sec.path)
			}
			newText, _ = readWorktreeFileText(repoDir, sec.path)
		}
		if oldText != newText {
			out[sec.label+"\x00"+sec.path] = gitSectionFullText{oldText: oldText, newText: newText}
		}
	}
	return out
}
