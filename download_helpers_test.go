package main

import (
	"context"
	"net/http"
)

func download(ctx context.Context, client *http.Client, a asset, root string, threads int, progress progressFn) (string, error) {
	return downloadWithPolicy(ctx, client, a, root, threads, defaultRetryCount, progress, nil)
}
func downloadWithPolicy(ctx context.Context, client *http.Client, a asset, root string, threads, retries int, progress progressFn, stage downloadStageFn) (string, error) {
	result, err := downloadWithSettingsDetailed(ctx, client, a, root, threads, retries, true, true, true, false, progress, stage, nil, nil)
	return result.path, err
}
func verifyFile(path string, a asset) error {
	_, err := verifyDigest(context.Background(), path, a)
	return err
}
