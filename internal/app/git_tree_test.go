package app

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
	"jijm/internal/model"
)

func TestParseGitTreeRefsClassifiesAndSorts(t *testing.T) {
	local := map[string]bool{"main": true, "release/0.15": true, "hotfix/search": true}
	refs := parseGitTreeRefs("origin/main, tag: v0.15.0, release/0.15, HEAD -> main, hotfix/search, origin/feat/x", local)
	want := []gitTreeRef{
		{Kind: gitTreeRefHead, Label: "HEAD → main"},
		{Kind: gitTreeRefBranch, Label: "release/0.15"},
		{Kind: gitTreeRefBranch, Label: "hotfix/search"},
		{Kind: gitTreeRefTag, Label: "v0.15.0"},
		{Kind: gitTreeRefRemote, Label: "origin/main"},
		{Kind: gitTreeRefRemote, Label: "origin/feat/x"},
	}
	if !slices.Equal(refs, want) {
		t.Fatalf("refs = %+v, want %+v", refs, want)
	}
	if got := parseGitTreeRefs("HEAD", local); len(got) != 1 || got[0] != (gitTreeRef{Kind: gitTreeRefHead, Label: "HEAD"}) {
		t.Fatalf("detached HEAD refs = %+v", got)
	}
	if got := parseGitTreeRefs("  ", local); got != nil {
		t.Fatalf("empty refs = %+v, want nil", got)
	}
	// Without a local branch list, a slash name is treated as remote.
	got := parseGitTreeRefs("release/0.15", nil)
	if len(got) != 1 || got[0].Kind != gitTreeRefRemote || got[0].Label != "release/0.15" {
		t.Fatalf("unknown slash ref = %+v, want remote fallback", got)
	}
}

func TestLayoutGitGraphMergesAndFork(t *testing.T) {
	commits := []model.Commit{
		{Hash: "merge", Parents: "left right"},
		{Hash: "left", Parents: "base"},
		{Hash: "right", Parents: "base"},
		{Hash: "base", Parents: "root"},
		{Hash: "root"},
	}
	rows := layoutGitGraph(commits)
	if len(rows) != len(commits) {
		t.Fatalf("rows = %d, want %d", len(rows), len(commits))
	}
	if rows[0].lane != 0 || !slices.Equal(rows[0].edges, []int{0, 1}) || rows[0].ownExisted || len(rows[0].through) != 0 {
		t.Fatalf("merge row = %+v, want lane 0 opening lanes 0 and 1", rows[0])
	}
	if rows[1].lane != 0 || !rows[1].ownExisted || !slices.Equal(rows[1].through, []int{1}) {
		t.Fatalf("left row = %+v, want lane 0 with lane 1 passing through", rows[1])
	}
	if rows[2].lane != 1 || !rows[2].ownExisted || !slices.Equal(rows[2].through, []int{0}) {
		t.Fatalf("right row = %+v, want lane 1 with lane 0 passing through", rows[2])
	}
	if rows[3].lane != 0 || !slices.Equal(rows[3].incoming, []int{1}) || !slices.Equal(rows[3].edges, []int{0}) {
		t.Fatalf("base row = %+v, want lane 0 receiving lane 1 and continuing to root", rows[3])
	}
	if got := gitNodeKindOf(commits[0], rows[0]); got != gitNodeMerge {
		t.Fatalf("merge kind = %v, want merge", got)
	}
	if got := gitNodeKindOf(commits[1], rows[1]); got != gitNodePlain {
		t.Fatalf("left kind = %v, want plain", got)
	}
	if got := gitNodeKindOf(commits[3], rows[3]); got != gitNodeJunction {
		t.Fatalf("base kind = %v, want junction", got)
	}
	if got := gitNodeKindOf(commits[4], rows[4]); got != gitNodeRoot {
		t.Fatalf("root kind = %v, want root", got)
	}
	if got := gitGraphWidth(rows); got != gitGraphMinWidth {
		t.Fatalf("2-lane graph width = %v, want %v", got, gitGraphMinWidth)
	}
	if got := gitGraphWidth([]gitGraphRow{{lanes: 5}}); got != 5*gitLaneWidth {
		t.Fatalf("5-lane graph width = %v, want %v", got, 5*gitLaneWidth)
	}
	// A parent outside the loaded page must not keep a lane alive.
	cut := layoutGitGraph([]model.Commit{{Hash: "tip", Parents: "missing"}})
	if len(cut) != 1 || len(cut[0].edges) != 0 || len(cut[0].through) != 0 {
		t.Fatalf("cut log row = %+v, want no dangling edge", cut[0])
	}
}

func TestFindGitTreeCommitPrefersRefsAndNeverFilters(t *testing.T) {
	commits := []model.Commit{
		{Hash: "aaaa111111111111111111111111111111111111", Short: "aaaa111", Subject: "Merge feature", Author: "Ada", Refs: "HEAD -> main, origin/main"},
		{Hash: "bbbb222222222222222222222222222222222222", Short: "bbbb222", Subject: "fix search", Author: "Lin", Refs: "tag: v0.14.2, hotfix/search"},
		{Hash: "cccc333333333333333333333333333333333333", Short: "cccc333", Subject: "refactor graph", Author: "Ada", Refs: "release/0.15"},
	}
	local := map[string]bool{"main": true, "hotfix/search": true, "release/0.15": true}
	cases := []struct {
		query string
		want  string
	}{
		{"v0.14.2", "bbbb222222222222222222222222222222222222"},
		{"main", "aaaa111111111111111111111111111111111111"},
		{"hotfix", "bbbb222222222222222222222222222222222222"},
		{"bbbb222", "bbbb222222222222222222222222222222222222"},
		{"graph", "cccc333333333333333333333333333333333333"},
		{"lin", "bbbb222222222222222222222222222222222222"},
	}
	for _, tc := range cases {
		got, ok := findGitTreeCommit(commits, tc.query, local)
		if !ok || got.Hash != tc.want {
			t.Errorf("find %q = %q / %v, want %s", tc.query, got.Hash, ok, tc.want)
		}
	}
	if got, ok := findGitTreeCommit(commits, "zzz", local); ok || got.Hash != "" {
		t.Fatalf("unmatched query found %q", got.Hash)
	}
	if got, ok := findGitTreeCommit(commits, "  ", local); ok || got.Hash != "" {
		t.Fatalf("blank query found %q", got.Hash)
	}
}

func TestGitTreeCommitTooltipCarriesOmittedDetails(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	commit := model.Commit{
		Hash: "merge1234567890", Short: "merge12", Subject: "Merge topic",
		Author: "Ada", Email: "ada@example.test", Time: now.Add(-2 * time.Hour).Unix(),
		Parents: "left1234567890 right1234567890", Refs: "HEAD -> main, tag: v1.0",
	}
	byHash := map[string]model.Commit{
		"left1234567890":  {Hash: "left1234567890", Short: "left123"},
		"right1234567890": {Hash: "right1234567890", Short: "right12"},
	}
	rows := layoutGitGraph([]model.Commit{
		commit,
		{Hash: "left1234567890", Parents: "right1234567890"},
		{Hash: "right1234567890"},
	})
	refs := parseGitTreeRefs(commit.Refs, map[string]bool{"main": true})
	tip := gitTreeCommitTooltip(commit, rows[0], refs, byHash, now)
	for _, want := range []string{
		"Merge topic", "merge1234567890", "作者: Ada <ada@example.test>",
		"节点: 合并提交", "父提交: left123、right12", "引用:", "HEAD → main", "v1.0",
	} {
		if !strings.Contains(tip, want) {
			t.Errorf("tooltip missing %q:\n%s", want, tip)
		}
	}
	root := model.Commit{Hash: "root", Short: "root123", Subject: "init", Author: "Ada"}
	rootRows := layoutGitGraph([]model.Commit{root})
	rootTip := gitTreeCommitTooltip(root, rootRows[0], nil, nil, now)
	if !strings.Contains(rootTip, "节点: 根提交") || !strings.Contains(rootTip, "父提交: 无（根提交）") {
		t.Fatalf("root tooltip = %q", rootTip)
	}
}

func TestChatGitTreeTabLocatesWithoutFilteringOrExpanding(t *testing.T) {
	a, tt, _ := composerChatFixture(t)
	now := time.Now().Unix()
	commits := []git.Commit{
		{Hash: "1111111111111111111111111111111111111111", Short: "1111111", Subject: "Merge branch 'feature'", Author: "Ada", Email: "ada@example.test", Time: now - 60, Parents: "2222222222222222222222222222222222222222 3333333333333333333333333333333333333333", Refs: "HEAD -> main, origin/main"},
		{Hash: "2222222222222222222222222222222222222222", Short: "2222222", Subject: "fix search", Author: "Lin", Email: "lin@example.test", Time: now - 120, Parents: "4444444444444444444444444444444444444444", Refs: "hotfix/search-narrow"},
		{Hash: "3333333333333333333333333333333333333333", Short: "3333333", Subject: "release prep", Author: "Ada", Email: "ada@example.test", Time: now - 180, Parents: "4444444444444444444444444444444444444444", Refs: "tag: v0.14.2"},
		{Hash: "4444444444444444444444444444444444444444", Short: "4444444", Subject: "base topology", Author: "Ada", Email: "ada@example.test", Time: now - 240, Parents: "5555555555555555555555555555555555555555"},
		{Hash: "5555555555555555555555555555555555555555", Short: "5555555", Subject: "initial commit", Author: "Ada", Email: "ada@example.test", Time: now - 300},
	}
	a.git.req = gitRequest{seq: 1, runID: "project:p1", cwd: "/code/jijm"}
	a.git.open = true
	a.inspector.tab = inspectorGit
	a.git.historyTab = true
	a.git.selectedCommit = commits[1]
	a.git.data = gitData{
		Status:   git.Status{Branch: "main"},
		Branches: []git.Branch{{Name: "main", Current: true}, {Name: "hotfix/search-narrow"}, {Name: "release/0.15"}},
		Log:      git.Log{Commits: commits},
	}
	a.publishUI()
	tt.Frame()

	if err := tt.Click("git tab tree"); err != nil {
		t.Fatalf("click tree tab: %v", err)
	}
	tt.Frame()
	if !a.git.chatTree {
		t.Fatal("tree tab did not open")
	}
	if _, ok := tt.Find("chat git tree"); !ok {
		t.Fatalf("tree pane missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat git history"); ok {
		t.Fatal("tree tab still rendered history")
	}
	if _, ok := tt.Find("git tree search input"); !ok {
		t.Fatal("tree search input missing")
	}
	if a.git.selectedCommit.Hash != commits[1].Hash {
		t.Fatalf("tree changed history selection to %q", a.git.selectedCommit.Hash)
	}
	for _, commit := range commits {
		if _, ok := tt.Find("git tree commit " + commit.Hash); !ok {
			t.Fatalf("tree row missing for %q", commit.Subject)
		}
	}
	if _, ok := tt.Find("git tree ref hotfix/search-narrow"); !ok {
		t.Fatal("branch chip missing")
	}
	if _, ok := tt.Find("git tree ref v0.14.2"); !ok {
		t.Fatal("tag chip missing")
	}

	// Clicking a Tree row is read-only: it expands nothing and keeps
	// History's selection untouched.
	rect, _ := tt.Find("git tree commit " + commits[2].Hash)
	tt.ClickAt(ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2})
	tt.Frame()
	if a.git.selectedCommit.Hash != commits[1].Hash {
		t.Fatalf("clicking tree row changed history selection to %q", a.git.selectedCommit.Hash)
	}
	if _, ok := tt.Find("git commit files"); ok {
		t.Fatal("tree row click expanded commit files")
	}
	if _, ok := tt.Find("git commit diff"); ok {
		t.Fatal("tree row click expanded a commit diff")
	}

	// Typing a query never filters the topology, and does not remake the pane.
	if err := tt.Focus("git tree search input"); err != nil {
		t.Fatalf("focus tree search: %v", err)
	}
	tt.Frame()
	mark := len(tt.Remakes())
	tt.Type("zzz-nothing")
	tt.Frame()
	if remakes := tt.Remakes()[mark:]; len(remakes) != 0 {
		t.Fatalf("typing tree query remade %v", remakes)
	}
	for _, commit := range commits {
		if _, ok := tt.Find("git tree commit " + commit.Hash); !ok {
			t.Fatalf("query filtered out tree row %q", commit.Subject)
		}
	}

	// Enter locates a tag match and highlights that row.
	if err := tt.Focus("git tree search input"); err != nil {
		t.Fatalf("focus tree search before query: %v", err)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Focus("git tree search input")
	tt.Type("v0.14.2")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.git.treeLocate != commits[2].Hash {
		t.Fatalf("locate = %q, want tagged commit %q", a.git.treeLocate, commits[2].Hash)
	}

	// The clear button clears the query and the highlight.
	if err := tt.Click("clear git tree search"); err != nil {
		t.Fatalf("clear tree search: %v", err)
	}
	tt.Frame()
	if a.git.treeSearch != "" || a.git.treeLocate != "" {
		t.Fatalf("cleared search = %q locate = %q", a.git.treeSearch, a.git.treeLocate)
	}

	// Leaving Tree clears search and returns to the untouched History.
	if err := tt.Focus("git tree search input"); err != nil {
		t.Fatalf("focus tree search before leaving: %v", err)
	}
	tt.Type("hotfix")
	tt.Frame()
	if err := tt.Click("git tab history"); err != nil {
		t.Fatalf("click history tab: %v", err)
	}
	tt.Frame()
	if a.git.chatTree || a.git.treeSearch != "" || a.git.treeLocate != "" {
		t.Fatalf("leaving tree kept state: tree=%v search=%q locate=%q", a.git.chatTree, a.git.treeSearch, a.git.treeLocate)
	}
	if _, ok := tt.Find("git tree search input"); ok {
		t.Fatal("tree search input stayed on History")
	}
	if _, ok := tt.Find("chat git history"); !ok {
		t.Fatal("History pane did not return")
	}
	if _, ok := tt.Find("chat git tree"); ok {
		t.Fatal("Tree pane stayed on History")
	}
	if a.git.selectedCommit.Hash != commits[1].Hash {
		t.Fatalf("History selection changed to %q", a.git.selectedCommit.Hash)
	}
}

func TestChatGitTreeEmptyHistory(t *testing.T) {
	a, tt, _ := composerChatFixture(t)
	a.git.req = gitRequest{seq: 1, runID: "project:p1", cwd: "/code/jijm"}
	a.git.open = true
	a.inspector.tab = inspectorGit
	a.git.data = gitData{Status: git.Status{Branch: "main"}}
	a.publishUI()
	tt.Frame()
	if err := tt.Click("git tab tree"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("没有历史") {
		t.Fatalf("empty tree did not show the empty state: %q", tt.Texts())
	}
}
