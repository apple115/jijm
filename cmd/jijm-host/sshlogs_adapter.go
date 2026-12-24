package main

import (
	"context"
	"path/filepath"

	"jijm/internal/model"
	"jijm/internal/sshlogs"
)

// sshLogsAdapter is the production hostcore.SSHLogsPort. It lives in the
// composition root so internal/hostcore stays free of the sshlogs package.
type sshLogsAdapter struct{}

func (sshLogsAdapter) StartBridge(ctx context.Context, filename, project, chat string, allowed func(context.Context) bool) (string, func(), error) {
	return sshlogs.StartBridge(ctx, filename, project, chat, allowed)
}

func (sshLogsAdapter) ListActive(filename, project string) (bool, error) {
	resources, err := sshlogs.List(filename, project)
	if err != nil {
		return false, err
	}
	for _, resource := range resources {
		if resource.Active() {
			return true, nil
		}
	}
	return false, nil
}

// remoteSSHLogsAdapter is the production remote.SSHLogsPort, delegating
// to the internal/sshlogs package functions.
type remoteSSHLogsAdapter struct{}

func (remoteSSHLogsAdapter) List(filename, project string) (map[string]model.SSHResource, error) {
	return sshlogs.List(filename, project)
}

func (remoteSSHLogsAdapter) Save(filename, project, id, password string, resource model.SSHResource) error {
	return sshlogs.Save(filename, project, id, password, resource)
}

func (remoteSSHLogsAdapter) Delete(filename, project, id string) error {
	return sshlogs.Delete(filename, project, id)
}

func (remoteSSHLogsAdapter) ProbeFingerprint(ctx context.Context, address, user string) (string, error) {
	return sshlogs.ProbeFingerprint(ctx, address, user)
}

func (remoteSSHLogsAdapter) TestDocker(ctx context.Context, filename, project, id string) ([]model.SSHContainer, error) {
	return sshlogs.TestDocker(ctx, filename, project, id)
}

func (remoteSSHLogsAdapter) TestSource(ctx context.Context, filename, project, id, source string) error {
	return sshlogs.TestSource(ctx, filename, project, id, source)
}

func (remoteSSHLogsAdapter) Recent(filename, project, target string) ([]model.SSHLogsAuditEntry, error) {
	return sshlogs.Recent(filepath.Join(filepath.Dir(filename), "ssh-logs.audit.jsonl"), project, target)
}
