package app

import "jijm/internal/platform"

func fetchWebAssetFaviconBytes(target string) []byte {
	return platform.FetchFaviconBytes(target, webAssetFaviconTimeout, webAssetFaviconMaxBytes)
}
