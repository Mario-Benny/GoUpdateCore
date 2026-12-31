package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxVersionFileBytes = 64 * 1024

type checkResult struct {
	Release           *releaseDetails `json:"release,omitempty"`
	Error             map[string]any  `json:"error,omitempty"`
	Status            string          `json:"status"`
	CurrentVersion    string          `json:"current_version,omitempty"`
	LatestVersion     string          `json:"latest_version,omitempty"`
	UpdateAvailable   bool            `json:"update_available"`
	DownloadStarted   bool            `json:"download_started"`
	DownloadAttempted bool            `json:"download_attempted,omitempty"`
	Resource          *resourceInfo   `json:"resource,omitempty"`
	Reason            string          `json:"reason,omitempty"`
	DownloadResult    *downloadResult `json:"download_result,omitempty"`
	DownloadError     string          `json:"download_error,omitempty"`
}

func readVersionFile(ctx context.Context, root string, params taskParams, core map[string]any, policy corePolicy) (string, error) {
	location := params.VersionLocation
	var data []byte
	var err error
	if strings.HasPrefix(location, "http://") || strings.HasPrefix(location, "https://") {
		data, err = fetchContext(ctx, location, policy.Hosts, maxVersionFileBytes, core)
	} else {
		if strings.Contains(location, "://") {
			return "", inputErr("unsupported version source URL")
		}
		path := location
		if !filepath.IsAbs(path) {
			clean := filepath.Clean(path)
			if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.VolumeName(clean) != "" {
				return "", inputErr("version file escapes data root")
			}
			path = filepath.Join(root, clean)
		}
		// M6: only regular, non-symlink files are readable. Absolute paths are
		// still allowed and remain outside the runtime root restriction.
		info, statErr := os.Lstat(path)
		if statErr != nil {
			return "", tagErr(errFile, "version file unavailable: %v", statErr)
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return "", inputErr("unsafe version file type")
		}
		if info.Size() > maxVersionFileBytes {
			return "", inputErr("version file too large")
		}
		file, openErr := os.Open(path)
		if openErr != nil {
			return "", tagErr(errFile, "cannot open version file: %v", openErr)
		}
		defer file.Close()
		opened, statErr := file.Stat()
		if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
			return "", inputErr("unsafe version file type")
		}
		data, err = io.ReadAll(io.LimitReader(file, maxVersionFileBytes+1))
		if err != nil {
			return "", tagErr(errFile, "cannot read version file: %v", err)
		}
		if len(data) > maxVersionFileBytes {
			return "", inputErr("version file too large")
		}
	}
	if err != nil {
		return "", err
	}
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	if len(data) == 0 {
		return "", inputErr("empty version file")
	}
	if params.VersionSource == "txt" {
		return string(data), nil
	}
	var document any
	if err := json.Unmarshal(data, &document); err != nil {
		return "", inputErr("version JSON: %v", err)
	}
	key := params.VersionJSONKey
	if key == "" {
		key = "version"
	}
	value := document
	for _, segment := range strings.Split(key, ".") {
		object, ok := value.(map[string]any)
		if !ok || segment == "" {
			return "", inputErr("version JSON key not found")
		}
		value, ok = object[segment]
		if !ok {
			return "", inputErr("version JSON key not found")
		}
	}
	version, ok := value.(string)
	if !ok || strings.TrimSpace(version) == "" {
		return "", inputErr("version JSON value must be a nonempty string")
	}
	return strings.TrimSpace(version), nil
}

func runVersionCheck(ctx context.Context, root string, params taskParams, core map[string]any, policy corePolicy) (checkResult, error) {
	tr := tracing(ctx)
	if tr.root == "" {
		tr = trace{root: root, p: policy.Log}
		ctx = context.WithValue(ctx, traceKey{}, tr)
	}
	tr.emit("CHECK_STARTED", params.VersionSource)
	result := checkResult{Status: "unknown", CurrentVersion: strings.TrimSpace(params.CurrentVersion)}
	fail := func(err error) (checkResult, error) {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if err == nil {
			err = errInternal
		}
		result.Status = "check_failed"
		result.Error = diagnostic(err)
		result.Reason = result.Error["message"].(string)
		tr.emit(eventForError(err, "CHECK_FAILED"), errorDetail(err))
		return result, nil
	}
	var info *resourceInfo
	resourceAttempted := false
	latest := strings.TrimSpace(params.LatestVersion)
	switch params.VersionSource {
	case "json", "txt":
		value, err := readVersionFile(ctx, root, params, core, policy)
		if err != nil {
			return fail(err)
		}
		latest = value
	case "github_release":
		lookup := params
		if params.VersionLocation != "" {
			lookup.URL = params.VersionLocation
			lookup.ManifestURL = ""
		}
		ref, isRelease, err := parseReleaseURL(lookup.URL)
		if err != nil {
			return fail(err)
		}
		if !isRelease {
			return fail(inputErr("version location must be a GitHub Release URL"))
		}
		ref, release, err := fetchGitHubRelease(ctx, ref, lookup, core, policy)
		if err != nil {
			return fail(err)
		}
		result.Release = release.details()
		latest = strings.TrimPrefix(strings.TrimPrefix(release.Tag, "v"), "V")
		if params.URL == "" || params.URL == lookup.URL {
			resourceAttempted = true
			resolved, selectErr := selectGitHubAsset(ctx, ref, release, lookup, core, policy)
			if selectErr != nil {
				result.Reason = "download resource unavailable: " + selectErr.Error()
			} else {
				info = &resolved
			}
		}
	case "manual":
	default:
		return fail(inputErr("unsupported version source"))
	}
	if info == nil && !resourceAttempted && (params.URL != "" || params.ManifestURL != "") {
		resolved, err := resolveResource(ctx, params, core, policy)
		if err != nil {
			return fail(err)
		}
		info = &resolved
		if latest == "" && (resolved.Source == "github_release" || resolved.Source == "manifest") {
			latest = resolved.Version
		}
	}
	if result.Release == nil && info != nil {
		result.Release = info.Release
	}
	result.Resource = info
	result.LatestVersion = strings.TrimSpace(latest)
	if result.CurrentVersion == "" || result.LatestVersion == "" {
		result.Reason = "current or latest version is missing"
		tr.emit("VERSION_UNAVAILABLE", "current or latest version is missing")
		return result, nil
	}
	order, err := compareVersions(result.LatestVersion, result.CurrentVersion)
	if err != nil {
		result.Reason = err.Error()
		tr.emit("VERSION_NOT_COMPARABLE", err.Error())
		return result, nil
	}
	switch {
	case order > 0:
		result.Status = "update_available"
		result.UpdateAvailable = true
		tr.emit("UPDATE_AVAILABLE", result.CurrentVersion+" -> "+result.LatestVersion)
	case order < 0:
		result.Status = "ahead"
		tr.emit("NO_UPDATE", result.CurrentVersion+" -> "+result.LatestVersion)
	default:
		result.Status = "up_to_date"
		tr.emit("NO_UPDATE", result.CurrentVersion+" -> "+result.LatestVersion)
	}
	return result, nil
}
