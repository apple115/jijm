package app

import (
	"context"
	"errors"
	"time"

	"jijm/internal/hc"
	"jijm/internal/host"
)

type hcFilesRunner struct {
	exec    execCaller
	timeout time.Duration
}

func (r hcFilesRunner) Exec(ctx context.Context, on, cwd string, argv []string, input []byte, timeout time.Duration) (host.FilesCommand, error) {
	if r.exec == nil {
		return host.FilesCommand{}, errors.New("hc 未连接")
	}
	if timeout <= 0 {
		timeout = r.timeout
	}
	res, err := r.exec.Exec(ctx, hc.ExecSpec{On: on, Cwd: cwd, Argv: argv, Input: input, Timeout: timeout})
	if err != nil {
		return host.FilesCommand{}, err
	}
	command := host.FilesCommand{
		Stdout:    res.Stdout,
		Stderr:    res.Stderr,
		TimedOut:  res.TimedOut,
		Truncated: res.Truncated,
	}
	if res.Code != nil {
		code := int(*res.Code)
		command.Code = &code
	}
	return command, nil
}

type filesSource struct {
	files host.Files
	ref   host.ProjectRef

	rpc filesRPC
}

func (a *App) filesSourceFor(target filesTarget) (filesSource, bool) {
	if isRemoteFilesTarget(target) {
		panel, ok := a.remoteFilesPanelTarget()
		if !ok || remoteFilesTarget(panel) != target {
			return filesSource{}, false
		}
		return filesSource{
			files: a.remoteHost(panel).Files(),
			ref:   host.ProjectRef{ProjectID: panel.projectID, Machine: panel.host},
		}, true
	}
	client := a.filesClient()
	if client == nil {
		return filesSource{}, false
	}
	return localFilesSource(client, target), true
}

func (a *App) agentChangeRemoteSource() (host.Files, host.ProjectRef, bool) {
	panel, ok := a.remoteFilesPanelTarget()
	if !ok || panel.link == nil || panel.link.State() != remoteChatOnline {
		return nil, host.ProjectRef{}, false
	}
	files := a.remoteHost(panel).Files()
	if files == nil {
		return nil, host.ProjectRef{}, false
	}
	return files, host.ProjectRef{ProjectID: panel.projectID, Machine: panel.host}, true
}

func localFilesSource(client filesRPC, target filesTarget) filesSource {
	local := host.NewLocalHost("local", nil, nil, host.Caps{}).
		WithFiles(hcFilesRunner{exec: client, timeout: filesTimeout})
	return filesSource{
		files: local.Files(),
		ref:   host.ProjectRef{Machine: target.On, Cwd: target.Root},
		rpc:   client,
	}
}
