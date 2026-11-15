package app

import (
	"context"

	"jijm/internal/host"
)

// filesEditLimit is the most a Files document may hold when it is saved. The
// host package owns the bound, so the editor and the helper refuse the same
// content.
const filesEditLimit = host.FilesEditLimit

// The file helper's request, hits and reply are the host package's types: the
// panel's save, search and fallback go through the one implementation, so the
// safety rules cannot drift between a read and a write.
type (
	filesOperation = host.FilesOperation
	filesHit       = host.FilesHit
	filesReply     = host.FilesReply
)

// runFilesOperation runs one file helper operation on the target machine
// through this machine's machine.exec caller. It is the local panel's write
// and search path; the Files read itself goes through the host interface.
func runFilesOperation(ctx context.Context, client filesRPC, target filesTarget, op filesOperation) (filesReply, error) {
	return host.RunFilesOperation(ctx,
		hcFilesRunner{exec: client, timeout: filesTimeout},
		target.on, target.root, filesTimeout, op)
}
