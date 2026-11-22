package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"jijm/internal/git"
	"jijm/internal/host"
	"jijm/internal/review"
)

// remoteGitCaptureTimeout bounds the UI-thread lookup a server-side read
// needs. A wedged UI still answers the connection.
const remoteGitCaptureTimeout = 10 * time.Second

// localGitHost is the host a local target reads through. execOverride makes
// it the runner a test injects; a nil client means Git has nothing to read.
func (a *App) localGitHost() *host.LocalHost {
	exec := a.gitExec()
	if exec == nil {
		return nil
	}
	return host.NewLocalHost("local", hcGitRunner{exec: exec, timeout: gitExecTimeout}, nil, host.Caps{})
}

// gitRunnerFor adapts one machine.exec caller, or nothing when there is no
// connection. A nil git.Runner is a host that cannot run git, not a typed nil.
func gitRunnerFor(exec execCaller) git.Runner {
	if exec == nil {
		return nil
	}
	return hcGitRunner{exec: exec, timeout: gitExecTimeout}
}

// Host is the same local implementation the host process registers on the
// wire, for every domain. Its resolver posts a project lookup to the UI
// thread, so the server can call it from a connection goroutine; Files reads
// this host's own disk, because a server has no machine.exec caller of its own.
func (a *App) Host() host.Host {
	return host.NewLocalHost("local", nil, a.resolveHostGitTarget, host.Caps{}).
		WithGitHub(a.hostGitHubDeps()).
		WithTerminal(hostTerminalConnector{app: a}).
		WithProjectTerminals(hostProjectTerminalsBackend{app: a})
}

// resolveHostGitTarget resolves one server-side Git read. A target that
// already names a path needs no lookup; a project id is resolved on the UI
// thread, which owns the project list and the machine connection.
func (a *App) resolveHostGitTarget(_ context.Context, ref host.ProjectRef) (host.Target, error) {
	if strings.TrimSpace(ref.Cwd) != "" {
		return host.Target{
			On:     ref.Machine,
			Cwd:    ref.Cwd,
			Runner: gitRunnerFor(a.gitExec()),
		}, nil
	}
	type resolved struct {
		target host.Target
		err    error
	}
	ch := make(chan resolved, 1)
	a.submit(func() {
		p, ok := a.projectByID(ref.ProjectID)
		if !ok || !a.hostServesProject(ref.ProjectID) {
			ch <- resolved{err: host.ErrUnknownProject}
			return
		}
		// hc names this machine with an empty address; the project's display
		// host says "local" for it. A missing machine.exec caller leaves the
		// runner nil: the Files domain still reads this host's own disk, and
		// a Git read answers ErrNotReady.
		ch <- resolved{target: host.Target{
			On:     pathPickerOn(p.Host()),
			Cwd:    p.Path,
			Runner: gitRunnerFor(a.projectExec()),
		}}
	})
	select {
	case r := <-ch:
		return r.target, r.err
	case <-time.After(remoteGitCaptureTimeout):
		return host.Target{}, host.ErrNotReady
	}
}

// hostServesProject reports whether this device is the host a project's row
// is bound to. Every device's document layer carries every workspace
// project, so a project bound to another host is not one this host may serve
// -- its path need not even exist here. A row with no binding predates the
// field and belongs to this host.
func (a *App) hostServesProject(projectID string) bool {
	if a.localDocs == nil {
		return true
	}
	binding := a.localDocs.ProjectHostBinding(projectID)
	return binding == "" || binding == a.localDocs.DeviceID()
}

// remoteHost is one remote panel target's host, with the capabilities that
// host announced in hello. Every panel's remote source uses it, so a panel
// never builds a host of its own.
func (a *App) remoteHost(target remotePanelTarget) host.Host {
	return host.NewRemoteHost(target.host, target.link, target.link.Caps())
}

// gitReadSource is the one place a Git read chooses its host: a remote
// chat's machine, or this machine for a local target. Both answer the same
// interface, so the loader below has no local/remote branch.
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

// gitProjectID names the project a target follows, empty for a bare run.
func gitProjectID(runID string) string {
	if id, ok := strings.CutPrefix(runID, "project:"); ok {
		return id
	}
	return ""
}

// gitTargetCurrent reports whether the panel still points at the target a
// request names. A remote reply is stale when its chat, project or link is
// gone, even if no newer load bumped the panel's seq yet.
func (a *App) gitTargetCurrent(runID string) bool {
	if !strings.HasPrefix(runID, "remote:") {
		return true
	}
	target, ok := a.remoteGitPanelTarget()
	return ok && target.link.State() == remoteChatOnline && remoteGitRunID(target) == runID
}

// gitCanWrite is the capability gate every write entry point asks. The local
// host writes; a remote host writes when its hello announced the write
// version, so an older host keeps its read-only badge and none of its rows
// offer an action that would fail.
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

// gitWriteTarget is the target one write runs on. A local panel uses the
// same target its reads follow; a remote panel's write names the request its
// repository discovery installed, which carries the host's repository root.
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

// runRemoteGitWrite sends one write to the active remote host and returns
// the text a failure shows: the wire's error, or git's own refusal as the
// host reported it. An empty string means the write succeeded.
func (a *App) runRemoteGitWrite(ctx context.Context, target gitRequest, op host.WriteOp) string {
	panel, ok := a.remoteGitPanelTarget()
	if !ok || panel.link.State() != remoteChatOnline {
		return "远端 host 未连接"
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

// gitHostOnline reports that the active remote chat's link is live.
func (a *App) gitHostOnline() bool {
	if !a.chatIsRemote(a.active()) {
		return false
	}
	l := a.remoteChatLink()
	return l != nil && l.State() == remoteChatOnline
}

// remoteHostCaps is the active remote host's advertised capabilities, and
// whether its hello event has arrived.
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

// remoteGitCaps is the Git panel's name for the shared capability read.
func (a *App) remoteGitCaps() (host.Caps, bool) { return a.remoteHostCaps() }

// hostNeedsUpgrade reports the one upgrade prompt a remote panel shows when
// the host interface is older than this build requires.
func (a *App) hostNeedsUpgrade() bool {
	caps, seen := a.remoteHostCaps()
	return seen && a.gitHostOnline() && caps.Outdated()
}

// hostMissingDomain reports a same-version host that does not serve one
// domain, which disables that panel as a whole instead of probing every
// method.
func (a *App) hostMissingDomain(domain uint32) bool {
	caps, seen := a.remoteHostCaps()
	return seen && a.gitHostOnline() && !caps.Has(domain)
}

// gitHostNeedsUpgrade is the Git panel's name for the shared upgrade gate.
func (a *App) gitHostNeedsUpgrade() bool { return a.hostNeedsUpgrade() }

// gitHostMissingDomain is the Git panel's name for the shared domain gate.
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

// fetchGitHost reads the five sections in order through the host, so one
// command or RPC is in flight at a time. The first error wins and keeps git's
// stderr text; the other sections still load. Worktrees and Branches are best
// effort: a missing or unsupported read only hides its selector.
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
				// The wire carries Unix milliseconds; the panel's commits are
				// Unix seconds.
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

// gitStatusFromHost maps a host status result into the panel's status.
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

// gitDiffFromHost maps one host text block into the panel's diff.
func gitDiffFromHost(text host.Text) git.Diff {
	return text
}

// gitFileDiffFromHost maps one host file diff into the panel's diff. The
// wire's error text is kept as the patch's failure, like git's stderr.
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

// gitCommitDiffFromHost maps one host commit patch into the panel's diff.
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
		return nil, errors.New("远端 host 缺少 git.review RPC：只能审查工作区或暂存区")
	}
	if strings.TrimSpace(projectRoot) == "" || strings.TrimSpace(repoRoot) == "" {
		return nil, errors.New("无法确定 host 上的项目或仓库目录")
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
		return nil, errors.New("没有可审查的改动")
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
			reason = "远端 host 未完整返回此文件"
		}
		cov.Omitted = append(cov.Omitted, review.Omission{FileID: f.ID, Reason: reason})
	}
	if dropped > 0 {
		cov.Complete = false
		cov.Omitted = append(cov.Omitted, review.Omission{Reason: fmt.Sprintf("远端审查一次最多 %d 个文件", remoteReviewFileLimit)})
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
	snapshot.ID, err = remoteReviewSnapshotID(*snapshot)
	if err != nil {
		return nil, err
	}
	snapshot.CapturedAt = time.Now().UTC()
	return snapshot, nil
}

func (a *App) remoteReviewCapture(request review.Request) (func(context.Context) (*review.ReviewSnapshot, error), string) {
	panel, ok := a.remoteGitPanelTarget()
	if !ok || panel.link.State() != remoteChatOnline {
		return nil, "host 未连接，无法采集快照"
	}
	p, ok := a.projectByID(request.Owner.ProjectID)
	if !ok || strings.TrimSpace(p.Path) == "" {
		return nil, "无法确定 host 上的项目目录"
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
		file.Omission = "host git.diff 输出被截断"
		file.PatchComplete = false
	}
	if !workOK {
		file.Omission = "host files.read 未返回完整内容"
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
					file.Omission = "无法从 host diff 还原改动前内容：" + err.Error()
				} else {
					oldText = text
				}
			}
			if file.Omission == "" && hasIndexChange(entry) {
				if text, err := applyReviewPatchReverse(patch.Staged.Text, oldText); err != nil {
					file.Omission = "无法从 host diff 还原改动前内容：" + err.Error()
				} else {
					oldText = text
				}
			}
		}
	} else {
		if hasWorkChange(entry) {
			if text, err := applyReviewPatchReverse(patch.Work.Text, newText); err != nil {
				file.Omission = "无法从 host diff 还原暂存区内容：" + err.Error()
			} else {
				newText = text
			}
		}
		if file.Omission == "" {
			if text, err := applyReviewPatchReverse(patch.Staged.Text, newText); err != nil {
				file.Omission = "无法从 host diff 还原 HEAD 内容：" + err.Error()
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
		file.Omission = "未跟踪目录"
		file.PatchComplete = false
		return file
	}
	if file.Omission == "" {
		file.Patch = remoteReviewUnifiedDiff(oldPath, newPath, oldText, newText)
		file.Hunks = remoteReviewHunks(file.Patch)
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
		return "", false, "文件在 host 项目外，无法读取"
	}
	res, err := files.Read(ctx, ref, filepath.ToSlash(rel))
	if err != nil {
		if strings.Contains(err.Error(), "no such file") || strings.Contains(err.Error(), "不存在") || strings.Contains(err.Error(), "not exist") {
			return "", true, ""
		}
		return "", false, "host files.read 失败：" + err.Error()
	}
	if res.Binary {
		return "", false, "二进制文件没有可引用的文本内容"
	}
	if res.Truncated {
		return "", false, "host files.read 输出被截断"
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

func remoteReviewSnapshotID(s review.ReviewSnapshot) (string, error) {
	s.ID, s.CapturedAt = "", time.Time{}
	data, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return review.Hash("review-v1\x00" + string(data)), nil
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

var remoteReviewHunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

func remoteReviewHunks(patch string) []review.Hunk {
	var hunks []review.Hunk
	var current *review.Hunk
	for _, line := range strings.Split(strings.TrimSuffix(patch, "\n"), "\n") {
		if m := remoteReviewHunkHeader.FindStringSubmatch(line); m != nil {
			num := func(s string, fallback int) int {
				if s == "" {
					return fallback
				}
				n, _ := strconv.Atoi(s)
				return n
			}
			hunks = append(hunks, review.Hunk{OldStart: num(m[1], 0), OldLines: num(m[2], 1), NewStart: num(m[3], 0), NewLines: num(m[4], 1)})
			current = &hunks[len(hunks)-1]
		} else if current != nil && len(line) > 0 && strings.ContainsRune(" +-\\", rune(line[0])) {
			current.Lines = append(current.Lines, line)
		}
	}
	return hunks
}

func applyReviewPatchReverse(patch, newText string) (string, error) {
	hunks, err := parseReviewPatchHunks(patch)
	if err != nil {
		return "", err
	}
	if len(hunks) == 0 {
		return newText, nil
	}
	newLines := reviewFileLines(newText)
	var old []string
	at := 0
	for _, hunk := range hunks {
		start := hunk.newStart - 1
		if hunk.newLines == 0 {
			start = hunk.newStart
		}
		if start < at || start > len(newLines) {
			return "", fmt.Errorf("hunk 位置无效")
		}
		old = append(old, newLines[at:start]...)
		at = start
		for _, line := range hunk.lines {
			if line == "" {
				continue
			}
			text := line[1:]
			switch line[0] {
			case ' ':
				if at >= len(newLines) || newLines[at] != text {
					return "", fmt.Errorf("hunk 上下文与 host 内容不一致")
				}
				old = append(old, text)
				at++
			case '-':
				old = append(old, text)
			case '+':
				if at >= len(newLines) || newLines[at] != text {
					return "", fmt.Errorf("hunk 新增行与 host 内容不一致")
				}
				at++
			case '\\':
			}
		}
	}
	old = append(old, newLines[at:]...)
	return reviewJoinLines(old), nil
}

type reviewPatchHunk struct {
	oldStart, oldLines, newStart, newLines int
	lines                                  []string
}

func parseReviewPatchHunks(patch string) ([]reviewPatchHunk, error) {
	var hunks []reviewPatchHunk
	var current *reviewPatchHunk
	for _, line := range strings.Split(patch, "\n") {
		if m := remoteReviewHunkHeader.FindStringSubmatch(line); m != nil {
			num := func(s string, fallback int) int {
				if s == "" {
					return fallback
				}
				n, _ := strconv.Atoi(s)
				return n
			}
			hunks = append(hunks, reviewPatchHunk{
				oldStart: num(m[1], 0), oldLines: num(m[2], 1),
				newStart: num(m[3], 0), newLines: num(m[4], 1),
			})
			current = &hunks[len(hunks)-1]
			continue
		}
		if current == nil || line == "" {
			continue
		}
		switch line[0] {
		case ' ', '+', '-', '\\':
			current.lines = append(current.lines, line)
		}
	}
	return hunks, nil
}

type reviewLineEdit struct {
	kind byte
	text string
}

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
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

func reviewJoinLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

func reviewLineEdits(a, b []string) []reviewLineEdit {
	const maxLines = 20000
	const maxDistance = 1500
	if len(a)+len(b) > maxLines {
		return reviewWholeReplacement(a, b)
	}
	n, m := len(a), len(b)
	v := map[int]int{1: 0}
	var trace []map[int]int
	for d := 0; d <= n+m; d++ {
		snapshot := make(map[int]int, len(v))
		for k, x := range v {
			snapshot[k] = x
		}
		trace = append(trace, snapshot)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[k-1] < v[k+1]) {
				x = v[k+1]
			} else {
				x = v[k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x, y = x+1, y+1
			}
			v[k] = x
			if x >= n && y >= m {
				return reviewBacktrack(trace, a, b)
			}
		}
		if d > maxDistance {
			break
		}
	}
	return reviewWholeReplacement(a, b)
}

func reviewBacktrack(trace []map[int]int, a, b []string) []reviewLineEdit {
	x, y := len(a), len(b)
	var reversed []reviewLineEdit
	for d := len(trace) - 1; d >= 0; d-- {
		v := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && v[k-1] < v[k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := v[prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			reversed = append(reversed, reviewLineEdit{kind: ' ', text: a[x-1]})
			x, y = x-1, y-1
		}
		if d == 0 {
			break
		}
		if x == prevX {
			reversed = append(reversed, reviewLineEdit{kind: '+', text: b[prevY]})
			y--
		} else {
			reversed = append(reversed, reviewLineEdit{kind: '-', text: a[prevX]})
			x--
		}
	}
	edits := make([]reviewLineEdit, len(reversed))
	for i := range reversed {
		edits[len(reversed)-1-i] = reversed[i]
	}
	return edits
}

func reviewWholeReplacement(a, b []string) []reviewLineEdit {
	edits := make([]reviewLineEdit, 0, len(a)+len(b))
	for _, line := range a {
		edits = append(edits, reviewLineEdit{kind: '-', text: line})
	}
	for _, line := range b {
		edits = append(edits, reviewLineEdit{kind: '+', text: line})
	}
	return edits
}

func writeReviewHunks(b *strings.Builder, edits []reviewLineEdit) {
	prefixOld := make([]int, len(edits)+1)
	prefixNew := make([]int, len(edits)+1)
	for i, e := range edits {
		prefixOld[i+1], prefixNew[i+1] = prefixOld[i], prefixNew[i]
		switch e.kind {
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
		if edits[i].kind == ' ' {
			i++
			continue
		}
		start, last, j := i, i, i
		for j < len(edits) {
			if edits[j].kind != ' ' {
				last = j
			}
			if j-last > 2*remoteReviewDiffContext {
				break
			}
			j++
		}
		for n := 0; start > 0 && n < remoteReviewDiffContext && edits[start-1].kind == ' '; n++ {
			start--
		}
		end := last + 1
		for n := 0; end < len(edits) && n < remoteReviewDiffContext && edits[end].kind == ' '; n++ {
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
			b.WriteByte(e.kind)
			b.WriteString(e.text)
			b.WriteByte('\n')
		}
		i = end
	}
}
