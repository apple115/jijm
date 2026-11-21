package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	githubpkg "jijm/internal/github"
	"jijm/internal/host"
)

func githubFixtureApp(t *testing.T) *App {
	t.Helper()
	settingsFile(t)
	a := New("")
	a.cfg.Theme = "light"
	a.git.open = true
	a.inspector.tab = inspectorGitHub
	a.github.reposLoaded = true
	a.github.repos = []githubpkg.Repo{
		{Name: "jijm", Path: "/w/jijm", Branch: "feat/local-first-sync", HasRemote: true,
			Remote: githubpkg.Remote{Owner: "apple115", Name: "jijm"}},
		{Name: "local", Path: "/w/local", Branch: "main"},
	}
	a.github.selected = a.github.repos[0]
	a.github.tab = githubTabPullRequests
	a.github.checksOpen = true
	a.github.data = githubData{
		login: "apple115",
		pr: &githubpkg.PullRequest{
			Number: 128, Title: "feat: local-first sync", State: "OPEN",
			Author: "apple115", HeadRefName: "feat/local-first-sync",
			URL:       "https://github.com/apple115/jijm/pull/128",
			UpdatedAt: time.Unix(time.Now().Unix()-120, 0),
		},
		checks: []githubpkg.Check{
			{Name: "CI", Event: "push", Branch: "feat/local-first-sync", Bucket: "pass"},
			{Name: "Preview", Event: "workflow_dispatch", Branch: "master", Bucket: "pass"},
		},
		runs: []githubpkg.WorkflowRun{
			{Name: "CI", DisplayTitle: "fix sync", Branch: "feat/local-first-sync", Conclusion: "success", CreatedAt: time.Now()},
		},
		issues: []githubpkg.Issue{
			{Number: 7, Title: "Crash on empty sync", Labels: []string{"bug"}, Comments: 3,
				URL: "https://github.com/apple115/jijm/issues/7"},
		},
	}
	return a
}

func TestGitHubRelativeTime(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.Local)
	cases := []struct {
		when time.Time
		want string
	}{
		{now.Add(-30 * time.Second), "刚刚"},
		{now.Add(-2 * time.Minute), "2 分钟前"},
		{now.Add(-3 * time.Hour), "3 小时前"},
		{now.Add(-50 * time.Hour), "2 天前"},
		{time.Date(2026, 10, 1, 9, 0, 0, 0, time.Local), "2026-10-01"},
		{time.Time{}, ""},
	}
	for _, tc := range cases {
		if got := githubRelativeTime(tc.when, now); got != tc.want {
			t.Errorf("githubRelativeTime(%v) = %q, want %q", tc.when, got, tc.want)
		}
	}
}

func TestGitHubFormatting(t *testing.T) {
	checks := []githubpkg.Check{
		{Name: "CI", Bucket: "pass"},
		{Name: "Preview", Bucket: "fail"},
		{Name: "Lint", Bucket: "pending"},
	}
	if got := githubCheckSummary(checks); got != "1/3 checks" {
		t.Fatalf("summary = %q", got)
	}
	if got := githubCheckStatus(checks[0]); got != "通过" {
		t.Fatalf("pass = %q", got)
	}
	if got := githubCheckStatus(checks[1]); got != "失败" {
		t.Fatalf("fail = %q", got)
	}
	if got := githubCheckStatus(checks[2]); got != "进行中" {
		t.Fatalf("pending = %q", got)
	}
	run := githubpkg.WorkflowRun{Status: "in_progress", Conclusion: ""}
	if got := githubRunStatus(run); got != "进行中" {
		t.Fatalf("run = %q", got)
	}
	run = githubpkg.WorkflowRun{Status: "completed", Conclusion: "failure"}
	if got := githubRunStatus(run); got != "失败" {
		t.Fatalf("failed run = %q", got)
	}
	pr := &githubpkg.PullRequest{State: "OPEN"}
	if got := githubPRPill(pr); got != "Open" {
		t.Fatalf("open pill = %q", got)
	}
	pr.IsDraft = true
	if got := githubPRPill(pr); got != "Draft" {
		t.Fatalf("draft pill = %q", got)
	}
	pr = &githubpkg.PullRequest{State: "MERGED"}
	if got := githubPRPill(pr); got != "Merged" {
		t.Fatalf("merged pill = %q", got)
	}
	if got := githubPRPill(nil); got != "" {
		t.Fatalf("nil pill = %q", got)
	}
}

func TestGitHubSequenceGuardAndCache(t *testing.T) {
	a := New("")
	a.github.seq = 2
	stale := githubData{login: "stale"}
	a.applyGitHubResult(githubRequest{seq: 1}, githubSource{}, host.GitHubSnapshotResult{}, stale)
	if a.github.data.login != "" {
		t.Fatalf("stale result installed: %+v", a.github.data)
	}
	fresh := githubData{login: "fresh"}
	a.applyGitHubResult(githubRequest{seq: 2}, githubSource{}, host.GitHubSnapshotResult{}, fresh)
	if a.github.data.login != "fresh" {
		t.Fatalf("fresh result dropped: %+v", a.github.data)
	}
	a.github.checksOpen = false
	a.applyGitHubResult(githubRequest{seq: 2}, githubSource{}, host.GitHubSnapshotResult{}, githubData{pr: &githubpkg.PullRequest{Number: 1}})
	if !a.github.checksOpen {
		t.Fatal("a freshly loaded PR did not open its checks")
	}

	now := time.Now()
	if !githubCacheFresh(githubCacheEntry{at: now.Add(-59 * time.Second)}, now) {
		t.Fatal("59s old cache must stay fresh")
	}
	if githubCacheFresh(githubCacheEntry{at: now.Add(-61 * time.Second)}, now) {
		t.Fatal("61s old cache must expire")
	}
}

func TestGitHubRepoSettingsDefaultsAndValidation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a := New("")
	if got, want := a.githubReposDir(), filepath.Join(home, "Develop"); got != want {
		t.Fatalf("default repos dir = %q, want %q", got, want)
	}
	custom := filepath.Join(home, "work")
	if err := os.MkdirAll(custom, 0o755); err != nil {
		t.Fatal(err)
	}
	a.cfg.GitHubReposDir = custom
	if got := a.githubReposDir(); got != custom {
		t.Fatalf("configured repos dir = %q", got)
	}
	if err := validatePathTarget(pathTargetGitHubRepos, custom); err != nil {
		t.Fatalf("directory refused: %v", err)
	}
	file := filepath.Join(home, "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validatePathTarget(pathTargetGitHubRepos, file); err == nil {
		t.Fatal("a file must not pass as a repos directory")
	}
	gh := filepath.Join(home, "gh")
	if err := os.WriteFile(gh, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := validatePathTarget(pathTargetGitHub, gh); err != nil {
		t.Fatalf("gh executable refused: %v", err)
	}
	if err := validatePathTarget(pathTargetGitHub, custom); err == nil {
		t.Fatal("a directory must not pass as gh")
	}
}

func TestGitHubRepoFilteringAndSelection(t *testing.T) {
	settingsFile(t)
	repo := githubpkg.Repo{
		Name: "jijm", Path: "/w/jijm", HasRemote: true,
		Remote: githubpkg.Remote{Owner: "apple115", Name: "jijm"},
	}
	for _, query := range []string{"", "jij", "apple", "apple115/jijm"} {
		if !githubRepoMatches(repo, query) {
			t.Errorf("query %q did not match", query)
		}
	}
	for _, query := range []string{"other", "layerfs"} {
		if githubRepoMatches(repo, query) {
			t.Errorf("query %q matched", query)
		}
	}

	a := New("")
	a.github.repos = []githubpkg.Repo{repo, {Name: "local", Path: "/w/local"}}
	a.github.selected = a.github.repos[0]
	a.github.recent = []string{"/w/local"}
	a.selectGitHubRepo("/w/local")
	if a.github.selected.Path != "/w/local" {
		t.Fatalf("selected = %+v", a.github.selected)
	}
	if len(a.github.recent) != 2 || a.github.recent[0] != "/w/local" {
		t.Fatalf("recent = %+v", a.github.recent)
	}
}

func TestGitHubTabIsAvailableForRemoteChatsAndHasCmd7(t *testing.T) {
	if inspectorHostLocalTab(inspectorGitHub) {
		t.Fatal("GitHub is account-level and must stay available for remote chats")
	}
	if len(inspectorShortcutTabs) != 7 || inspectorShortcutTabs[6] != inspectorGitHub {
		t.Fatalf("shortcut tabs = %+v", inspectorShortcutTabs)
	}
}

func TestGitHubPanelRendersPRChecksActionsAndIssues(t *testing.T) {
	a := githubFixtureApp(t)
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()

	for _, want := range []string{
		"apple115/jijm",
		"feat/local-first-sync",
		"Pull Requests",
		"feat: local-first sync",
		"#128",
		"CI",
		"Preview",
		"workflow_dispatch",
		"全部通过",
	} {
		if !tt.HasText(want) {
			t.Errorf("PR view is missing %q: %q", want, tt.Texts())
		}
	}

	if err := tt.Click("github segment actions"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("fix sync") || !tt.HasText("feat/local-first-sync") {
		t.Fatalf("Actions view = %q", tt.Texts())
	}

	if err := tt.Click("github segment issues"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Crash on empty sync") || !tt.HasText("bug") || !tt.HasText("3") {
		t.Fatalf("Issues view = %q", tt.Texts())
	}
	if err := tt.Click("github issue 7"); err != nil {
		t.Fatal(err)
	}
	if a.inspector.tab != inspectorBrowser {
		t.Fatal("an issue did not open in jijm's Browser tab")
	}
	if a.browserActiveTab() == nil {
		t.Fatal("the issue did not create a Browser tab")
	}
	if a.browser.address != "https://github.com/apple115/jijm/issues/7" {
		t.Fatalf("browser address = %q", a.browser.address)
	}
}

func TestGitHubPanelEmptyStates(t *testing.T) {
	a := githubFixtureApp(t)
	a.github.data = githubData{login: "apple115", branchPushed: false, pushChecked: true}
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if !tt.HasText("分支尚未推送") || !tt.HasText("git push -u origin feat/local-first-sync") {
		t.Fatalf("unpushed state = %q", tt.Texts())
	}

	a.github.selected = githubpkg.Repo{Name: "local", Path: "/w/local", Branch: "main"}
	a.github.data = githubData{login: "apple115"}
	tt.Frame()
	if !tt.HasText("没有 GitHub remote") {
		t.Fatalf("no remote state = %q", tt.Texts())
	}

	a.github.ghErr = "未找到 gh；已搜索：/opt/homebrew/bin/gh"
	a.github.selected = a.github.repos[0]
	a.github.data = githubData{errKind: githubErrMissing, ghErr: a.github.ghErr}
	tt.Frame()
	if !tt.HasText("未找到 gh") || !tt.HasText("/opt/homebrew/bin/gh") {
		t.Fatalf("missing gh state = %q", tt.Texts())
	}

	a.github.data = githubData{errKind: githubErrNotLoggedIn}
	tt.Frame()
	if !tt.HasText("gh auth login") || !tt.HasText("未登录") {
		t.Fatalf("login state = %q", tt.Texts())
	}
}

func TestGitHubBranchChipUsesTheSelectedRepo(t *testing.T) {
	a := githubFixtureApp(t)
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if !tt.HasText("feat/local-first-sync") {
		t.Fatalf("branch chip missing: %q", tt.Texts())
	}
}

func TestGitHubSelectionAndRecentPersistPerChat(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.activeChatID = "chat-a"
	a.github.repos = []githubpkg.Repo{
		{Name: "jijm", Path: "/w/jijm", Branch: "feat/sync", HasRemote: true,
			Remote: githubpkg.Remote{Owner: "o", Name: "jijm"}},
		{Name: "local", Path: "/w/local", Branch: "main"},
	}
	a.github.selected = a.github.repos[0]
	a.github.recent = []string{"/w/jijm"}
	a.selectGitHubRepo("/w/local")
	waitSettings()

	saved, err := readSettings()
	if err != nil {
		t.Fatal(err)
	}
	if saved.GitHubChatRepo["chat-a"] != "/w/local" {
		t.Fatalf("chat repo = %+v", saved.GitHubChatRepo)
	}
	if len(saved.GitHubRecent) != 2 || saved.GitHubRecent[0] != "/w/local" ||
		saved.GitHubRecent[1] != "/w/jijm" {
		t.Fatalf("recent = %+v", saved.GitHubRecent)
	}

	// A fresh session resolves this chat's repository from settings even
	// before the repos scan runs.
	a.cfg = saved
	a.github.chatID = ""
	a.github.selected = githubpkg.Repo{}
	a.githubBindChat()
	if a.github.selected.Path != "/w/local" {
		t.Fatalf("rebound repo = %+v", a.github.selected)
	}

	saved.GitHubReposDir = "/Users/dev/work"
	saved.GitHubPath = "/opt/homebrew/bin/gh"
	if err := saveSettings(saved); err != nil {
		t.Fatal(err)
	}
	got, err := readSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got.GitHubReposDir != saved.GitHubReposDir || got.GitHubPath != saved.GitHubPath {
		t.Fatalf("round trip = %+v", got)
	}
}

func TestGitHubRepoSwitcherAndAllRepos(t *testing.T) {
	a := githubFixtureApp(t)
	a.github.recent = []string{"/w/jijm"}
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()

	if err := tt.Click("github repo switcher"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"最近", "本地仓库", "全部仓库"} {
		if !tt.HasText(want) {
			t.Fatalf("repo picker is missing %q: %q", want, tt.Texts())
		}
	}
	if err := tt.Click("github repo /w/local"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.github.selected.Path != "/w/local" {
		t.Fatalf("selected = %+v", a.github.selected)
	}
	if !tt.HasText("没有 GitHub remote") {
		t.Fatalf("local repo state = %q", tt.Texts())
	}

	if err := tt.Click("github repo switcher"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("github all repos"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"全部仓库", "GitHub", "仅本地", "jijm", "local", "main"} {
		if !tt.HasText(want) {
			t.Fatalf("All repos view is missing %q: %q", want, tt.Texts())
		}
	}
	if err := tt.Click("github all repo /w/jijm"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.github.selected.Path != "/w/jijm" || a.github.allRepos {
		t.Fatalf("all-repos selection = %+v all=%v", a.github.selected, a.github.allRepos)
	}
}

func TestGitHubActionsIssuesAndPRDoNotInventRows(t *testing.T) {
	a := githubFixtureApp(t)
	a.github.data = githubData{login: "apple115", branchPushed: true, pushChecked: true}
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if !tt.HasText("当前没有打开的 Pull Request") || !tt.HasText("已推送") {
		t.Fatalf("no-PR state = %q", tt.Texts())
	}

	if err := tt.Click("github segment actions"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("没有最近的 Actions 运行") {
		t.Fatalf("empty Actions = %q", tt.Texts())
	}
	if err := tt.Click("github segment issues"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("没有打开的 Issues") {
		t.Fatalf("empty Issues = %q", tt.Texts())
	}
}

func TestGitHubPathTargetsAndDirectoryMode(t *testing.T) {
	settingsFile(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	repos := filepath.Join(home, "repos")
	if err := os.Mkdir(repos, 0o755); err != nil {
		t.Fatal(err)
	}
	gh := filepath.Join(home, "gh")
	if err := os.WriteFile(gh, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	if got := pathPickerModeFor(pathPickerGitHubRepos); got != pathPickerModeLocalDir {
		t.Fatalf("repos picker mode = %v, want local directory", got)
	}
	if got := pathPickerModeFor(pathPickerGitHubPath); got != pathPickerModeFile {
		t.Fatalf("gh picker mode = %v, want file", got)
	}
	if got := pathPickerField(pathTargetGitHubRepos); got != pathPickerGitHubRepos {
		t.Fatalf("repos picker field = %q", got)
	}
	if got := pathPickerField(pathTargetGitHub); got != pathPickerGitHubPath {
		t.Fatalf("gh picker field = %q", got)
	}

	a := New("")
	if !a.applyPath(pathTargetGitHubRepos, repos) || a.cfg.GitHubReposDir != repos {
		t.Fatalf("repos path = %q", a.cfg.GitHubReposDir)
	}
	if a.applyPath(pathTargetGitHubRepos, gh) {
		t.Fatal("an executable file was accepted as the repos folder")
	}
	if !a.applyPath(pathTargetGitHub, gh) || a.cfg.GitHubPath != gh {
		t.Fatalf("gh path = %q", a.cfg.GitHubPath)
	}
}

func TestGitHubLoadUsesAFreshCache(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.github.selected = githubpkg.Repo{
		Name: "jijm", Path: "/w/jijm", Branch: "feat/sync", HasRemote: true,
		Remote: githubpkg.Remote{Owner: "o", Name: "jijm"},
	}
	key := githubRequestKey(a.github.selected.Path, a.github.selected.Remote, a.github.selected.Branch)
	a.github.cache = map[string]githubCacheEntry{
		key: {at: time.Now(), data: githubData{login: "cached", key: key}},
	}
	a.loadGitHub(false)
	if a.github.data.login != "cached" {
		t.Fatalf("cache was not used: %+v", a.github.data)
	}
}
