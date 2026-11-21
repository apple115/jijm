package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	githubpkg "jijm/internal/github"
	"jijm/internal/host"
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

func (a *App) githubReposDir() string {
	if p := strings.TrimSpace(a.cfg.GitHubReposDir); p != "" {
		return filepath.Clean(p)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, "Develop")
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
		return "刚刚"
	}
	d := now.Sub(when)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	default:
		return when.Format("2006-01-02")
	}
}

func githubCheckSummary(checks []githubpkg.Check) string {
	if len(checks) == 0 {
		return "没有 checks"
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
		return "通过"
	case "fail":
		return "失败"
	case "skipping":
		return "已跳过"
	case "cancel":
		return "已取消"
	default:
		return "进行中"
	}
}

func githubRunStatus(run githubpkg.WorkflowRun) string {
	if run.Conclusion != "" {
		switch strings.ToLower(run.Conclusion) {
		case "success":
			return "成功"
		case "failure", "timed_out", "startup_failure":
			return "失败"
		case "cancelled", "canceled":
			return "已取消"
		case "skipped":
			return "已跳过"
		case "neutral":
			return "完成"
		default:
			return run.Conclusion
		}
	}
	switch strings.ToLower(run.Status) {
	case "in_progress", "inprogress":
		return "进行中"
	case "queued", "requested", "waiting", "pending":
		return "等待中"
	case "completed":
		return "完成"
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

func isGitCheckout(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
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

func (a *App) openGitHubURL(c *ui.Context, raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" || !ui.SafeToOpen(raw) {
		return
	}
	c.OpenURL(raw)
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

func (a *App) githubPRURL() string {
	if a.github.data.pr == nil {
		return ""
	}
	return a.github.data.pr.URL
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

func (a *App) githubPanelView(c *ui.Context) {
	if a.github.allRepos {
		a.githubAllReposView(c)
		return
	}
	ui.Column(c).FillWidth().FillHeight().MinHeight(0).Children(func() {
		a.githubPanelHeader(c)
		a.githubSegments(c)
		a.githubBody(c)
	})
}

func (a *App) githubPanelHeader(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().MinWidth(0).Gap(8).Height(inspectorHeaderHeight).Padding(0, 16).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		a.githubRepoSwitcher(c)
		ui.Spacer(c)
		if a.github.loading {
			a.spinner(c, "github", t.TextMuted)
		}
		a.githubBranchChip(c)
	})
}

func (a *App) githubRepoSwitcher(c *ui.Context) {
	t := c.Theme()
	repo := a.githubRepoLabel()
	b := ui.ButtonBase(c).Height(24).Padding(0, 4).Radius(5).Gap(5).
		MinWidth(0).Shrink(1).Label("github repo switcher").Tooltip("切换仓库")
	b.Children(func() {
		ui.Text(c, repo).FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text).
			SingleLine().MinWidth(0).Shrink(1)
		if repo != "" && repo != "GitHub" {
			ui.Text(c, "· GitHub").FontSize(textSize(textInterface, 0)).FontWeight(600).
				TextColor(t.Text).SingleLine().Shrink(0)
		}
		ui.Icon(c, iconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		if !a.github.repoOpen {
			// A fresh open starts from the whole list, not a stale filter.
			a.github.repoQuery = ""
		}
		a.github.repoOpen = !a.github.repoOpen
		a.github.allRepos = false
		if a.github.repoOpen && !a.github.reposLoaded && !a.github.reposLoading {
			a.ensureGitHubRepos()
		}
	}
	ui.PopoverBase(c, b, &a.github.repoOpen, func(panel ui.Element) {
		a.githubRepoPopover(c, panel)
	})
}

// githubBranchChip is the header's right end: the checked-out branch in
// the design's plain mono, with the icon it is drawn by and no pill.
func (a *App) githubBranchChip(c *ui.Context) {
	t := c.Theme()
	branch := a.githubBranchLabel()
	ui.Row(c).Height(20).Gap(4).Shrink(1).MinWidth(0).
		AlignItems(ui.Center).Label("github branch chip").Tooltip(branch).Children(func() {
		ui.Icon(c, iconBranch).FontSize(11).TextColor(inkTertiaryColor(t)).Shrink(0)
		ui.Text(c, branch).Font("monospace").FontSize(textSize(textCode, -1)).TextColor(inkTertiaryColor(t)).
			SingleLine().MinWidth(0)
	})
}

func (a *App) githubMoreButton(c *ui.Context) {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(5).Radius(6).Label("github more").Tooltip("更多").Children(func() {
		ui.Icon(c, iconMore).FontSize(13).TextColor(t.TextMuted)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.github.moreOpen = !a.github.moreOpen
	}
	ui.PopoverBase(c, b, &a.github.moreOpen, func(panel ui.Element) {
		panel.Padding(4).Radius(6).Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).
			Width(210).Label("github more menu")
		panel.Children(func() {
			if login := a.github.data.login; login != "" {
				ui.Row(c).Padding(5, 7).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconGithub).FontSize(12).TextColor(t.TextMuted)
					ui.Text(c, "gh · "+login).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
				})
				dialogRule(c)
			}
			if url := a.githubRepoURL(); url != "" {
				item := ui.ButtonBase(c).FillWidth().Height(rowHeightDense).Padding(0, 7).Radius(6).Gap(7).
					Label("open github repo").Tooltip(url).Children(func() {
					ui.Icon(c, iconExternal).FontSize(11).TextColor(t.TextMuted)
					ui.Text(c, "在 GitHub 打开仓库").FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine()
				})
				if item.Hovered() {
					item.Background(t.SurfaceHover)
				}
				if item.Clicked() {
					a.github.moreOpen = false
					a.openGitHubURL(c, url)
				}
			}
			item := ui.ButtonBase(c).FillWidth().Height(rowHeightDense).Padding(0, 7).Radius(6).Gap(7).
				Label("github more refresh").Children(func() {
				ui.Icon(c, iconRefresh).FontSize(11).TextColor(t.TextMuted)
				ui.Text(c, "刷新").FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine()
			})
			if item.Hovered() {
				item.Background(t.SurfaceHover)
			}
			if item.Clicked() {
				a.github.moreOpen = false
				a.refreshGitHub()
			}
			settings := ui.ButtonBase(c).FillWidth().Height(26).Padding(0, 7).Radius(4).Gap(7).
				Label("github settings").Children(func() {
				ui.Icon(c, iconGear).FontSize(11).TextColor(t.TextMuted)
				ui.Text(c, "设置").FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine()
			})
			if settings.Hovered() {
				settings.Background(t.SurfaceHover)
			}
			if settings.Clicked() {
				a.github.moreOpen = false
				a.openSettings()
			}
		})
	})
}

func (a *App) githubRepoPopover(c *ui.Context, panel ui.Element) {
	t := c.Theme()
	width := min(float32(360), a.inspectorWidth(c)-16)
	if width < 240 {
		width = 240
	}
	panel.Width(width).MaxHeight(430).Padding(6).Radius(10).
		Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border).
		Label("github repo picker").Children(func() {
		ui.Row(c).Height(28).Margin(2, 2, 6, 2).Padding(0, 8).Gap(6).
			Radius(6).BorderWidth(0.5).BorderColor(t.Border).Background(t.Surface).
			AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconSearch).FontSize(12).TextColor(t.TextMuted)
			in := ui.TextInput(c, &a.github.repoQuery).Label("github repo search").
				FontSize(textSize(textInterface, 0)).MinWidth(0).Grow(1).Placeholder("搜索仓库…")
			if in.Changed() {
				a.github.allRepos = false
			}
		})
		ui.Scroll(c).FillWidth().MaxHeight(310).MinHeight(0).Label("github repo list").Children(func() {
			ui.Column(c).FillWidth().Gap(1).Children(func() {
				recent := a.filteredGitHubRepos(a.githubRecentRepos())
				other := a.filteredGitHubRepos(a.githubOtherRepos())
				if len(recent) == 0 && len(other) == 0 {
					ui.Text(c, "没有匹配的仓库").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).Padding(8)
				}
				if len(recent) > 0 {
					githubPopLabel(c, "最近", len(recent))
					for _, repo := range recent {
						a.githubRepoPopoverRow(c, repo)
					}
				}
				if len(other) > 0 {
					githubPopLabel(c, a.githubReposGroupTitle(), len(other))
					for _, repo := range other {
						a.githubRepoPopoverRow(c, repo)
					}
				}
			})
		})
		if a.github.reposLoading {
			ui.Row(c).Padding(6, 8).Gap(6).AlignItems(ui.Center).Children(func() {
				a.spinner(c, "github-repos", t.TextMuted)
				ui.Text(c, a.githubReposLoadingText()).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
			})
		}
		if a.github.reposErr != "" {
			ui.Text(c, a.github.reposErr).FontSize(textSize(textInterface, -1.5)).TextColor(t.Danger).
				SingleLine().Padding(4, 8).Tooltip(a.github.reposErr)
		}
		dialogRule(c)
		footer := ui.ButtonBase(c).FillWidth().Height(30).Padding(0, 8).Radius(4).Gap(6).
			Label("github all repos").Tooltip("查看全部仓库").Children(func() {
			ui.Text(c, "全部仓库").FontSize(textSize(textInterface, -1)).FontWeight(600).TextColor(t.Accent).Grow(1)
			ui.Text(c, strconv.Itoa(len(a.github.repos))).FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).
				Padding(0, 5).Radius(999).Background(t.SurfaceHover)
			ui.Icon(c, iconChevronRight).FontSize(11).TextColor(t.TextMuted)
		})
		if footer.Hovered() {
			footer.Background(t.SurfaceHover)
		}
		if footer.Clicked() {
			a.github.repoOpen = false
			a.github.allRepos = true
			a.github.repoQuery = ""
		}
	})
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

func githubPopLabel(c *ui.Context, text string, count int) {
	t := c.Theme()
	ui.Row(c).Padding(5, 8, 3, 8).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, text).FontSize(textSize(textInterface, -2)).FontWeight(600).TextColor(t.TextMuted)
		ui.Text(c, strconv.Itoa(count)).FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).
			Padding(0, 5).Radius(999).Background(t.SurfaceHover)
	})
}

func (a *App) githubRepoPopoverRow(c *ui.Context, repo githubpkg.Repo) {
	t := c.Theme()
	selected := samePath(repo.Path, a.github.selected.Path)
	row := ui.ButtonBase(c).FillWidth().MinWidth(0).Height(34).Padding(0, 8).Radius(6).Gap(8).
		Label("github repo " + repo.Path).Tooltip(repo.Path).Children(func() {
		color := t.TextMuted
		if selected {
			color = t.Accent
		}
		ui.Icon(c, iconRepo).FontSize(12).TextColor(color)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, repo.Name).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine()
			ui.Text(c, a.githubRepoSubtitleText(repo)).FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).SingleLine()
		})
		if selected {
			ui.Icon(c, iconCheck).FontSize(12).TextColor(t.Accent)
		}
	})
	switch {
	case selected:
		row.Background(t.Accent.Alpha(0.10))
	case row.Hovered():
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() {
		a.selectGitHubRepo(repo.Path)
	}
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
		return branch + " · 非 GitHub remote"
	}
	return branch + " · 无 remote"
}

func (a *App) githubSegments(c *ui.Context) {
	t := c.Theme()
	// The design's segmented control: one washi track, the chosen item a
	// white slider inside it, and the counts riding the labels.
	ui.Row(c).FillWidth().Shrink(0).Height(48).Padding(0, 16).Gap(8).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Row(c).Gap(2).Height(28).Padding(4).Radius(6).
			Background(t.SurfaceHover).Label("github segments track").Children(func() {
			a.githubSegment(c, githubTabPullRequests, "Pull Requests", "github segment pull requests")
			a.githubSegment(c, githubTabActions, "Actions", "github segment actions")
			a.githubSegment(c, githubTabIssues, "Issues", "github segment issues")
		})
		ui.Spacer(c)
		iconButton(c, iconRefresh, "refresh github", "刷新 PR、checks、Actions 和 Issues",
			a.github.loading, a.refreshGitHub)
		a.githubMoreButton(c)
	})
}

func (a *App) githubSegment(c *ui.Context, tab githubTab, text, label string) {
	t := c.Theme()
	active := a.github.tab == tab
	count := githubSegmentCount(tab, a.github.data)
	b := ui.ButtonBase(c).Height(22).Padding(0, 10).Radius(4).Label(label).Children(func() {
		color, weight := t.TextMuted, 400
		if active {
			color, weight = t.Text, 500
		}
		ui.Text(c, text+" · "+strconv.Itoa(count)).FontSize(textSize(textInterface, -1)).
			FontWeight(weight).TextColor(color).SingleLine()
	})
	if active {
		// The slider is the only white in the track, so the choice reads at
		// a glance without a border.
		b.Background(raisedSurface(t))
	}
	if b.Clicked() {
		a.github.tab = tab
	}
}

func (a *App) githubBody(c *ui.Context) {
	switch {
	case a.remoteGitHubActive() && a.hostNeedsUpgrade():
		// One prompt for the whole panel: an older host is not probed
		// feature by feature.
		a.githubDisabledState(c, "host 版本过旧",
			"对方主机的 jijm 版本过旧，升级后才能使用 GitHub 面板")
		return
	case a.remoteGitHubActive() && a.hostMissingDomain(host.DomainGitHub):
		// A same-version host without gh has no GitHub domain; the panel
		// says so once instead of degrading every section.
		a.githubDisabledState(c, "该主机未提供 GitHub",
			"对方主机没有 GitHub 面板（没有 gh 或该平台不提供）")
		return
	case a.remoteGitHubOffline():
		a.githubOfflineState(c)
		return
	case a.github.data.errKind == githubErrMissing || (a.github.ghErr != "" && a.github.selected.Path == ""):
		a.githubMissingState(c)
		return
	case a.github.data.errKind == githubErrNotLoggedIn:
		a.githubLoginState(c)
		return
	case a.github.selected.Path == "":
		a.githubNoReposState(c)
		return
	case a.github.data.errKind == githubErrGeneric:
		a.githubErrorState(c)
		return
	// A host repository's remote is unknown until its snapshot arrives, so
	// the loader must win over the no-remote state on a first remote read.
	case a.github.loading && a.github.data.loadedAt.IsZero() && a.github.data.errKind == githubErrNone:
		ui.Column(c).FillWidth().Grow(1).Center().Gap(6).Children(func() {
			a.spinner(c, "github-body", c.Theme().TextMuted)
			ui.Text(c, "正在读取 GitHub…").FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted)
		})
		return
	case a.github.selected.Remote.String() == "":
		a.githubNoRemoteState(c)
		return
	case a.githubPullRequestQuiet():
		// The design's empty PR page: a pushed branch with nothing open is a
		// settled state, not an action card.
		a.githubQuietState(c)
		return
	}
	ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Label("github content").Children(func() {
		ui.Column(c).FillWidth().Children(func() {
			switch a.github.tab {
			case githubTabActions:
				a.githubActionsView(c)
			case githubTabIssues:
				a.githubIssuesView(c)
			default:
				a.githubPullRequestsView(c)
			}
		})
	})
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

// githubQuietState is one centered confirmation on the panel's paper: a
// hairline ring, the state in one line, and the repo/branch that earned it.
func (a *App) githubQuietState(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Grow(1).FillWidth().Center().Gap(6).Padding(0, 24).Children(func() {
		ui.Box(c).Width(32).Height(32).Radius(16).BorderWidth(1).BorderColor(t.Border).
			Center().Children(func() {
			ui.Icon(c, iconCheck).FontSize(13).TextColor(t.TextMuted)
		})
		ui.Text(c, "当前没有打开的 Pull Request").FontSize(textSize(textInterface, 1)).
			FontWeight(500).TextColor(t.Text)
		hint := a.githubRepoLabel() + " · " + a.githubBranchLabel() + " 已推送"
		ui.Text(c, hint).Font("monospace").FontSize(textSize(textCode, -1)).
			TextColor(inkTertiaryColor(t)).SingleLine()
	})
}

func (a *App) githubPullRequestsView(c *ui.Context) {
	if pr := a.github.data.pr; pr != nil {
		a.githubPRCard(c, pr)
		a.githubChecksView(c, pr)
		return
	}
	if errText := a.github.data.prErr; errText != "" {
		a.githubInlineError(c, "读取 PR 失败", errText)
		return
	}
	branch := a.githubBranchLabel()
	switch {
	case branch == "—":
		a.githubEmpty(c, iconGithub, "当前仓库没有分支", "分离 HEAD 上无法按分支查找 PR。")
	case a.github.data.pushErr != "":
		a.githubInlineError(c, "无法确认分支是否已推送", a.github.data.pushErr)
	case a.github.data.pushChecked && !a.github.data.branchPushed:
		a.githubEmptyWithAction(c, iconGithub, "分支尚未推送", "推送后再刷新：",
			"git push -u origin "+branch, "复制命令", func() {
				c.WriteClipboard("git push -u origin " + branch)
				c.Toast("已复制推送命令")
			})
	default:
		a.githubEmptyWithAction(c, iconGithub, "当前分支没有 PR", "分支已推送，但还没有 PR。",
			"", "在 GitHub 打开分支", func() {
				a.openGitHubURL(c, a.githubBranchURL())
			})
	}
}

func (a *App) githubPRCard(c *ui.Context, pr *githubpkg.PullRequest) {
	t := c.Theme()
	ui.Column(c).FillWidth().Padding(12, 12, 0, 12).Children(func() {
		card := ui.Column(c).FillWidth().Padding(11, 12).Gap(7).Radius(8).
			Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border)
		card.Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconBranch).FontSize(11).TextColor(t.TextMuted)
				ui.Text(c, pr.HeadRefName).Font("monospace").FontSize(textSize(textCode, -1.5)).TextColor(t.TextMuted).
					SingleLine().Grow(1).MinWidth(0)
				githubPill(c, githubPRPill(pr), githubPRPillColor(t, pr))
			})
			ui.Text(c, pr.Title).FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
				FillWidth().LineHeight(1.35)
			meta := "#" + strconv.Itoa(pr.Number)
			if pr.Author != "" {
				meta += " · " + pr.Author
			}
			if age := githubRelativeTime(pr.UpdatedAt, time.Now()); age != "" {
				meta += " · " + age
			}
			ui.Text(c, meta).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
			a.githubCheckSummaryRow(c)
			ui.Row(c).Gap(6).Wrap().Children(func() {
				actionButton(c, actionPrimary, "在 GitHub 打开", "open pull request in browser",
					"在默认浏览器中打开", false, func() {
						a.openGitHubURL(c, pr.URL)
					}).Height(26)
				branch := pr.HeadRefName
				actionButton(c, actionNeutral, "复制分支", "copy pull request branch",
					"复制分支名", false, func() {
						c.WriteClipboard(branch)
						c.Toast("已复制分支")
					}).Height(26).BorderWidth(0.5).BorderColor(t.Border)
			})
		})
	})
}

func githubPRPillColor(t *ui.Theme, pr *githubpkg.PullRequest) ui.Color {
	if pr == nil || pr.IsDraft {
		return t.TextMuted
	}
	switch strings.ToUpper(pr.State) {
	case "OPEN":
		return t.Success
	case "MERGED":
		return t.Accent
	case "CLOSED":
		return t.Danger
	}
	return t.TextMuted
}

func githubPill(c *ui.Context, text string, color ui.Color) {
	if text == "" {
		return
	}
	ui.Text(c, text).FontSize(textSize(textInterface, -2)).FontWeight(600).TextColor(color).
		Padding(1, 6).Radius(999).Background(color.Alpha(0.12)).Shrink(0)
}

func (a *App) githubCheckSummaryRow(c *ui.Context) {
	t := c.Theme()
	checks := a.githubChecks()
	passed, failed, pending := 0, 0, 0
	for _, check := range checks {
		switch check.Bucket {
		case "pass", "skipping":
			passed++
		case "fail", "cancel":
			failed++
		default:
			pending++
		}
	}
	glyph, color := iconClock, t.Warning
	switch {
	case len(checks) == 0:
		glyph, color = iconDot, t.TextMuted
	case failed > 0:
		glyph, color = iconAlert, t.Danger
	case pending > 0:
		glyph, color = iconClock, t.Warning
	default:
		glyph, color = iconCheck, t.Success
	}
	row := ui.ButtonBase(c).FillWidth().Height(24).Padding(0, 0).Gap(6).Label("toggle github checks").
		Tooltip("展开或收起 checks").Children(func() {
		ui.Icon(c, glyph).FontSize(12).TextColor(color)
		ui.Text(c, githubCheckSummary(checks)).FontSize(textSize(textInterface, -1)).FontWeight(600).TextColor(color)
		if names := githubCheckNames(checks); names != "" {
			ui.Text(c, names).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine().MinWidth(0).Grow(1)
		} else {
			ui.Spacer(c)
		}
		ui.Icon(c, iconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
	})
	if row.Hovered() {
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() {
		a.github.checksOpen = !a.github.checksOpen
	}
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

func (a *App) githubChecksView(c *ui.Context, pr *githubpkg.PullRequest) {
	if !a.github.checksOpen {
		return
	}
	t := c.Theme()
	checks := a.githubChecks()
	passed, failed, pending := 0, 0, 0
	for _, check := range checks {
		switch check.Bucket {
		case "pass", "skipping":
			passed++
		case "fail", "cancel":
			failed++
		default:
			pending++
		}
	}
	ui.Row(c).FillWidth().Padding(12, 12, 6, 12).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "Checks").FontSize(textSize(textInterface, -1)).FontWeight(600).TextColor(t.TextMuted)
		ui.Text(c, strconv.Itoa(len(checks))).FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).
			Padding(0, 5).Radius(999).Background(t.SurfaceHover)
		ui.Spacer(c)
		switch {
		case len(checks) == 0:
			ui.Text(c, "没有 checks").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
		case failed > 0:
			ui.Text(c, strconv.Itoa(failed)+" 个失败").FontSize(textSize(textInterface, -1)).FontWeight(600).TextColor(t.Danger)
		case pending > 0:
			ui.Text(c, strconv.Itoa(pending)+" 个进行中").FontSize(textSize(textInterface, -1)).FontWeight(600).TextColor(t.Warning)
		default:
			ui.Text(c, "全部通过").FontSize(textSize(textInterface, -1)).FontWeight(600).TextColor(t.Success)
		}
	})
	if len(checks) == 0 {
		if errText := a.github.data.checksErr; errText != "" {
			a.githubInlineError(c, "读取 checks 失败", errText)
		}
		return
	}
	for _, check := range checks {
		a.githubCheckRow(c, check)
	}
}

func (a *App) githubCheckRow(c *ui.Context, check githubpkg.Check) {
	t := c.Theme()
	glyph, color := iconCheck, t.Success
	switch check.Bucket {
	case "fail", "cancel":
		glyph, color = iconAlert, t.Danger
	case "pending":
		glyph, color = iconClock, t.Warning
	case "skipping":
		glyph, color = iconMinus, t.TextMuted
	}
	row := ui.ButtonBase(c).FillWidth().MinWidth(0).Padding(8, 12).Gap(8).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Label("github check " + check.Name).
		Tooltip(check.Link).Children(func() {
		ui.Icon(c, glyph).FontSize(14).TextColor(color).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, check.Name).FontSize(textSize(textInterface, 0)).FontWeight(500).TextColor(t.Text).SingleLine()
			sub := check.Event
			if sub == "" {
				sub = "check"
			}
			if check.Branch != "" {
				sub += " · " + check.Branch
			}
			ui.Text(c, sub).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
		})
		ui.Text(c, githubCheckStatus(check)).FontSize(textSize(textInterface, -1)).FontWeight(600).TextColor(color).Shrink(0)
	})
	if row.Hovered() {
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() && check.Link != "" {
		a.openGitHubURL(c, check.Link)
	}
}

func (a *App) githubActionsView(c *ui.Context) {
	t := c.Theme()
	if errText := a.github.data.runsErr; errText != "" {
		a.githubInlineError(c, "读取 Actions 失败", errText)
		return
	}
	runs := a.github.data.runs
	if len(runs) > 8 {
		runs = runs[:8]
	}
	if len(runs) == 0 {
		a.githubEmpty(c, iconPlay, "没有最近的 Actions 运行", "这个仓库还没有可显示的运行记录。")
		return
	}
	ui.Row(c).FillWidth().Padding(12, 12, 6, 12).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "Actions").FontSize(textSize(textInterface, -1)).FontWeight(600).TextColor(t.TextMuted)
		ui.Text(c, strconv.Itoa(len(runs))).FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).
			Padding(0, 5).Radius(999).Background(t.SurfaceHover)
	})
	for _, run := range runs {
		a.githubRunRow(c, run)
	}
}

func (a *App) githubRunRow(c *ui.Context, run githubpkg.WorkflowRun) {
	t := c.Theme()
	glyph, color := iconPlay, t.TextMuted
	switch githubRunStatus(run) {
	case "成功":
		glyph, color = iconCheck, t.Success
	case "失败":
		glyph, color = iconAlert, t.Danger
	case "进行中", "等待中":
		glyph, color = iconClock, t.Warning
	}
	row := ui.ButtonBase(c).FillWidth().MinWidth(0).Padding(8, 12).Gap(8).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Label("github run " + run.Name).
		Tooltip(run.URL).Children(func() {
		ui.Icon(c, glyph).FontSize(13).TextColor(color).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, run.Name).FontSize(textSize(textInterface, 0)).FontWeight(500).TextColor(t.Text).SingleLine()
			title := run.DisplayTitle
			if title == "" {
				title = run.Branch
			}
			sub := title
			if run.Branch != "" && run.Branch != title {
				sub += " · " + run.Branch
			}
			if age := githubRelativeTime(run.CreatedAt, time.Now()); age != "" {
				sub += " · " + age
			}
			ui.Text(c, sub).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
		})
		ui.Text(c, githubRunStatus(run)).FontSize(textSize(textInterface, -1)).FontWeight(600).TextColor(color).Shrink(0)
	})
	if row.Hovered() {
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() {
		a.openGitHubURL(c, run.URL)
	}
}

func (a *App) githubIssuesView(c *ui.Context) {
	t := c.Theme()
	if errText := a.github.data.issuesErr; errText != "" {
		a.githubInlineError(c, "读取 Issues 失败", errText)
		return
	}
	issues := a.github.data.issues
	if len(issues) > 10 {
		issues = issues[:10]
	}
	if len(issues) == 0 {
		a.githubEmpty(c, iconIssue, "没有打开的 Issues", "这个仓库目前没有 open issue。")
		return
	}
	ui.Row(c).FillWidth().Padding(12, 12, 6, 12).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "Issues").FontSize(textSize(textInterface, -1)).FontWeight(600).TextColor(t.TextMuted)
		ui.Text(c, strconv.Itoa(len(issues))).FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).
			Padding(0, 5).Radius(999).Background(t.SurfaceHover)
	})
	for _, issue := range issues {
		a.githubIssueRow(c, issue)
	}
}

func (a *App) githubIssueRow(c *ui.Context, issue githubpkg.Issue) {
	t := c.Theme()
	row := ui.ButtonBase(c).FillWidth().MinWidth(0).Padding(8, 12).Gap(8).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Label("github issue " + strconv.Itoa(issue.Number)).
		Tooltip(issue.URL).Children(func() {
		ui.Icon(c, iconIssue).FontSize(13).TextColor(t.Success).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, "#"+strconv.Itoa(issue.Number)+"  "+issue.Title).FontSize(textSize(textInterface, 0)).
				FontWeight(500).TextColor(t.Text).SingleLine()
			if len(issue.Labels) > 0 {
				ui.Row(c).Gap(4).Wrap().Children(func() {
					for i, label := range issue.Labels {
						if i == githubIssueLabelLimit {
							break
						}
						githubLabelChip(c, label)
					}
				})
			}
		})
		if issue.Comments > 0 {
			ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, iconComment).FontSize(11).TextColor(t.TextMuted)
				ui.Text(c, strconv.Itoa(issue.Comments)).FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted)
			})
		}
	})
	if row.Hovered() {
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() {
		a.openGitHubURL(c, issue.URL)
	}
}

func githubLabelChip(c *ui.Context, label string) {
	t := c.Theme()
	ui.Text(c, label).FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).Padding(0, 5).Radius(999).
		Background(t.SurfaceHover).BorderWidth(0.5).BorderColor(t.Border).SingleLine()
}

func (a *App) githubMissingState(c *ui.Context) {
	t := c.Theme()
	errText := a.github.ghErr
	if errText == "" {
		errText = a.github.data.ghErr
	}
	remoteHost := strings.TrimSpace(a.github.data.remoteHost)
	ui.Column(c).FillWidth().Grow(1).Padding(14, 12).Gap(6).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconAlert).FontSize(14).TextColor(t.Warning)
			ui.Text(c, "未找到 gh").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text)
		})
		if errText != "" {
			ui.Text(c, errText).Font("monospace").FontSize(textSize(textCode, -1.5)).TextColor(t.TextMuted).
				FillWidth().Selectable()
		}
		if remoteHost != "" {
			ui.Text(c, "在 "+remoteHost+" 上安装 GitHub CLI 并让 gh 出现在 PATH 中，然后刷新。").
				FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
			actionButton(c, actionNeutral, "重试", "retry github", "重新读取主机上的 gh",
				false, a.refreshGitHub).BorderWidth(0.5).BorderColor(t.Border)
			return
		}
		ui.Text(c, "安装 GitHub CLI，或在设置里指定 gh 路径。").
			FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
		ui.Row(c).Gap(6).Children(func() {
			actionButton(c, actionPrimary, "打开设置", "open settings from github missing",
				"设置 gh 路径", false, a.openSettings)
			actionButton(c, actionNeutral, "重试", "retry github", "重新检测 gh", false, a.refreshGitHub).
				BorderWidth(0.5).BorderColor(t.Border)
		})
	})
}

func (a *App) githubLoginState(c *ui.Context) {
	t := c.Theme()
	remoteHost := strings.TrimSpace(a.github.data.remoteHost)
	ui.Column(c).FillWidth().Grow(1).Padding(14, 12).Gap(6).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconGithub).FontSize(14).TextColor(t.Warning)
			ui.Text(c, "gh 未登录").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text)
		})
		hint := "运行以下命令登录 GitHub，然后刷新："
		if remoteHost != "" {
			hint = "在 " + remoteHost + " 上运行以下命令登录 GitHub，然后刷新："
		}
		ui.Text(c, hint).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
		ui.Row(c).FillWidth().Height(30).Padding(0, 4, 0, 8).Gap(6).Radius(6).
			Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).AlignItems(ui.Center).
			Children(func() {
				ui.Text(c, "gh auth login").Font("monospace").FontSize(textSize(textCode, 0)).TextColor(t.Text).
					Selectable().Grow(1)
				iconButton(c, iconClipboard, "copy github login command", "复制命令", false, func() {
					c.WriteClipboard("gh auth login")
					c.Toast("已复制登录命令")
				})
			})
		if a.github.data.errText != "" {
			ui.Text(c, a.github.data.errText).Font("monospace").FontSize(textSize(textCode, -1.5)).
				TextColor(t.TextMuted).FillWidth().Selectable()
		}
		ui.Row(c).Gap(6).Children(func() {
			actionButton(c, actionPrimary, "登录后刷新", "refresh github after login",
				"重新读取 GitHub", false, a.refreshGitHub)
			if remoteHost == "" {
				actionButton(c, actionNeutral, "打开设置", "open settings from github login",
					"设置 gh 路径", false, a.openSettings).BorderWidth(0.5).BorderColor(t.Border)
			}
		})
	})
}

// githubDisabledState is the one body a host-bound GitHub tab draws when the
// host cannot serve it: an older interface, or a host without the domain.
func (a *App) githubDisabledState(c *ui.Context, title, hint string) {
	t := c.Theme()
	ui.Column(c).FillWidth().Grow(1).Padding(14, 12).Gap(6).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconGithub).FontSize(14).TextColor(t.TextMuted)
			ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(t.Text)
		})
		if hint != "" {
			ui.Text(c, hint).FontSize(12).TextColor(t.TextMuted).FillWidth()
		}
	})
}

func (a *App) githubOfflineState(c *ui.Context) {
	t := c.Theme()
	host := a.remoteGitHubHostLabel()
	ui.Column(c).FillWidth().Grow(1).Padding(14, 12).Gap(6).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconGithub).FontSize(14).TextColor(t.TextMuted)
			ui.Text(c, "主机离线").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text)
		})
		ui.Text(c, host+" 的连接已断开。重新连接后会自动读取 GitHub。").
			FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
	})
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
	return "主机"
}

func (a *App) githubNoReposState(c *ui.Context) {
	t := c.Theme()
	if a.github.remote.known || a.github.data.remoteHost != "" || a.remoteGitHubActive() {
		host := a.remoteGitHubHostLabel()
		title := "没有找到主机仓库"
		if a.github.reposErr != "" {
			// A failed discovery is not an empty project.
			title = "读取主机仓库失败"
		}
		ui.Column(c).FillWidth().Grow(1).Padding(14, 12).Gap(6).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconRepo).FontSize(14).TextColor(t.TextMuted)
				ui.Text(c, title).FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text)
			})
			if a.github.reposLoading {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					a.spinner(c, "github-empty-repos", t.TextMuted)
					ui.Text(c, "正在读取主机仓库…").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
				})
			}
			if a.github.reposErr != "" {
				ui.Text(c, a.github.reposErr).Font("monospace").FontSize(textSize(textCode, -1.5)).
					TextColor(t.Danger).FillWidth().Selectable()
				ui.Text(c, "检查 "+host+" 的连接后重试。").
					FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
			} else {
				ui.Text(c, host+" 的项目中没有发现 Git 仓库。").
					FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
			}
			actionButton(c, actionPrimary, "刷新", "refresh github repos", "重新读取主机仓库",
				false, a.refreshGitHub)
		})
		return
	}
	root := a.githubReposDir()
	ui.Column(c).FillWidth().Grow(1).Padding(14, 12).Gap(6).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconRepo).FontSize(14).TextColor(t.TextMuted)
			ui.Text(c, "没有找到本地仓库").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text)
		})
		if a.github.reposLoading {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				a.spinner(c, "github-empty-repos", t.TextMuted)
				ui.Text(c, "正在扫描仓库…").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			})
		}
		if a.github.reposErr != "" {
			ui.Text(c, a.github.reposErr).Font("monospace").FontSize(textSize(textCode, -1.5)).
				TextColor(t.Danger).FillWidth().Selectable()
		}
		ui.Text(c, "仓库文件夹："+root).Font("monospace").FontSize(textSize(textCode, -1.5)).
			TextColor(t.TextMuted).FillWidth().Selectable()
		ui.Text(c, "把包含 .git 的仓库放在这个文件夹下，或选择一个本地项目。").
			FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
		ui.Row(c).Gap(6).Children(func() {
			actionButton(c, actionPrimary, "刷新", "refresh github repos", "重新扫描仓库",
				false, a.refreshGitHub)
			actionButton(c, actionNeutral, "打开设置", "open settings from github repos",
				"修改仓库文件夹", false, a.openSettings).BorderWidth(0.5).BorderColor(t.Border)
		})
	})
}

func (a *App) githubNoRemoteState(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().Grow(1).Padding(14, 12).Gap(6).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconRepo).FontSize(14).TextColor(t.TextMuted)
			ui.Text(c, "没有 GitHub remote").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text)
		})
		ui.Text(c, a.github.selected.Path).Font("monospace").FontSize(textSize(textCode, -1.5)).
			TextColor(t.TextMuted).FillWidth().Selectable()
		hint := "这个仓库没有 origin，或 origin 不是 github.com。"
		if host := strings.TrimSpace(a.github.data.remoteHost); host != "" {
			hint = host + " 上的仓库没有 origin，或 origin 不是 github.com。"
		}
		ui.Text(c, hint).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
		ui.Row(c).Gap(6).Children(func() {
			actionButton(c, actionNeutral, "选择仓库", "choose another github repo",
				"打开仓库切换器", false, func() {
					a.github.repoOpen = true
				}).BorderWidth(0.5).BorderColor(t.Border)
			actionButton(c, actionNeutral, "刷新", "refresh github no remote",
				"重新扫描仓库", false, a.refreshGitHub).BorderWidth(0.5).BorderColor(t.Border)
		})
	})
}

func (a *App) githubErrorState(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().Grow(1).Padding(14, 12).Gap(6).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconAlert).FontSize(14).TextColor(t.Danger)
			ui.Text(c, "读取 GitHub 失败").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text)
		})
		if host := strings.TrimSpace(a.github.data.remoteHost); host != "" {
			ui.Text(c, "在 "+host+" 上读取失败。").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
		}
		ui.Text(c, a.github.data.errText).Font("monospace").FontSize(textSize(textCode, -1.5)).
			TextColor(t.TextMuted).FillWidth().Selectable()
		actionButton(c, actionNeutral, "重试", "retry github error", "重新读取",
			false, a.refreshGitHub).BorderWidth(0.5).BorderColor(t.Border)
	})
}

func (a *App) githubInlineError(c *ui.Context, title, text string) {
	t := c.Theme()
	ui.Column(c).FillWidth().Padding(12, 12, 0, 12).Children(func() {
		ui.Column(c).FillWidth().Padding(10).Gap(3).Radius(7).
			Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
				ui.Text(c, title).FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Danger)
			})
			ui.Text(c, text).Font("monospace").FontSize(textSize(textCode, -1.5)).TextColor(t.TextMuted).
				FillWidth().Selectable()
		})
	})
}

func (a *App) githubEmpty(c *ui.Context, glyph *ui.SVG, title, hint string) {
	a.githubEmptyWithAction(c, glyph, title, hint, "", "", nil)
}

func (a *App) githubEmptyWithAction(c *ui.Context, glyph *ui.SVG, title, hint, code, action string, fn func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().Padding(12, 12, 0, 12).Children(func() {
		ui.Column(c).FillWidth().Padding(11, 12).Gap(5).Radius(8).
			Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, glyph).FontSize(13).TextColor(t.TextMuted)
				ui.Text(c, title).FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text).SingleLine()
			})
			if hint != "" {
				ui.Text(c, hint).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).FillWidth()
			}
			if code != "" {
				ui.Text(c, code).Font("monospace").FontSize(textSize(textCode, -1)).TextColor(t.Text).
					Selectable().FillWidth()
			}
			if action != "" && fn != nil {
				actionButton(c, actionNeutral, action, "github empty action "+action,
					action, false, fn).Height(26).BorderWidth(0.5).BorderColor(t.Border)
			}
		})
	})
}

func (a *App) githubAllReposView(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().FillHeight().MinHeight(0).Children(func() {
		a.githubAllReposHeader(c)
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Label("github all repos").Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				filtered := a.githubFilteredRepos()
				if a.github.remote.known {
					// Host repositories carry no per-repo remote until read,
					// so the GitHub/local split would be a guess.
					a.githubRepoGroup(c, "主机仓库", iconRepo, filtered, a.github.selected.Path, a.selectGitHubRepo)
					if len(filtered) == 0 {
						ui.Column(c).FillWidth().Padding(14, 12).Gap(5).Children(func() {
							ui.Text(c, "没有匹配的仓库").FontSize(textSize(textInterface, 0)).TextColor(t.Text)
							ui.Text(c, "修改搜索，或刷新主机仓库。").
								FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
						})
					}
					return
				}
				remote, local := githubpkg.GroupRepos(filtered)
				a.githubRepoGroup(c, "GitHub", iconGithub, remote, a.github.selected.Path, a.selectGitHubRepo)
				a.githubRepoGroup(c, "仅本地", iconRepo, local, a.github.selected.Path, a.selectGitHubRepo)
				if len(remote) == 0 && len(local) == 0 {
					ui.Column(c).FillWidth().Padding(14, 12).Gap(5).Children(func() {
						ui.Text(c, "没有匹配的仓库").FontSize(textSize(textInterface, 0)).TextColor(t.Text)
						ui.Text(c, "修改搜索，或刷新仓库列表。").
							FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
					})
				}
			})
		})
		if a.github.reposLoading {
			ui.Row(c).Shrink(0).Padding(6, 12).Gap(6).AlignItems(ui.Center).Children(func() {
				a.spinner(c, "github-all-repos", t.TextMuted)
				ui.Text(c, a.githubReposLoadingText()).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
			})
		}
		if a.github.reposErr != "" {
			ui.Text(c, a.github.reposErr).FontSize(textSize(textInterface, -1.5)).TextColor(t.Danger).
				SingleLine().Padding(0, 12, 8, 12).Tooltip(a.github.reposErr)
		}
	})
}

func (a *App) githubAllReposHeader(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().Shrink(0).Height(64).Padding(4, 12).Gap(3).
		Justify(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			iconButton(c, iconArrowLeft, "github all repos back", "返回当前仓库", false, func() {
				a.github.allRepos = false
				a.github.repoQuery = ""
			})
			ui.Text(c, "全部仓库").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).Grow(1)
			if a.github.reposLoading {
				a.spinner(c, "github-all-header", t.TextMuted)
			}
			iconButton(c, iconRefresh, "refresh github all repos", "刷新全部仓库", false, a.refreshGitHub)
		})
		ui.Row(c).FillWidth().Height(28).Padding(0, 8).Gap(6).Radius(6).
			Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).
			AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconSearch).FontSize(12).TextColor(t.TextMuted)
			ui.TextInput(c, &a.github.repoQuery).Label("github all repos search").
				FontSize(textSize(textInterface, 0)).MinWidth(0).Grow(1).Placeholder("搜索仓库…")
		})
	})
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

func (a *App) githubRepoGroup(c *ui.Context, title string, glyph *ui.SVG, repos []githubpkg.Repo, selectedPath string, choose func(string)) {
	if len(repos) == 0 {
		return
	}
	t := c.Theme()
	ui.Column(c).FillWidth().Children(func() {
		ui.Row(c).FillWidth().Padding(10, 12, 4, 12).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, glyph).FontSize(11).TextColor(t.TextMuted)
			ui.Text(c, title).FontSize(textSize(textInterface, -1)).FontWeight(600).TextColor(t.TextMuted)
			ui.Text(c, strconv.Itoa(len(repos))).FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).
				Padding(0, 5).Radius(999).Background(t.SurfaceHover)
		})
		for _, repo := range repos {
			selected := samePath(repo.Path, selectedPath)
			row := ui.ButtonBase(c).FillWidth().MinWidth(0).Height(38).Padding(0, 12).Gap(8).
				Label("github all repo " + repo.Path).Tooltip(repo.Path).Children(func() {
				color := t.TextMuted
				if selected {
					color = t.Accent
				}
				ui.Icon(c, iconRepo).FontSize(12).TextColor(color)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, repo.Name).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine()
					ui.Text(c, a.githubRepoSubtitleText(repo)).FontSize(textSize(textInterface, -1.5)).
						TextColor(t.TextMuted).SingleLine()
				})
				if selected {
					ui.Icon(c, iconCheck).FontSize(12).TextColor(t.Accent)
				} else {
					status := "GitHub"
					if repo.Remote.String() == "" {
						status = "仅本地"
						if repo.HasRemote {
							status = "非 GitHub"
						}
					}
					ui.Text(c, status).FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).Shrink(0)
				}
			})
			switch {
			case selected:
				row.Background(t.Accent.Alpha(0.10))
			case row.Hovered():
				row.Background(t.SurfaceHover)
			}
			if row.Clicked() {
				choose(repo.Path)
			}
		}
	})
}
