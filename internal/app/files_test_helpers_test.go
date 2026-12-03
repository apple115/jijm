package app

import "context"

// fetchFiles reads through a local files source, as the old panel tests do.
func fetchFiles(ctx context.Context, client filesRPC, req filesRequest) filesData {
	return fetchFilesFrom(ctx, localFilesSource(client, req.target), req)
}
