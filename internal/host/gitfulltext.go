package host

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"jijm/internal/model"
)

const (
	GitFullTextMaxBytes = 512 << 10
	GitFullTextBudget   = 16 << 20
)

type hostGitTextSource struct {
	spec string
	file string
}

type hostGitTextStatus uint8

const (
	hostGitTextOK hostGitTextStatus = iota
	hostGitTextMissing
	hostGitTextTooLarge
	hostGitTextBinary
	hostGitTextFailed
)

func hostGitArgv(args ...string) []string {
	out := []string{"git", "--no-pager", "-c", "color.ui=false", "-c", "core.quotePath=false"}
	return append(out, args...)
}

func hostGitRun(ctx context.Context, runner GitRunner, on, cwd string, args ...string) (model.GitResult, bool) {
	res, err := runner.Exec(ctx, on, cwd, hostGitArgv(args...))
	if err != nil || res.TimedOut || res.Code != 0 {
		return res, false
	}
	return res, true
}

func hostGitTopLevel(ctx context.Context, runner GitRunner, on, cwd string) string {
	res, ok := hostGitRun(ctx, runner, on, cwd, "rev-parse", "--show-toplevel")
	if ok {
		if top := strings.TrimSpace(res.Stdout); top != "" {
			return top
		}
	}
	return cwd
}

func hostGitObjectSize(ctx context.Context, runner GitRunner, on, repoRoot, spec string) (int64, bool) {
	if strings.TrimSpace(spec) == "" {
		return 0, false
	}
	res, ok := hostGitRun(ctx, runner, on, repoRoot, "cat-file", "-s", spec)
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(res.Stdout), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func hostGitObjectText(ctx context.Context, runner GitRunner, on, repoRoot, spec string) (string, hostGitTextStatus) {
	if strings.TrimSpace(spec) == "" {
		return "", hostGitTextOK
	}
	if size, ok := hostGitObjectSize(ctx, runner, on, repoRoot, spec); ok && size > GitFullTextMaxBytes {
		return "", hostGitTextTooLarge
	}
	res, err := runner.Exec(ctx, on, repoRoot, hostGitArgv("show", spec))
	if err != nil || res.TimedOut {
		return "", hostGitTextFailed
	}
	if res.Code != 0 {
		if ctx.Err() != nil {
			return "", hostGitTextFailed
		}
		return "", hostGitTextMissing
	}
	if res.Truncated || len(res.Stdout) > GitFullTextMaxBytes {
		return "", hostGitTextTooLarge
	}
	if bytes.IndexByte([]byte(res.Stdout), 0) >= 0 {
		return "", hostGitTextBinary
	}
	return res.Stdout, hostGitTextOK
}

func hostGitWorktreeText(repoRoot, relPath string) (string, hostGitTextStatus) {
	if err := validateEntryPath(relPath); err != nil {
		return "", hostGitTextFailed
	}
	full := filepath.Join(repoRoot, filepath.FromSlash(relPath))
	if !pathWithin(repoRoot, full) {
		return "", hostGitTextFailed
	}
	info, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return "", hostGitTextMissing
		}
		return "", hostGitTextFailed
	}
	if info.IsDir() {
		return "", hostGitTextMissing
	}
	if info.Size() > GitFullTextMaxBytes {
		return "", hostGitTextTooLarge
	}
	f, err := os.Open(full)
	if err != nil {
		if os.IsNotExist(err) {
			return "", hostGitTextMissing
		}
		return "", hostGitTextFailed
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, GitFullTextMaxBytes+1))
	if err != nil {
		return "", hostGitTextFailed
	}
	if len(data) > GitFullTextMaxBytes {
		return "", hostGitTextTooLarge
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", hostGitTextBinary
	}
	return string(data), hostGitTextOK
}

func hostGitTextSourceSize(ctx context.Context, runner GitRunner, on, repoRoot string, src hostGitTextSource) (int64, bool) {
	switch {
	case src.spec != "":
		return hostGitObjectSize(ctx, runner, on, repoRoot, src.spec)
	case src.file != "":
		if err := validateEntryPath(src.file); err != nil {
			return 0, false
		}
		full := filepath.Join(repoRoot, filepath.FromSlash(src.file))
		if !pathWithin(repoRoot, full) {
			return 0, false
		}
		info, err := os.Stat(full)
		if err != nil || info.IsDir() {
			return 0, false
		}
		return info.Size(), true
	default:
		return 0, true
	}
}

func readHostGitTextSource(ctx context.Context, runner GitRunner, on, repoRoot string, src hostGitTextSource) (string, hostGitTextStatus) {
	switch {
	case src.spec != "":
		return hostGitObjectText(ctx, runner, on, repoRoot, src.spec)
	case src.file != "":
		return hostGitWorktreeText(repoRoot, src.file)
	default:
		return "", hostGitTextOK
	}
}

func hostGitSectionSources(ctx context.Context, runner GitRunner, on, repoRoot, commit string, sec model.GitFullTextSection) (hostGitTextSource, hostGitTextSource) {
	path := sec.Path
	if commit != "" {
		return hostGitTextSource{spec: commit + "~1:" + path}, hostGitTextSource{spec: commit + ":" + path}
	}
	switch {
	case strings.HasPrefix(sec.Label, "staged:"):
		return hostGitTextSource{spec: "HEAD:" + path}, hostGitTextSource{spec: ":" + path}
	case strings.HasPrefix(sec.Label, "untracked:") || strings.HasPrefix(sec.Label, "new file:"):
		return hostGitTextSource{}, hostGitTextSource{file: path}
	default:
		old := hostGitTextSource{spec: ":" + path}
		if _, ok := hostGitObjectSize(ctx, runner, on, repoRoot, old.spec); !ok {
			old = hostGitTextSource{spec: "HEAD:" + path}
		}
		return old, hostGitTextSource{file: path}
	}
}

func isHostGitNewFileSection(sec model.GitFullTextSection) bool {
	return strings.HasPrefix(sec.Label, "untracked:") || strings.HasPrefix(sec.Label, "new file:")
}

func (g localGit) FullTexts(ctx context.Context, project ProjectRef, repo string, req model.GitFullTextRequest) (GitFullTextResult, error) {
	result := GitFullTextResult{Sections: []GitSectionFullText{}}
	target, runner, err := g.host.repoCwd(ctx, project, repo)
	if err != nil {
		return result, err
	}
	repoRoot := hostGitTopLevel(ctx, runner, target.On, target.Cwd)
	type candidate struct {
		sec    model.GitFullTextSection
		oldSrc hostGitTextSource
		newSrc hostGitTextSource
	}
	var candidates []candidate
	var total int64
	for _, sec := range req.Sections {
		if err := validateEntryPath(sec.Path); err != nil {
			continue
		}
		oldSrc, newSrc := hostGitSectionSources(ctx, runner, target.On, repoRoot, req.Commit, sec)
		oldSize, oldOK := hostGitTextSourceSize(ctx, runner, target.On, repoRoot, oldSrc)
		newSize, newOK := hostGitTextSourceSize(ctx, runner, target.On, repoRoot, newSrc)
		if (oldOK && oldSize > GitFullTextMaxBytes) || (newOK && newSize > GitFullTextMaxBytes) {
			continue
		}
		if !newOK && isHostGitNewFileSection(sec) {
			continue
		}
		total += oldSize + newSize
		if total > GitFullTextBudget {
			return GitFullTextResult{Sections: []GitSectionFullText{}}, nil
		}
		candidates = append(candidates, candidate{sec: sec, oldSrc: oldSrc, newSrc: newSrc})
	}
	for _, c := range candidates {
		oldText, oldSt := readHostGitTextSource(ctx, runner, target.On, repoRoot, c.oldSrc)
		newText, newSt := readHostGitTextSource(ctx, runner, target.On, repoRoot, c.newSrc)
		if oldSt == hostGitTextTooLarge || newSt == hostGitTextTooLarge ||
			oldSt == hostGitTextFailed || newSt == hostGitTextFailed ||
			oldSt == hostGitTextBinary || newSt == hostGitTextBinary {
			continue
		}
		if oldSt == hostGitTextMissing {
			oldText = ""
		}
		if newSt == hostGitTextMissing {
			newText = ""
		}
		if oldText == newText {
			continue
		}
		result.Sections = append(result.Sections, GitSectionFullText{
			Label: c.sec.Label, Path: c.sec.Path, OldText: oldText, NewText: newText,
		})
	}
	return result, nil
}
