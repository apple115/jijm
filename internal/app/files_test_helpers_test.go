package app

import "context"

func fetchFiles(ctx context.Context, client filesRPC, req filesRequest) filesData {
	return fetchFilesFrom(ctx, localFilesSource(client, req.target), req)
}
