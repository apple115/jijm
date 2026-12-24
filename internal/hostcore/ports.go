package hostcore

import "context"

// SSHLogsPort is the SSH-logs bridge the chat runtime needs: start the
// per-chat MCP bridge and report whether a project has an active SSH
// log resource. The production adapter lives in cmd/jijm-host (the
// composition root); tests inject their own. A nil port disables SSH
// log resources.
type SSHLogsPort interface {
	StartBridge(ctx context.Context, filename, project, chat string, allowed func(context.Context) bool) (string, func(), error)
	ListActive(filename, project string) (bool, error)
}
