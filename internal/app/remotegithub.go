package app

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"time"

	githubpkg "jijm/internal/github"
	"jijm/internal/remote"
)

// The GitHub tab's remote loader. A chat bound to another host has no local
// checkout or gh: the tab discovers the host project's repositories through
// git.repos and reads the selected one through github.snapshot. The host
// resolves the project path itself, so nothing here joins a local path, and
// the selection stays in memory rather than in this machine's settings.

// remoteGitHubPanel is the GitHub tab's remote-loader bookkeeping. The
// panel's own seq already drops replies from another target; these fields
// only decide when a read is needed and whether what is on screen came over a
// live link. busy and pending are separate from the local loader's: the two
// never share a connection, and a local reply must not release a remote slot.
type remoteGitHubPanel struct {
	target  remotePanelTarget
	known   bool
	online  bool
	started bool // a read for target was issued while the link was online
	loaded  bool // data for target arrived over a live link

	// reposLoaded says git.repos answered for target, successfully or not;
	// reposBusy says a discovery is in flight. A target change or a reconnect
	// clears both, so the list is read once per online epoch.
	reposLoaded bool
	reposBusy   bool

	root string // the host project root git.repos resolved
	repo string // the repository the next queued snapshot wants

	busy    bool
	pending bool
}

// remoteGitHubActive reports whether the GitHub tab must read another host:
// the active chat runs remotely and names a project the host serves. It reads
// the chat by id rather than through active(), which would repoint the
// selection as a side effect.
func (a *App) remoteGitHubActive() bool {
	return a.remoteChatProject(a.chatByID(a.activeChatID)) != ""
}

// remoteGitHubPanelTarget is the active chat's GitHub source. It is
// unavailable until the live link exists and the chat names a project.
func (a *App) remoteGitHubPanelTarget() (remotePanelTarget, bool) {
	if !a.remoteGitHubActive() {
		return remotePanelTarget{}, false
	}
	return a.remoteGitPanelTarget()
}

// remoteGitHubOffline reports the state the panel should draw while a remote
// chat has no live link: connecting, dropped, or never opened.
func (a *App) remoteGitHubOffline() bool {
	if !a.remoteGitHubActive() {
		return false
	}
	if _, ok := a.remoteGitHubPanelTarget(); !ok {
		return true
	}
	return !a.github.remote.online
}

// syncRemoteGitHubPanel follows the active chat's link: it starts the first
// read, drops data when the link leaves, and reloads once when it returns.
// It runs on the UI loop as the panel draws; it never polls on a timer.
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
		// A dropped link and a different target both clear what is on
		// screen, including the repository list the switcher shows.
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
			// The link came back: read the host again once.
			a.loadRemoteGitHub()
		}
		return
	}
	a.loadRemoteGitHub()
}

// loadRemoteGitHub starts or queues one read for the active remote chat. The
// repository list comes first because it decides which working tree the
// snapshot targets.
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
		// Another chat or project has nothing in common with this one.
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
	a.loadRemoteGitHubSnapshot(a.remoteGitHubSnapshotRepo())
}

// remoteGitHubSnapshotRepo is the repository the next snapshot reads: the
// in-memory selection when it belongs to the host's list, else the project
// root (empty repo).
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

// startRemoteGitHubReposLoad runs one git.repos on the link. It never holds a
// ui.Element; the result comes back as plain data through submit.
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

// applyRemoteGitHubReposResult installs one host discovery for the target it
// was read for. A host that predates git.repos answers unsupported; the
// snapshot then reads the project root exactly as before.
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
			// A failed discovery is not "no repositories". Keep its error on
			// screen instead of reading the project root as a guess, which
			// would replace the failure with a misleading no_remote state.
			text := remoteGitHubDiscoveryErrorText(target.host, err)
			a.github.reposErr = text
			a.github.data = githubData{
				errKind: githubErrGeneric, errText: text,
				remoteHost: target.host, key: a.github.req.key,
			}
			return
		}
		// An older host has no git.repos; the root read below still works.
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
		// Keep only repositories at or under the project root, so a stray
		// host answer cannot point the panel at a parent repository.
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

	// The active project's root repository is the default; otherwise the
	// first host repository wins. The previous selection is kept when it is
	// still in the list, so a refresh does not move the page.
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

// loadRemoteGitHubSnapshot starts or queues one github.snapshot. The
// selection is kept on screen while the same target's refresh runs.
func (a *App) loadRemoteGitHubSnapshot(repo string) {
	target, ok := a.remoteGitHubPanelTarget()
	if !ok || !a.github.remote.known || target != a.github.remote.target ||
		target.link.State() != remoteChatOnline {
		a.github.loading = false
		a.github.remote.pending = false
		return
	}
	key := remoteGitHubRequestKey(target, repo)
	a.github.seq++
	seq := a.github.seq
	a.github.req = githubRequest{seq: seq, key: key, path: repo}
	if a.github.data.key != key {
		a.github.data = githubData{key: key, remoteHost: target.host}
	}
	a.github.loading = true
	a.github.remote.started = true
	a.github.remote.repo = repo
	if a.github.remote.busy {
		a.github.remote.pending = true
		return
	}
	a.startRemoteGitHubSnapshot(seq, target, repo)
}

// remoteGitHubRequestKey identifies one host read; the prefix keeps it from
// ever matching a local cache key.
func remoteGitHubRequestKey(target remotePanelTarget, repo string) string {
	return "remote-github:" + remoteGitRunID(target) + "\x00" + repo
}

// startRemoteGitHubSnapshot runs one github.snapshot on the link. It never
// holds a ui.Element; the result comes back as plain data through submit.
func (a *App) startRemoteGitHubSnapshot(seq int, target remotePanelTarget, repo string) {
	if a.github.remote.busy {
		return
	}
	link, projectID := target.link, target.projectID
	params := map[string]any{"project_id": projectID}
	if repo != "" {
		params["repo"] = repo
	}
	a.github.remote.busy = true
	a.github.remote.pending = false
	a.github.remote.started = true

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), githubLoadTimeout)
		defer cancel()
		var res remote.GitHubSnapshotResult
		err := link.Call(ctx, "github.snapshot", params, &res)
		a.submit(func() {
			a.github.remote.busy = false
			a.applyRemoteGitHubResult(seq, target, repo, res, err)
			if a.github.remote.pending {
				a.github.remote.pending = false
				a.loadRemoteGitHubSnapshot(a.github.remote.repo)
			}
		})
	}()
}

// applyRemoteGitHubResult installs a host snapshot only for the target it was
// read for and only while that link is still online. Another chat, a closed
// panel or a dropped connection never reaches the panel's data.
func (a *App) applyRemoteGitHubResult(seq int, target remotePanelTarget, repo string, res remote.GitHubSnapshotResult, err error) {
	if seq != a.github.seq {
		return
	}
	current, ok := a.remoteGitHubPanelTarget()
	if !ok || current != target || target.link.State() != remoteChatOnline {
		a.github.loading = false
		return
	}
	a.github.loading = false
	a.github.remote.loaded = true
	if err != nil {
		a.github.data = githubData{
			errKind:    githubErrGeneric,
			errText:    remoteGitHubErrorText(target.host, err),
			remoteHost: target.host,
			key:        a.github.req.key,
		}
		return
	}
	data := remoteGitHubData(res, target.host, a.github.req.key)
	if res.Repo.Path != "" {
		// The host inspected the checkout it actually read; its name, remote
		// and branch are authoritative over discovery.
		a.github.selected = remoteGitHubRepoFromWire(res.Repo)
		a.installRemoteGitHubRepo(a.github.selected)
	}
	if a.github.data.pr == nil && data.pr != nil {
		a.github.checksOpen = true
	}
	a.github.data = data
}

// installRemoteGitHubRepo folds the host-inspected fields into the switcher's
// list, adding the repository when discovery did not name it.
func (a *App) installRemoteGitHubRepo(repo githubpkg.Repo) {
	for i := range a.github.repos {
		if samePath(a.github.repos[i].Path, repo.Path) {
			a.github.repos[i] = repo
			return
		}
	}
	a.github.repos = append(a.github.repos, repo)
}

// resetRemoteGitHubData clears what the panel showed for another target.
// Target and link bookkeeping stay with the caller.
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
	a.github.remote.busy = false
	a.github.remote.pending = false
	a.github.remote.root = ""
	a.github.remote.repo = ""
}

// dropRemoteGitHubData clears the panel when the live link is gone, so
// nothing on screen claims to be the host's current state.
func (a *App) dropRemoteGitHubData() {
	a.resetRemoteGitHubData()
}

// remoteGitHubErrorText is the client-side wording for a transport failure,
// naming the host the read was sent to.
func remoteGitHubErrorText(host string, err error) string {
	name := strings.TrimSpace(host)
	if name == "" {
		name = "主机"
	}
	var protocolErr *remote.ProtocolError
	if errors.As(err, &protocolErr) && protocolErr.Code == "unsupported" {
		return name + " 上的 jijm 版本不支持 GitHub 读取，请更新主机后重试"
	}
	return name + " 上读取 GitHub 失败：" + err.Error()
}

// remoteGitHubDiscoveryErrorText is the client-side wording for a failed
// repository discovery. A discovery failure is not "no repositories", so it
// names the step that failed instead of reusing the snapshot's wording.
func remoteGitHubDiscoveryErrorText(host string, err error) string {
	name := strings.TrimSpace(host)
	if name == "" {
		name = "主机"
	}
	return name + " 上读取仓库列表失败：" + err.Error()
}

// remoteGitHubData maps one host snapshot into the panel's existing data.
// Fatal host states become the panel's error kinds; section errors stay in
// their own fields, exactly like the local Snapshot mapping.
func remoteGitHubData(res remote.GitHubSnapshotResult, host, key string) githubData {
	data := githubData{
		login:        res.Login,
		branchPushed: res.BranchPushed,
		pushChecked:  res.PushChecked,
		prErr:        res.PRErr,
		checksErr:    res.ChecksErr,
		runsErr:      res.RunsErr,
		issuesErr:    res.IssuesErr,
		pushErr:      res.PushErr,
		remoteHost:   host,
		loadedAt:     time.Now(),
		key:          key,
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
		// The selected repository has no GitHub remote; the body's no-remote
		// state renders it, as the local panel does. Keep the host's text so
		// the state can name why the checkout was rejected.
		data.errText = res.Error
	default:
		if res.Error != "" {
			data.errKind = githubErrGeneric
			data.errText = res.Error
		}
	}
	if res.PR != nil {
		pr := remoteGitHubPullRequest(res.PR)
		data.pr = &pr
	}
	data.checks = remoteGitHubChecks(res.Checks)
	data.runs = remoteGitHubRuns(res.Runs)
	data.issues = remoteGitHubIssues(res.Issues)
	return data
}

func remoteGitHubRepoFromWire(repo remote.GitHubRepo) githubpkg.Repo {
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

func remoteGitHubTime(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

func remoteGitHubPullRequest(pr *remote.GitHubPullRequest) githubpkg.PullRequest {
	out := githubpkg.PullRequest{
		Number: pr.Number, Title: pr.Title, State: pr.State, IsDraft: pr.IsDraft,
		Author: pr.Author, URL: pr.URL, HeadRefName: pr.HeadRefName,
		BaseRefName: pr.BaseRefName, UpdatedAt: remoteGitHubTime(pr.UpdatedAtMS),
	}
	out.Checks = remoteGitHubChecks(pr.Checks)
	return out
}

func remoteGitHubChecks(checks []remote.GitHubCheck) []githubpkg.Check {
	if len(checks) == 0 {
		return nil
	}
	out := make([]githubpkg.Check, 0, len(checks))
	for _, check := range checks {
		out = append(out, githubpkg.Check{
			Name: check.Name, State: check.State, Bucket: check.Bucket,
			Event: check.Event, Workflow: check.Workflow, Branch: check.Branch,
			Link: check.Link,
		})
	}
	return out
}

func remoteGitHubRuns(runs []remote.GitHubRun) []githubpkg.WorkflowRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]githubpkg.WorkflowRun, 0, len(runs))
	for _, run := range runs {
		out = append(out, githubpkg.WorkflowRun{
			ID: run.ID, Name: run.Name, DisplayTitle: run.DisplayTitle,
			Branch: run.Branch, Status: run.Status, Conclusion: run.Conclusion,
			Event: run.Event, CreatedAt: remoteGitHubTime(run.CreatedAtMS), URL: run.URL,
		})
	}
	return out
}

func remoteGitHubIssues(issues []remote.GitHubIssue) []githubpkg.Issue {
	if len(issues) == 0 {
		return nil
	}
	out := make([]githubpkg.Issue, 0, len(issues))
	for _, issue := range issues {
		out = append(out, githubpkg.Issue{
			Number: issue.Number, Title: issue.Title, URL: issue.URL,
			Labels: issue.Labels, Comments: issue.Comments,
			UpdatedAt: remoteGitHubTime(issue.UpdatedAtMS),
		})
	}
	return out
}

// githubRepoSubtitleText is the row's second line. A host repository list is
// not inspected until its row is read, so an unknown remote is shown as
// unknown rather than as "no remote".
// githubReposGroupTitle is the switcher group's heading: a host's
// repositories are not this machine's local checkouts.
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
