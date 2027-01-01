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
	"regexp"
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

const (
	maxResponseHeaderBytes = 64 << 10
	maxETagBytes           = 256
	maxContentRangeBytes   = 128
)

var errRangeUnsupported = errors.New("server ignored Range")

type cancelReader struct {
	ctx context.Context
	io.Reader
}

func (r cancelReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func verifyDigest(ctx context.Context, path string, a asset) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", tagErr(errFile, "cannot open file for verification: %v", err)
	}
	defer file.Close()
	h := sha256.New()
	n, err := io.Copy(h, cancelReader{ctx, file})
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", tagErr(errFile, "verification read failed: %v", err)
	}
	if n != a.Size {
		return "", tagErr(errVerification, "size mismatch: %d != %d", n, a.Size)
	}
	digest := hex.EncodeToString(h.Sum(nil))
	if a.SHA256 != "" && !strings.EqualFold(digest, a.SHA256) {
		return "", tagErr(errVerification, "SHA-256 mismatch")
	}
	return digest, nil
}
func atomicJSON(path string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return tagErr(errInternal, "cannot encode JSON state: %v", e)
	}
	if len(b) > maxDataFileBytes {
		return tagErr(errFile, "internal state exceeds 1 MiB")
	}
	tmp, e := os.CreateTemp(filepath.Dir(path), ".state-*.tmp")
	if e != nil {
		return tagErr(errFile, "cannot create state temporary file: %v", e)
	}
	defer os.Remove(tmp.Name())
	_, e = tmp.Write(b)
	if e == nil {
		e = tmp.Sync()
	}
	closeErr := tmp.Close()
	if e != nil {
		return tagErr(errFile, "cannot write state file: %v", e)
	}
	if closeErr != nil {
		return tagErr(errFile, "cannot close state file: %v", closeErr)
	}
	if e := os.Rename(tmp.Name(), path); e != nil {
		return tagErr(errFile, "cannot replace state file: %v", e)
	}
	return nil
}
func readResume(path string) (resumeState, error) {
	var v resumeState
	b, e := readBounded(path)
	if errors.Is(e, os.ErrNotExist) {
		return v, nil
	}
	if errors.Is(e, errTooLarge) {
		return v, tagErr(errCorruptResume, "resume state exceeds 1 MiB")
	}
	if e != nil {
		return v, e
	}
	e = json.Unmarshal(b, &v)
	if e != nil {
		return v, fmt.Errorf("%w: %v", errCorruptResume, e)
	}
	if v.Schema != 1 {
		return v, tagErr(errCorruptResume, "unsupported resume state")
	}
	if v.ETag != "" && !validStrongETag(v.ETag) {
		return v, tagErr(errCorruptResume, "invalid resume state")
	}
	return v, nil
}

// validStrongETag admits one bounded, quoted, strong entity-tag. Weak,
// malformed, control-bearing and overlong values are never reused for resume
// or sent as If-Range.
func validStrongETag(tag string) bool {
	if len(tag) < 2 || len(tag) > maxETagBytes || tag[0] != '"' || tag[len(tag)-1] != '"' {
		return false
	}
	for i := 1; i < len(tag)-1; i++ {
		c := tag[i]
		if c < 0x21 || c == '"' || c > 0x7e {
			return false
		}
	}
	return true
}

func strongETag(raw string) string {
	if validStrongETag(raw) {
		return raw
	}
	return ""
}

var contentRangePattern = regexp.MustCompile(`^bytes (0|[1-9][0-9]{0,18})-(0|[1-9][0-9]{0,18})/(0|[1-9][0-9]{0,18})$`)

func parseContentRange(raw string) (start, end, total int64, ok bool) {
	if len(raw) == 0 || len(raw) > maxContentRangeBytes {
		return 0, 0, 0, false
	}
	m := contentRangePattern.FindStringSubmatch(raw)
	if len(m) != 4 {
		return 0, 0, 0, false
	}
	start, e1 := strconv.ParseInt(m[1], 10, 64)
	end, e2 := strconv.ParseInt(m[2], 10, 64)
	total, e3 := strconv.ParseInt(m[3], 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || start < 0 || end < start || total <= 0 || end >= total {
		return 0, 0, 0, false
	}
	return start, end, total, true
}
func identity(a, b asset) bool {
	return a.URL == b.URL && a.Size == b.Size && strings.EqualFold(a.SHA256, b.SHA256) && a.Name == b.Name
}
func rangeHeaders(r *http.Response, start, end, total int64) error {
	if r.StatusCode != 206 {
		return tagErr(errVerification, "expected 206, got %d", r.StatusCode)
	}
	hs, he, ht, ok := parseContentRange(r.Header.Get("Content-Range"))
	if !ok || hs != start || he != end || ht != total {
		return tagErr(errVerification, "invalid Content-Range")
	}
	if r.ContentLength >= 0 && r.ContentLength != end-start+1 {
		return tagErr(errVerification, "invalid Content-Length")
	}
	return nil
}
func request(ctx context.Context, client *http.Client, a asset, start, end int64, tag string) (*http.Response, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", a.URL, nil)
	if e != nil {
		return nil, inputErr("invalid resource URL: %v", e)
	}
	req.Header.Set("Accept-Encoding", "identity")
	if start >= 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		if validStrongETag(tag) {
			req.Header.Set("If-Range", tag)
		}
	}
	resp, e := client.Do(req)
	if e != nil {
		return nil, fmt.Errorf("%w: %w", errNetwork, e)
	}
	return resp, nil
}
func existingPartBytes(dir string, a asset, threads int) int64 {
	if threads < 1 || a.Size <= 0 {
		return 0
	}
	var total int64
	for i := 0; i < threads; i++ {
		start := a.Size * int64(i) / int64(threads)
		end := a.Size*int64(i+1)/int64(threads) - 1
		bound := end - start + 1
		info, err := os.Lstat(filepath.Join(dir, fmt.Sprintf("part_%02d.part", i)))
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.Size() < 0 || info.Size() > bound {
			continue
		}
		total += info.Size()
		if total > a.Size {
			return a.Size
		}
	}
	return total
}

// A Range task needs space for missing bytes plus one merged file.
// Reusable parts are counted only after the remote validator is checked.
func checkDownloadSpace(dir string, size, reusable int64) error {
	return space(dir, 2*size-reusable)
}

func downloadWithSettingsDetailed(ctx context.Context, client *http.Client, a asset, root string, threads, retries int, requireSHA, verifyETag, clearTemp, lockHeld bool, progress progressFn, stage downloadStageFn, used func(int, string), reset func(string)) (publishedFile, error) {
	if retries < 0 || retries > 10 {
		return publishedFile{}, inputErr("retry count must be from 0 to 10")
	}
	if threads < 1 || threads > 64 {
		return publishedFile{}, inputErr("threads must be between 1 and 64")
	}
	if a.Size <= 0 || a.Size > 1<<40 {
		return publishedFile{}, inputErr("invalid asset size")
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
		return publishedFile{}, e
	}
	if e := validResourceName(a.Name); e != nil {
		return publishedFile{}, e
	}
	if e := safeDir(filepath.Join(root, "temp")); e != nil {
		return publishedFile{}, e
	}
	if _, e := downloadTarget(root, a.Name); e != nil {
		return publishedFile{}, e
	}
	key := sha256.Sum256([]byte(a.URL + "\x00" + strconv.FormatInt(a.Size, 10) + "\x00" + a.SHA256))
	dir := filepath.Join(root, "temp", "task_"+hex.EncodeToString(key[:8]))
	var result publishedFile
	work := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e := safeDir(dir); e != nil {
			return e
		}
		var inner error
		result, inner = downloadLockedDetailed(ctx, client, a, root, dir, threads, retries, verifyETag, clearTemp, progress, stage, used, reset)
		return inner
	}
	if lockHeld {
		err := work()
		return result, err
	}
	err := withTryFileLock(filepath.Join(root, ".download.lock"), work)
	return result, err
}
func downloadLockedDetailed(ctx context.Context, client *http.Client, a asset, root, dir string, threads, retries int, verifyETag, clearTemp bool, progress progressFn, stage downloadStageFn, used func(int, string), reset func(string)) (publishedFile, error) {
	statePath := filepath.Join(dir, "resume.json")
	tr := tracing(ctx)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return publishedFile{}, tagErr(errFile, "cannot read cache directory: %v", err)
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !singleLink(filepath.Join(dir, entry.Name())) {
			return publishedFile{}, tagErr(errFile, "unsafe cache entry")
		}
	}
	old, e := readResume(statePath)
	if e != nil {
		if errors.Is(e, errCorruptResume) {
			// An oversized, malformed or unsafe-validator resume state is an
			// invalid cache: discard its fields and rebuild under the lock.
			old = resumeState{}
		} else {
			return publishedFile{}, e
		}
	}
	probe, e := retryRequest(ctx, client, a, 0, 0, retries)
	if e != nil {
		return publishedFile{}, e
	}
	if probe.StatusCode >= 400 && probe.StatusCode != 416 {
		probe.Body.Close()
		return publishedFile{}, responseError(probe)
	}
	rangeOK := probe.StatusCode == 206 && rangeHeaders(probe, 0, 0, a.Size) == nil
	tag := strongETag(probe.Header.Get("ETag"))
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
	reuse := verifyETag && old.Schema == 1 && identity(old.Asset, a) && old.Threads == threads && validStrongETag(old.ETag) && old.ETag == tag

	if !reuse {
		if old.Schema == 1 && old.Threads != threads && reset != nil {
			reset("connection count changed; old part boundaries discarded")
		}
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return publishedFile{}, tagErr(errFile, "cannot read cache directory: %v", readErr)
		}
		for _, entry := range entries {
			if partNamePattern.MatchString(entry.Name()) {
				if entry.IsDir() {
					return publishedFile{}, tagErr(errFile, "unsafe part directory")
				}
				if removeErr := os.Remove(filepath.Join(dir, entry.Name())); removeErr != nil {
					return publishedFile{}, tagErr(errFile, "cannot discard stale part: %v", removeErr)
				}
			}
		}
	}
	reusable := int64(0)
	if reuse {
		reusable = existingPartBytes(dir, a, threads)
	}
	if e = checkDownloadSpace(dir, a.Size, reusable); e != nil {
		return publishedFile{}, e
	}
	if reuse {
		tr.emit("DOWNLOAD_RESUMED", fmt.Sprintf("connections=%d reused_bytes=%d", threads, reusable))
	}
	state := resumeState{Schema: 1, Asset: a, ETag: tag, Threads: threads}
	if e = atomicJSON(statePath, state); e != nil {
		return publishedFile{}, e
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
		part := filepath.Join(dir, fmt.Sprintf("part_%02d.part", i))
		wg.Add(1)
		go func() {
			defer wg.Done()
			size := int64(0)
			if reuse {
				if f, openErr := openRegularNoFollow(part, false, false); openErr == nil {
					if st, statErr := f.Stat(); statErr == nil {
						size = st.Size()
					}
					_ = f.Close()
				} else if !errors.Is(openErr, os.ErrNotExist) {
					errs <- tagErr(errFile, "cannot open part file: %v", openErr)
					cancel()
					return
				}
			}
			if size > end-start+1 {
				errs <- tagErr(errVerification, "part exceeds range")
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
			truncateNext := false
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
						truncateNext = true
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
						e = tagErr(errVerification, "HTTP %d", r.StatusCode)
					}
					if e == nil && tag != "" && r.Header.Get("ETag") != "" && r.Header.Get("ETag") != tag {
						e = tagErr(errVerification, "ETag changed")
					}
					if e == nil {
						f, fe := openRegularNoFollow(part, true, false)
						if fe != nil {
							fe = tagErr(errFile, "cannot open part file: %v", fe)
						} else {
							if truncateNext {
								if te := f.Truncate(0); te != nil {
									fe = tagErr(errFile, "cannot truncate part: %v", te)
								} else {
									truncateNext = false
								}
							}
							if fe == nil {
								if _, se := f.Seek(size, io.SeekStart); se != nil {
									fe = tagErr(errFile, "cannot seek part: %v", se)
								}
							}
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
										fe = tagErr(errVerification, "part overflow")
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
										fe = tagErr(errFile, "part write failed: %v", we)
										break
									}
									if wn != n {
										fe = tagErr(errFile, "part short write: %v", io.ErrShortWrite)
										break
									}
								}
								if re == io.EOF {
									break
								}
								if re != nil {
									fe = fmt.Errorf("%w: %w", errNetwork, re)
									break
								}
							}
						}
						if f != nil {
							if se := f.Sync(); fe == nil && se != nil {
								fe = tagErr(errFile, "part sync failed: %v", se)
							}
							if ce := f.Close(); fe == nil && ce != nil {
								fe = tagErr(errFile, "part close failed: %v", ce)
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
					if fields["code"] == "RateLimited" {
						tr.emit("API_RATE_LIMITED", fmt.Sprintf("status=%v attempt=%d", fields["http_status"], attempt+2))
					}
					tr.emit("DOWNLOAD_RETRY", fmt.Sprintf("attempt=%d code=%v retryable=%v", attempt+2, fields["code"], fields["retryable"]))
					if tr.notify != nil {
						tr.notify("retry", fields)
					}
					if tag == "" && size > 0 {
						truncateNext = true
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
			tr.emit("DOWNLOAD_PAUSED", fmt.Sprintf("downloaded_bytes=%d total_bytes=%d connections=%d", total, a.Size, threads))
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
		return downloadLockedDetailed(parentCtx, client, a, root, dir, 1, retries, verifyETag, clearTemp, progress, stage, used, reset)
	}
	if firstErr != nil {
		return publishedFile{}, firstErr
	}
	if stage != nil {
		stage("download_merging", a.Size, a.Size)
	}
	merged := filepath.Join(dir, "merged.tmp")
	out, e := openRegularNoFollow(merged, true, true)
	if e != nil {
		return publishedFile{}, tagErr(errFile, "cannot create merged file: %v", e)
	}
	for i := 0; i < threads; i++ {
		f, fe := openRegularNoFollow(filepath.Join(dir, fmt.Sprintf("part_%02d.part", i)), false, false)
		if fe != nil {
			out.Close()
			return publishedFile{}, tagErr(errFile, "cannot open part for merge: %v", fe)
		}
		_, fe = io.Copy(out, cancelReader{ctx, f})
		f.Close()
		if fe != nil {
			out.Close()
			if ctx.Err() != nil {
				return publishedFile{}, ctx.Err()
			}
			return publishedFile{}, tagErr(errFile, "cannot merge parts: %v", fe)
		}
	}
	if e = out.Sync(); e != nil {
		out.Close()
		return publishedFile{}, tagErr(errFile, "cannot sync merged file: %v", e)
	}
	if e = out.Close(); e != nil {
		return publishedFile{}, tagErr(errFile, "cannot close merged file: %v", e)
	}
	if stage != nil {
		stage("download_verifying", a.Size, a.Size)
	}
	result, e := publishVerified(ctx, merged, root, a)
	if e != nil {
		if errors.Is(e, errVerification) {
			_ = os.Remove(statePath)
		}
		return publishedFile{}, e
	}
	if clearTemp {
		paths := make([]string, 0, threads+2)
		for i := 0; i < threads; i++ {
			paths = append(paths, filepath.Join(dir, fmt.Sprintf("part_%02d.part", i)))
		}
		cleanupPublished(ctx, &result, append(paths, statePath, dir)...)
	}
	return result, nil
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
		if i >= retries {
			return nil, e
		}
		if ctx.Err() != nil && (errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded)) {
			return nil, ctx.Err()
		}
		if !retryable(e) {
			return nil, e
		}
		fields := diagnostic(e)
		fields["attempt"] = i + 2
		if fields["code"] == "RateLimited" {
			tr.emit("API_RATE_LIMITED", fmt.Sprintf("status=%v attempt=%d", fields["http_status"], i+2))
		}
		tr.emit("DOWNLOAD_RETRY", fmt.Sprintf("attempt=%d code=%v retryable=%v", i+2, fields["code"], fields["retryable"]))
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
