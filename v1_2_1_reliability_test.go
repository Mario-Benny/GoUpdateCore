package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func writeRootConfig(t *testing.T, root string, mutate func(user, core map[string]any)) {
	t.Helper()
	user, core, err := loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	mutate(user, core)
	for name, value := range map[string]any{"userdata.json": user, "coredata.json": core} {
		b, _ := json.Marshal(value)
		if err := os.WriteFile(filepath.Join(root, "data", name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func createDeliveredTaskCache(t *testing.T, root string) (string, string, []byte) {
	t.Helper()
	payload := []byte("delivered bytes already published")
	downloadRoot := filepath.Join(root, "download")
	dir := filepath.Join(downloadRoot, "temp", "task_0123456789abcdef")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	a := asset{Name: "delivered.zip", URL: "https://example.com/delivered.zip", Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
	if err := atomicJSON(filepath.Join(dir, "resume.json"), resumeState{Schema: 1, Asset: a, ETag: `"stable"`, Threads: 1}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "part_00.part"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	merged := filepath.Join(dir, "merged.tmp")
	if err := os.WriteFile(merged, payload, 0600); err != nil {
		t.Fatal(err)
	}
	// Simulate the interrupted window: publish moved merged.tmp into download/
	// while the complete part, resume state and task directory remain.
	published, err := publishVerified(context.Background(), merged, downloadRoot, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(merged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("merged.tmp was not published: %v", err)
	}
	return dir, published.path, payload
}

func createResumableTaskCache(t *testing.T, root string) string {
	t.Helper()
	dir := filepath.Join(root, "download", "temp", "task_fedcba9876543210")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	a := asset{Name: "partial.zip", URL: "https://example.com/partial.zip", Size: 10, SHA256: strings.Repeat("a", 64)}
	if err := atomicJSON(filepath.Join(dir, "resume.json"), resumeState{Schema: 1, Asset: a, ETag: `"stable"`, Threads: 1}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "part_00.part"), []byte("12345"), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestV121DeliveredOrphanCacheCleanup(t *testing.T) {
	root := t.TempDir()
	dir, final, payload := createDeliveredTaskCache(t, root)
	partial := createResumableTaskCache(t, root)
	if _, err := os.Stat(filepath.Join(root, "download", "state.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("fixture unexpectedly has state.json")
	}

	dry, err := runCleanWithPolicy(root, false, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if !dry.DryRun || len(dry.Paths) != 1 || dry.Paths[0] != dir || dry.Bytes <= 0 {
		t.Fatalf("dry run=%+v", dry)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("dry run removed cache: %v", err)
	}
	if _, err := os.Stat(partial); err != nil {
		t.Fatalf("dry run removed resumable cache: %v", err)
	}

	// When automatic cache cleanup is disabled, default clean keeps the
	// delivered-but-uncleaned cache; clean --all still removes it.
	kept, err := runCleanWithPolicy(root, false, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(kept.Paths) != 0 {
		t.Fatalf("disabled cleanup removed cache: %+v", kept)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("delivered cache lost with cleanup disabled: %v", err)
	}

	removed, err := runCleanWithPolicy(root, false, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed.Paths) != 1 || removed.Paths[0] != dir {
		t.Fatalf("normal clean=%+v", removed)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan cache retained: %v", err)
	}
	if _, err := os.Stat(partial); err != nil {
		t.Fatalf("resumable cache removed: %v", err)
	}
	got, err := os.ReadFile(final)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("final downloaded file was modified: %v", err)
	}

	all, err := runClean(root, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Paths) != 1 || all.Paths[0] != partial {
		t.Fatalf("clean --all=%+v", all)
	}
	if _, err := os.Stat(partial); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("clean --all retained resumable cache: %v", err)
	}
	if _, err := os.Stat(final); err != nil {
		t.Fatalf("clean --all removed final file: %v", err)
	}
}

func TestV121SweepRespectsClearTempAndKeepsResumable(t *testing.T) {
	root := t.TempDir()
	oldDir, oldFinal, oldPayload := createDeliveredTaskCache(t, root)
	partial := createResumableTaskCache(t, root)

	payload1 := []byte("fresh payload one")
	sum1 := sha256.Sum256(payload1)
	var requests1 atomic.Int32
	server1 := rangeServer(t, payload1, &requests1)
	defer server1.Close()
	writeV2Config(t, root, server1.URL+"/new1.zip", hex.EncodeToString(sum1[:]))
	writeRootConfig(t, root, func(user, core map[string]any) {
		section(core, "cleanup")["clear_temp_on_success"] = false
	})
	user, core, err := loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := parsePolicy(core)
	if err != nil {
		t.Fatal(err)
	}
	params, err := resolveParams(user, nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	first, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
	if err != nil || first.Status != "completed" {
		t.Fatalf("first download: %+v %v", first, err)
	}
	if _, err := os.Stat(oldDir); err != nil {
		t.Fatalf("clear_temp_on_success=false still swept cache: %v", err)
	}
	if _, err := os.Stat(partial); err != nil {
		t.Fatalf("resumable cache lost: %v", err)
	}

	payload2 := []byte("fresh payload two")
	sum2 := sha256.Sum256(payload2)
	var requests2 atomic.Int32
	server2 := rangeServer(t, payload2, &requests2)
	defer server2.Close()
	writeRootConfig(t, root, func(user, core map[string]any) {
		section(user, "defaults")["url"] = server2.URL + "/new2.zip"
		section(user, "defaults")["expected_sha256"] = hex.EncodeToString(sum2[:])
		section(core, "cleanup")["clear_temp_on_success"] = true
	})
	user, core, err = loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	policy, err = parsePolicy(core)
	if err != nil {
		t.Fatal(err)
	}
	params, err = resolveParams(user, nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	second, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
	if err != nil || second.Status != "completed" {
		t.Fatalf("second download: %+v %v", second, err)
	}
	if _, err := os.Stat(oldDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("enabled auto cleanup did not sweep delivered cache: %v", err)
	}
	if _, err := os.Stat(partial); err != nil {
		t.Fatalf("auto cleanup removed resumable cache: %v", err)
	}
	got, err := os.ReadFile(oldFinal)
	if err != nil || !bytes.Equal(got, oldPayload) {
		t.Fatalf("auto cleanup modified delivered file: %v", err)
	}
	got, err = os.ReadFile(second.Path)
	if err != nil || !bytes.Equal(got, payload2) {
		t.Fatalf("second delivery: %v", err)
	}
}

func TestV121UnknownLengthHashPolicy(t *testing.T) {
	payload := bytes.Repeat([]byte("unknown-length-stream"), 2048)
	correct := sha256.Sum256(payload)

	setup := func(t *testing.T, hash string, require bool) (string, map[string]any, corePolicy, taskParams) {
		t.Helper()
		var count atomic.Int32
		server := chunkedServer(payload, &count)
		t.Cleanup(server.Close)
		root := t.TempDir()
		writeV2Config(t, root, server.URL+"/stream.zip", hash)
		if require {
			writeRootConfig(t, root, func(user, core map[string]any) {
				section(core, "security")["require_sha256"] = true
			})
		}
		user, core, err := loadConfig(root)
		if err != nil {
			t.Fatal(err)
		}
		policy, err := parsePolicy(core)
		if err != nil {
			t.Fatal(err)
		}
		params, err := resolveParams(user, nil, policy)
		if err != nil {
			t.Fatal(err)
		}
		return root, core, policy, params
	}

	t.Run("required_without_hash_rejected", func(t *testing.T) {
		root, core, policy, params := setup(t, "", true)
		_, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
		if err == nil || !strings.Contains(err.Error(), "expected SHA-256 required") {
			t.Fatalf("expected SHA-256 requirement failure, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "download", "stream.zip")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("file delivered without required hash: %v", err)
		}
		// The check path uses the same resolver and reports check_failed.
		checkParams := params
		checkParams.VersionSource = "manual"
		checkParams.CurrentVersion, checkParams.LatestVersion = "1.0.0", "2.0.0"
		result, checkErr := runVersionCheck(context.Background(), root, checkParams, core, policy)
		if checkErr != nil || result.Status != "check_failed" || result.Error == nil {
			t.Fatalf("check path: %+v %v", result, checkErr)
		}
		if !strings.Contains(fmt.Sprint(result.Error["message"]), "expected SHA-256 required") {
			t.Fatalf("check error: %+v", result.Error)
		}
	})

	t.Run("wrong_hash_rejected", func(t *testing.T) {
		root, core, policy, params := setup(t, strings.Repeat("b", 64), true)
		_, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
		if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
			t.Fatalf("wrong hash accepted: %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "download", "stream.zip")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("file delivered with wrong hash: %v", err)
		}
	})

	t.Run("disabled_verification_reports_skipped", func(t *testing.T) {
		root, core, policy, params := setup(t, "", false)
		result, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if result.Status != "completed" || result.Verification.SHA256 != "skipped" ||
			result.ExpectedHashPresent || result.ExpectedHashMatched || result.Verification.Size != "passed" {
			t.Fatalf("verification result: %+v", result)
		}
		got, err := os.ReadFile(result.Path)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("delivered content: %v", err)
		}
	})

	t.Run("pre_resolved_resource_validated", func(t *testing.T) {
		root := t.TempDir()
		info := resourceInfo{Name: "stream.zip", URL: "https://example.com/stream.zip", Size: -1, Source: "direct"}
		policy := corePolicy{SHARequired: true, MaxSize: 1 << 20, Hosts: []any{"example.com"}, HTTPS: true}
		_, err := runDownloadTaskResolved(context.Background(), root, taskParams{}, map[string]any{}, policy, "", &info, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "expected SHA-256 required") {
			t.Fatalf("pre-resolved resource bypassed digest requirement: %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "download", "stream.zip")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("pre-resolved resource delivered: %v", err)
		}
	})

	t.Run("correct_hash_delivers", func(t *testing.T) {
		root, core, policy, params := setup(t, hex.EncodeToString(correct[:]), true)
		result, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if result.Verification.SHA256 != "passed" || !result.ExpectedHashMatched {
			t.Fatalf("expected verified result: %+v", result)
		}
	})
}

func TestV121StreamSpaceChecksBatchedAndDiskFull(t *testing.T) {
	payload := bytes.Repeat([]byte("z"), 256*1024)
	prepare := func(t *testing.T) (string, map[string]any, corePolicy, taskParams) {
		t.Helper()
		var count atomic.Int32
		server := chunkedServer(payload, &count)
		t.Cleanup(server.Close)
		root := t.TempDir()
		writeV2Config(t, root, server.URL+"/stream.zip", "")
		user, core, err := loadConfig(root)
		if err != nil {
			t.Fatal(err)
		}
		policy, err := parsePolicy(core)
		if err != nil {
			t.Fatal(err)
		}
		params, err := resolveParams(user, nil, policy)
		if err != nil {
			t.Fatal(err)
		}
		return root, core, policy, params
	}

	t.Run("batched_checks", func(t *testing.T) {
		oldBatch, oldCheck := streamSpaceBatch, checkSpace
		streamSpaceBatch = 128 * 1024
		var calls int64
		checkSpace = func(path string, n int64) error {
			calls++
			return oldCheck(path, n)
		}
		defer func() {
			streamSpaceBatch, checkSpace = oldBatch, oldCheck
		}()
		root, core, policy, params := prepare(t)
		result, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if result.Size != int64(len(payload)) {
			t.Fatalf("size=%d", result.Size)
		}
		// 256 KiB with a 128 KiB batch needs two checks, not one per 64 KiB read.
		if calls != 2 {
			t.Fatalf("space checks not batched: calls=%d", calls)
		}
	})

	t.Run("mid_stream_disk_full_standardized", func(t *testing.T) {
		oldBatch, oldCheck := streamSpaceBatch, checkSpace
		streamSpaceBatch = 64 * 1024
		calls := 0
		checkSpace = func(path string, n int64) error {
			calls++
			if calls > 1 {
				return errSpace
			}
			return oldCheck(path, n)
		}
		defer func() {
			streamSpaceBatch, checkSpace = oldBatch, oldCheck
		}()
		root, core, policy, params := prepare(t)
		_, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
		if err == nil {
			t.Fatal("disk full was ignored")
		}
		if d := diagnostic(err); d["code"] != "DiskFull" {
			t.Fatalf("disk full not standardized: %+v (%v)", d, err)
		}
		if _, err := os.Stat(filepath.Join(root, "download", "stream.zip")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("partial file delivered after disk full: %v", err)
		}
	})
}

func TestV121PartFileSafeOpen(t *testing.T) {
	root := t.TempDir()
	part := filepath.Join(root, "part_00.part")
	if err := os.WriteFile(part, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	// Existing resume parts must be opened without O_EXCL and without truncation.
	f, err := openRegularNoFollow(part, true, false)
	if err != nil {
		t.Fatalf("existing part rejected: %v", err)
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if _, err := f.WriteString("def"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(part)
	if err != nil || string(got) != "abcdef" {
		t.Fatalf("existing part was truncated or replaced: %q %v", got, err)
	}
	// Explicit truncate applies through the opened handle.
	f, err = openRegularNoFollow(part, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("x"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	if got, _ = os.ReadFile(part); string(got) != "x" {
		t.Fatalf("truncate flag failed: %q", got)
	}
	if _, err := openRegularNoFollow(filepath.Join(root, "missing.part"), false, false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing part error=%v", err)
	}
	dirPath := filepath.Join(root, "part_dir")
	if err := os.Mkdir(dirPath, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := openRegularNoFollow(dirPath, true, false); err == nil {
		t.Fatal("directory accepted as part file")
	}
	// Symlink / reparse point protection. Skip only when the platform denies
	// creating the test link (Windows without symlink privilege).
	target := filepath.Join(root, "target.txt")
	link := filepath.Join(root, "part_link.part")
	if err := os.WriteFile(target, []byte("target"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err == nil {
		if _, err := openRegularNoFollow(link, true, false); err == nil {
			t.Fatal("symlink/reparse part accepted")
		}
		if got, _ := os.ReadFile(target); string(got) != "target" {
			t.Fatalf("symlink target modified: %q", got)
		}
	} else {
		t.Logf("symlink creation unavailable on this host: %v", err)
	}
}

func TestV121SpecialPurposeIPFiltering(t *testing.T) {
	for _, value := range []string{"100.64.0.0", "100.64.0.1", "100.127.255.255", "198.18.0.0", "198.18.1.2", "198.19.255.255", "192.0.0.1", "192.0.0.8", "192.0.0.11", "192.0.0.255", "127.0.0.1", "10.0.0.1", "169.254.1.1", "::1", "fe80::1", "::ffff:100.64.0.1", "::ffff:192.0.0.1"} {
		if !blockedIP(net.ParseIP(value)) {
			t.Fatalf("accepted special-purpose address %s", value)
		}
	}
	for _, value := range []string{"192.0.0.9", "192.0.0.10", "8.8.8.8", "1.1.1.1", "2606:4700:4700::1111", "::ffff:192.0.0.9"} {
		if blockedIP(net.ParseIP(value)) {
			t.Fatalf("rejected public address %s", value)
		}
	}
	for _, value := range []string{"100.64.0.1", "198.18.0.1", "192.0.0.1"} {
		url := "https://" + value + "/file.zip"
		hosts := []any{value}
		if err := safeURLPolicy(url, hosts, true, false); err == nil {
			t.Fatalf("URL accepted special-purpose address %s", value)
		}
		if err := safeURLPolicy(url, hosts, true, true); err != nil {
			t.Fatalf("allow_private_hosts rejected %s: %v", value, err)
		}
	}
	if err := safeURLPolicy("https://192.0.0.9/file.zip", []any{"192.0.0.9"}, true, false); err != nil {
		t.Fatalf("globally reachable anycast rejected: %v", err)
	}
	if _, err := dialSafely(context.Background(), &net.Dialer{Timeout: time.Second}, "tcp", "100.64.0.1:80", time.Second, corePolicy{}); err == nil || !strings.Contains(err.Error(), "private or local destination not allowed") {
		t.Fatalf("direct dial accepted special-purpose destination: %v", err)
	}
	// A local proxy endpoint (for example Clash) remains reachable even when
	// private destinations are disabled; only the proxy receives the dial.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "example.invalid" {
			http.Error(w, "unexpected target", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "ok from proxy")
	}))
	defer proxy.Close()
	core := map[string]any{
		"security": map[string]any{"require_https": false, "allow_private_hosts": false, "allowed_hosts": []any{"example.invalid"}},
		"network":  map[string]any{"proxy_mode": "custom", "proxy_url": proxy.URL},
	}
	client, err := secureClient(core, []any{"example.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(context.Background(), "GET", "http://example.invalid/asset.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("local proxy rejected with allow_private_hosts=false: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "ok from proxy" {
		t.Fatalf("proxy response: %d %q", resp.StatusCode, body)
	}
}
