package app

import (
	"context"
	"errors"
	"time"

	"jijm/internal/hc"
	"jijm/internal/host"
)

// hcFilesRunner adapts machine.exec to host.FilesRunner. The file helper reads
// its operation from stdin, so the adapter carries input as well as argv.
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

// filesSource is one Files panel read's host: a remote chat's machine or this
// one. The panel's paths are project-relative by the time they reach it, so a
// local read and a remote read ask the same question.
type filesSource struct {
	files host.Files
	ref   host.ProjectRef
	// rpc is this machine's machine.exec caller, for the local-only extras
	// (chat diffs and the suffix search). It is nil for a remote target, which
	// must never run a command here.
	rpc filesRPC
}

// filesSourceFor resolves one panel target to the host it reads through. A
// remote target is the chat's live host; a local target is this machine,
// where the panel's own machine.exec caller answers.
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

// agentChangeRemoteSource is the Agent changes journal's remote read:
// the panel target's host Files domain and the project ref its reads
// name, resolved here so UI files never construct host values directly.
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

// localFilesSource is the host-backed source for one local target: the panel's
// own machine.exec caller answers its reads, exactly as the desktop always
// did, and a target on another hc machine runs there.
func localFilesSource(client filesRPC, target filesTarget) filesSource {
	local := host.NewLocalHost("local", nil, nil, host.Caps{}).
		WithFiles(hcFilesRunner{exec: client, timeout: filesTimeout})
	return filesSource{
		files: local.Files(),
		ref:   host.ProjectRef{Machine: target.On, Cwd: target.Root},
		rpc:   client,
	}
}
