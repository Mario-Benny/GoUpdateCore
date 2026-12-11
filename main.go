package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
)

const version = "1.0.0"

func main() {
	rootFlag := flag.String("data-root", "", "data root")
	stdio := flag.Bool("stdio", false, "JSON Lines IPC")
	urlFlag := flag.String("url", "", "resource URL")
	destinationFlag := flag.String("destination", "", "output directory")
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
	flag.Usage = func() { fmt.Fprint(os.Stdout, usage()) }
	if err := flag.CommandLine.Parse(reorderFlags(os.Args[1:])); err != nil {
		os.Exit(2)
	}
	args := flag.Args()
	if len(args) == 0 && !(*stdio) {
		fmt.Print(usage())
		return
	}
	if len(args) > 0 && args[0] == "version" {
		fmt.Println(version)
		return
	}
	root, err := resolveDataRoot(*rootFlag)
	if err != nil {
		failCLI(root, err)
	}
	if *stdio || len(args) > 0 && args[0] == "serve" {
		serve(root)
		return
	}
	explicit := map[string]any{}
	names := map[string]func(){
		"url":              func() { explicit["url"] = *urlFlag },
		"destination":      func() { explicit["destination"] = *destinationFlag },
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
			failCLI(root, err)
		}
		writeJSON(map[string]any{"created": created, "data_root": root})
	case "validate":
		if err := validateDetailed(root); err != nil {
			failCLI(root, err)
		}
		writeJSON(map[string]any{"valid": true, "version": version})
	case "check", "download":
		user, core, err := loadConfig(root)
		if err != nil {
			failCLI(root, err)
		}
		policy, err := parsePolicy(core)
		if err != nil {
			failCLI(root, err)
		}
		params, err := resolveParams(user, explicit, policy)
		if err != nil {
			failCLI(root, err)
		}
		if args[0] == "check" {
			checked, err := runVersionCheck(context.Background(), root, params, core, policy)
			if err != nil {
				failCLI(root, err)
			}
			if policy.AutoDownload && checked.Status == "update_available" && checked.Resource != nil {
				checked.DownloadAttempted = true
				downloaded, downloadErr := runDownloadTaskResolved(context.Background(), root, params, core, policy, "", checked.Resource, nil, func(status string, _, _ int64) {
					if status == "download_started" {
						checked.DownloadStarted = true
					}
				})
				if downloadErr != nil {
					checked.DownloadError = downloadErr.Error()
				} else {
					checked.DownloadResult = &downloaded
				}
			}
			writeJSON(checked)
		} else {
			result, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
			if err != nil {
				failCLI(root, err)
			}
			writeJSON(result)
		}
	case "clean":
		result, err := runClean(root, *allFlag, *dryFlag)
		if err != nil {
			failCLI(root, err)
		}
		writeJSON(result)
	default:
		failCLI(root, errors.New("unknown command"))
	}
}

func failCLI(root string, err error) {
	if root != "" {
		code := "CLIError"
		for _, arg := range os.Args[1:] {
			switch arg {
			case "validate":
				code = "ValidateError"
			case "clean":
				code = "CleanError"
			case "check":
				code = "CheckError"
			case "download":
				code = "DownloadError"
			}
		}
		logRuntime(root, "cli_error", code)
	}
	fmt.Fprintln(os.Stderr, err)
	os.Exit(2)
}
func writeJSON(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Println(string(b))
}

func reorderFlags(args []string) []string {
	valued := map[string]bool{"--data-root": true, "--url": true, "--destination": true, "--filename": true,
		"--asset-pattern": true, "--threads": true, "--current-version": true, "--target-version": true,
		"--expected-sha256": true, "--manifest-url": true, "--latest-version": true,
		"--version-source": true, "--version-location": true, "--version-json-key": true}
	boolean := map[string]bool{"--stdio": true, "--all": true, "--dry-run": true}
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
