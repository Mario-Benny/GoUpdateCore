package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFinalETagAndContentRangeHardening(t *testing.T) {
	valid := []string{`"v1"`, `"stable"`, `"a!#$%&'()*+,-./:;<=>?@[]^_` + "`" + `{|}~"`}
	for _, tag := range valid {
		if !validStrongETag(tag) || strongETag(tag) != tag {
			t.Fatalf("rejected valid strong ETag %q", tag)
		}
	}
	maxTag := `"` + strings.Repeat("a", maxETagBytes-2) + `"`
	if !validStrongETag(maxTag) || len(maxTag) != maxETagBytes {
		t.Fatal("rejected boundary-length strong ETag")
	}
	over := `"` + strings.Repeat("a", maxETagBytes-1) + `"`
	for _, tag := range []string{"", "strong", `W/"v1"`, `"a b"`, "\"a\nb\"", `"a"extra`, over, `"` + strings.Repeat("a", 100000) + `"`} {
		if validStrongETag(tag) || strongETag(tag) != "" {
			t.Fatalf("accepted invalid or overlong ETag len=%d", len(tag))
		}
	}
	for _, raw := range []string{"bytes 0-0/10", "bytes 5-9/10", "bytes 0-1023/1024"} {
		if _, _, _, ok := parseContentRange(raw); !ok {
			t.Fatalf("rejected valid Content-Range %q", raw)
		}
	}
	for _, raw := range []string{"", "bytes */10", "bytes 00-00/10", "bytes 0-0/*", "bytes 5-4/10", "bytes 0-10/10", "bytes 0-0/", "bytes 0-0/" + strings.Repeat("9", 2048)} {
		if _, _, _, ok := parseContentRange(raw); ok {
			t.Fatalf("accepted invalid Content-Range len=%d", len(raw))
		}
	}

	r := &http.Response{StatusCode: 206, Header: http.Header{"Content-Range": []string{"bytes 0-0/" + strings.Repeat("9", 2048)}}}
	err := rangeHeaders(r, 0, 0, 10)
	if err == nil || len(err.Error()) > 64 || strings.Contains(err.Error(), "9999") {
		t.Fatalf("Content-Range error echoed header or was missing: %v", err)
	}
}

func TestFinalOversizedResponseHeadersDoNotPolluteState(t *testing.T) {
	t.Run("oversized_header_rejected_and_state_untouched", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Oversized", strings.Repeat("A", maxResponseHeaderBytes+4096))
			w.Header().Set("Content-Length", "4")
			w.WriteHeader(200)
			_, _ = w.Write([]byte("data"))
		}))
		defer server.Close()
		core := map[string]any{
			"security": map[string]any{"require_https": false, "allow_private_hosts": true},
			"network":  map[string]any{"proxy_mode": "direct"},
		}
		client, err := downloadClient(core, []any{"127.0.0.1"})
		if err != nil {
			t.Fatal(err)
		}
		pt, ok := client.Transport.(*policyTransport)
		if !ok || pt.MaxResponseHeaderBytes != maxResponseHeaderBytes {
			t.Fatalf("response header limit not configured: %+v", client.Transport)
		}
		client.CloseIdleConnections()

		root := t.TempDir()
		writeV2Config(t, root, server.URL+"/big.bin", "")
		user, coreMap, err := loadConfig(root)
		if err != nil {
			t.Fatal(err)
		}
		policy, err := parsePolicy(coreMap)
		if err != nil {
			t.Fatal(err)
		}
		params, err := resolveParams(user, nil, policy)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := runDownloadTask(context.Background(), root, params, coreMap, policy, "", nil, nil); err == nil {
			t.Fatal("oversized response headers were accepted")
		}
		if b, err := os.ReadFile(filepath.Join(root, "download", "state.json")); err == nil {
			if len(b) > maxDataFileBytes || strings.Contains(string(b), "AAAA") {
				t.Fatalf("state polluted by oversized header: size=%d", len(b))
			}
		}
	})

	t.Run("overlong_etag_not_persisted_or_reused", func(t *testing.T) {
		payload := bytes.Repeat([]byte("0123456789abcdef"), 8192)
		sum := sha256.Sum256(payload)
		hugeETag := `"` + strings.Repeat("e", 4096) + `"`
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("ETag", hugeETag)
			if r.Method == "HEAD" {
				w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
				return
			}
			if rg := r.Header.Get("Range"); rg != "" {
				var start, end int
				if _, err := fmt.Sscanf(rg, "bytes=%d-%d", &start, &end); err == nil && start >= 0 && end < len(payload) && start <= end {
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
					w.WriteHeader(206)
					_, _ = w.Write(payload[start : end+1])
					return
				}
			}
			_, _ = w.Write(payload)
		}))
		defer server.Close()
		root := t.TempDir()
		writeV2Config(t, root, server.URL+"/big.bin", hex.EncodeToString(sum[:]))
		writeRootConfig(t, root, func(user, core map[string]any) {
			section(core, "cleanup")["clear_temp_on_success"] = false
			section(core, "cleanup")["clear_state_on_success"] = false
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
		if _, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil); err != nil {
			t.Fatal(err)
		}
		resumePath := filepath.Join(root, "download", "temp", "task_"+taskDigest(params.URL, int64(len(payload)), params.ExpectedSHA256), "resume.json")
		b, err := os.ReadFile(resumePath)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) > maxDataFileBytes || strings.Contains(string(b), "eeee") {
			t.Fatalf("resume.json polluted by ETag: size=%d", len(b))
		}
		var state resumeState
		if err := json.Unmarshal(b, &state); err != nil {
			t.Fatal(err)
		}
		if state.ETag != "" {
			t.Fatalf("invalid ETag persisted: %q", state.ETag)
		}
	})

	t.Run("oversized_content_range_not_echoed_into_state", func(t *testing.T) {
		payload := bytes.Repeat([]byte("0123456789abcdef"), 32768) // 512 KiB keeps 2 connections
		sum := sha256.Sum256(payload)
		hugeRange := "bytes 0-0/" + strings.Repeat("9", 2048)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("ETag", `"v1"`)
			if r.Method == "HEAD" {
				w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
				return
			}
			rg := r.Header.Get("Range")
			if rg == "bytes=0-0" {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
				w.WriteHeader(206)
				_, _ = w.Write(payload[:1])
				return
			}
			if rg != "" {
				w.Header().Set("Content-Range", hugeRange)
				w.WriteHeader(206)
				return
			}
			_, _ = w.Write(payload)
		}))
		defer server.Close()
		root := t.TempDir()
		writeV2Config(t, root, server.URL+"/big.bin", hex.EncodeToString(sum[:]))
		writeRootConfig(t, root, func(user, core map[string]any) {
			section(user, "defaults")["threads"] = float64(2)
			section(core, "cleanup")["clear_state_on_success"] = false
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
		if _, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil); err == nil {
			t.Fatal("oversized Content-Range accepted")
		}
		statePath := filepath.Join(root, "download", "state.json")
		b, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) > maxDataFileBytes {
			t.Fatalf("state.json exceeds limit: %d", len(b))
		}
		var state map[string]any
		if err := json.Unmarshal(b, &state); err != nil {
			t.Fatal(err)
		}
		if state["status"] != "failed" {
			t.Fatalf("unexpected state: %+v", state)
		}
		msg, _ := state["error"].(string)
		if msg == "" || len(msg) > 700 || strings.Contains(msg, strings.Repeat("9", 32)) {
			t.Fatalf("persisted error leaked or was unbounded: len=%d %q", len(msg), msg)
		}
	})
}

func taskDigest(url string, size int64, sum string) string {
	key := sha256.Sum256([]byte(url + "\x00" + fmt.Sprint(size) + "\x00" + sum))
	return hex.EncodeToString(key[:8])
}

func TestFinalCorruptInternalStateRecovery(t *testing.T) {
	oversized := bytes.Repeat([]byte("x"), maxDataFileBytes+64)
	t.Run("oversized_state_quarantined_and_rebuilt", func(t *testing.T) {
		root := t.TempDir()
		if _, err := initConfig(root); err != nil {
			t.Fatal(err)
		}
		statePath := filepath.Join(root, "download", "state.json")
		if err := os.WriteFile(statePath, oversized, 0600); err != nil {
			t.Fatal(err)
		}
		if err := updateState(root, map[string]any{"status": "completed"}); err != nil {
			t.Fatalf("oversized state blocked updateState: %v", err)
		}
		b, err := os.ReadFile(statePath)
		if err != nil || len(b) > maxDataFileBytes {
			t.Fatalf("rebuilt state invalid: len=%d err=%v", len(b), err)
		}
		var state map[string]any
		if err := json.Unmarshal(b, &state); err != nil || state["status"] != "completed" {
			t.Fatalf("rebuilt state content: %v %v", state, err)
		}
		matches, _ := filepath.Glob(statePath + ".corrupt.*")
		if len(matches) != 1 {
			t.Fatalf("expected one quarantine file, got %v", matches)
		}
		if got, _ := os.ReadFile(matches[0]); len(got) != len(oversized) {
			t.Fatalf("quarantine altered size: %d", len(got))
		}
	})

	t.Run("clean_recovers_oversized_state", func(t *testing.T) {
		root := t.TempDir()
		if _, err := initConfig(root); err != nil {
			t.Fatal(err)
		}
		statePath := filepath.Join(root, "download", "state.json")
		if err := os.WriteFile(statePath, oversized, 0600); err != nil {
			t.Fatal(err)
		}
		dry, err := runClean(root, false, true)
		if err != nil {
			t.Fatalf("dry clean failed: %v", err)
		}
		found := false
		for _, p := range dry.Paths {
			if p == statePath {
				found = true
			}
		}
		if !found {
			t.Fatalf("oversized state not listed: %+v", dry)
		}
		if _, err := runClean(root, false, false); err != nil {
			t.Fatalf("clean failed: %v", err)
		}
		if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("oversized state retained: %v", err)
		}
	})

	t.Run("oversized_and_invalid_resume_treated_as_invalid_cache", func(t *testing.T) {
		root := t.TempDir()
		if _, err := initConfig(root); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, "download", "temp", "task_0123456789abcdef")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "resume.json"), oversized, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "part_00.part"), []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
		dry, err := runClean(root, false, true)
		if err != nil {
			t.Fatalf("dry clean failed on oversized resume: %v", err)
		}
		if len(dry.Paths) != 1 || dry.Paths[0] != dir {
			t.Fatalf("oversized resume cache not listed: %+v", dry)
		}
		if _, err := runClean(root, true, false); err != nil {
			t.Fatalf("clean --all failed on oversized resume: %v", err)
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("invalid cache retained: %v", err)
		}
		// Invalid ETag in an otherwise small resume is also an invalid cache.
		dir2 := filepath.Join(root, "download", "temp", "task_fedcba9876543210")
		if err := os.MkdirAll(dir2, 0700); err != nil {
			t.Fatal(err)
		}
		a := asset{Name: "bad.zip", URL: "https://example.com/bad.zip", Size: 4, SHA256: strings.Repeat("a", 64)}
		if err := atomicJSON(filepath.Join(dir2, "resume.json"), resumeState{Schema: 1, Asset: a, ETag: `"` + strings.Repeat("e", maxETagBytes) + `"`, Threads: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := runClean(root, false, false); err != nil {
			t.Fatalf("clean failed on invalid ETag resume: %v", err)
		}
		if _, err := os.Stat(dir2); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("invalid ETag cache retained: %v", err)
		}
	})

	t.Run("oversized_resume_does_not_block_redownload", func(t *testing.T) {
		payload := bytes.Repeat([]byte("redownload"), 4096)
		sum := sha256.Sum256(payload)
		var requests atomic.Int32
		server := rangeServer(t, payload, &requests)
		defer server.Close()
		root := t.TempDir()
		writeV2Config(t, root, server.URL+"/asset.zip", hex.EncodeToString(sum[:]))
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
		dir := filepath.Join(root, "download", "temp", "task_"+taskDigest(params.URL, int64(len(payload)), params.ExpectedSHA256))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "resume.json"), oversized, 0600); err != nil {
			t.Fatal(err)
		}
		result, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
		if err != nil || result.Status != "completed" {
			t.Fatalf("download failed with oversized resume: %+v %v", result, err)
		}
		got, err := os.ReadFile(result.Path)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("delivery mismatch: %v", err)
		}
	})

	t.Run("config_files_are_not_auto_recovered", func(t *testing.T) {
		root := t.TempDir()
		if _, err := initConfig(root); err != nil {
			t.Fatal(err)
		}
		cfg := filepath.Join(root, "data", "coredata.json")
		if err := os.WriteFile(cfg, oversized, 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := loadConfig(root); err == nil || !errors.Is(err, errCfgRead) {
			t.Fatalf("oversized config accepted or misclassified: %v", err)
		}
		if st, err := os.Lstat(cfg); err != nil || st.Size() != int64(len(oversized)) {
			t.Fatalf("config file was modified or quarantined: %v %v", st, err)
		}
		matches, _ := filepath.Glob(cfg + ".corrupt.*")
		if len(matches) != 0 {
			t.Fatalf("config was quarantined: %v", matches)
		}
	})
}

func TestFinalOpenAndReadSafety(t *testing.T) {
	t.Run("rejected_part_not_truncated", func(t *testing.T) {
		root := t.TempDir()
		original := filepath.Join(root, "original.part")
		alias := filepath.Join(root, "alias.part")
		if err := os.WriteFile(original, []byte("keep me intact"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(original, alias); err != nil {
			t.Fatal(err)
		}
		if _, err := openRegularNoFollow(alias, true, true); err == nil {
			t.Fatal("multi-link part accepted")
		}
		for _, path := range []string{original, alias} {
			if got, err := os.ReadFile(path); err != nil || string(got) != "keep me intact" {
				t.Fatalf("rejected part was truncated or modified: %q %v", got, err)
			}
		}
		target := filepath.Join(root, "target.txt")
		link := filepath.Join(root, "symlink.part")
		if err := os.WriteFile(target, []byte("symlink target intact"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err == nil {
			if _, err := openRegularNoFollow(link, true, true); err == nil {
				t.Fatal("symlink part accepted")
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != "symlink target intact" {
				t.Fatalf("symlink target was truncated: %q %v", got, err)
			}
		} else {
			t.Logf("symlink creation unavailable on this host: %v", err)
		}
		dirPath := filepath.Join(root, "dir.part")
		if err := os.Mkdir(dirPath, 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := openRegularNoFollow(dirPath, true, true); err == nil {
			t.Fatal("directory accepted as part")
		}
	})

	t.Run("read_bounded_is_read_only_and_handle_checked", func(t *testing.T) {
		root := t.TempDir()
		file := filepath.Join(root, "data.json")
		content := []byte("read only content")
		if err := os.WriteFile(file, content, 0600); err != nil {
			t.Fatal(err)
		}
		got, err := readBounded(file)
		if err != nil || !bytes.Equal(got, content) {
			t.Fatalf("readBounded regular file: %q %v", got, err)
		}
		if after, err := os.ReadFile(file); err != nil || !bytes.Equal(after, content) {
			t.Fatalf("readBounded modified file: %q %v", after, err)
		}
		big := filepath.Join(root, "big.json")
		if err := os.WriteFile(big, bytes.Repeat([]byte("y"), maxDataFileBytes+1), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readBounded(big); err == nil || !errors.Is(err, errTooLarge) {
			t.Fatalf("oversized readBounded error: %v", err)
		}
		if st, err := os.Lstat(big); err != nil || st.Size() != int64(maxDataFileBytes+1) {
			t.Fatalf("oversized file was modified: %v %v", st, err)
		}
		if _, err := readBounded(root); err == nil {
			t.Fatal("directory accepted by readBounded")
		}
		link := filepath.Join(root, "data.link")
		if err := os.Symlink(file, link); err == nil {
			if _, err := readBounded(link); err == nil {
				t.Fatal("symlink accepted by readBounded")
			}
			if after, err := os.ReadFile(file); err != nil || !bytes.Equal(after, content) {
				t.Fatalf("readBounded symlink modified target: %q %v", after, err)
			}
		} else {
			t.Logf("symlink creation unavailable on this host: %v", err)
		}
	})
}

func TestFinalStructuredRedactionSpecialCharacters(t *testing.T) {
	cases := []struct {
		input string
		keep  []string
		hide  []string
	}{
		{`password="p|a ss" attempt=2 stage=verify`, []string{"attempt=2", "stage=verify"}, []string{"p|a", "a ss"}},
		{`token=abc|def attempt=2`, []string{"token=[redacted]", "attempt=2"}, []string{"abc", "def"}},
		{`Authorization: Bearer ab|cd ef gh attempt=2`, []string{"Bearer [redacted]", "attempt=2"}, []string{"ab|cd", "ef gh"}},
		{`Cookie: sid=ab|cd; theme="dark mode" code=NetworkError`, []string{"code=NetworkError"}, []string{"sid=", "ab|cd", "dark mode"}},
		{`password=alpha beta|gamma "delta epsilon" retryable=true`, []string{"retryable=true"}, []string{"alpha", "beta", "gamma", "delta", "epsilon"}},
		{"token=\"line1\nline2\" stage=download_retrying", []string{"stage=download_retrying"}, []string{"line1", "line2"}},
		{`api_key="a\"b|c d" status=503`, []string{"status=503"}, []string{`a\"b`, "b|c", "c d"}},
	}
	for _, tc := range cases {
		got := logDetail(tc.input)
		for _, keep := range tc.keep {
			if !strings.Contains(got, keep) {
				t.Fatalf("diagnostic %q lost from %q -> %q", keep, tc.input, got)
			}
		}
		for _, hide := range tc.hide {
			if strings.Contains(got, hide) {
				t.Fatalf("secret %q leaked from %q -> %q", hide, tc.input, got)
			}
		}
		if !strings.Contains(got, "[redacted]") {
			t.Fatalf("redaction marker missing: %q -> %q", tc.input, got)
		}
		line := logLine(testLogTime(), "WARN", "NETWORK_ERROR", tc.input)
		if strings.Count(line, "\n") != 1 {
			t.Fatalf("record spans lines: %q", line)
		}
	}
}

func TestFinalAtomicJSONSizeLimit(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "state.json")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	huge := map[string]any{"payload": strings.Repeat("a", maxDataFileBytes+1)}
	if err := atomicJSON(path, huge); err == nil {
		t.Fatal("atomicJSON wrote a state file over 1 MiB")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "old" {
		t.Fatalf("failed atomicJSON replaced existing file: %q %v", got, err)
	}
	matches, _ := filepath.Glob(filepath.Join(root, ".state-*.tmp"))
	if len(matches) != 0 {
		t.Fatalf("atomicJSON left temporary files: %v", matches)
	}
}

func testLogTime() time.Time {
	return time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
}
