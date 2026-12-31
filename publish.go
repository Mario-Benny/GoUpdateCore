package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

type publishedFile struct {
	path     string
	size     int64
	digest   string
	warnings []string
}

// publishVerified checks the complete staged file before the platform commits
// it. The source and final name must be in the fixed download tree.
func publishVerified(ctx context.Context, source, downloadDir string, a asset) (publishedFile, error) {
	var result publishedFile
	final, err := downloadTarget(downloadDir, a.Name)
	if err != nil {
		return result, err
	}
	if err := checkExistingDir(filepath.Dir(source)); err != nil {
		return result, err
	}
	temp := filepath.Join(downloadDir, "temp")
	rel, err := filepath.Rel(temp, source)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return result, tagErr(errFile, "staged file must be in download/temp")
	}
	info, err := os.Lstat(source)
	if err != nil {
		return result, err
	}
	if !info.Mode().IsRegular() || redirected(info) || !singleLink(source) {
		return result, tagErr(errFile, "unsafe staged file")
	}
	hash, err := verifyDigest(ctx, source, a)
	if err != nil {
		return result, err
	}
	if a.SHA256 != "" {
		tracing(ctx).emit("VERIFICATION_PASSED", "sha256=passed")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := publishMove(source, final); err != nil {
		return result, err
	}
	return publishedFile{path: final, size: a.Size, digest: hash}, nil
}

func downloadTarget(downloadDir, name string) (string, error) {
	if err := validResourceName(name); err != nil {
		return "", err
	}
	if err := checkExistingDir(downloadDir); err != nil {
		return "", tagErr(errFile, "publish directory unavailable: %v", err)
	}
	final := filepath.Join(downloadDir, name)
	if _, err := os.Lstat(final); err == nil {
		return "", errTargetExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return final, nil
}

func cleanupPublished(ctx context.Context, result *publishedFile, paths ...string) {
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			if len(result.warnings) == 0 {
				result.warnings = append(result.warnings, "cache_cleanup_failed")
			}
			tracing(ctx).emit("CLEANUP_FAILED", err.Error())
		}
	}
}
