package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type asset struct {
	Name, URL, SHA256 string
	Size              int64
}
type resumeState struct {
	Schema  int    `json:"schema_version"`
	Asset   asset  `json:"asset"`
	ETag    string `json:"etag"`
	Threads int    `json:"threads"`
}
type progressFn func(int64, int64)

func retryDelay(attempt int) time.Duration {
	return time.Duration(min(1<<attempt, 60)) * time.Second
}

type downloadStageFn func(string, int64, int64)

const defaultRetryCount = 3

var errRangeUnsupported = errors.New("server ignored Range")

func verifyFile(path string, a asset) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, f)
	if e != nil {
		return e
	}
	if n != a.Size {
		return fmt.Errorf("size mismatch: %d != %d", n, a.Size)
	}
	if a.SHA256 != "" && !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), a.SHA256) {
		return errors.New("SHA-256 mismatch")
	}
	return nil
}
func atomicJSON(path string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	tmp, e := os.CreateTemp(filepath.Dir(path), ".state-*.tmp")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	_, e = tmp.Write(b)
	if e == nil {
		e = tmp.Sync()
	}
	closeErr := tmp.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}
func readResume(path string) (resumeState, error) {
	var v resumeState
	b, e := readBounded(path)
	if errors.Is(e, os.ErrNotExist) {
		return v, nil
	}
	if e != nil {
		return v, e
	}
	e = json.Unmarshal(b, &v)
	if e != nil {
		return v, fmt.Errorf("%w: %w", errCorruptResume, e)
	}
	if v.Schema != 1 {
		return v, errors.New("unsupported resume state")
	}
	return v, nil
}
func identity(a, b asset) bool {
	return a.URL == b.URL && a.Size == b.Size && strings.EqualFold(a.SHA256, b.SHA256) && a.Name == b.Name
}
func rangeHeaders(r *http.Response, start, end, total int64) error {
	if r.StatusCode != 206 {
		return fmt.Errorf("expected 206, got %d", r.StatusCode)
	}
	want := fmt.Sprintf("bytes %d-%d/%d", start, end, total)
	if r.Header.Get("Content-Range") != want {
		return fmt.Errorf("invalid Content-Range: %q", r.Header.Get("Content-Range"))
	}
	if r.ContentLength >= 0 && r.ContentLength != end-start+1 {
		return errors.New("invalid Content-Length")
	}
	return nil
}
func request(ctx context.Context, client *http.Client, a asset, start, end int64, tag string) (*http.Response, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", a.URL, nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Accept-Encoding", "identity")
	if start >= 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		if tag != "" {
			req.Header.Set("If-Range", tag)
		}
	}
	return client.Do(req)
}
func download(ctx context.Context, client *http.Client, a asset, root string, threads int, progress progressFn) (string, error) {
	return downloadWithPolicy(ctx, client, a, root, threads, defaultRetryCount, progress, nil)
}
func downloadWithPolicy(ctx context.Context, client *http.Client, a asset, root string, threads, retries int, progress progressFn, stage downloadStageFn) (string, error) {
	return downloadWithSettings(ctx, client, a, root, root, threads, retries, true, true, true, false, progress, stage)
}
func downloadWithSettings(ctx context.Context, client *http.Client, a asset, root, destination string, threads, retries int, requireSHA, verifyETag, clearTemp, lockHeld bool, progress progressFn, stage downloadStageFn) (string, error) {
	return downloadWithSettingsDetailed(ctx, client, a, root, destination, threads, retries, requireSHA, verifyETag, clearTemp, lockHeld, progress, stage, nil, nil)
}
func downloadWithSettingsDetailed(ctx context.Context, client *http.Client, a asset, root, destination string, threads, retries int, requireSHA, verifyETag, clearTemp, lockHeld bool, progress progressFn, stage downloadStageFn, used func(int, string), reset func(string)) (string, error) {
	if retries < 0 || retries > 10 {
		return "", errors.New("retry count must be from 0 to 10")
	}
	if threads < 1 || threads > 64 {
		return "", errors.New("threads must be between 1 and 64")
	}
	if a.Size <= 0 || a.Size > 1<<40 {
		return "", errors.New("invalid asset size")
	}
	if used != nil {
		used(threads, "")
	}
	if a.Size < int64(threads)*256*1024 {
		adjusted := int(a.Size / (256 * 1024))
		if adjusted < 1 {
			adjusted = 1
		}
		if adjusted < threads {
			threads = adjusted
			if used != nil {
				used(threads, "resource too small for requested connections")
			}
		}
	}
	if e := validateExpectedHash(a.SHA256, requireSHA); e != nil {
		return "", e
	}
	if e := validResourceName(a.Name, corePolicy{}); e != nil {
		return "", e
	}
	if e := safeDir(filepath.Join(root, "temp")); e != nil {
		return "", e
	}
	if info, e := os.Lstat(root); e != nil {
		return "", e
	} else if info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("download cache is a link")
	}
	if info, e := os.Lstat(filepath.Join(root, "temp")); e != nil {
		return "", e
	} else if info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("download temp is a link")
	}
	if e := safeDir(destination); e != nil {
		return "", e
	}
	if info, e := os.Lstat(destination); e != nil {
		return "", e
	} else if info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("destination is a link")
	}
	resolvedDestination, e := filepath.EvalSymlinks(destination)
	if e != nil {
		return "", e
	}
	absDestination, e := filepath.Abs(destination)
	if e != nil {
		return "", e
	}
	if !strings.EqualFold(resolvedDestination, absDestination) {
		return "", errors.New("destination traverses a link")
	}
	final := filepath.Join(destination, a.Name)
	key := sha256.Sum256([]byte(a.URL + "\x00" + strconv.FormatInt(a.Size, 10) + "\x00" + a.SHA256))
	dir := filepath.Join(root, "temp", "task_"+hex.EncodeToString(key[:8]))
	var result string
	work := func() error {
		if _, e := os.Lstat(final); e == nil {
			return errors.New("output file already exists")
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		if e := safeDir(dir); e != nil {
			return e
		}
		if info, e := os.Lstat(dir); e != nil {
			return e
		} else if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("resume directory is a link")
		}
		if e := space(dir, 2*a.Size); e != nil {
			return e
		}
		if e := space(destination, a.Size); e != nil {
			return e
		}
		var inner error
		result, inner = downloadLockedDetailed(ctx, client, a, root, dir, final, threads, retries, verifyETag, clearTemp, progress, stage, used, reset)
		return inner
	}
	if lockHeld {
		err := work()
		return result, err
	}
	err := withTryFileLock(filepath.Join(root, ".download.lock"), work)
	return result, err
}
func downloadLockedDetailed(ctx context.Context, client *http.Client, a asset, root, dir, final string, threads, retries int, verifyETag, clearTemp bool, progress progressFn, stage downloadStageFn, used func(int, string), reset func(string)) (string, error) {
	statePath := filepath.Join(dir, "resume.json")
	tr := tracing(ctx)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !singleLink(filepath.Join(dir, entry.Name())) {
			return "", errors.New("unsafe cache entry")
		}
	}
	old, e := readResume(statePath)
	if e != nil {
		return "", e
	}
	probe, e := retryRequest(ctx, client, a, 0, 0, retries)
	if e != nil {
		return "", e
	}
	if probe.StatusCode >= 400 && probe.StatusCode != 416 {
		probe.Body.Close()
		return "", responseError(probe)
	}
	rangeOK := probe.StatusCode == 206 && rangeHeaders(probe, 0, 0, a.Size) == nil
	tag := probe.Header.Get("ETag")
	if strings.HasPrefix(tag, "W/") {
		tag = ""
	}
	io.Copy(io.Discard, io.LimitReader(probe.Body, 2))
	probe.Body.Close()
	if threads > 1 && tag == "" && a.SHA256 == "" {
		rangeOK = false
	}
	if threads > 1 && !rangeOK {
		threads = 1
		if used != nil {
			used(1, "server does not support Range")
		}
	}
	if threads == 1 && !rangeOK {
		tag = ""
	}
	reuse := verifyETag && old.Schema == 1 && identity(old.Asset, a) && old.Threads == threads && old.ETag != "" && old.ETag == tag

	if reuse {
		tr.emit("INFO", "resume_restored", "", map[string]any{"actual_connections": threads})
	}
	if !reuse {
		if old.Schema == 1 && old.Threads != threads && reset != nil {
			reset("connection count changed; old part boundaries discarded")
		}
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return "", readErr
		}
		for _, entry := range entries {
			if partNamePattern.MatchString(entry.Name()) {
				if entry.IsDir() {
					return "", errors.New("unsafe part directory")
				}
				if removeErr := os.Remove(filepath.Join(dir, entry.Name())); removeErr != nil {
					return "", removeErr
				}
			}
		}
	}
	state := resumeState{Schema: 1, Asset: a, ETag: tag, Threads: threads}
	if e = atomicJSON(statePath, state); e != nil {
		return "", e
	}
	var total int64
	var mu sync.Mutex
	parentCtx := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, threads)
	for i := 0; i < threads; i++ {
		start := a.Size * int64(i) / int64(threads)
		end := a.Size*int64(i+1)/int64(threads) - 1
		part := filepath.Join(dir, fmt.Sprintf("part_%02d", i))
		wg.Add(1)
		go func() {
			defer wg.Done()
			size := int64(0)
			if reuse {
				if st, err := os.Stat(part); err == nil {
					size = st.Size()
				}
			}
			if size > end-start+1 {
				errs <- errors.New("part exceeds range")
				cancel()
				return
			}
			mu.Lock()
			total += size
			if progress != nil {
				progress(total, a.Size)
			}
			mu.Unlock()
			if size == end-start+1 {
				return
			}
			var lastErr error
			attempts := 0
			for attempt := 0; attempt <= retries; attempt++ {
				if ctx.Err() != nil {
					errs <- ctx.Err()
					return
				}
				attempts++
				if tr.notify != nil {
					tr.notify("download_attempt", map[string]any{"attempt": attempt + 1})
				}
				offset := start + size
				useRange := threads > 1 || size > 0
				r, e := request(ctx, client, a, func() int64 {
					if useRange {
						return offset
					}
					return -1
				}(), end, tag)
				if e == nil {
					if useRange && r.StatusCode == 200 && threads > 1 {
						r.Body.Close()
						errs <- errRangeUnsupported
						cancel()
						return
					}
					if useRange && r.StatusCode == 200 && threads == 1 {
						if truncErr := os.Truncate(part, 0); truncErr != nil {
							r.Body.Close()
							errs <- truncErr
							cancel()
							return
						}
						mu.Lock()
						total -= size
						mu.Unlock()
						size = 0
						useRange = false
					}
					if r.StatusCode >= 400 {
						e = responseError(r)
					} else if useRange {
						e = rangeHeaders(r, offset, end, a.Size)
					} else if r.StatusCode != 200 {
						e = fmt.Errorf("HTTP %d", r.StatusCode)
					}
					if e == nil && tag != "" && r.Header.Get("ETag") != "" && r.Header.Get("ETag") != tag {
						e = errors.New("ETag changed")
					}
					if e == nil {
						f, fe := os.OpenFile(part, os.O_CREATE|os.O_WRONLY, 0600)
						if fe == nil {
							_, fe = f.Seek(size, io.SeekStart)
						}
						if fe == nil {
							buf := make([]byte, 64*1024)
							for {
								if ctx.Err() != nil {
									fe = ctx.Err()
									break
								}
								n, re := r.Body.Read(buf)
								if n > 0 {
									if size+int64(n) > end-start+1 {
										fe = errors.New("part overflow")
										break
									}
									wn, we := f.Write(buf[:n])
									size += int64(wn)
									mu.Lock()
									total += int64(wn)
									if progress != nil {
										progress(total, a.Size)
									}
									mu.Unlock()
									if we != nil {
										fe = we
										break
									}
									if wn != n {
										fe = io.ErrShortWrite
										break
									}
								}
								if re == io.EOF {
									break
								}
								if re != nil {
									fe = re
									break
								}
							}
						}
						if f != nil {
							if se := f.Sync(); fe == nil {
								fe = se
							}
							if ce := f.Close(); fe == nil {
								fe = ce
							}
						}
						e = fe
					}
					r.Body.Close()
				}
				if e == nil && size == end-start+1 {
					return
				}
				if e == nil {
					e = io.ErrUnexpectedEOF
				}
				lastErr = e
				if ctx.Err() != nil {
					errs <- ctx.Err()
					return
				}
				if !retryable(e) {
					break
				}
				if attempt < retries {
					delay := retryDelay(attempt)
					var he *httpFailure
					if errors.As(e, &he) {
						delay = max(delay, he.delay)
					}
					fields := diagnostic(e)
					fields["attempt"] = attempt + 2
					tr.emit("WARN", "network_retry", fields["code"].(string), fields)
					if tr.notify != nil {
						tr.notify("retry", fields)
					}
					if tag == "" && size > 0 {
						if te := os.Truncate(part, 0); te != nil {
							errs <- te
							cancel()
							return
						}
						mu.Lock()
						total -= size
						mu.Unlock()
						size = 0
					}
					if stage != nil {
						mu.Lock()
						done := total
						mu.Unlock()
						stage("download_retrying", done, a.Size)
					}
					select {
					case <-time.After(delay):
					case <-ctx.Done():
						errs <- ctx.Err()
						return
					}
				}
			}
			errs <- fmt.Errorf("download failed after %d attempts: %w", attempts, lastErr)
			cancel()
		}()
	}
	wg.Wait()
	if parentCtx.Err() != nil && total > 0 && total < a.Size && verifyETag && tag != "" {
		if ok, _ := validTaskCache(dir); ok {
			tr.emit("INFO", "download_paused", "Cancelled", map[string]any{"stage": "checkpoint", "downloaded_bytes": total, "total_bytes": a.Size, "actual_connections": threads})
		}
	}
	close(errs)
	var firstErr error
	for err := range errs {
		if errors.Is(err, errRangeUnsupported) {
			firstErr = errRangeUnsupported
		} else if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if errors.Is(firstErr, errRangeUnsupported) {
		if used != nil {
			used(1, "server ignored Range")
		}
		return downloadLockedDetailed(parentCtx, client, a, root, dir, final, 1, retries, verifyETag, clearTemp, progress, stage, used, reset)
	}
	if firstErr != nil {
		return "", firstErr
	}
	if stage != nil {
		stage("download_merging", a.Size, a.Size)
	}
	merged := filepath.Join(dir, "merged.tmp")
	out, e := os.OpenFile(merged, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if e != nil {
		return "", e
	}
	for i := 0; i < threads; i++ {
		f, fe := os.Open(filepath.Join(dir, fmt.Sprintf("part_%02d", i)))
		if fe != nil {
			out.Close()
			return "", fe
		}
		_, fe = io.Copy(out, f)
		f.Close()
		if fe != nil {
			out.Close()
			return "", fe
		}
	}
	if e = out.Sync(); e != nil {
		out.Close()
		return "", e
	}
	out.Close()
	if stage != nil {
		stage("download_verifying", a.Size, a.Size)
	}
	if e = verifyFile(merged, a); e != nil {
		_ = os.Remove(statePath)
		return "", e
	}
	if e = ctx.Err(); e != nil {
		return "", e
	}
	tr.emit("INFO", "sha256_checked", "", nil)
	if e = publishVerified(merged, final, a); e != nil {
		return "", e
	}
	if clearTemp {
		for i := 0; i < threads; i++ {
			_ = os.Remove(filepath.Join(dir, fmt.Sprintf("part_%02d", i)))
		}
		_ = os.Remove(merged)
		_ = os.Remove(statePath)
		_ = os.Remove(dir)
	}
	return final, nil
}

func retryRequest(ctx context.Context, c *http.Client, a asset, start, end int64, retries int) (*http.Response, error) {
	tr := tracing(ctx)
	for i := 0; ; i++ {
		r, e := request(ctx, c, a, start, end, "")
		delay := retryDelay(i)
		if e == nil {
			h := responseError(r)
			if !h.retry || i >= retries {
				return r, nil
			}
			r.Body.Close()
			delay = max(delay, h.delay)
			e = h
		}
		if i >= retries || !retryable(e) {
			return nil, e
		}
		fields := diagnostic(e)
		fields["attempt"] = i + 2
		tr.emit("WARN", "network_retry", fields["code"].(string), fields)
		if tr.notify != nil {
			tr.notify("retry", fields)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}
