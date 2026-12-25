package app

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"jijm/internal/git"
	"jijm/internal/host"
	"jijm/internal/platform"
)

const (
	gitFullTextMaxBytes = host.GitFullTextMaxBytes
	gitFullTextBudget   = host.GitFullTextBudget
)

type gitSectionFullText struct {
	oldText string
	newText string
}

type gitTextSource struct {
	spec string
	file string
}

type gitTextReadStatus uint8

const (
	gitTextOK gitTextReadStatus = iota
	gitTextMissing
	gitTextTooLarge
	gitTextBinary
	gitTextFailed
)

func gitFullTextKey(sec *gitDiffSection) string {
	return sec.label + "\x00" + sec.path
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

func gitObjectSize(ctx context.Context, repoDir, spec string) (int64, bool) {
	if strings.TrimSpace(repoDir) == "" || strings.TrimSpace(spec) == "" {
		return 0, false
	}
	out, err := platform.RunCommandOutput(ctx, "git", "-C", repoDir, "cat-file", "-s", spec)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func readGitObjectText(ctx context.Context, repoDir, spec string) (string, gitTextReadStatus) {
	if strings.TrimSpace(repoDir) == "" || strings.TrimSpace(spec) == "" {
		return "", gitTextOK
	}
	if size, ok := gitObjectSize(ctx, repoDir, spec); ok && size > gitFullTextMaxBytes {
		return "", gitTextTooLarge
	}
	data, tooLarge, err := platform.RunCommandOutputLimited(ctx, "git", gitFullTextMaxBytes, "-C", repoDir, "show", spec)
	if tooLarge {
		return "", gitTextTooLarge
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", gitTextFailed
		}
		return "", gitTextMissing
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", gitTextBinary
	}
	return string(data), gitTextOK
}

func readWorktreeFileText(repoDir, relPath string) (string, gitTextReadStatus) {
	if strings.TrimSpace(repoDir) == "" || strings.TrimSpace(relPath) == "" {
		return "", gitTextOK
	}
	full := filepath.Join(repoDir, filepath.FromSlash(relPath))
	info, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return "", gitTextMissing
		}
		return "", gitTextFailed
	}
	if info.IsDir() {
		return "", gitTextMissing
	}
	if info.Size() > gitFullTextMaxBytes {
		return "", gitTextTooLarge
	}
	f, err := os.Open(full)
	if err != nil {
		if os.IsNotExist(err) {
			return "", gitTextMissing
		}
		return "", gitTextFailed
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, gitFullTextMaxBytes+1))
	if err != nil {
		return "", gitTextFailed
	}
	if len(data) > gitFullTextMaxBytes {
		return "", gitTextTooLarge
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", gitTextBinary
	}
	return string(data), gitTextOK
}

func gitTextSourceSize(ctx context.Context, repoDir string, src gitTextSource) (int64, bool) {
	if src.spec != "" {
		return gitObjectSize(ctx, repoDir, src.spec)
	}
	if src.file != "" {
		info, err := os.Stat(filepath.Join(repoDir, filepath.FromSlash(src.file)))
		if err != nil || info.IsDir() {
			return 0, false
		}
		return info.Size(), true
	}
	return 0, true
}

func readGitTextSource(ctx context.Context, repoDir string, src gitTextSource) (string, gitTextReadStatus) {
	switch {
	case src.spec != "":
		return readGitObjectText(ctx, repoDir, src.spec)
	case src.file != "":
		return readWorktreeFileText(repoDir, src.file)
	default:
		return "", gitTextOK
	}
}

func gitSectionTextSources(ctx context.Context, repoDir string, req gitDiffRequest, sec *gitDiffSection) (gitTextSource, gitTextSource) {
	path := sec.path
	if req.commit != "" {
		return gitTextSource{spec: req.commit + "~1:" + path}, gitTextSource{spec: req.commit + ":" + path}
	}
	switch {
	case strings.HasPrefix(sec.label, "staged:"):
		return gitTextSource{spec: "HEAD:" + path}, gitTextSource{spec: ":" + path}
	case strings.HasPrefix(sec.label, "untracked:") || strings.HasPrefix(sec.label, "new file:"):
		return gitTextSource{}, gitTextSource{file: path}
	default:
		old := gitTextSource{spec: ":" + path}
		if _, ok := gitObjectSize(ctx, repoDir, old.spec); !ok {
			old = gitTextSource{spec: "HEAD:" + path}
		}
		return old, gitTextSource{file: path}
	}
}

func isGitNewFileSection(sec *gitDiffSection) bool {
	return strings.HasPrefix(sec.label, "untracked:") || strings.HasPrefix(sec.label, "new file:")
}

func gitFullTextSections(req gitDiffRequest, fd git.FileDiff, d git.Diff) ([]gitDiffSection, bool) {
	if req.commit != "" {
		sections, err := buildGitCommitSections(d)
		if err != nil {
			return nil, false
		}
		return sections, true
	}
	sections, err := buildGitDiffSections(fd)
	if err != nil {
		return nil, false
	}
	return sections, true
}

func loadGitFullSectionTexts(ctx context.Context, repoDir string, req gitDiffRequest, fd git.FileDiff, d git.Diff) map[string]gitSectionFullText {
	out := map[string]gitSectionFullText{}
	on := strings.TrimSpace(req.on)
	if (on != "" && on != "local") || strings.HasPrefix(req.runID, "remote:") {
		return out
	}
	repoDir = resolveGitTopLevel(ctx, repoDir)
	if repoDir == "" {
		return out
	}
	sections, ok := gitFullTextSections(req, fd, d)
	if !ok {
		return out
	}
	type candidate struct {
		key    string
		oldSrc gitTextSource
		newSrc gitTextSource
	}
	var candidates []candidate
	var total int64
	for i := range sections {
		sec := &sections[i]
		if sec.state == nil || sec.path == "" {
			continue
		}
		oldSrc, newSrc := gitSectionTextSources(ctx, repoDir, req, sec)
		oldSize, oldOK := gitTextSourceSize(ctx, repoDir, oldSrc)
		newSize, newOK := gitTextSourceSize(ctx, repoDir, newSrc)
		if (oldOK && oldSize > gitFullTextMaxBytes) || (newOK && newSize > gitFullTextMaxBytes) {
			continue
		}
		if !newOK && isGitNewFileSection(sec) {
			continue
		}
		total += oldSize + newSize
		if total > gitFullTextBudget {
			return out
		}
		candidates = append(candidates, candidate{key: gitFullTextKey(sec), oldSrc: oldSrc, newSrc: newSrc})
	}
	for _, c := range candidates {
		oldText, oldSt := readGitTextSource(ctx, repoDir, c.oldSrc)
		newText, newSt := readGitTextSource(ctx, repoDir, c.newSrc)
		if oldSt == gitTextTooLarge || newSt == gitTextTooLarge ||
			oldSt == gitTextFailed || newSt == gitTextFailed ||
			oldSt == gitTextBinary || newSt == gitTextBinary {
			continue
		}
		if oldSt == gitTextMissing {
			oldText = ""
		}
		if newSt == gitTextMissing {
			newText = ""
		}
		if oldText != newText {
			out[c.key] = gitSectionFullText{oldText: oldText, newText: newText}
		}
	}
	return out
}

func gitDiffUsesHostFullText(req gitDiffRequest) bool {
	on := strings.TrimSpace(req.on)
	return strings.HasPrefix(req.runID, "remote:") || (on != "" && on != "local")
}

func loadHostGitFullSectionTexts(ctx context.Context, gitHost host.Git, ref host.ProjectRef, req gitDiffRequest, fd git.FileDiff, d git.Diff) map[string]gitSectionFullText {
	sections, ok := gitFullTextSections(req, fd, d)
	if !ok {
		return nil
	}
	reqSections := make([]host.GitFullTextSection, 0, len(sections))
	for i := range sections {
		sec := &sections[i]
		if sec.state == nil || sec.path == "" {
			continue
		}
		reqSections = append(reqSections, host.GitFullTextSection{Label: sec.label, Path: sec.path})
	}
	if len(reqSections) == 0 {
		return nil
	}
	res, err := gitHost.FullTexts(ctx, ref, req.repo, host.GitFullTextRequest{Commit: req.commit, Sections: reqSections})
	if err != nil {
		return nil
	}
	out := make(map[string]gitSectionFullText, len(res.Sections))
	for _, sec := range res.Sections {
		if sec.OldText == sec.NewText {
			continue
		}
		out[sec.Label+"\x00"+sec.Path] = gitSectionFullText{oldText: sec.OldText, newText: sec.NewText}
	}
	return out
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
