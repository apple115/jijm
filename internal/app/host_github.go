package app

import (
	"jijm/internal/host"
)

type githubSource struct {
	host   host.GitHub
	ref    host.ProjectRef
	repo   string
	key    string
	name   string
	remote bool
}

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

func (a *App) localGitHubHost() *host.LocalHost {
	return host.NewLocalHost("local", nil, nil, host.Caps{}).WithGitHub(a.panelGitHubDeps())
}
