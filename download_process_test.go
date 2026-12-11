package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDownloadProcessChild(t *testing.T) {
	if os.Getenv("GOUPDATE_DL_CHILD") != "1" {
		return
	}
	a := asset{Name: "setup.exe", URL: os.Getenv("GOUPDATE_DL_URL"), Size: 1024, SHA256: os.Getenv("GOUPDATE_DL_HASH")}
	_, e := download(context.Background(), &http.Client{Timeout: 20 * time.Second}, a, os.Getenv("GOUPDATE_DL_ROOT"), 1, nil)
	if e != nil {
		t.Fatal(e)
	}
}
func TestTwoProcessDownloadLock(t *testing.T) {
	payload := []byte(strings.Repeat("x", 1024))
	sum := sha256.Sum256(payload)
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFirst := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseFirst()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", "bytes 0-0/1024")
			w.Header().Set("ETag", `"stable"`)
			w.WriteHeader(206)
			w.Write(payload[:1])
			return
		}
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("ETag", `"stable"`)
		w.Write(payload)
	}))
	defer server.Close()
	root := t.TempDir()
	cmd := func(suffix string) *exec.Cmd {
		c := exec.Command(os.Args[0], "-test.run=^TestDownloadProcessChild$")
		c.Env = append(os.Environ(), "GOUPDATE_DL_CHILD=1", "GOUPDATE_DL_ROOT="+root, "GOUPDATE_DL_URL="+server.URL+suffix, "GOUPDATE_DL_HASH="+hex.EncodeToString(sum[:]))
		return c
	}
	first := cmd("/first")
	if e := first.Start(); e != nil {
		t.Fatal(e)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first download not started")
	}
	second := cmd("/second")
	out, e := second.CombinedOutput()
	releaseFirst()
	if e == nil || !strings.Contains(string(out), "busy") {
		t.Fatalf("second process did not reject contention: %v %s", e, out)
	}
	if e = first.Wait(); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(root + "/setup.exe"); e != nil {
		t.Fatal(e)
	}
}
