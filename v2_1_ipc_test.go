package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type ipcV21Harness struct {
	input *io.PipeWriter
	lines chan map[string]any
	done  chan struct{}
}

func startV21IPC(t *testing.T, root string) *ipcV21Harness {
	t.Helper()
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	h := &ipcV21Harness{input: inWriter, lines: make(chan map[string]any, 256), done: make(chan struct{})}
	go func() {
		(&ipcServer{root: root, in: inReader, out: outWriter, startup: true}).serve()
		outWriter.Close()
		close(h.done)
	}()
	go func() {
		scanner := bufio.NewScanner(outReader)
		for scanner.Scan() {
			var record map[string]any
			if json.Unmarshal(scanner.Bytes(), &record) == nil {
				h.lines <- record
			}
		}
	}()
	return h
}

func (h *ipcV21Harness) send(t *testing.T, id, command string, params map[string]any) {
	t.Helper()
	line, _ := json.Marshal(map[string]any{"protocol_version": 4, "type": "request", "request_id": id, "command": command, "params": params})
	if _, err := h.input.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
}

func (h *ipcV21Harness) until(t *testing.T, predicate func(map[string]any) bool) map[string]any {
	t.Helper()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for {
		select {
		case record := <-h.lines:
			if predicate(record) {
				return record
			}
		case <-timer.C:
			t.Fatal("IPC event timeout")
		}
	}
}

func (h *ipcV21Harness) stop(t *testing.T) {
	t.Helper()
	h.send(t, "quit", "shutdown", nil)
	h.until(t, func(v map[string]any) bool { return v["request_id"] == "quit" })
	h.input.Close()
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		t.Fatal("IPC did not exit")
	}
}

func configureV21IPC(t *testing.T, root, url, hash string, autoCheck, autoDownload bool) {
	t.Helper()
	writeV2Config(t, root, url, hash)
	for _, name := range []string{"userdata.json", "coredata.json"} {
		path := filepath.Join(root, "data", name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var config map[string]any
		if err := json.Unmarshal(data, &config); err != nil {
			t.Fatal(err)
		}
		if name == "userdata.json" {
			section(config, "version")["current_version"] = "1.2.0"
			section(config, "version")["latest_version"] = "1.3.0"
		} else {
			section(config, "update")["auto_check"] = autoCheck
			section(config, "update")["auto_download"] = autoDownload
		}
		data, _ = json.Marshal(config)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestV21FourAutoSwitchCombinations(t *testing.T) {
	payload := bytes.Repeat([]byte("v0.2.1"), 4096)
	hash := sha256.Sum256(payload)
	var ranges atomic.Int32
	server := rangeServer(t, payload, &ranges)
	defer server.Close()
	for _, combo := range []struct{ check, download bool }{{true, true}, {true, false}, {false, true}, {false, false}} {
		t.Run(fmt.Sprintf("check_%v_download_%v", combo.check, combo.download), func(t *testing.T) {
			root := t.TempDir()
			configureV21IPC(t, root, server.URL+"/asset.zip", hex.EncodeToString(hash[:]), combo.check, combo.download)
			h := startV21IPC(t, root)
			ready := h.until(t, func(v map[string]any) bool { return v["event"] == "ready" })
			if ready["data"].(map[string]any)["ready"] != true {
				t.Fatalf("not ready: %+v", ready)
			}
			if !combo.check {
				h.send(t, "before", "get_status", nil)
				status := h.until(t, func(v map[string]any) bool { return v["request_id"] == "before" })
				if len(status["result"].(map[string]any)["tasks"].(map[string]any)) != 0 {
					t.Fatalf("unexpected startup task: %+v", status)
				}
				h.send(t, "manual", "check", nil)
			}
			checkEvent := h.until(t, func(v map[string]any) bool { return v["event"] == "version_check_result" })
			checked := checkEvent["data"].(map[string]any)
			if checked["status"] != "update_available" || checked["download_started"] != combo.download {
				t.Fatalf("check result: %+v", checked)
			}
			if combo.download {
				finish := h.until(t, func(v map[string]any) bool {
					return v["event"] == "task_finished" && v["data"].(map[string]any)["trigger_check_task_id"] != nil
				})
				data := finish["data"].(map[string]any)
				if data["status"] != "completed" || data["result"].(map[string]any)["sha256"] != hex.EncodeToString(hash[:]) {
					t.Fatalf("auto download: %+v", finish)
				}
				if data["trigger_check_task_id"] != checkEvent["task_id"] {
					t.Fatalf("lost check association: %+v", finish)
				}
			} else if !combo.check {
				h.send(t, "explicit", "download", nil)
				finish := h.until(t, func(v map[string]any) bool {
					return v["event"] == "task_finished" && v["data"].(map[string]any)["result"] != nil
				})
				if finish["data"].(map[string]any)["status"] != "completed" {
					t.Fatalf("manual download: %+v", finish)
				}
			}
			h.stop(t)
		})
	}
}

func TestV21ShutdownCancelsStartupCheck(t *testing.T) {
	entered := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { entered <- struct{}{}; <-r.Context().Done() }))
	defer server.Close()
	root := t.TempDir()
	configureV21IPC(t, root, "", "", true, false)
	userPath := filepath.Join(root, "data", "userdata.json")
	data, _ := os.ReadFile(userPath)
	var user map[string]any
	json.Unmarshal(data, &user)
	version := section(user, "version")
	version["source"] = "txt"
	version["location"] = server.URL + "/version.txt"
	data, _ = json.Marshal(user)
	os.WriteFile(userPath, data, 0600)
	h := startV21IPC(t, root)
	h.until(t, func(v map[string]any) bool { return v["event"] == "ready" })
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("check not started")
	}
	h.stop(t)
}

func TestV21PlainDownloadRequiresNoVersion(t *testing.T) {
	payload := []byte("plain download")
	hash := sha256.Sum256(payload)
	var requests atomic.Int32
	server := rangeServer(t, payload, &requests)
	defer server.Close()
	root := t.TempDir()
	configureV21IPC(t, root, server.URL+"/plain.zip", hex.EncodeToString(hash[:]), false, false)
	userPath := filepath.Join(root, "data", "userdata.json")
	data, _ := os.ReadFile(userPath)
	var user map[string]any
	json.Unmarshal(data, &user)
	section(user, "version")["current_version"] = ""
	section(user, "version")["latest_version"] = ""
	data, _ = json.Marshal(user)
	os.WriteFile(userPath, data, 0600)
	loaded, core, err := loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	policy, _ := parsePolicy(core)
	params, err := resolveParams(loaded, nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	result, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
	if err != nil || result.Status != "completed" {
		t.Fatalf("plain download: %+v %v", result, err)
	}
	if !strings.HasSuffix(result.Path, "plain.zip") {
		t.Fatal(result.Path)
	}
}

func TestV21ConcurrentChecksRejectedAndOneAutoDownload(t *testing.T) {
	payload := []byte("one automatic download")
	hash := sha256.Sum256(payload)
	entered := make(chan struct{}, 1)
	releaseChecks := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version.txt" {
			entered <- struct{}{}
			select {
			case <-releaseChecks:
			case <-r.Context().Done():
				return
			}
			w.Write([]byte("1.3.0"))
			return
		}
		w.Header().Set("ETag", `"stable"`)
		w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
		if r.Method == "HEAD" {
			return
		}
		if r.Header.Get("Range") == "bytes=0-0" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
			w.WriteHeader(206)
			w.Write(payload[:1])
			return
		}
		w.Write(payload)
	}))
	defer server.Close()
	root := t.TempDir()
	configureV21IPC(t, root, server.URL+"/asset.zip", hex.EncodeToString(hash[:]), true, true)
	path := filepath.Join(root, "data", "userdata.json")
	b, _ := os.ReadFile(path)
	var user map[string]any
	json.Unmarshal(b, &user)
	section(user, "version")["source"] = "txt"
	section(user, "version")["location"] = server.URL + "/version.txt"
	b, _ = json.Marshal(user)
	os.WriteFile(path, b, 0600)
	h := startV21IPC(t, root)
	h.until(t, func(v map[string]any) bool { return v["event"] == "ready" })
	h.send(t, "manual", "check", nil)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("check did not start")
	}
	// H2: a second active check is rejected instead of overlapping.
	h.send(t, "manual2", "check", nil)
	rejected := h.until(t, func(v map[string]any) bool { return v["request_id"] == "manual2" })
	if rejected["success"] != false || rejected["error"].(map[string]any)["code"] != "Busy" {
		t.Fatalf("concurrent check not rejected as Busy: %+v", rejected)
	}
	close(releaseChecks)
	checks, starts, downloads := 0, 0, 0
	for checks < 1 || downloads < 1 {
		record := h.until(t, func(map[string]any) bool { return true })
		switch record["event"] {
		case "version_check_result":
			checks++
		case "auto_download_started":
			starts++
		case "task_finished":
			data := record["data"].(map[string]any)
			if data["trigger_check_task_id"] != nil {
				if data["status"] != "completed" {
					t.Fatalf("download failed: %+v", record)
				}
				downloads++
			}
		}
	}
	if starts != 1 || downloads != 1 {
		t.Fatalf("duplicate automatic downloads: starts=%d finished=%d", starts, downloads)
	}
	h.stop(t)
}

func TestV21AutoDownloadSkipsBusyTask(t *testing.T) {
	payload := []byte("blocked download")
	hash := sha256.Sum256(payload)
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"stable"`)
		w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
		if r.Method == "HEAD" {
			return
		}
		if r.Header.Get("Range") == "bytes=0-0" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
			w.WriteHeader(206)
			w.Write(payload[:1])
			return
		}
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()
	root := t.TempDir()
	configureV21IPC(t, root, server.URL+"/asset.zip", hex.EncodeToString(hash[:]), false, true)
	h := startV21IPC(t, root)
	h.until(t, func(v map[string]any) bool { return v["event"] == "ready" })
	h.send(t, "download", "download", nil)
	accepted := h.until(t, func(v map[string]any) bool { return v["request_id"] == "download" })
	id := accepted["result"].(map[string]any)["task_id"].(string)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("download did not start")
	}
	h.send(t, "check", "check", nil)
	checked := h.until(t, func(v map[string]any) bool { return v["event"] == "version_check_result" })
	if checked["data"].(map[string]any)["status"] != "update_available" || checked["data"].(map[string]any)["download_started"] != false {
		t.Fatalf("wrong check: %+v", checked)
	}
	skipped := h.until(t, func(v map[string]any) bool { return v["event"] == "auto_download_skipped" })
	if skipped["data"].(map[string]any)["reason"] != "busy" {
		t.Fatalf("not busy: %+v", skipped)
	}
	h.send(t, "cancel", "cancel", map[string]any{"task_id": id})
	h.until(t, func(v map[string]any) bool { return v["request_id"] == "cancel" })
	h.stop(t)
}
