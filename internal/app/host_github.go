package app

import (
	"jijm/internal/host"
)

// githubSource is one GitHub panel read's host. A local target inspects the
// selected checkout on this machine; a remote target reads the chat's host
// with the absolute repository path the host's own discovery returned.
type githubSource struct {
	host   host.GitHub
	ref    host.ProjectRef
	repo   string
	key    string
	name   string // the host a remote read names, empty for this machine
	remote bool
}

// githubSourceFor resolves the GitHub panel's read target. A local selection
// without a GitHub remote has nothing to read, as before; a host repository's
// remote is unknown until its snapshot arrives, so the remote path proceeds.
func (a *App) githubSourceFor() (githubSource, bool) {
	if a.remoteGitHubActive() {
		target, ok := a.remoteGitHubPanelTarget()
		if !ok {
			return githubSource{}, false
		}
		repo := a.remoteGitHubSnapshotRepo()
		return githubSource{
			host:   a.remoteHost(target).GitHub(),
			ref:    host.ProjectRef{ProjectID: target.projectID, Machine: target.host},
			repo:   repo,
			key:    remoteGitHubRequestKey(target, repo),
			name:   target.host,
			remote: true,
		}, true
	}
	selected := a.github.selected
	if selected.Path == "" || selected.Remote.String() == "" {
		return githubSource{}, false
	}
	return githubSource{
		host: a.localGitHubHost().GitHub(),
		ref:  host.ProjectRef{Cwd: selected.Path},
		key:  githubRequestKey(selected.Path, selected.Remote, selected.Branch),
	}, true
}

// localGitHubHost is this machine's host for the GitHub tab: gh and git run
// here directly, as the tab has always run them.
func (a *App) localGitHubHost() *host.LocalHost {
	return host.NewLocalHost("local", nil, nil, host.Caps{}).WithGitHub(a.panelGitHubDeps())
}
