package app

import (
	githubpkg "jijm/internal/github"
	"jijm/internal/host"
	"time"
)

// The host's GitHub read (spec: remote GitHub inspector). The read itself
// lives in internal/host's GitHub domain, shared with the desktop panel: this
// file is the one adapter that gives it this process's executables.

// hostFindGH and hostFindGit resolve the host's executables. They are
// variables so a test can describe a host without gh. Production resolves
// through PATH and the fixed directories github.FindGH knows, never through
// the client's configured gh path.
var (
	hostFindGH  = githubpkg.FindGH
	hostFindGit = githubpkg.FindGit
)

// hostGitHubDeps is the machine the server's GitHub reads run on: the
// project's own machine through machine.exec, with this host's executables
// resolved only for its own projects.
func (a *App) hostGitHubDeps() host.GitHubDeps {
	deps := host.HCGitHubDeps(a.hostExec, hostFindGH, hostFindGit, githubCommandTimeout)
	deps.NewClient = newPanelGitHubClient
	return deps
}

// newPanelGitHubClient builds the concrete gh/git client for host.GitHubClient.
func newPanelGitHubClient(gitPath string, runner host.GitHubRunner, timeout time.Duration) host.GitHubClient {
	if runner == nil {
		runner = githubpkg.ExecRunner{}
	}
	return &githubpkg.Client{GitPath: gitPath, Runner: runner, Timeout: timeout}
}

// panelGitHubDeps is the desktop panel's read: this process runs gh and git
// directly, exactly as the tab always did, and remembers the gh path the
// person configured.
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
