package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCustomThreadCountsAndBoundaries(t *testing.T) {
	for _, n := range []int{1, 2, 3, 4, 7, 8, 12, 16, 24, 31, 32, 33, 64} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			payload := bytes.Repeat([]byte{byte(n)}, n*256*1024+31)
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
			section(core, "download")["max_threads"] = float64(64)
			policy, err := parsePolicy(core)
			if err != nil {
				t.Fatal(err)
			}
			params, err := resolveParams(user, map[string]any{"threads": float64(n)}, policy)
			if err != nil {
				t.Fatal(err)
			}
			result, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			minimumRequests := int32(n + 1)
			if n == 1 {
				minimumRequests = 1
			}
			if result.RequestedThreads != n || result.ActualThreads != n || !result.ExpectedHashMatched || result.Size != int64(len(payload)) || requests.Load() < minimumRequests {
				t.Fatalf("threads=%d result=%+v requests=%d", n, result, requests.Load())
			}
		})
	}
}

func TestCustomThreadConfigAndLegacy(t *testing.T) {
	for _, test := range []struct {
		core    map[string]any
		wantMax int
		wantErr bool
	}{
		{map[string]any{}, 32, false},
		{map[string]any{"download": map[string]any{"allowed_threads": []any{float64(1), float64(4), float64(16), float64(32)}}}, 32, false},
		{map[string]any{"download": map[string]any{"default_threads": float64(12), "max_threads": float64(64)}}, 64, false},
		{map[string]any{"download": map[string]any{"max_threads": float64(65)}}, 0, true},
		{map[string]any{"download": map[string]any{"max_threads": float64(0)}}, 0, true},
		{map[string]any{"download": map[string]any{"default_threads": float64(4), "max_threads": float64(3)}}, 0, true},
	} {
		p, err := parsePolicy(test.core)
		if (err != nil) != test.wantErr || !test.wantErr && p.MaxThreads != test.wantMax {
			t.Fatalf("core=%v policy=%+v err=%v", test.core, p, err)
		}
	}
	p, _ := parsePolicy(map[string]any{"download": map[string]any{"allowed_threads": []any{float64(1), float64(4), float64(16), float64(32)}}})
	user := map[string]any{"defaults": map[string]any{"threads": float64(7)}}
	params, err := resolveParams(user, nil, p)
	if err != nil || params.Threads != 7 {
		t.Fatalf("legacy now permits 7: %+v %v", params, err)
	}
	params, err = resolveParams(user, map[string]any{"threads": float64(12)}, p)
	if err != nil || params.Threads != 12 {
		t.Fatalf("override: %+v %v", params, err)
	}
	for _, value := range []any{float64(0), float64(-1), float64(33), float64(1.5), "12"} {
		if _, err := resolveParams(user, map[string]any{"threads": value}, p); err == nil {
			t.Fatalf("accepted invalid %v", value)
		}
	}
}

func TestCustomThreadsSmallAndChangedResume(t *testing.T) {
	payload := bytes.Repeat([]byte("odd-range"), 512*1024)
	sum := sha256.Sum256(payload)
	var requests atomic.Int32
	server := rangeServer(t, payload, &requests)
	defer server.Close()
	root := t.TempDir()
	writeV2Config(t, root, server.URL+"/asset.zip", hex.EncodeToString(sum[:]))
	user, core, _ := loadConfig(root)
	section(core, "download")["max_threads"] = float64(64)
	policy, _ := parsePolicy(core)
	params, _ := resolveParams(user, map[string]any{"threads": float64(12)}, policy)
	a := asset{Name: "asset.zip", URL: params.URL, Size: int64(len(payload)), SHA256: params.ExpectedSHA256}
	key := sha256.Sum256([]byte(a.URL + "\x00" + fmt.Sprint(a.Size) + "\x00" + a.SHA256))
	dir := filepath.Join(root, "download", "temp", "task_"+hex.EncodeToString(key[:8]))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicJSON(filepath.Join(dir, "resume.json"), resumeState{Schema: 1, Asset: a, ETag: `"stable"`, Threads: 4}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "part_00"), bytes.Repeat([]byte("bad"), 100), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.RequestedThreads != 12 || result.ActualThreads != 12 || !result.ExpectedHashMatched || !strings.Contains(result.ResumeResetReason, "connection count changed") {
		t.Fatalf("changed resume: %+v", result)
	}
	smallRoot := t.TempDir()
	small := asset{Name: "small.zip", URL: server.URL + "/small.zip", Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
	actual, reason := 64, ""
	_, err = downloadWithSettingsDetailed(context.Background(), server.Client(), small, smallRoot, smallRoot, 64, 0, true, true, true, false, nil, nil, func(n int, why string) { actual, reason = n, why }, nil)
	if err != nil || actual >= 64 || reason == "" {
		t.Fatalf("small downgrade %d %q %v", actual, reason, err)
	}
}

func TestCustomThreadsIPCAndUnknownSize(t *testing.T) {
	payload := bytes.Repeat([]byte("ipc-custom"), 360000)
	sum := sha256.Sum256(payload)
	var requests atomic.Int32
	server := rangeServer(t, payload, &requests)
	defer server.Close()
	root := t.TempDir()
	configureAutoIPC(t, root, server.URL+"/asset.zip", hex.EncodeToString(sum[:]), false, false)
	corePath := filepath.Join(root, "data", "coredata.json")
	b, _ := os.ReadFile(corePath)
	var core map[string]any
	_ = json.Unmarshal(b, &core)
	section(core, "download")["max_threads"] = float64(64)
	b, _ = json.Marshal(core)
	if err := os.WriteFile(corePath, b, 0600); err != nil {
		t.Fatal(err)
	}
	h := startAutoIPC(t, root)
	h.until(t, func(v map[string]any) bool { return v["event"] == "ready" })
	h.send(t, "custom", "download", map[string]any{"threads": float64(12)})
	finished := h.until(t, func(v map[string]any) bool { return v["event"] == "task_finished" })
	result := finished["data"].(map[string]any)["result"].(map[string]any)
	if result["requested_threads"] != float64(12) || result["actual_threads"] != float64(12) {
		t.Fatalf("IPC result: %+v", result)
	}
	h.stop(t)
	var full atomic.Int32
	unknown := chunkedServer([]byte("unknown-size-content"), &full)
	defer unknown.Close()
	streamRoot := t.TempDir()
	streamHash := sha256.Sum256([]byte("unknown-size-content"))
	writeV2Config(t, streamRoot, unknown.URL+"/stream.zip", hex.EncodeToString(streamHash[:]))
	user, streamCore, _ := loadConfig(streamRoot)
	section(streamCore, "download")["max_threads"] = float64(64)
	policy, _ := parsePolicy(streamCore)
	params, err := resolveParams(user, map[string]any{"threads": float64(64)}, policy)
	if err != nil {
		t.Fatal(err)
	}
	streamResult, err := runDownloadTask(context.Background(), streamRoot, params, streamCore, policy, "", nil, nil)
	if err != nil || streamResult.RequestedThreads != 64 || streamResult.ActualThreads != 1 || streamResult.DowngradeReason == "" {
		t.Fatalf("unknown size: %+v %v", streamResult, err)
	}
}

func TestCustomThreadsLegacyPartsPreservedOnCountChange(t *testing.T) {
	root := t.TempDir()
	a := asset{Name: "asset.zip", URL: "https://example.com/asset.zip", Size: 1024 * 1024, SHA256: strings.Repeat("a", 64)}
	dir := filepath.Join(root, "temp", "task_identity")
	old := filepath.Join(root, "task_identity")
	if err := os.MkdirAll(old, 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicJSON(filepath.Join(old, "state.json"), resumeState{Schema: 1, Asset: a, ETag: `"stable"`, Threads: 4}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "part_00"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyParts(root, dir, a, 12); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(old, "part_00")); err != nil {
		t.Fatalf("old part was lost: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("incompatible part migrated: %v", err)
	}
}
