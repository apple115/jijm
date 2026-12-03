package app

import (
	"time"

	"jijm/internal/git"
)

func gitWideFixture() *App {
	a := gitAppWithEntries(
		git.Entry{X: "M", Y: " ", Path: "src/server.go"},
		git.Entry{X: " ", Y: "M", Path: "src/routes.go"},
		git.Entry{X: "?", Y: "?", Path: "README.md"},
	)
	gitFixtureProject(a)
	base, _ := a.gitBaseTarget()
	a.git.req = base
	a.git.repositories = gitRepositories{base: base, paths: []string{base.cwd, base.cwd + "/services/api", base.cwd + "/packages/ui"}, selected: base.cwd}
	a.git.data.Worktrees = []git.Worktree{{Path: base.cwd, Branch: "main", Main: true}, {Path: base.cwd + "/wt/topic", Branch: "topic"}}
	a.git.data.Status.Branch = "main"
	// One fixed local noon a day back keeps every row on the same calendar
	// day, so a day caption never splits the graph depending on the hour
	// the test runs at.
	day := time.Now().AddDate(0, 0, -1)
	noon := time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, day.Location()).Unix()
	a.git.data.Log = git.Log{Commits: []git.Commit{
		{Hash: "merge123456", Short: "merge12", Author: "Ada", Email: "ada@example.test", Time: noon, Subject: "Merge topic", Parents: "left123 right123", Graph: "*   ", GraphAfter: "|\\  \n", Refs: "HEAD -> main"},
		{Hash: "right123", Short: "right12", Author: "Lin", Email: "lin@example.test", Time: noon - 60, Subject: "Add routes", Parents: "root123", Graph: "| * "},
		{Hash: "left123", Short: "left123", Author: "Ada", Email: "ada@example.test", Time: noon - 120, Subject: "Update server", Parents: "root123", Graph: "* | ", GraphAfter: "|/  \n"},
		{Hash: "root123", Short: "root123", Author: "Ada", Email: "ada@example.test", Time: noon - 180, Subject: "Initial commit", Graph: "*"},
	}}
	return a
}
