package app

import (
	githubpkg "jijm/internal/github"
	"jijm/internal/host"
	"time"
)

var (
	hostFindGH  = githubpkg.FindGH
	hostFindGit = githubpkg.FindGit
)

func (a *App) hostGitHubDeps() host.GitHubDeps {
	deps := host.HCGitHubDeps(a.hostExec, hostFindGH, hostFindGit, githubCommandTimeout)
	deps.NewClient = newPanelGitHubClient
	return deps
}

func newPanelGitHubClient(gitPath string, runner host.GitHubRunner, timeout time.Duration) host.GitHubClient {
	if runner == nil {
		runner = githubpkg.ExecRunner{}
	}
	return &githubpkg.Client{GitPath: gitPath, Runner: runner, Timeout: timeout}
}

func (a *App) panelGitHubDeps() host.GitHubDeps {
	return host.GitHubDeps{
		NewClient: newPanelGitHubClient,
		FindGH: func(string) (string, error) {
			return hostFindGH(a.githubPath())
		},
		FindGit: hostFindGit,
		Timeout: githubCommandTimeout,
	}
}
