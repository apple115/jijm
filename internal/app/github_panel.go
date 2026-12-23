package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	githubpkg "jijm/internal/github"
	"jijm/internal/host"

	"jijm/internal/i18n"
)

const (
	// githubCommandTimeout is one gh or git command's budget.
	githubCommandTimeout = 15 * time.Second
	// githubLoadTimeout leaves room for the five commands a snapshot runs,
	// each capped by githubCommandTimeout.
	githubLoadTimeout = 90 * time.Second
	// githubCacheTTL keeps a loaded repository on screen across tab visits.
	githubCacheTTL = 60 * time.Second
	// githubRecentLimit bounds the persisted recent list.
	githubRecentLimit = 6
	// githubIssueLabelLimit keeps one row readable at 380px.
	githubIssueLabelLimit = 3
)

// githubTab is the segmented control's selection.
type githubTab uint8

const (
	githubTabPullRequests githubTab = iota
	githubTabActions
	githubTabIssues
)

// githubErrorKind is a fatal panel state; section errors stay in data.
type githubErrorKind uint8

const (
	githubErrNone githubErrorKind = iota
	githubErrMissing
	githubErrNotLoggedIn
	githubErrGeneric
)

// githubRequest names one repository read. key is what the cache stores.
type githubRequest struct {
	seq int
	key string
	// hostTarget names the remote chat and link a host read follows, so a
	// reply lands only for the target it was sent to. It is zero for a local
	// read.
	hostTarget remotePanelTarget
}

// githubData is one complete GitHub read. Section errors are independent;
// errKind is fatal and replaces the body with an actionable state.
type githubData struct {
	login        string
	pr           *githubpkg.PullRequest
	checks       []githubpkg.Check
	runs         []githubpkg.WorkflowRun
	issues       []githubpkg.Issue
	branchPushed bool
	pushChecked  bool
	prErr        string
	checksErr    string
	runsErr      string
	issuesErr    string
	pushErr      string
	errKind      githubErrorKind
	errText      string
	ghErr        string
	// remoteHost names the host a remote read came from; empty for a local
	// read. The fatal states use it so their copy never points at this Mac.
	remoteHost string
	loadedAt   time.Time
	key        string
}

// githubCacheEntry is one repository's cached snapshot.
type githubCacheEntry struct {
	at   time.Time
	data githubData
}

// githubPanelState is the inspector's GitHub tab. It lives on the UI
// thread; background reads arrive through submit.
type githubPanelState struct {
	seq     int
	req     githubRequest
	data    githubData
	loading bool
	busy    bool
	pending bool
	cache   map[string]githubCacheEntry

	tab        githubTab
	checksOpen bool
	repoOpen   bool
	repoQuery  string
	allRepos   bool
	moreOpen   bool

	repos        []githubpkg.Repo
	reposLoaded  bool
	reposLoading bool
	reposBusy    bool
	reposPending bool
	reposSeq     int
	reposErr     string

	selected githubpkg.Repo
	chatID   string
	// preferred is the repository this chat chose, kept even while the
	// repos scan has not resolved it yet.
	preferred string
	recent    []string
	ghErr     string

	// remote is the loader bookkeeping for a chat bound to another host. It
	// is unused for a local chat, whose reads keep the fields above.
	remote remoteGitHubPanel

	// runner is a test seam; production leaves it nil and uses
	// github.ExecRunner.
	runner githubpkg.Runner
}

func (a *App) githubPath() string {
	return strings.TrimSpace(a.cfg.GitHubPath)
}

func githubCacheFresh(entry githubCacheEntry, now time.Time) bool {
	if entry.at.IsZero() {
		return false
	}
	age := now.Sub(entry.at)
	return age >= 0 && age < githubCacheTTL
}

func githubRequestKey(path string, remote githubpkg.Remote, branch string) string {
	return filepath.Clean(path) + "\x00" + remote.String() + "\x00" + branch
}

// githubRelativeTime is the compact age the rows show. Older than a week
// becomes a date, so the column never grows a second line for time.
func githubRelativeTime(when, now time.Time) string {
	if when.IsZero() {
		return ""
	}
	if when.After(now) {
		return i18n.T("just now", "刚刚")
	}
	d := now.Sub(when)
	switch {
	case d < time.Minute:
		return i18n.T("just now", "刚刚")
	case d < time.Hour:
		return fmt.Sprintf(i18n.T("%d min ago", "%d 分钟前"), int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf(i18n.T("%d h ago", "%d 小时前"), int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf(i18n.T("%d d ago", "%d 天前"), int(d.Hours()/24))
	default:
		return when.Format("2006-01-02")
	}
}

func githubCheckSummary(checks []githubpkg.Check) string {
	if len(checks) == 0 {
		return i18n.T("No checks", "没有 checks")
	}
	passed := 0
	for _, check := range checks {
		if check.Bucket == "pass" || check.Bucket == "skipping" {
			passed++
		}
	}
	return fmt.Sprintf("%d/%d checks", passed, len(checks))
}

func githubCheckStatus(check githubpkg.Check) string {
	switch check.Bucket {
	case "pass":
		return i18n.T("Passing", "通过")
	case "fail":
		return i18n.T("Failed", "失败")
	case "skipping":
		return i18n.T("Skipped", "已跳过")
	case "cancel":
		return i18n.T("Cancelled", "已取消")
	default:
		return i18n.T("In progress", "进行中")
	}
}

func githubRunStatus(run githubpkg.WorkflowRun) string {
	if run.Conclusion != "" {
		switch strings.ToLower(run.Conclusion) {
		case "success":
			return i18n.T("Success", "成功")
		case "failure", "timed_out", "startup_failure":
			return i18n.T("Failed", "失败")
		case "cancelled", "canceled":
			return i18n.T("Cancelled", "已取消")
		case "skipped":
			return i18n.T("Skipped", "已跳过")
		case "neutral":
			return i18n.T("Done", "完成")
		default:
			return run.Conclusion
		}
	}
	switch strings.ToLower(run.Status) {
	case "in_progress", "inprogress":
		return i18n.T("In progress", "进行中")
	case "queued", "requested", "waiting", "pending":
		return i18n.T("Waiting", "等待中")
	case "completed":
		return i18n.T("Done", "完成")
	default:
		return run.Status
	}
}

func githubPRPill(pr *githubpkg.PullRequest) string {
	if pr == nil {
		return ""
	}
	if pr.IsDraft {
		return "Draft"
	}
	switch strings.ToUpper(pr.State) {
	case "OPEN":
		return "Open"
	case "MERGED":
		return "Merged"
	case "CLOSED":
		return "Closed"
	default:
		return strings.Title(strings.ToLower(pr.State))
	}
}

func githubRepoMatches(repo githubpkg.Repo, query string) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	haystack := strings.ToLower(strings.Join([]string{
		repo.Name, repo.Path, repo.FullName(), repo.Remote.String(),
	}, "\x00"))
	return strings.Contains(haystack, query)
}

func (a *App) githubRepoByPath(path string) (githubpkg.Repo, bool) {
	for _, repo := range a.github.repos {
		if samePath(repo.Path, path) {
			return repo, true
		}
	}
	return githubpkg.Repo{}, false
}

// selectGitHubRepo switches the whole panel to one scanned checkout and
// remembers it for this chat and in the recent list.
func (a *App) selectGitHubRepo(path string) {
	repo, ok := a.githubRepoByPath(path)
	if !ok {
		return
	}
	changed := !samePath(repo.Path, a.github.selected.Path)
	previous := a.github.selected.Path
	a.github.selected = repo
	a.github.repoOpen = false
	a.github.allRepos = false
	a.github.repoQuery = ""
	a.github.chatID = a.activeChatID
	if a.remoteGitHubActive() {
		// A host path is one chat's in-memory choice: it is not this
		// machine's recent list and never reaches settings.
		if changed {
			a.github.data = githubData{}
			a.github.checksOpen = true
		}
		a.loadGitHub(false)
		return
	}
	a.github.preferred = repo.Path
	if changed {
		a.github.data = githubData{}
		a.github.checksOpen = true
	}
	if previous != "" && !samePath(previous, repo.Path) {
		// The repo the person was just looking at stays one click away.
		a.github.recent = prependGitHubRecent(a.github.recent, previous)
	}
	a.rememberGitHubRepo(repo.Path)
	a.loadGitHub(false)
}

// prependGitHubRecent moves path to the front of one recent list.
func prependGitHubRecent(recent []string, path string) []string {
	if path == "" {
		return recent
	}
	path = filepath.Clean(path)
	next := []string{path}
	for _, other := range recent {
		if samePath(other, path) {
			continue
		}
		next = append(next, other)
	}
	if len(next) > githubRecentLimit {
		next = next[:githubRecentLimit]
	}
	return next
}

func (a *App) rememberGitHubRepo(path string) {
	if path == "" {
		return
	}
	path = filepath.Clean(path)
	recent := prependGitHubRecent(a.github.recent, path)
	a.github.recent = recent
	a.cfg.GitHubRecent = append([]string(nil), recent...)
	if a.cfg.GitHubChatRepo == nil {
		a.cfg.GitHubChatRepo = make(map[string]string)
	}
	chatID := a.activeChatID
	a.cfg.GitHubChatRepo[chatID] = path
	queueSettings(func(s *settingsState) {
		s.GitHubRecent = append([]string(nil), recent...)
		if s.GitHubChatRepo == nil {
			s.GitHubChatRepo = make(map[string]string)
		}
		s.GitHubChatRepo[chatID] = path
	})
}

func (a *App) githubBindChat() {
	chatID := a.activeChatID
	remote := a.remoteGitHubActive()
	if a.github.chatID == chatID {
		// A remote chat is bound once its target is known; a local chat
		// keeps the repository it resolved from settings.
		if remote && a.github.remote.known {
			return
		}
		if !remote && a.github.selected.Path != "" {
			return
		}
	}
	if a.github.chatID != chatID {
		// A read for the previous chat must not land in this one.
		a.github.seq++
		a.github.reposSeq++
	}
	a.github.chatID = chatID
	if remote {
		// Host paths are in-memory only: this chat's recent list and
		// repository choice belong to the host, not to this machine.
		a.github.remote = remoteGitHubPanel{}
		a.resetRemoteGitHubData()
		a.github.recent = nil
		a.github.preferred = ""
		return
	}
	// A host's repository list and selection belong to that chat. Leaving
	// them in place would let a local scan resolve a host path, and a later
	// local selection would persist it into this machine's settings.
	hadRemote := a.github.remote.known || a.github.remote.started ||
		a.github.data.remoteHost != ""
	a.github.remote = remoteGitHubPanel{}
	if hadRemote {
		a.github.seq++
		a.github.reposSeq++
		a.github.repos = nil
		a.github.reposLoaded = false
		a.github.reposLoading = false
		a.github.reposBusy = false
		a.github.reposErr = ""
	}
	if a.github.data.remoteHost != "" {
		// A host's answer must not stay on screen for a local chat.
		a.github.data = githubData{}
	}
	a.github.recent = append([]string(nil), a.cfg.GitHubRecent...)
	a.github.selected = githubpkg.Repo{}
	a.github.preferred = strings.TrimSpace(a.cfg.GitHubChatRepo[chatID])
	if a.github.preferred != "" {
		if repo, ok := a.githubRepoByPath(a.github.preferred); ok {
			a.github.selected = repo
		}
	}
	a.githubChooseDefaultRepo()
}

// githubChooseDefaultRepo resolves the first useful repository: the
// active project's checkout, then a recent GitHub repo, then any GitHub
// repo, then the active project even without a remote, then any checkout.
func (a *App) githubChooseDefaultRepo() {
	if a.github.selected.Path != "" {
		return
	}
	projectPath := ""
	if p, ok := a.selectedProject(); ok {
		if strings.TrimSpace(p.Machine) == "" || p.Machine == "local" {
			projectPath = p.Path
		}
	}
	if projectPath != "" {
		if repo, ok := a.githubRepoByPath(projectPath); ok {
			a.github.selected = repo
			return
		}
	}
	for _, path := range a.github.recent {
		if repo, ok := a.githubRepoByPath(path); ok && repo.Remote.String() != "" {
			a.github.selected = repo
			return
		}
	}
	for _, repo := range a.github.repos {
		if repo.Remote.String() != "" {
			a.github.selected = repo
			return
		}
	}
	if projectPath != "" {
		if repo, ok := a.githubRepoByPath(projectPath); ok {
			a.github.selected = repo
			return
		}
	}
	if len(a.github.repos) > 0 {
		a.github.selected = a.github.repos[0]
	}
}

func (a *App) githubRecentRepos() []githubpkg.Repo {
	seen := make(map[string]bool, len(a.github.recent))
	var repos []githubpkg.Repo
	for _, path := range a.github.recent {
		clean := filepath.Clean(path)
		if seen[clean] {
			continue
		}
		if repo, ok := a.githubRepoByPath(path); ok {
			seen[clean] = true
			repos = append(repos, repo)
		}
	}
	return repos
}

func (a *App) githubOtherRepos() []githubpkg.Repo {
	recent := make(map[string]bool, len(a.github.recent))
	for _, path := range a.github.recent {
		recent[filepath.Clean(path)] = true
	}
	var repos []githubpkg.Repo
	for _, repo := range a.github.repos {
		if !recent[filepath.Clean(repo.Path)] {
			repos = append(repos, repo)
		}
	}
	return repos
}

// ensureGitHubLoaded is the tab activation. It binds the selected repo to
// the active chat, scans the repos folder on first use, then reads.
func (a *App) ensureGitHubLoaded() {
	a.githubBindChat()
	if a.remoteGitHubActive() {
		// A remote chat reads its own host; nothing here scans this Mac.
		a.syncRemoteGitHubPanel()
		return
	}
	if !a.github.reposLoaded && !a.github.reposLoading {
		a.loadGitHubRepos()
		return
	}
	if a.github.selected.Path == "" {
		a.githubChooseDefaultRepo()
	}
	if a.github.selected.Path != "" {
		a.loadGitHub(false)
	}
}

// ensureGitHubRepos loads the repository list the switcher shows: the host's
// list for a remote chat, this machine's scan otherwise.
func (a *App) ensureGitHubRepos() {
	if a.remoteGitHubActive() {
		a.loadRemoteGitHub()
		return
	}
	a.loadGitHubRepos()
}

func (a *App) loadGitHubRepos() {
	if a.github.reposBusy {
		a.github.reposPending = true
		return
	}
	projectPath := ""
	if p, ok := a.selectedProject(); ok {
		if strings.TrimSpace(p.Machine) == "" || p.Machine == "local" {
			projectPath = p.Path
		}
	}
	a.github.reposSeq++
	seq := a.github.reposSeq
	root := a.githubReposDir()
	a.github.reposLoading = true
	a.github.reposErr = ""
	// Discovery only needs git: a missing gh must not hide the local
	// repositories the picker and All repos view list.
	client := a.githubGitClient()
	a.github.reposBusy = true
	a.github.reposPending = false
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), githubLoadTimeout)
		defer cancel()
		repos, rootErr := fetchGitHubRepos(ctx, client, root, projectPath)
		msg := ""
		if rootErr != nil && len(repos) == 0 {
			msg = rootErr.Error()
		}
		a.submit(func() {
			a.github.reposBusy = false
			a.applyGitHubRepos(seq, repos, msg)
			if a.github.reposPending {
				a.github.reposPending = false
				a.loadGitHubRepos()
			}
		})
	}()
}

func fetchGitHubRepos(ctx context.Context, client *githubpkg.Client, root, projectPath string) ([]githubpkg.Repo, error) {
	repos, rootErr := client.DiscoverRepos(ctx, root)
	if projectPath != "" && isGitCheckout(projectPath) {
		projectRepo := client.InspectRepo(ctx, projectPath)
		duplicate := false
		for _, repo := range repos {
			if samePath(repo.Path, projectRepo.Path) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			repos = append(repos, projectRepo)
		}
	}
	sort.Slice(repos, func(i, j int) bool {
		a, b := strings.ToLower(repos[i].Name), strings.ToLower(repos[j].Name)
		if a == b {
			return repos[i].Path < repos[j].Path
		}
		return a < b
	})
	if rootErr != nil && len(repos) == 0 {
		return nil, rootErr
	}
	return repos, nil
}

func (a *App) applyGitHubRepos(seq int, repos []githubpkg.Repo, errText string) {
	if seq != a.github.reposSeq {
		return
	}
	a.github.reposLoading = false
	a.github.reposLoaded = true
	a.github.reposErr = errText
	a.github.repos = repos
	previous := a.github.selected
	a.github.selected = githubpkg.Repo{}
	if a.github.preferred != "" {
		if repo, ok := a.githubRepoByPath(a.github.preferred); ok {
			a.github.selected = repo
		}
	}
	if a.github.selected.Path == "" && previous.Path != "" {
		if repo, ok := a.githubRepoByPath(previous.Path); ok {
			a.github.selected = repo
		}
	}
	a.githubChooseDefaultRepo()
	if a.github.selected.Path == "" {
		a.github.data = githubData{}
		return
	}
	branchChanged := previous.Branch != a.github.selected.Branch || previous.Path != a.github.selected.Path
	if a.inspector.tab == inspectorGitHub && (branchChanged || a.github.data.key == "") {
		a.loadGitHub(false)
	}
}

func (a *App) githubGitClient() *githubpkg.Client {
	gitPath, _ := githubpkg.FindGit()
	return &githubpkg.Client{
		GitPath: gitPath, Runner: a.github.runner, Timeout: githubCommandTimeout,
	}
}

func (a *App) loadGitHub(force bool) {
	source, ok := a.githubSourceFor()
	if !ok {
		a.github.seq++
		a.github.loading = false
		a.github.data = githubData{}
		return
	}
	key := source.key
	// A local snapshot is cached for a tab visit. A host read is not: its
	// link and its selection are live state, and a reconnect must show the
	// host's current answer.
	if !source.remote && !force {
		if entry, ok := a.github.cache[key]; ok && githubCacheFresh(entry, time.Now()) {
			a.github.data = entry.data
			a.github.loading = false
			return
		}
	}
	a.github.seq++
	req := githubRequest{seq: a.github.seq, key: key}
	if source.remote {
		req.hostTarget, _ = a.remoteGitHubPanelTarget()
	}
	a.github.req = req
	if a.github.data.key != key {
		a.github.data = githubData{key: key, remoteHost: source.name}
	}
	a.github.loading = true
	if a.github.busy {
		a.github.pending = true
		return
	}
	a.startGitHubLoad(source, req)
}

// startGitHubLoad runs one snapshot through the target's host. It never holds
// a ui.Element; the result comes back as plain data through submit.
func (a *App) startGitHubLoad(source githubSource, req githubRequest) {
	if a.github.busy {
		return
	}
	a.github.busy = true
	a.github.pending = false
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), githubLoadTimeout)
		defer cancel()
		res, err := source.host.Snapshot(ctx, source.ref, source.repo)
		data := githubDataFromHost(res, err, source.name, source.key)
		a.submit(func() {
			a.github.busy = false
			a.applyGitHubResult(req, source, res, data)
			if a.github.pending {
				a.github.pending = false
				a.loadGitHub(true)
			}
		})
	}()
}

// applyGitHubResult installs data only for the newest request and only while
// the target it was read for is still current, so a repo switch, another chat
// or a dropped link drops the reply.
func (a *App) applyGitHubResult(req githubRequest, source githubSource, res host.GitHubSnapshotResult, data githubData) {
	if req.seq != a.github.seq {
		return
	}
	if source.remote {
		current, ok := a.remoteGitHubPanelTarget()
		if !ok || current != req.hostTarget || req.hostTarget.link.State() != remoteChatOnline {
			a.github.loading = false
			return
		}
	}
	// A freshly arrived PR opens its checks, as the artboard shows. A
	// refresh keeps the person's collapsed state.
	if a.github.data.pr == nil && data.pr != nil {
		a.github.checksOpen = true
	}
	a.github.loading = false
	a.github.data = data
	if source.remote && res.Repo.Path != "" {
		// The host inspected the checkout it actually read; its name, remote
		// and branch are authoritative over discovery.
		a.github.selected = githubRepoFromHost(res.Repo)
		a.installRemoteGitHubRepo(a.github.selected)
	}
	if source.remote {
		return
	}
	if data.errKind == githubErrNone && data.key != "" {
		if a.github.cache == nil {
			a.github.cache = make(map[string]githubCacheEntry)
		}
		a.github.cache[data.key] = githubCacheEntry{at: time.Now(), data: data}
	}
}

func (a *App) refreshGitHub() {
	a.github.cache = make(map[string]githubCacheEntry)
	if a.inspector.tab != inspectorGitHub {
		return
	}
	if a.remoteGitHubActive() {
		// Read the host's list and snapshot again. The sequence bump drops
		// any reply already in flight for the previous epoch.
		a.github.seq++
		a.github.remote.reposLoaded = false
		a.github.remote.reposBusy = false
		a.github.remote.started = false
		a.loadRemoteGitHub()
		return
	}
	a.github.reposLoaded = false
	a.loadGitHubRepos()
	if a.github.selected.Path != "" && a.github.selected.Remote.String() != "" {
		a.loadGitHub(true)
	}
}

func (a *App) githubRepoLabel() string {
	if a.github.selected.Path == "" {
		return "GitHub"
	}
	if name := a.github.selected.FullName(); name != "" {
		return name
	}
	return a.github.selected.Name
}

func (a *App) githubBranchLabel() string {
	if branch := strings.TrimSpace(a.github.selected.Branch); branch != "" {
		return branch
	}
	return "—"
}

func (a *App) githubRepoURL() string {
	remote := a.github.selected.Remote.String()
	if remote == "" {
		return ""
	}
	return "https://github.com/" + remote
}

func (a *App) githubBranchURL() string {
	if a.githubRepoURL() == "" || a.github.selected.Branch == "" {
		return ""
	}
	return a.githubRepoURL() + "/tree/" + a.github.selected.Branch
}

func githubSegmentCount(tab githubTab, data githubData) int {
	switch tab {
	case githubTabPullRequests:
		if data.pr != nil {
			return 1
		}
	case githubTabActions:
		return len(data.runs)
	case githubTabIssues:
		return len(data.issues)
	}
	return 0
}

func (a *App) filteredGitHubRepos(repos []githubpkg.Repo) []githubpkg.Repo {
	query := strings.TrimSpace(a.github.repoQuery)
	if query == "" {
		return repos
	}
	out := make([]githubpkg.Repo, 0, len(repos))
	for _, repo := range repos {
		if githubRepoMatches(repo, query) {
			out = append(out, repo)
		}
	}
	return out
}

func githubRepoSubtitle(repo githubpkg.Repo) string {
	branch := repo.Branch
	if branch == "" {
		branch = "—"
	}
	if repo.Remote.String() != "" {
		return repo.Remote.Owner + " · " + branch
	}
	if repo.HasRemote {
		return branch + i18n.T(" · non-GitHub remote", " · 非 GitHub remote")
	}
	return branch + i18n.T(" · no remote", " · 无 remote")
}

// githubPullRequestQuiet is the design's centered empty page: the branch is
// pushed and no PR is open. Unpushed, detached and failed states keep their
// own cards because they still ask for an action.
func (a *App) githubPullRequestQuiet() bool {
	d := a.github.data
	if a.github.tab != githubTabPullRequests || d.pr != nil || d.prErr != "" {
		return false
	}
	return a.githubBranchLabel() != "—" && d.pushErr == "" && d.pushChecked && d.branchPushed
}

func (a *App) githubChecks() []githubpkg.Check {
	if len(a.github.data.checks) > 0 {
		return a.github.data.checks
	}
	if a.github.data.pr != nil {
		return a.github.data.pr.Checks
	}
	return nil
}

func githubCheckNames(checks []githubpkg.Check) string {
	var names []string
	for _, check := range checks {
		if check.Name != "" {
			names = append(names, check.Name)
		}
		if len(names) == 2 {
			break
		}
	}
	return strings.Join(names, "、")
}

// remoteGitHubHostLabel names the host the GitHub tab reads.
func (a *App) remoteGitHubHostLabel() string {
	if name := strings.TrimSpace(a.github.remote.target.host); name != "" {
		return name
	}
	if c := a.active(); c != nil {
		if name := remoteHostName(c); name != "" {
			return name
		}
	}
	return i18n.T("Host", "主机")
}

func (a *App) githubFilteredRepos() []githubpkg.Repo {
	query := strings.TrimSpace(a.github.repoQuery)
	if query == "" {
		return a.github.repos
	}
	out := make([]githubpkg.Repo, 0, len(a.github.repos))
	for _, repo := range a.github.repos {
		if githubRepoMatches(repo, query) {
			out = append(out, repo)
		}
	}
	return out
}

func (a *App) githubDomainMissing() bool {
	return a.hostMissingDomain(host.DomainGitHub)
}
