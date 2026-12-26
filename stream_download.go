package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// streamUnknownSize is deliberately separate from the Range engine. An unknown
// length cannot be resumed safely; each attempt truncates its previous part.
func streamUnknownSize(ctx context.Context, client *http.Client, a asset, root, destination string, maxSize int64, clearTemp bool, progress progressFn, stage downloadStageFn) (string, int64, error) {
	if maxSize <= 0 {
		return "", 0, errors.New("invalid stream size limit")
	}
	if err := safeDir(destination); err != nil {
		return "", 0, err
	}
	if info, err := os.Lstat(destination); err != nil || info.Mode()&os.ModeSymlink != 0 {
		return "", 0, errors.New("unsafe stream destination")
	}
	resolved, err := filepath.EvalSymlinks(destination)
	if err != nil {
		return "", 0, err
	}
	absolute, err := filepath.Abs(destination)
	if err != nil || !strings.EqualFold(resolved, absolute) {
		return "", 0, errors.New("stream destination traverses a link")
	}
	final := filepath.Join(destination, a.Name)
	if _, err := os.Lstat(final); err == nil {
		return "", 0, errors.New("output file already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", 0, err
	}
	key := sha256.Sum256([]byte(a.URL + "\x00stream\x00" + a.SHA256))
	dir := filepath.Join(root, "temp", "task_"+hex.EncodeToString(key[:8]))
	if err := safeDir(dir); err != nil {
		return "", 0, err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", 0, errors.New("unsafe stream temp directory")
	}
	part := filepath.Join(dir, "part_00")
	if info, err := os.Lstat(part); err == nil && (!info.Mode().IsRegular() || !singleLink(part)) {
		return "", 0, errors.New("unsafe stream part")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", 0, err
	}
	file, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return "", 0, err
	}
	response, err := retryRequest(ctx, client, a, -1, 0, tracing(ctx).retries)
	if err != nil {
		file.Close()
		return "", 0, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		file.Close()
		return "", 0, responseError(response)
	}
	if response.ContentLength > maxSize {
		file.Close()
		return "", 0, errors.New("stream exceeds max_file_size_mb")
	}
	var written int64
	buffer := make([]byte, 64*1024)
	for {
		if err := ctx.Err(); err != nil {
			file.Close()
			return "", written, err
		}
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			if written%(1<<20) < 65536 {
				if err := space(dir, int64(n)); err != nil {
					file.Close()
					return "", written, err
				}
			}
			if written+int64(n) > maxSize {
				file.Close()
				return "", written, errors.New("stream exceeds max_file_size_mb")
			}
			count, writeErr := file.Write(buffer[:n])
			written += int64(count)
			if writeErr != nil || count != n {
				file.Close()
				if writeErr != nil {
					return "", written, writeErr
				}
				return "", written, io.ErrShortWrite
			}
			if progress != nil {
				progress(written, -1)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			file.Close()
			return "", written, readErr
		}
	}
	if written == 0 {
		file.Close()
		return "", 0, errors.New("empty stream")
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return "", written, err
	}
	if err := file.Close(); err != nil {
		return "", written, err
	}
	a.Size = written
	if stage != nil {
		stage("download_verifying", written, written)
	}
	if err := verifyFile(part, a); err != nil {
		return "", written, err
	}
	if err := ctx.Err(); err != nil {
		return "", written, err
	}
	if err := publishVerified(part, final, a); err != nil {
		return "", written, err
	}
	if clearTemp {
		_ = os.Remove(part)
		_ = os.Remove(dir)
	}
	return final, written, nil
}
