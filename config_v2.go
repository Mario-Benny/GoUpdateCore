package main

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type corePolicy struct {
	DefaultThreads    int
	MaxThreads        int
	Retries           int
	MaxSize           int64
	StrictType        bool
	Extensions        []string
	HTTPS             bool
	SHARequired       bool
	VerifyETag        bool
	SignatureRequired bool
	AllowPrivate      bool
	Hosts             []any
	ClearState        bool
	ClearLogs         bool
	ClearTemp         bool
	AutoCheck         bool
	AutoDownload      bool
}

type taskParams struct {
	URL             string
	Destination     string
	Filename        string
	AssetPattern    string
	Threads         int
	CurrentVersion  string
	TargetVersion   string
	ExpectedSHA256  string
	ManifestURL     string
	LatestVersion   string
	VersionSource   string
	VersionLocation string
	VersionJSONKey  string
}

func section(m map[string]any, k string) map[string]any { v, _ := m[k].(map[string]any); return v }
func str(m map[string]any, k string) string             { v, _ := m[k].(string); return v }

func load(root string) (map[string]any, map[string]any, error) { return loadConfig(root) }
func loadConfig(root string) (map[string]any, map[string]any, error) {
	maps := make([]map[string]any, 2)
	for i, name := range []string{"userdata.json", "coredata.json"} {
		b, err := os.ReadFile(filepath.Join(root, "data", name))
		if err != nil {
			return nil, nil, err
		}
		if err = json.Unmarshal(b, &maps[i]); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		if maps[i]["schema_version"] != float64(2) {
			return nil, nil, fmt.Errorf("%s uses unsupported schema; v0.2.0 requires schema_version 2", name)
		}
	}
	if err := checkKeys(maps[0], "userdata", "schema_version", "defaults", "version"); err != nil {
		return nil, nil, err
	}
	if err := checkKeys(maps[1], "coredata", "schema_version", "download", "security", "network", "cleanup", "update"); err != nil {
		return nil, nil, err
	}
	for _, entry := range []struct {
		parent  map[string]any
		key     string
		allowed []string
	}{
		{maps[0], "defaults", []string{"url", "destination", "filename", "asset_pattern", "threads", "current_version", "target_version", "expected_sha256", "manifest_url"}},
		{maps[0], "version", []string{"current_version", "latest_version", "source", "location", "json_key"}},
		{maps[1], "download", []string{"allowed_threads", "default_threads", "max_threads", "max_concurrent_tasks", "retry_count", "max_file_size_mb", "strict_file_type", "allowed_extensions"}},
		{maps[1], "security", []string{"require_https", "require_sha256", "verify_etag", "signature_required", "allow_private_hosts", "allowed_hosts", "trusted_manifest_keys"}},
		{maps[1], "network", []string{"proxy_mode", "proxy_url"}},
		{maps[1], "cleanup", []string{"clear_state_on_success", "clear_logs_on_success", "clear_temp_on_success"}},
		{maps[1], "update", []string{"auto_check", "auto_download"}},
	} {
		raw, present := entry.parent[entry.key]
		if !present {
			continue
		}
		value, ok := raw.(map[string]any)
		if !ok {
			return nil, nil, fmt.Errorf("%s must be an object", entry.key)
		}
		if err := checkKeys(value, entry.key, entry.allowed...); err != nil {
			return nil, nil, err
		}
	}
	policy, err := parsePolicy(maps[1])
	if err != nil {
		return nil, nil, err
	}
	params, err := resolveParams(maps[0], nil, policy)
	if err != nil {
		return nil, nil, err
	}
	if policy.SignatureRequired && params.ManifestURL != "" && len(section(section(maps[1], "security"), "trusted_manifest_keys")) == 0 {
		return nil, nil, errors.New("trusted_manifest_keys required for signed manifest")
	}
	for _, key := range []string{"proxy_mode", "proxy_url"} {
		if _, err := optionalString(section(maps[1], "network"), key); err != nil {
			return nil, nil, err
		}
	}
	if _, err = proxyFunction(maps[1]); err != nil {
		return nil, nil, err
	}
	return maps[0], maps[1], nil
}
func checkKeys(value map[string]any, sectionName string, allowed ...string) error {
	set := map[string]bool{}
	for _, key := range allowed {
		set[key] = true
	}
	for key := range value {
		if !set[key] {
			return fmt.Errorf("unsupported %s field %q", sectionName, key)
		}
	}
	return nil
}

func configBool(m map[string]any, key string, def bool) (bool, error) {
	v, ok := m[key]
	if !ok {
		return def, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("%s must be boolean", key)
	}
	return b, nil
}
func configInt(m map[string]any, key string, def, min, max int) (int, error) {
	v, ok := m[key]
	if !ok {
		return def, nil
	}
	n, ok := v.(float64)
	if !ok || n != float64(int(n)) || int(n) < min || int(n) > max {
		return 0, fmt.Errorf("%s must be an integer from %d to %d", key, min, max)
	}
	return int(n), nil
}
func parsePolicy(core map[string]any) (corePolicy, error) {
	var p corePolicy
	d := section(core, "download")
	s := section(core, "security")
	cleanup := section(core, "cleanup")
	var err error
	if p.Retries, err = configInt(d, "retry_count", 3, 0, 10); err != nil {
		return p, err
	}
	maxMB, err := configInt(d, "max_file_size_mb", 2048, 1, 2048)
	if err != nil {
		return p, err
	}
	p.MaxSize = int64(maxMB) * 1024 * 1024
	// Legacy schema-2 files may contain the old fixed-value key. The runtime
	// remains single-download per data root; values above one are rejected.
	if _, err := configInt(d, "max_concurrent_tasks", 1, 1, 1); err != nil {
		return p, err
	}
	if p.StrictType, err = configBool(d, "strict_file_type", true); err != nil {
		return p, err
	}
	p.Extensions = append([]string(nil), defaultExtensions...)
	if raw, present := d["allowed_extensions"]; present {
		values, ok := raw.([]any)
		if !ok || (len(values) == 0 && p.StrictType) {
			return p, errors.New("allowed_extensions must be a nonempty array")
		}
		p.Extensions = nil
		for _, v := range values {
			name, ok := v.(string)
			if !ok || len(name) < 2 || name[0] != '.' || strings.ContainsAny(name, `\/:*?"<>| `) {
				return p, errors.New("invalid allowed extension")
			}
			p.Extensions = append(p.Extensions, strings.ToLower(name))
		}
	}
	p.MaxThreads = 32
	if raw, present := d["allowed_threads"]; present {
		values, ok := raw.([]any)
		if !ok || len(values) == 0 {
			return p, errors.New("allowed_threads must be a nonempty array")
		}
		legacyMax := 0
		for _, v := range values {
			n, ok := v.(float64)
			if !ok || n != float64(int(n)) || n < 1 || n > 64 {
				return p, errors.New("invalid legacy allowed_threads")
			}
			legacyMax = max(legacyMax, int(n))
		}
		p.MaxThreads = legacyMax
	}
	if p.MaxThreads, err = configInt(d, "max_threads", p.MaxThreads, 1, 64); err != nil {
		return p, err
	}
	defaultThreads := min(4, p.MaxThreads)
	if p.DefaultThreads, err = configInt(d, "default_threads", defaultThreads, 1, 64); err != nil {
		return p, err
	}
	if p.DefaultThreads > p.MaxThreads {
		return p, errors.New("default_threads exceeds max_threads")
	}
	if p.HTTPS, err = configBool(s, "require_https", true); err != nil {
		return p, err
	}
	if p.SHARequired, err = configBool(s, "require_sha256", false); err != nil {
		return p, err
	}
	if p.VerifyETag, err = configBool(s, "verify_etag", true); err != nil {
		return p, err
	}
	if p.SignatureRequired, err = configBool(s, "signature_required", false); err != nil {
		return p, err
	}
	if p.AllowPrivate, err = configBool(s, "allow_private_hosts", false); err != nil {
		return p, err
	}
	if raw, present := s["allowed_hosts"]; present {
		p.Hosts, _ = raw.([]any)
		if p.Hosts == nil {
			return p, errors.New("allowed_hosts must be an array")
		}
	}
	for _, v := range p.Hosts {
		h, ok := v.(string)
		if !ok || h == "" || strings.ContainsAny(h, "/:@ ") {
			return p, errors.New("invalid allowed host")
		}
	}
	if keys := section(s, "trusted_manifest_keys"); keys != nil {
		for id, value := range keys {
			encoded, ok := value.(string)
			if !ok || id == "" {
				return p, errors.New("invalid trusted key")
			}
			raw, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil || len(raw) != 32 {
				return p, errors.New("trusted Ed25519 key must decode to 32 bytes")
			}
		}
	}
	if raw, present := s["trusted_manifest_keys"]; present {
		if _, ok := raw.(map[string]any); !ok {
			return p, errors.New("trusted_manifest_keys must be an object")
		}
	}
	if p.ClearState, err = configBool(cleanup, "clear_state_on_success", true); err != nil {
		return p, err
	}
	if p.ClearLogs, err = configBool(cleanup, "clear_logs_on_success", true); err != nil {
		return p, err
	}
	if p.ClearTemp, err = configBool(cleanup, "clear_temp_on_success", true); err != nil {
		return p, err
	}
	if p.AutoCheck, err = configBool(section(core, "update"), "auto_check", true); err != nil {
		return p, err
	}
	if p.AutoDownload, err = configBool(section(core, "update"), "auto_download", false); err != nil {
		return p, err
	}
	return p, nil
}
func optionalString(m map[string]any, key string) (string, error) {
	v, ok := m[key]
	if !ok {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", key)
	}
	return s, nil
}
func resolveParams(user, explicit map[string]any, p corePolicy) (taskParams, error) {
	var out taskParams
	defaults := section(user, "defaults")
	fields := []struct {
		key string
		dst *string
	}{{"url", &out.URL}, {"destination", &out.Destination}, {"filename", &out.Filename}, {"asset_pattern", &out.AssetPattern}, {"current_version", &out.CurrentVersion}, {"target_version", &out.TargetVersion}, {"expected_sha256", &out.ExpectedSHA256}, {"manifest_url", &out.ManifestURL}}
	for _, f := range fields {
		value, err := optionalString(defaults, f.key)
		if err != nil {
			return out, err
		}
		*f.dst = value
		if explicit != nil {
			if _, ok := explicit[f.key]; ok {
				value, err = optionalString(explicit, f.key)
				if err != nil {
					return out, err
				}
				*f.dst = value
			}
		}
	}
	versionConfig := section(user, "version")
	for _, item := range []struct {
		key string
		dst *string
	}{{"latest_version", &out.LatestVersion}, {"source", &out.VersionSource}, {"location", &out.VersionLocation}, {"json_key", &out.VersionJSONKey}} {
		value, err := optionalString(versionConfig, item.key)
		if err != nil {
			return out, err
		}
		*item.dst = value
		if explicit != nil {
			if _, set := explicit["version_"+item.key]; set {
				*item.dst, err = optionalString(explicit, "version_"+item.key)
				if err != nil {
					return out, err
				}
			}
			if item.key == "latest_version" {
				if _, set := explicit[item.key]; set {
					*item.dst, err = optionalString(explicit, item.key)
					if err != nil {
						return out, err
					}
				}
			}
		}
	}
	configuredCurrent, err := optionalString(versionConfig, "current_version")
	if err != nil {
		return out, err
	}
	if configuredCurrent != "" && (explicit == nil || explicit["current_version"] == nil) {
		out.CurrentVersion = configuredCurrent
	}
	if out.VersionSource == "" {
		out.VersionSource = "manual"
	}
	switch out.VersionSource {
	case "manual":
		if out.LatestVersion == "" {
			out.LatestVersion = out.TargetVersion
		}
	case "json", "txt", "github_release":
		if out.VersionLocation == "" && !(out.VersionSource == "github_release" && out.URL != "") {
			return out, errors.New("version.location required for selected source")
		}
	default:
		return out, errors.New("unsupported version.source")
	}
	if out.VersionSource == "json" || out.VersionSource == "txt" {
		location := out.VersionLocation
		if strings.HasPrefix(location, "http://") || strings.HasPrefix(location, "https://") {
			if err := safeURLPolicy(location, p.Hosts, p.HTTPS, p.AllowPrivate); err != nil {
				return out, fmt.Errorf("version.location: %w", err)
			}
		} else if strings.Contains(location, "://") || !filepath.IsAbs(location) && (filepath.Clean(location) == ".." || strings.HasPrefix(filepath.Clean(location), ".."+string(filepath.Separator))) {
			return out, errors.New("invalid version.location")
		}
	}
	if out.VersionSource == "github_release" && out.VersionLocation != "" {
		if err := safeURLPolicy(out.VersionLocation, p.Hosts, p.HTTPS, p.AllowPrivate); err != nil {
			return out, fmt.Errorf("version.location: %w", err)
		}
		if _, ok, err := parseReleaseURL(out.VersionLocation); err != nil || !ok {
			return out, errors.New("version.location must be a GitHub Release page or API URL")
		}
	}
	n, err := configInt(defaults, "threads", p.DefaultThreads, 1, p.MaxThreads)
	if err != nil {
		return out, err
	}
	out.Threads = n
	if explicit != nil {
		if _, ok := explicit["threads"]; ok {
			n, err = configInt(explicit, "threads", p.DefaultThreads, 1, p.MaxThreads)
			if err != nil {
				return out, err
			}
			out.Threads = n
		}
	}
	if out.ExpectedSHA256 != "" {
		b, err := hex.DecodeString(out.ExpectedSHA256)
		if err != nil || len(b) != 32 {
			return out, errors.New("expected_sha256 must be 64 hex digits")
		}
	}
	if out.URL == "" && out.ManifestURL == "" && out.ExpectedSHA256 != "" {
		return out, errors.New("expected_sha256 requires a default URL")
	}
	if explicit != nil {
		for _, key := range []string{"url", "target_version", "asset_pattern", "manifest_url"} {
			if _, set := explicit[key]; set {
				if _, hasExplicitHash := explicit["expected_sha256"]; !hasExplicitHash {
					out.ExpectedSHA256 = ""
				}
				break
			}
		}
	}
	if explicit != nil {
		if _, set := explicit["url"]; set {
			if _, also := explicit["manifest_url"]; !also {
				out.ManifestURL = ""
			}
		}
		if _, set := explicit["manifest_url"]; set {
			if _, also := explicit["url"]; !also {
				out.URL = ""
			}
		}
	}
	if out.URL != "" {
		if err := safeURLPolicy(out.URL, p.Hosts, p.HTTPS, p.AllowPrivate); err != nil {
			return out, fmt.Errorf("url: %w", err)
		}
	}
	if out.ManifestURL != "" {
		if err := safeURLPolicy(out.ManifestURL, p.Hosts, p.HTTPS, p.AllowPrivate); err != nil {
			return out, fmt.Errorf("manifest_url: %w", err)
		}
	}
	if out.Filename != "" {
		if err := validResourceName(out.Filename, p); err != nil {
			return out, err
		}
	}
	if out.Destination != "" {
		if !filepath.IsAbs(out.Destination) && (filepath.VolumeName(out.Destination) != "" || filepath.Clean(out.Destination) == ".." || strings.HasPrefix(filepath.Clean(out.Destination), ".."+string(filepath.Separator))) {
			return out, errors.New("destination escapes data root")
		}
	}
	return out, nil
}
