package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

// streamSpaceBatch is the amount of free space reserved by one periodic disk
// check while receiving an unknown-length stream.
var streamSpaceBatch = int64(4 << 20)

// streamUnknownSize is deliberately separate from the Range engine. An unknown
// length cannot be resumed safely; each attempt truncates its previous part.
func streamUnknownSize(ctx context.Context, client *http.Client, a asset, root string, maxSize int64, clearTemp bool, progress progressFn, stage downloadStageFn) (publishedFile, error) {
	if maxSize <= 0 {
		return publishedFile{}, inputErr("invalid stream size limit")
	}
	if _, err := downloadTarget(root, a.Name); err != nil {
		return publishedFile{}, err
	}
	key := sha256.Sum256([]byte(a.URL + "\x00stream\x00" + a.SHA256))
	dir := filepath.Join(root, "temp", "task_"+hex.EncodeToString(key[:8]))
	if err := safeDir(dir); err != nil {
		return publishedFile{}, err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || redirected(info) {
		return publishedFile{}, tagErr(errFile, "unsafe stream temp directory")
	}
	part := filepath.Join(dir, "part_00.part")
	file, err := openRegularNoFollow(part, true, true)
	if err != nil {
		return publishedFile{}, tagErr(errFile, "cannot create stream part: %v", err)
	}
	// Verify space before the transfer starts and then in bounded batches so
	// unknown-length streams do not query free space for every read chunk.
	batch := streamSpaceBatch
	if maxSize < batch {
		batch = maxSize
	}
	if batch < 1 {
		batch = 1
	}
	if err := checkSpace(dir, batch); err != nil {
		file.Close()
		return publishedFile{}, err
	}
	reserve := batch
	response, err := retryRequest(ctx, client, a, -1, 0, tracing(ctx).retries)
	if err != nil {
		file.Close()
		return publishedFile{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		file.Close()
		return publishedFile{}, responseError(response)
	}
	if response.ContentLength > maxSize {
		file.Close()
		return publishedFile{}, inputErr("stream exceeds max_file_size_mb")
	}
	var written int64
	buffer := make([]byte, 64*1024)
	for {
		if err := ctx.Err(); err != nil {
			file.Close()
			return publishedFile{}, err
		}
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			next := written + int64(n)
			if next > maxSize {
				file.Close()
				return publishedFile{}, inputErr("stream exceeds max_file_size_mb")
			}
			if reserve < int64(n) {
				want := batch
				if int64(n) > want {
					want = int64(n)
				}
				if err := checkSpace(dir, want); err != nil {
					file.Close()
					return publishedFile{}, err
				}
				reserve = want
			}
			reserve -= int64(n)
			// The stream itself is the staged file. A rename needs no copy.
			count, writeErr := file.Write(buffer[:n])
			written += int64(count)
			if writeErr != nil || count != n {
				file.Close()
				if writeErr != nil {
					if isNoSpaceError(writeErr) {
						return publishedFile{}, tagErr(errSpace, "stream write failed: %v", writeErr)
					}
					return publishedFile{}, tagErr(errFile, "stream write failed: %v", writeErr)
				}
				return publishedFile{}, tagErr(errFile, "stream short write: %v", io.ErrShortWrite)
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
			return publishedFile{}, fmt.Errorf("%w: stream read failed: %w", errNetwork, readErr)
		}
	}
	if written == 0 {
		file.Close()
		return publishedFile{}, inputErr("empty stream")
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return publishedFile{}, tagErr(errFile, "stream sync failed: %v", err)
	}
	if err := file.Close(); err != nil {
		return publishedFile{}, tagErr(errFile, "stream close failed: %v", err)
	}
	a.Size = written
	if stage != nil {
		stage("download_verifying", written, written)
	}
	result, err := publishVerified(ctx, part, root, a)
	if err != nil {
		return publishedFile{}, err
	}
	if clearTemp {
		cleanupPublished(ctx, &result, dir)
	}
	return result, nil
}
