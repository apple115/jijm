package main

import (
	"context"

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
