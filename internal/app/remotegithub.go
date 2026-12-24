package app

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"time"

	githubpkg "jijm/internal/github"
	"jijm/internal/host"
	"jijm/internal/remote"
)

const remoteGitLoadTimeout = gitLoadTimeout

type remoteGitHubPanel struct {
	target  remotePanelTarget
	known   bool
	online  bool
	started bool
	loaded  bool

	reposLoaded bool
	reposBusy   bool

	root string
}

func (a *App) remoteGitHubActive() bool {
	return a.remoteChatProject(a.chatByID(a.activeChatID)) != ""
}

func (a *App) remoteGitHubPanelTarget() (remotePanelTarget, bool) {
	if !a.remoteGitHubActive() {
		return remotePanelTarget{}, false
	}
	return a.remoteGitPanelTarget()
}

func (a *App) remoteGitHubOffline() bool {
	if !a.remoteGitHubActive() {
		return false
	}
	if _, ok := a.remoteGitHubPanelTarget(); !ok {
		return true
	}
	return !a.github.remote.online
}

func (a *App) syncRemoteGitHubPanel() {
	if !a.remoteGitHubActive() {
		if a.github.remote.known {
			a.github.remote = remoteGitHubPanel{}
			a.dropRemoteGitHubData()
		}
		return
	}
	target, ok := a.remoteGitHubPanelTarget()
	if !ok {
		if a.github.remote.known || a.github.remote.started {
			a.github.remote = remoteGitHubPanel{}
			a.dropRemoteGitHubData()
		}
		return
	}
	online := target.link.State() == remoteChatOnline
	same := a.github.remote.known && a.github.remote.target == target
	wasOnline := a.github.remote.known && a.github.remote.online
	a.github.remote.target, a.github.remote.known, a.github.remote.online = target, true, online
	if !online {

		if !same || a.github.remote.loaded || a.github.loading ||
			len(a.github.repos) > 0 || a.github.selected.Path != "" {
			a.dropRemoteGitHubData()
		}
		a.github.remote.started = false
		a.github.remote.loaded = false
		a.github.remote.reposLoaded = false
		a.github.remote.reposBusy = false
		return
	}
	if same && a.github.remote.started {
		if !wasOnline {

			a.loadRemoteGitHub()
		}
		return
	}
	a.loadRemoteGitHub()
}

func (a *App) loadRemoteGitHub() {
	target, ok := a.remoteGitHubPanelTarget()
	if !ok {
		if a.github.remote.known || a.github.remote.started {
			a.github.remote = remoteGitHubPanel{}
			a.dropRemoteGitHubData()
		}
		return
	}
	if !a.github.remote.known || a.github.remote.target != target {

		a.resetRemoteGitHubData()
	}
	a.github.remote.target = target
	a.github.remote.known = true
	a.github.remote.online = target.link.State() == remoteChatOnline
	if !a.github.remote.online {
		a.dropRemoteGitHubData()
		a.github.remote.started = false
		a.github.remote.loaded = false
		return
	}
	if !a.github.remote.reposLoaded {
		a.github.loading = true
		a.github.reposLoading = true
		if a.github.remote.reposBusy {
			return
		}
		a.startRemoteGitHubReposLoad()
		return
	}
	a.loadGitHub(false)
}

func (a *App) remoteGitHubSnapshotRepo() string {
	path := strings.TrimSpace(a.github.selected.Path)
	if path == "" {
		return ""
	}
	if _, ok := a.githubRepoByPath(path); !ok {
		return ""
	}
	return path
}

func (a *App) startRemoteGitHubReposLoad() {
	if a.github.remote.reposBusy {
		return
	}
	target, ok := a.remoteGitHubPanelTarget()
	if !ok || target != a.github.remote.target || target.link.State() != remoteChatOnline {
		a.github.reposLoading = false
		a.github.loading = false
		return
	}
	a.github.reposSeq++
	seq := a.github.reposSeq
	a.github.reposLoading = true
	a.github.reposErr = ""
	a.github.remote.reposBusy = true
	a.github.remote.started = true
	link, projectID := target.link, target.projectID

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteGitLoadTimeout)
		defer cancel()
		var res remote.GitReposResult
		err := link.Call(ctx, "git.repos", map[string]any{"project_id": projectID}, &res)
		a.submit(func() { a.applyRemoteGitHubReposResult(seq, target, res, err) })
	}()
}

func (a *App) applyRemoteGitHubReposResult(seq int, target remotePanelTarget, res remote.GitReposResult, err error) {
	if seq != a.github.reposSeq {
		return
	}
	current, ok := a.remoteGitHubPanelTarget()
	if !ok || current != target || target.link.State() != remoteChatOnline {
		a.github.remote.reposBusy = false
		a.github.reposLoading = false
		a.github.loading = false
		return
	}
	a.github.remote.reposBusy = false
	a.github.remote.reposLoaded = true
	a.github.reposLoading = false
	a.github.loading = false
	a.github.reposErr = ""
	a.github.remote.root = ""

	if err != nil {
		var protocolErr *remote.ProtocolError
		if !errors.As(err, &protocolErr) || protocolErr.Code != "unsupported" {

			text := remoteGitHubDiscoveryErrorText(target.host, err)
			a.github.reposErr = text
			a.github.data = githubData{
				errKind: githubErrGeneric, errText: text,
				remoteHost: target.host, key: a.github.req.key,
			}
			return
		}

	}
	if err == nil {
		root := strings.TrimSpace(res.Root)
		if root != "" {
			root = filepath.Clean(root)
		}
		a.github.remote.root = root
		if res.Error != "" {
			a.github.reposErr = res.Error
		}

		repos := make([]githubpkg.Repo, 0, len(res.Paths))
		for _, path := range res.Paths {
			if strings.TrimSpace(path) == "" {
				continue
			}
			path = filepath.Clean(path)
			if root != "" && !pathWithin(root, path) {
				continue
			}
			repos = append(repos, githubpkg.Repo{Name: filepath.Base(path), Path: path})
		}
		sort.Slice(repos, func(i, j int) bool {
			a, b := strings.ToLower(repos[i].Name), strings.ToLower(repos[j].Name)
			if a == b {
				return repos[i].Path < repos[j].Path
			}
			return a < b
		})
		a.github.repos = repos
	}

	previous := a.github.selected.Path
	a.github.selected = githubpkg.Repo{}
	if previous != "" {
		if repo, ok := a.githubRepoByPath(previous); ok {
			a.github.selected = repo
		}
	}
	if a.github.selected.Path == "" && a.github.remote.root != "" {
		if repo, ok := a.githubRepoByPath(a.github.remote.root); ok {
			a.github.selected = repo
		}
	}
	if a.github.selected.Path == "" && len(a.github.repos) > 0 {
		a.github.selected = a.github.repos[0]
	}
	a.loadRemoteGitHub()
}

func remoteGitHubRequestKey(target remotePanelTarget, repo string) string {
	return "remote-github:" + remoteGitRunID(target) + "\x00" + repo
}

func (a *App) installRemoteGitHubRepo(repo githubpkg.Repo) {
	for i := range a.github.repos {
		if samePath(a.github.repos[i].Path, repo.Path) {
			a.github.repos[i] = repo
			return
		}
	}
	a.github.repos = append(a.github.repos, repo)
}

func (a *App) resetRemoteGitHubData() {
	a.github.seq++
	a.github.reposSeq++
	a.github.loading = false
	a.github.busy = false
	a.github.pending = false
	a.github.data = githubData{}
	a.github.repos = nil
	a.github.reposLoaded = false
	a.github.reposLoading = false
	a.github.reposErr = ""
	a.github.selected = githubpkg.Repo{}
	a.github.preferred = ""
	a.github.ghErr = ""
	a.github.remote.loaded = false
	a.github.remote.reposLoaded = false
	a.github.remote.reposBusy = false
	a.github.remote.root = ""
}

func (a *App) dropRemoteGitHubData() {
	a.resetRemoteGitHubData()
}

func githubReadErrorText(host string, err error) string {
	name := strings.TrimSpace(host)
	if name == "" {
		return err.Error()
	}
	var protocolErr *remote.ProtocolError
	if errors.As(err, &protocolErr) && protocolErr.Code == "unsupported" {
		return name + " 上的 jijm 版本不支持 GitHub 读取，请更新主机后重试"
	}
	return name + " 上读取 GitHub 失败：" + err.Error()
}

func remoteGitHubDiscoveryErrorText(host string, err error) string {
	name := strings.TrimSpace(host)
	if name == "" {
		name = "主机"
	}
	return name + " 上读取仓库列表失败：" + err.Error()
}

func githubDataFromHost(res host.GitHubSnapshotResult, err error, hostName, key string) githubData {
	data := githubData{
		login:        res.Login,
		branchPushed: res.BranchPushed,
		pushChecked:  res.PushChecked,
		prErr:        res.PRErr,
		checksErr:    res.ChecksErr,
		runsErr:      res.RunsErr,
		issuesErr:    res.IssuesErr,
		pushErr:      res.PushErr,
		remoteHost:   hostName,
		loadedAt:     time.Now(),
		key:          key,
	}
	if err != nil {
		data.errKind = githubErrGeneric
		data.errText = githubReadErrorText(hostName, err)
		return data
	}
	switch res.ErrCode {
	case "gh_missing":
		data.errKind = githubErrMissing
		data.errText = res.Error
		data.ghErr = res.Error
	case "not_logged_in":
		data.errKind = githubErrNotLoggedIn
		data.errText = res.Error
	case "no_remote":

		data.errText = res.Error
	default:
		if res.Error != "" {
			data.errKind = githubErrGeneric
			data.errText = res.Error
		}
	}
	if res.PR != nil {
		pr := githubPullRequestFromHost(res.PR)
		data.pr = &pr
	}
	data.checks = githubChecksFromHost(res.Checks)
	data.runs = githubRunsFromHost(res.Runs)
	data.issues = githubIssuesFromHost(res.Issues)
	return data
}

func githubRepoFromHost(repo host.GitHubRepo) githubpkg.Repo {
	out := githubpkg.Repo{HasRemote: repo.HasRemote, Branch: repo.Branch}
	if path := strings.TrimSpace(repo.Path); path != "" {
		out.Path = filepath.Clean(path)
		out.Name = repo.Name
		if out.Name == "" {
			out.Name = filepath.Base(out.Path)
		}
	} else {
		out.Name = repo.Name
	}
	raw := strings.TrimSpace(repo.Remote)
	switch {
	case raw == "":
	case strings.Contains(raw, "://") || strings.HasPrefix(raw, "git@"):
		if parsed, ok := githubpkg.ParseRemote(raw); ok {
			out.Remote, out.HasRemote = parsed, true
		}
	default:
		if owner, name, ok := strings.Cut(raw, "/"); ok && owner != "" && name != "" {
			out.Remote = githubpkg.Remote{Owner: owner, Name: name}
			out.HasRemote = true
		}
	}
	return out
}

func githubTimeFromMS(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

func githubPullRequestFromHost(pr *remote.GitHubPullRequest) githubpkg.PullRequest {
	out := githubpkg.PullRequest{
		Number: pr.Number, Title: pr.Title, State: pr.State, IsDraft: pr.IsDraft,
		Author: pr.Author, URL: pr.URL, HeadRefName: pr.HeadRefName,
		BaseRefName: pr.BaseRefName, UpdatedAt: githubTimeFromMS(pr.UpdatedAtMS),
	}
	out.Checks = githubChecksFromHost(pr.Checks)
	return out
}

func githubChecksFromHost(checks []remote.GitHubCheck) []githubpkg.Check {
	if len(checks) == 0 {
		return nil
	}
	return append([]githubpkg.Check(nil), checks...)
}

func githubRunsFromHost(runs []remote.GitHubRun) []githubpkg.WorkflowRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]githubpkg.WorkflowRun, 0, len(runs))
	for _, run := range runs {
		out = append(out, githubpkg.WorkflowRun{
			ID: run.ID, Name: run.Name, DisplayTitle: run.DisplayTitle,
			Branch: run.Branch, Status: run.Status, Conclusion: run.Conclusion,
			Event: run.Event, CreatedAt: githubTimeFromMS(run.CreatedAtMS), URL: run.URL,
		})
	}
	return out
}

func githubIssuesFromHost(issues []remote.GitHubIssue) []githubpkg.Issue {
	if len(issues) == 0 {
		return nil
	}
	out := make([]githubpkg.Issue, 0, len(issues))
	for _, issue := range issues {
		out = append(out, githubpkg.Issue{
			Number: issue.Number, Title: issue.Title, URL: issue.URL,
			Labels: issue.Labels, Comments: issue.Comments,
			UpdatedAt: githubTimeFromMS(issue.UpdatedAtMS),
		})
	}
	return out
}

func (a *App) githubReposGroupTitle() string {
	if a.github.remote.known {
		return "主机仓库"
	}
	return "本地仓库"
}

func (a *App) githubReposLoadingText() string {
	if a.github.remote.known || a.remoteGitHubActive() {
		return "正在读取主机仓库…"
	}
	return "正在扫描仓库…"
}

func (a *App) githubRepoSubtitleText(repo githubpkg.Repo) string {
	if !a.github.remote.known {
		return githubRepoSubtitle(repo)
	}
	branch := repo.Branch
	if branch == "" {
		branch = "—"
	}
	if repo.Remote.String() != "" {
		return repo.Remote.Owner + " · " + branch
	}
	if repo.Branch != "" {
		return branch
	}
	return "—"
}
