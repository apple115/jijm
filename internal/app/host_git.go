package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/git"
	"jijm/internal/host"
	"jijm/internal/review"

	"jijm/internal/i18n"
)

func (a *App) localGitHost() *host.LocalHost {
	exec := a.gitExec()
	if exec == nil {
		return nil
	}
	return host.NewLocalHost("local", hcGitRunner{exec: exec, timeout: gitExecTimeout}, nil, host.Caps{}).WithGitRepoFactory(appGitRepoFactory)
}

func (a *App) Host() host.Host {
	return a.serverHost()
}

func (a *App) hostExec() host.ExecCaller { return a.gitExec() }

func (a *App) serverHost() *host.LocalHost {
	return host.NewServerHost(host.ServerConfig{
		ID:             "local",
		Lookup:         a.lookupHostProject,
		Submit:         a.submit,
		Exec:           a.hostExec,
		ExecTimeout:    gitExecTimeout,
		Caps:           host.Caps{},
		GitHub:         a.hostGitHubDeps(),
		GitRepoFactory: appGitRepoFactory,
		Terminal:       hostTerminalConnector{app: a},
		ChatTerminals:  a.hostChatTerminals(),
	})
}

func (a *App) lookupHostProject(projectID string) (host.ProjectTarget, bool) {
	p, ok := a.projectByID(projectID)
	if !ok || !a.hostServesProject(projectID) {
		return host.ProjectTarget{}, false
	}
	return host.ProjectTarget{On: pathPickerOn(p.Host()), Cwd: p.Path}, true
}

func (a *App) resolveHostGitTarget(ctx context.Context, ref host.ProjectRef) (host.Target, error) {
	return a.serverHost().ResolveTarget(ctx, ref)
}

func (a *App) hostServesProject(projectID string) bool {
	if a.localDocs == nil {
		return true
	}
	binding := a.localDocs.ProjectHostBinding(projectID)
	return binding == "" || binding == a.localDocs.DeviceID()
}

func (a *App) remoteHost(target remotePanelTarget) host.Host {
	return host.NewRemoteHost(target.host, target.link, target.link.Caps())
}

func (a *App) gitReadSource(runID, on, cwd, repo string) (host.Git, host.ProjectRef, bool) {
	if a.chatIsRemote(a.active()) {
		target, ok := a.remoteGitPanelTarget()
		if !ok {
			return nil, host.ProjectRef{}, false
		}
		return a.remoteHost(target).Git(), host.ProjectRef{
			ProjectID: target.projectID,
			Machine:   target.host,
			Cwd:       cwd,
		}, true
	}
	local := a.localGitHost()
	if local == nil {
		return nil, host.ProjectRef{}, false
	}
	return local.Git(), host.ProjectRef{
		ProjectID: gitProjectID(runID),
		RunID:     runID,
		Machine:   on,
		Cwd:       cwd,
	}, true
}

func gitProjectID(runID string) string {
	if id, ok := strings.CutPrefix(runID, "project:"); ok {
		return id
	}
	return ""
}

func (a *App) gitTargetCurrent(runID string) bool {
	if !strings.HasPrefix(runID, "remote:") {
		return true
	}
	target, ok := a.remoteGitPanelTarget()
	return ok && target.link.State() == remoteChatOnline && remoteGitRunID(target) == runID
}

func (a *App) gitCanWrite() bool {
	if !a.chatIsRemote(a.active()) {
		return true
	}
	target, ok := a.remoteGitPanelTarget()
	if !ok {
		return false
	}
	return a.remoteHost(target).Git().CanWrite()
}

func (a *App) gitWriteTarget() (gitRequest, bool) {
	if !a.chatIsRemote(a.active()) {
		return a.gitTarget()
	}
	target := a.git.req
	panel, ok := a.remoteGitPanelTarget()
	if !ok || target.runID != remoteGitRunID(panel) {
		return gitRequest{}, false
	}
	return target, true
}

func (a *App) gitCanReview() bool {
	if !a.chatIsRemote(a.active()) {
		return true
	}
	if !a.gitHostOnline() {
		return false
	}
	if a.gitHostNeedsUpgrade() || a.gitHostMissingDomain() {
		return false
	}
	_, _, ok := a.gitReviewOwner()
	return ok
}

func (a *App) runRemoteGitWrite(ctx context.Context, target gitRequest, op host.WriteOp) string {
	panel, ok := a.remoteGitPanelTarget()
	if !ok || panel.link.State() != remoteChatOnline {
		return i18n.T("Remote host not connected", "远端 host 未连接")
	}
	res, err := a.remoteHost(panel).Git().Write(ctx, host.ProjectRef{
		ProjectID: panel.projectID,
		Machine:   panel.host,
		Cwd:       target.cwd,
	}, target.repo, op)
	if err != nil {
		return err.Error()
	}
	return res.Error
}

func (a *App) gitHostOnline() bool {
	if !a.chatIsRemote(a.active()) {
		return false
	}
	l := a.remoteChatLink()
	return l != nil && l.State() == remoteChatOnline
}

func (a *App) remoteHostCaps() (host.Caps, bool) {
	if !a.chatIsRemote(a.active()) {
		return host.Caps{}, false
	}
	l := a.remoteChatLink()
	if l == nil {
		return host.Caps{}, false
	}
	return l.Caps(), l.HelloSeen()
}

func (a *App) remoteGitCaps() (host.Caps, bool) { return a.remoteHostCaps() }

func (a *App) hostNeedsUpgrade() bool {
	caps, seen := a.remoteHostCaps()
	return seen && a.gitHostOnline() && caps.Outdated()
}

func (a *App) hostMissingDomain(domain uint32) bool {
	caps, seen := a.remoteHostCaps()
	return seen && a.gitHostOnline() && !caps.Has(domain)
}

func (a *App) gitHostNeedsUpgrade() bool { return a.hostNeedsUpgrade() }

func (a *App) gitHostMissingDomain() bool { return a.hostMissingDomain(host.DomainGit) }

type chatFileWorkspaceDiff struct {
	patch          git.FileDiff
	added, deleted int
	counted        bool
	err            string
}

func fetchRemoteChatFileWorkspaceDiff(ctx context.Context, g host.Git, ref host.ProjectRef, projectRoot, rel string) chatFileWorkspaceDiff {
	root := filepath.Clean(projectRoot)
	abs := filepath.Join(root, filepath.FromSlash(rel))
	repo, repoRel, status, errText := remoteChatDiffRepo(ctx, g, ref, root, rel, abs)
	if errText != "" {
		return chatFileWorkspaceDiff{err: errText}
	}
	var entry host.Entry
	found := false
	for _, e := range status.Entries {
		if filepath.ToSlash(e.Path) == repoRel || (e.Orig != "" && filepath.ToSlash(e.Orig) == repoRel) {
			entry, found = e, true
			break
		}
	}
	if !found {
		return chatFileWorkspaceDiff{patch: git.FileDiff{Path: repoRel, Work: git.Diff{Note: "no workspace diff"}}}
	}
	res, err := g.FileDiff(ctx, ref, repo, entry, 0)
	if err != nil {
		return chatFileWorkspaceDiff{err: err.Error()}
	}
	if res.Error != "" {
		return chatFileWorkspaceDiff{err: res.Error}
	}
	patch := git.FileDiff{
		Path:             entry.Path,
		Untracked:        res.Untracked,
		Staged:           res.Staged,
		Work:             res.Work,
		UntrackedEntries: append([]git.UntrackedEntry(nil), res.UntrackedEntries...),
		Truncated:        res.Truncated,
	}
	added, deleted := 0, 0
	for _, text := range []string{res.Staged.Text, res.Work.Text} {
		a, d := chatDiffTextCounts(text)
		added, deleted = added+a, deleted+d
	}
	for _, u := range res.UntrackedEntries {
		if u.Path != entry.Path {
			continue
		}
		a, d := chatDiffTextCounts(u.Diff.Text)
		added, deleted = added+a, deleted+d
	}
	counted := !(res.Untracked && strings.Contains(res.Staged.Note, "untracked directory"))
	return chatFileWorkspaceDiff{patch: patch, added: added, deleted: deleted, counted: counted}
}

func remoteChatDiffRepo(ctx context.Context, g host.Git, ref host.ProjectRef, projectRoot, rel, abs string) (string, string, host.StatusResult, string) {
	status, err := g.Status(ctx, ref, "", 0)
	if err != nil {
		return "", "", host.StatusResult{}, err.Error()
	}
	if status.Error == "" {
		return "", rel, status, ""
	}
	repos, repoErr := g.Repos(ctx, ref)
	if repoErr != nil {
		return "", "", status, status.Error
	}
	best := ""
	for _, path := range repos.Paths {
		if pathWithin(path, abs) && len(path) > len(best) {
			best = path
		}
	}
	if best == "" || filepath.Clean(best) == projectRoot {
		return "", "", status, status.Error
	}
	sub, subErr := g.Status(ctx, ref, best, 0)
	if subErr != nil {
		return "", "", status, subErr.Error()
	}
	if sub.Error != "" {
		return "", "", sub, sub.Error
	}
	relRepo, relErr := filepath.Rel(best, abs)
	if relErr != nil {
		return "", "", status, status.Error
	}
	return best, filepath.ToSlash(relRepo), sub, ""
}

func chatDiffTextCounts(text string) (added, deleted int) {
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "+++ "), strings.HasPrefix(line, "--- "):
			continue
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			deleted++
		}
	}
	return added, deleted
}

func fetchGitHost(ctx context.Context, g host.Git, ref host.ProjectRef, repo string, logLimit int) gitData {
	var data gitData
	if status, err := g.Status(ctx, ref, repo, logLimit); err != nil {
		data.Err = err.Error()
	} else {
		data.Status = gitStatusFromHost(status)
		data.Stat = gitDiffFromHost(status.Stat)
		for _, commit := range status.Log {
			data.Log.Commits = append(data.Log.Commits, git.Commit{
				Hash:    commit.Hash,
				Short:   commit.Short,
				Subject: commit.Subject,
				Author:  commit.Author,
				Email:   commit.Email,
				Parents: commit.Parents,
				Refs:    commit.Refs,

				Time: commit.TimeMS / 1000,
			})
		}
		data.Log.Truncated = status.LogTruncated
		data.Err = status.Error
	}
	if worktrees, err := g.Worktrees(ctx, ref, repo); err == nil && worktrees.Error == "" {
		data.Worktrees = append(data.Worktrees, worktrees.Worktrees...)
	}
	if branches, err := g.Branches(ctx, ref, repo); err == nil && branches.Error == "" {
		data.Branches = append(data.Branches, branches.Branches...)
	}
	return data
}

func gitStatusFromHost(res host.StatusResult) git.Status {
	return git.Status{
		Branch:       res.Branch,
		Upstream:     res.Upstream,
		UpstreamGone: res.UpstreamGone,
		Detached:     res.Detached,
		NoCommits:    res.NoCommits,
		Ahead:        res.Ahead,
		Behind:       res.Behind,
		Changed:      res.Changed,
		Untracked:    res.Untracked,
		Truncated:    res.Truncated,
		Entries:      append([]git.Entry(nil), res.Entries...),
	}
}

func gitDiffFromHost(text host.Text) git.Diff {
	return text
}

func gitFileDiffFromHost(res host.FileDiffResult, entry git.Entry, err error) (git.FileDiff, string) {
	if err != nil {
		return git.FileDiff{}, err.Error()
	}
	path := res.Path
	if path == "" {
		path = entry.Path
	}
	return git.FileDiff{
		Path:             path,
		Untracked:        res.Untracked,
		Staged:           res.Staged,
		Work:             res.Work,
		UntrackedEntries: append([]git.UntrackedEntry(nil), res.UntrackedEntries...),
		Truncated:        res.Truncated,
	}, res.Error
}

func gitCommitDiffFromHost(res host.DiffResult, err error) (git.Diff, string) {
	if err != nil {
		return git.Diff{}, err.Error()
	}
	return git.Diff{Text: res.Text, Truncated: res.Truncated, Note: res.Note}, res.Error
}

const remoteReviewFileLimit = 128

const remoteReviewDiffContext = 3

func captureRemoteGitReview(ctx context.Context, g host.Git, files host.Files, ref host.ProjectRef, projectRoot, repoRoot string, req review.Request) (*review.ReviewSnapshot, error) {
	if req.Mode != review.Workspace && req.Mode != review.Staged {
		return nil, errors.New(i18n.T("Remote host lacks the git.review RPC: only working-tree or staged review is supported", "远端 host 缺少 git.review RPC：只能审查工作区或暂存区"))
	}
	if strings.TrimSpace(projectRoot) == "" || strings.TrimSpace(repoRoot) == "" {
		return nil, errors.New(i18n.T("Cannot determine the project or repository directory on the host", "无法确定 host 上的项目或仓库目录"))
	}
	projectRoot, repoRoot = filepath.Clean(projectRoot), filepath.Clean(repoRoot)
	repoArg := ""
	if repoRoot != projectRoot {
		repoArg = repoRoot
	}
	status, err := g.Status(ctx, ref, repoArg, 0)
	if err != nil {
		return nil, err
	}
	if status.Error != "" && repoArg == "" {
		if repos, repoErr := g.Repos(ctx, ref); repoErr == nil {
			chosen := ""
			for _, path := range repos.Paths {
				if chosen == "" || path == repos.Root {
					chosen = path
				}
			}
			if chosen != "" {
				if sub, subErr := g.Status(ctx, ref, chosen, 0); subErr == nil && sub.Error == "" {
					status, repoArg, repoRoot = sub, chosen, filepath.Clean(chosen)
				}
			}
		}
	}
	if status.Error != "" {
		return nil, errors.New(status.Error)
	}
	want := make(map[string]bool, len(req.Paths))
	for _, path := range req.Paths {
		want[filepath.ToSlash(path)] = true
	}
	var captured []review.File
	dropped := 0
	for _, entry := range status.Entries {
		if len(req.Paths) > 0 && !want[filepath.ToSlash(entry.Path)] && !want[filepath.ToSlash(entry.Orig)] {
			continue
		}
		if req.Mode == review.Staged && (!hasIndexChange(entry) || entry.X == "?") {
			continue
		}
		if len(captured) >= remoteReviewFileLimit {
			dropped++
			continue
		}
		file := buildRemoteReviewFile(ctx, g, files, ref, projectRoot, repoRoot, req.Mode, entry, repoArg)
		captured = append(captured, file)
	}
	if len(captured) == 0 {
		return nil, errors.New(i18n.T("No changes to review", "没有可审查的改动"))
	}
	cov := review.Coverage{Complete: true}
	for i := range captured {
		f := &captured[i]
		if f.Covered() {
			continue
		}
		cov.Complete = false
		reason := f.Omission
		if reason == "" {
			for _, v := range []review.Version{f.Old, f.New} {
				if v.Omission != "" {
					reason = v.Omission
					break
				}
			}
		}
		if reason == "" {
			reason = i18n.T("Remote host did not fully return this file", "远端 host 未完整返回此文件")
		}
		cov.Omitted = append(cov.Omitted, review.Omission{FileID: f.ID, Reason: reason})
	}
	if dropped > 0 {
		cov.Complete = false
		cov.Omitted = append(cov.Omitted, review.Omission{Reason: fmt.Sprintf(i18n.T("Remote review supports at most %d files at once", "远端审查一次最多 %d 个文件"), remoteReviewFileLimit)})
	}
	snapshot := &review.ReviewSnapshot{
		Request:  req,
		BaseSHA:  "HEAD",
		Files:    captured,
		Coverage: cov,
	}
	switch req.Mode {
	case review.Staged:
		snapshot.TargetSHA = "index"
	default:
		snapshot.TargetSHA = "worktree"
	}
	snapshot.Request.Owner.Repo = repoRoot
	snapshot.Request.Owner.Worktree = repoRoot
	snapshot.Fingerprint = remoteReviewFingerprint(snapshot)
	snapshot.ID, err = git.ReviewSnapshotID(*snapshot)
	if err != nil {
		return nil, err
	}
	snapshot.CapturedAt = time.Now().UTC()
	return snapshot, nil
}

func (a *App) remoteReviewCapture(request review.Request) (func(context.Context) (*review.ReviewSnapshot, error), string) {
	panel, ok := a.remoteGitPanelTarget()
	if !ok || panel.link.State() != remoteChatOnline {
		return nil, i18n.T("Host not connected; cannot capture snapshot", "host 未连接，无法采集快照")
	}
	p, ok := a.projectByID(request.Owner.ProjectID)
	if !ok || strings.TrimSpace(p.Path) == "" {
		return nil, i18n.T("Cannot determine the project directory on the host", "无法确定 host 上的项目目录")
	}
	h := a.remoteHost(panel)
	gitHost, filesHost := h.Git(), h.Files()
	ref := host.ProjectRef{ProjectID: panel.projectID, Machine: panel.host}
	projectRoot := p.Path
	repoRoot := strings.TrimSpace(request.Owner.Worktree)
	if repoRoot == "" {
		repoRoot = p.Path
	}
	return func(ctx context.Context) (*review.ReviewSnapshot, error) {
		return captureRemoteGitReview(ctx, gitHost, filesHost, ref, projectRoot, repoRoot, request)
	}, ""
}

func buildRemoteReviewFile(ctx context.Context, g host.Git, files host.Files, ref host.ProjectRef, projectRoot, repoRoot string, mode review.Mode, entry host.Entry, repoArg string) review.File {
	oldPath, newPath := entry.Path, entry.Path
	if entry.Orig != "" {
		oldPath = entry.Orig
	}
	deleted := entry.X == "D" || entry.Y == "D"
	if deleted {
		newPath = ""
	}
	id := review.Hash(oldPath + "\x00" + newPath)
	file := review.File{ID: id, Status: remoteReviewStatus(entry), PatchComplete: true}
	untracked := entry.X == "?" && entry.Y == "?"
	if untracked {
		oldPath = ""
		file.Status = "?"
	}
	file.Old = review.Version{Path: oldPath, Complete: oldPath == "", Hash: review.Hash("")}
	file.New = review.Version{Path: newPath, Complete: newPath == "", Hash: review.Hash("")}

	workText, workOK, workErr := remoteReviewReadFile(ctx, files, ref, projectRoot, repoRoot, entry.Path)
	if workErr != "" {
		if !deleted {
			file.Omission = workErr
			file.PatchComplete = false
			return file
		}
		workText, workOK = "", true
	}
	patch, err := g.FileDiff(ctx, ref, repoArg, entry, 0)
	if err != nil {
		file.Omission = err.Error()
		file.PatchComplete = false
		return file
	}
	if patch.Error != "" {
		file.Omission = patch.Error
		file.PatchComplete = false
		return file
	}
	if patch.Truncated || patch.Staged.Truncated || patch.Work.Truncated {
		file.Omission = i18n.T("host git.diff output was truncated", "host git.diff 输出被截断")
		file.PatchComplete = false
	}
	if !workOK {
		file.Omission = i18n.T("host files.read returned incomplete content", "host files.read 未返回完整内容")
		file.PatchComplete = false
		return file
	}

	newText, oldText := workText, workText
	if mode == review.Workspace {
		if untracked {
			oldText = ""
		} else {
			if hasWorkChange(entry) {
				if text, err := applyReviewPatchReverse(patch.Work.Text, oldText); err != nil {
					file.Omission = i18n.T("Cannot reconstruct pre-change content from host diff: ", "无法从 host diff 还原改动前内容：") + err.Error()
				} else {
					oldText = text
				}
			}
			if file.Omission == "" && hasIndexChange(entry) {
				if text, err := applyReviewPatchReverse(patch.Staged.Text, oldText); err != nil {
					file.Omission = i18n.T("Cannot reconstruct pre-change content from host diff: ", "无法从 host diff 还原改动前内容：") + err.Error()
				} else {
					oldText = text
				}
			}
		}
	} else {
		if hasWorkChange(entry) {
			if text, err := applyReviewPatchReverse(patch.Work.Text, newText); err != nil {
				file.Omission = i18n.T("Cannot reconstruct staged content from host diff: ", "无法从 host diff 还原暂存区内容：") + err.Error()
			} else {
				newText = text
			}
		}
		if file.Omission == "" {
			if text, err := applyReviewPatchReverse(patch.Staged.Text, newText); err != nil {
				file.Omission = i18n.T("Cannot reconstruct HEAD content from host diff: ", "无法从 host diff 还原 HEAD 内容：") + err.Error()
			} else {
				oldText = text
			}
		}
	}
	if deleted {
		newText = ""
	}
	file.Old = remoteReviewVersion(oldPath, oldText, file.Omission)
	file.New = remoteReviewVersion(newPath, newText, file.Omission)

	if patch.Untracked && patch.Staged.Note != "" && strings.Contains(patch.Staged.Note, "untracked directory") {
		file.Omission = i18n.T("Untracked directory", "未跟踪目录")
		file.PatchComplete = false
		return file
	}
	if file.Omission == "" {
		file.Patch = remoteReviewUnifiedDiff(oldPath, newPath, oldText, newText)
		file.Hunks = git.ParseReviewHunks(file.Patch)
	}
	if file.Omission != "" {
		file.PatchComplete = false
	}
	return file
}

func remoteReviewReadFile(ctx context.Context, files host.Files, ref host.ProjectRef, projectRoot, repoRoot, repoPath string) (string, bool, string) {
	abs := filepath.Join(repoRoot, filepath.FromSlash(repoPath))
	rel, err := filepath.Rel(projectRoot, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false, i18n.T("File is outside the host project; cannot read it", "文件在 host 项目外，无法读取")
	}
	res, err := files.Read(ctx, ref, filepath.ToSlash(rel))
	if err != nil {
		if strings.Contains(err.Error(), "no such file") || strings.Contains(err.Error(), "不存在") || strings.Contains(err.Error(), "not exist") {
			return "", true, ""
		}
		return "", false, i18n.T("host files.read failed: ", "host files.read 失败：") + err.Error()
	}
	if res.Binary {
		return "", false, i18n.T("Binary files have no quotable text content", "二进制文件没有可引用的文本内容")
	}
	if res.Truncated {
		return "", false, i18n.T("host files.read output was truncated", "host files.read 输出被截断")
	}
	return res.Text, true, ""
}

func hasIndexChange(entry host.Entry) bool { return entry.X != " " && entry.X != "?" }
func hasWorkChange(entry host.Entry) bool  { return entry.Y != " " && entry.Y != "?" }

func remoteReviewStatus(entry host.Entry) string {
	if entry.X == "?" && entry.Y == "?" {
		return "?"
	}
	if entry.Orig != "" {
		return "R"
	}
	if entry.X != " " && entry.X != "?" {
		return string(entry.X)
	}
	if entry.Y != " " && entry.Y != "?" {
		return string(entry.Y)
	}
	return "M"
}

func remoteReviewVersion(path, text, omission string) review.Version {
	v := review.Version{Path: path, Mode: "100644"}
	if omission != "" {
		v.Omission = omission
		return v
	}
	v.Content, v.Size, v.Complete = text, int64(len(text)), true
	v.Hash = review.Hash(text)
	return v
}

func remoteReviewFingerprint(s *review.ReviewSnapshot) string {
	type version struct {
		Path             string
		Mode             string
		Hash             string
		Size             int64
		Complete, Binary bool
		Omission         string
	}
	type file struct {
		ID       string
		Old, New version
	}
	type scope struct {
		Request   review.Request
		BaseSHA   string
		TargetSHA string
		Files     []file
	}
	value := scope{Request: s.Request, BaseSHA: s.BaseSHA, TargetSHA: s.TargetSHA}
	for _, f := range s.Files {
		conv := func(v review.Version) version {
			return version{Path: v.Path, Mode: v.Mode, Hash: v.Hash, Size: v.Size,
				Complete: v.Complete, Binary: v.Binary, Omission: v.Omission}
		}
		value.Files = append(value.Files, file{ID: f.ID, Old: conv(f.Old), New: conv(f.New)})
	}
	data, _ := json.Marshal(value)
	return review.Hash(string(data))
}

func remoteReviewFreshness(snapshot *review.ReviewSnapshot, now *review.ReviewSnapshot) git.ReviewFreshness {
	if snapshot == nil || now == nil {
		return git.ReviewUnknown
	}
	if now.Fingerprint != snapshot.Fingerprint {
		return git.ReviewStale
	}
	if !snapshot.Coverage.Complete || !now.Coverage.Complete {
		return git.ReviewUnknown
	}
	return git.ReviewCurrent
}

func applyReviewPatchReverse(patch, newText string) (string, error) {
	hunks := git.ParseReviewHunks(patch)
	if len(hunks) == 0 {
		return newText, nil
	}
	newLines := reviewFileLines(newText)
	var old []string
	at := 0
	for _, hunk := range hunks {
		start := hunk.NewStart - 1
		if hunk.NewLines == 0 {
			start = hunk.NewStart
		}
		if start < at || start > len(newLines) {
			return "", errors.New(i18n.T("Invalid hunk position", "hunk 位置无效"))
		}
		old = append(old, newLines[at:start]...)
		at = start
		for _, line := range hunk.Lines {
			if line == "" {
				continue
			}
			text := line[1:]
			switch line[0] {
			case ' ':
				if at >= len(newLines) || newLines[at] != text {
					return "", errors.New(i18n.T("Hunk context does not match host content", "hunk 上下文与 host 内容不一致"))
				}
				old = append(old, text)
				at++
			case '-':
				old = append(old, text)
			case '+':
				if at >= len(newLines) || newLines[at] != text {
					return "", errors.New(i18n.T("Hunk added lines do not match host content", "hunk 新增行与 host 内容不一致"))
				}
				at++
			case '\\':
			}
		}
	}
	old = append(old, newLines[at:]...)
	return reviewJoinLines(old), nil
}

type reviewLineEdit = core.LineEdit

func remoteReviewUnifiedDiff(oldPath, newPath, oldText, newText string) string {
	if oldPath == "" && newPath == "" {
		return ""
	}
	var b strings.Builder
	oldName, newName := "a/"+oldPath, "b/"+newPath
	if oldPath == "" {
		oldName = "/dev/null"
	}
	if newPath == "" {
		newName = "/dev/null"
	}
	diffPath := newPath
	if diffPath == "" {
		diffPath = oldPath
	}
	fmt.Fprintf(&b, "diff --git a/%s b/%s\n", reviewDiffPath(oldPath), reviewDiffPath(diffPath))
	if oldPath == "" {
		b.WriteString("new file mode 100644\n")
	} else if newPath == "" {
		b.WriteString("deleted file mode 100644\n")
	}
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", reviewDiffName(oldName), reviewDiffName(newName))
	edits := reviewLineEdits(reviewFileLines(oldText), reviewFileLines(newText))
	writeReviewHunks(&b, edits)
	return b.String()
}

func reviewDiffPath(path string) string {
	if strings.ContainsAny(path, " \t\"") {
		return strconv.Quote(path)
	}
	return path
}

func reviewDiffName(name string) string {
	if name == "/dev/null" || !strings.ContainsAny(name, " \t\"") {
		return name
	}
	return strconv.Quote(name)
}

func reviewFileLines(text string) []string {
	return core.SplitLines(text)
}

func reviewJoinLines(lines []string) string {
	return core.JoinLines(lines)
}

func reviewLineEdits(a, b []string) []reviewLineEdit {
	return core.LineEdits(a, b)
}

func writeReviewHunks(b *strings.Builder, edits []reviewLineEdit) {
	prefixOld := make([]int, len(edits)+1)
	prefixNew := make([]int, len(edits)+1)
	for i, e := range edits {
		prefixOld[i+1], prefixNew[i+1] = prefixOld[i], prefixNew[i]
		switch e.Kind {
		case ' ':
			prefixOld[i+1]++
			prefixNew[i+1]++
		case '-':
			prefixOld[i+1]++
		case '+':
			prefixNew[i+1]++
		}
	}
	for i := 0; i < len(edits); {
		if edits[i].Kind == ' ' {
			i++
			continue
		}
		start, last, j := i, i, i
		for j < len(edits) {
			if edits[j].Kind != ' ' {
				last = j
			}
			if j-last > 2*remoteReviewDiffContext {
				break
			}
			j++
		}
		for n := 0; start > 0 && n < remoteReviewDiffContext && edits[start-1].Kind == ' '; n++ {
			start--
		}
		end := last + 1
		for n := 0; end < len(edits) && n < remoteReviewDiffContext && edits[end].Kind == ' '; n++ {
			end++
		}
		oldCount := prefixOld[end] - prefixOld[start]
		newCount := prefixNew[end] - prefixNew[start]
		oldFrom, newFrom := prefixOld[start]+1, prefixNew[start]+1
		if oldCount == 0 {
			oldFrom = prefixOld[start]
		}
		if newCount == 0 {
			newFrom = prefixNew[start]
		}
		fmt.Fprintf(b, "@@ -%d,%d +%d,%d @@\n", oldFrom, oldCount, newFrom, newCount)
		for _, e := range edits[start:end] {
			b.WriteByte(e.Kind)
			b.WriteString(e.Text)
			b.WriteByte('\n')
		}
		i = end
	}
}

func appGitRepoFactory(runner host.GitRunner, on, cwd string, contextLines int) host.GitRepo {
	repo := git.New(runner, on, cwd)
	repo.ContextLines = contextLines
	return repo
}
