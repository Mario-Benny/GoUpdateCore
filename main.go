package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

const version = "1.2.1"
const engineName = "GoUpdateCore"

// versionInfo reports identity from the live program constants and runtime
// instead of duplicating version values in callers or documents.
func versionInfo() map[string]any {
	return map[string]any{
		"engine_name":      engineName,
		"engine_version":   version,
		"protocol_version": protocolVersion,
		"config_schema":    configSchema,
		"log_schema":       logSchema,
		"platform":         runtime.GOOS,
		"arch":             runtime.GOARCH,
	}
}

func main() {
	pid := flag.Int("host-pid", 0, "optional trusted host PID")
	stdio := flag.Bool("stdio", false, "JSON Lines IPC")
	urlFlag := flag.String("url", "", "resource URL")
	filenameFlag := flag.String("filename", "", "output filename")
	patternFlag := flag.String("asset-pattern", "", "GitHub Release asset pattern")
	threadsFlag := flag.Int("threads", 0, "target connections: 1 to configured max_threads")
	currentFlag := flag.String("current-version", "", "current version")
	targetFlag := flag.String("target-version", "", "target version")
	hashFlag := flag.String("expected-sha256", "", "expected SHA-256")
	manifestFlag := flag.String("manifest-url", "", "signed manifest URL")
	latestFlag := flag.String("latest-version", "", "latest version override")
	sourceFlag := flag.String("version-source", "", "manual, json, txt or github_release")
	locationFlag := flag.String("version-location", "", "local file or version URL")
	jsonKeyFlag := flag.String("version-json-key", "", "nested JSON version field")
	allFlag := flag.Bool("all", false, "clean all eligible cache")
	dryFlag := flag.Bool("dry-run", false, "list cache without deleting")
	jsonFlag := flag.Bool("json", false, "structured output for version")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage()) }
	if err := flag.CommandLine.Parse(reorderFlags(os.Args[1:])); err != nil {
		os.Exit(2)
	}
	args := flag.Args()
	if len(args) == 0 && !(*stdio) {
		fmt.Fprint(os.Stderr, usage())
		return
	}
	if len(args) > 0 && args[0] == "version" {
		if *jsonFlag {
			writeJSON(versionInfo())
		} else {
			fmt.Println(version)
		}
		return
	}
	root, err := resolveDataRoot()
	if err != nil {
		failCLI("", err, eventForError(err, "CORE_START_FAILED"))
	}
	if *stdio || len(args) > 0 && args[0] == "serve" {
		s := ipcServer{root: root, in: os.Stdin, out: os.Stdout, startup: true, hostPID: *pid}
		s.serve()
		if s.exit == "config_error" {
			os.Exit(2)
		}
		if s.exit != "shutdown" {
			os.Exit(4)
		}
		return
	}
	explicit := map[string]any{}
	names := map[string]func(){
		"url":              func() { explicit["url"] = *urlFlag },
		"filename":         func() { explicit["filename"] = *filenameFlag },
		"asset-pattern":    func() { explicit["asset_pattern"] = *patternFlag },
		"threads":          func() { explicit["threads"] = float64(*threadsFlag) },
		"current-version":  func() { explicit["current_version"] = *currentFlag },
		"target-version":   func() { explicit["target_version"] = *targetFlag },
		"expected-sha256":  func() { explicit["expected_sha256"] = *hashFlag },
		"manifest-url":     func() { explicit["manifest_url"] = *manifestFlag },
		"latest-version":   func() { explicit["latest_version"] = *latestFlag },
		"version-source":   func() { explicit["version_source"] = *sourceFlag },
		"version-location": func() { explicit["version_location"] = *locationFlag },
		"version-json-key": func() { explicit["version_json_key"] = *jsonKeyFlag },
	}
	flag.Visit(func(f *flag.Flag) {
		if set := names[f.Name]; set != nil {
			set()
		}
	})
	switch args[0] {
	case "init":
		created, err := initConfig(root)
		if err != nil {
			failCLI(root, err, eventForError(err, "CORE_START_FAILED"))
		}
		writeJSON(map[string]any{"created": created, "data_root": root})
	case "validate":
		if err := validateDetailed(root); err != nil {
			failCLI(root, err, "CONFIG_INVALID")
		}
		writeJSON(map[string]any{"valid": true, "version": version})
	case "check", "download":
		user, core, err := loadConfig(root)
		if err != nil {
			failCLI(root, err, "CONFIG_INVALID")
		}
		policy, err := parsePolicy(core)
		if err != nil {
			failCLI(root, err, "CONFIG_INVALID")
		}
		params, err := resolveParams(user, explicit, policy)
		if err != nil {
			failCLI(root, err, "INVALID_INPUT")
		}
		progress, stage := cliProgress(os.Stderr)
		tr := trace{root: root, p: policy.Log}
		tr.emit("CORE_STARTED", "command="+args[0])
		ctx := context.WithValue(context.Background(), traceKey{}, tr)
		if args[0] == "check" {
			checked, err := runVersionCheck(ctx, root, params, core, policy)
			if err != nil {
				failCLI(root, err, eventForError(err, "CHECK_FAILED"))
			}
			if policy.AutoDownload && checked.Status == "update_available" && checked.Resource != nil {
				checked.DownloadAttempted = true
				downloaded, downloadErr := runDownloadTaskResolved(ctx, root, params, core, policy, "", checked.Resource, progress, func(status string, d, n int64) {
					stage(status, d, n)
					if status == "download_started" {
						checked.DownloadStarted = true
					}
				})
				if downloadErr != nil {
					checked.Error = diagnostic(downloadErr)
					checked.DownloadError = checked.Error["message"].(string)
				} else {
					checked.DownloadResult = &downloaded
				}
			}
			writeJSON(checked)
		} else {
			result, err := runDownloadTask(ctx, root, params, core, policy, "", progress, stage)
			if err != nil {
				failCLI(root, err, eventForError(err, "DOWNLOAD_FAILED"))
			}
			writeJSON(result)
		}
		tr.emit("CORE_EXITED", "command="+args[0])
		finalizeLogs()
	case "clean":
		_, cfg, e := loadConfig(root)
		if e != nil {
			failCLI(root, e, "CONFIG_INVALID")
		}
		p, e := parsePolicy(cfg)
		if e != nil {
			failCLI(root, e, "CONFIG_INVALID")
		}
		tr := trace{root: root, p: p.Log}
		tr.emit("CORE_STARTED", "command=clean")
		result, err := runCleanWithPolicy(root, *allFlag, *dryFlag, p.ClearTemp)
		if err != nil {
			failCLI(root, err, eventForError(err, "CLEANUP_FAILED"))
		}
		tr.emit("CACHE_CLEANED", fmt.Sprintf("paths=%d bytes=%d", len(result.Paths), result.Bytes))
		writeJSON(result)
		tr.emit("CORE_EXITED", "command=clean")
		finalizeLogs()
	default:
		failCLI(root, inputErr("unknown command"), "INVALID_INPUT")
	}
}

func failCLI(root string, err error, event string) {
	d := diagnostic(err)
	p := defaultLog()
	if root != "" {
		if _, c, e := loadConfig(root); e == nil {
			if policy, pe := parsePolicy(c); pe == nil {
				p = policy.Log
			}
		}
		if event == "" {
			event = "INTERNAL_ERROR"
		}
		trace{root: root, p: p}.emit(event, errorDetail(err))
		finalizeLogs()
	}
	_ = json.NewEncoder(os.Stderr).Encode(d)
	switch d["category"] {
	case "busy":
		os.Exit(3)
	case "config":
		os.Exit(2)
	default:
		os.Exit(1)
	}
}
func writeJSON(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		fmt.Fprintln(os.Stderr, safeField(err.Error()))
		os.Exit(2)
	}
	fmt.Println(string(b))
}

func reorderFlags(args []string) []string {
	valued := map[string]bool{"--host-pid": true, "--url": true, "--filename": true,
		"--asset-pattern": true, "--threads": true, "--current-version": true, "--target-version": true,
		"--expected-sha256": true, "--manifest-url": true, "--latest-version": true,
		"--version-source": true, "--version-location": true, "--version-json-key": true}
	boolean := map[string]bool{"--stdio": true, "--all": true, "--dry-run": true, "--json": true}
	var flags, rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		key, _, hasValue := strings.Cut(a, "=")
		if hasValue && (valued[key] || boolean[key]) {
			flags = append(flags, a)
		} else if valued[a] {
			flags = append(flags, a)
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else if boolean[a] {
			flags = append(flags, a)
		} else {
			rest = append(rest, a)
		}
	}
	return append(flags, rest...)
}

func cliProgress(w io.Writer) (progressFn, downloadStageFn) {
	var mu sync.Mutex
	var last time.Time
	var prev int64
	stage := func(s string, d, n int64) {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if s == "download_progress" && now.Sub(last) < 250*time.Millisecond && d != n {
			return
		}
		pct, total, eta, speed := "?", "?", "?", "?"
		if n > 0 {
			pct = fmt.Sprintf("%.1f%%", 100*float64(d)/float64(n))
			total = fmt.Sprint(n)
		}
		if !last.IsZero() && d > prev && now.After(last) {
			rate := float64(d-prev) / now.Sub(last).Seconds()
			speed = fmt.Sprintf("%.0f", rate)
			if n >= d {
				eta = fmt.Sprintf("%.1fs", float64(n-d)/rate)
			}
		}
		fmt.Fprintf(w, "%s %s %d/%s bytes %s B/s ETA %s\n", s, pct, d, total, speed, eta)
		last = now
		prev = d
	}
	return func(d, n int64) { stage("download_progress", d, n) }, stage
}
