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
	DefaultThreads                                            int
	MaxThreads                                                int
	Retries                                                   int
	MaxSize                                                   int64
	Log                                                       logPolicy
	Heartbeat, WriteTimeout, Connect, Header, Metadata, Stall int
	Agent                                                     string
	Sidecar                                                   bool
	HTTPS                                                     bool
	SHARequired                                               bool
	VerifyETag                                                bool
	SignatureRequired                                         bool
	AllowPrivate                                              bool
	Hosts                                                     []any
	ClearState                                                bool

	ClearTemp    bool
	AutoCheck    bool
	AutoDownload bool
}

type taskParams struct {
	URL                 string
	TrustedManifestKeys map[string]any
	Filename            string
	AssetPattern        string
	Threads             int
	CurrentVersion      string
	TargetVersion       string
	ExpectedSHA256      string
	ManifestURL         string
	LatestVersion       string
	VersionSource       string
	VersionLocation     string
	VersionJSONKey      string
}

func section(m map[string]any, k string) map[string]any { v, _ := m[k].(map[string]any); return v }
func str(m map[string]any, k string) string             { v, _ := m[k].(string); return v }

func loadConfig(root string) (map[string]any, map[string]any, error) {
	maps := make([]map[string]any, 2)
	for i, name := range []string{"userdata.json", "coredata.json"} {
		if err := checkExistingDir(filepath.Join(root, "data")); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil, tagErr(errNotInit, "configuration not initialized: run init")
			}
			return nil, nil, tagErr(errCfgRead, "cannot access data directory: %v", err)
		}
		b, err := readBounded(filepath.Join(root, "data", name))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil, tagErr(errCfgMissing, "%s missing: run init", name)
			}
			return nil, nil, tagErr(errCfgRead, "cannot read %s: %v", name, err)
		}
		if err = json.Unmarshal(b, &maps[i]); err != nil {
			return nil, nil, tagErr(errCfgJSON, "%s: invalid JSON: %v", name, err)
		}
		if maps[i] == nil {
			return nil, nil, tagErr(errCfgJSON, "%s: JSON object required", name)
		}
		if maps[i]["schema_version"] != float64(configSchema) {
			v := maps[i]["schema_version"]
			if v == nil {
				v = "missing"
			}
			return nil, nil, tagErr(errCfgSchema, "%s uses unsupported schema_version %v; requires schema_version %d", name, v, configSchema)
		}
	}
	if err := checkKeys(maps[0], "userdata", "schema_version", "defaults", "version", "trusted_manifest_keys"); err != nil {
		return nil, nil, configError(errCfgInvalid, err)
	}
	if err := checkKeys(maps[1], "coredata", "schema_version", "download", "security", "network", "cleanup", "update", "logging", "host"); err != nil {
		return nil, nil, configError(errCfgInvalid, err)
	}
	for _, entry := range []struct {
		parent  map[string]any
		key     string
		allowed []string
	}{
		{maps[0], "defaults", []string{"url", "filename", "asset_pattern", "threads", "target_version", "expected_sha256", "manifest_url"}},
		{maps[0], "version", []string{"current_version", "latest_version", "source", "location", "json_key"}},
		{maps[1], "download", []string{"default_threads", "max_threads", "retry_count", "max_file_size_mb"}},
		{maps[1], "security", []string{"require_https", "require_sha256", "verify_etag", "signature_required", "allow_private_hosts", "allowed_hosts", "auto_sha256"}},
		{maps[1], "network", []string{"proxy_mode", "proxy_url", "user_agent", "connect_seconds", "header_seconds", "metadata_seconds", "stall_seconds"}},
		{maps[1], "logging", []string{"enabled", "delete_on_success", "remove_info_on_failure", "record_heartbeat", "console_output"}},
		{maps[1], "host", []string{"heartbeat_seconds", "write_seconds"}},
		{maps[1], "cleanup", []string{"clear_state_on_success", "clear_temp_on_success"}},
		{maps[1], "update", []string{"auto_check", "auto_download"}},
	} {
		raw, present := entry.parent[entry.key]
		if !present {
			continue
		}
		value, ok := raw.(map[string]any)
		if !ok {
			return nil, nil, tagErr(errCfgInvalid, "%s must be an object", entry.key)
		}
		if err := checkKeys(value, entry.key, entry.allowed...); err != nil {
			return nil, nil, configError(errCfgInvalid, err)
		}
	}
	policy, err := parsePolicy(maps[1])
	if err != nil {
		return nil, nil, configError(errCfgInvalid, err)
	}
	params, err := resolveParams(maps[0], nil, policy)
	if err != nil {
		return nil, nil, configError(errCfgInvalid, err)
	}
	if policy.SignatureRequired && params.ManifestURL != "" && len(params.TrustedManifestKeys) == 0 {
		return nil, nil, tagErr(errCfgInvalid, "trusted_manifest_keys required for signed manifest")
	}
	for _, key := range []string{"proxy_mode", "proxy_url"} {
		if _, err := optionalString(section(maps[1], "network"), key); err != nil {
			return nil, nil, configError(errCfgInvalid, err)
		}
	}
	if _, err = proxyFunction(maps[1]); err != nil {
		return nil, nil, configError(errCfgInvalid, err)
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
			return inputErr("unsupported %s field %q", sectionName, key)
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
		return false, inputErr("%s must be boolean", key)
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
		return 0, inputErr("%s must be an integer from %d to %d", key, min, max)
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
	maxMB, err := configInt(d, "max_file_size_mb", 2048, 1, 1048576)
	if err != nil {
		return p, err
	}
	p.MaxSize = int64(maxMB) * 1024 * 1024
	p.MaxThreads = 32
	if p.MaxThreads, err = configInt(d, "max_threads", p.MaxThreads, 1, 64); err != nil {
		return p, err
	}
	defaultThreads := min(4, p.MaxThreads)
	if p.DefaultThreads, err = configInt(d, "default_threads", defaultThreads, 1, 64); err != nil {
		return p, err
	}
	if p.DefaultThreads > p.MaxThreads {
		return p, inputErr("default_threads exceeds max_threads")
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
			return p, inputErr("allowed_hosts must be an array")
		}
	}
	for _, v := range p.Hosts {
		h, ok := v.(string)
		if !ok || h == "" || strings.ContainsAny(h, "/:@ ") {
			return p, inputErr("invalid allowed host")
		}
	}
	if p.ClearState, err = configBool(cleanup, "clear_state_on_success", true); err != nil {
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
	p.Log = defaultLog()
	l, n, h := section(core, "logging"), section(core, "network"), section(core, "host")
	for _, key := range []struct {
		name string
		dst  *bool
	}{
		{"enabled", &p.Log.Enabled},
		{"delete_on_success", &p.Log.DeleteOnSuccess},
		{"remove_info_on_failure", &p.Log.RemoveInfoOnFailure},
		{"record_heartbeat", &p.Log.RecordHeartbeat},
		{"console_output", &p.Log.Console},
	} {
		if *key.dst, err = configBool(l, key.name, *key.dst); err != nil {
			return p, err
		}
	}
	for _, x := range []struct {
		m           map[string]any
		k           string
		ptr         *int
		def, lo, hi int
	}{
		{h, "heartbeat_seconds", &p.Heartbeat, 0, 0, 3600}, {h, "write_seconds", &p.WriteTimeout, 5, 1, 120}, {n, "connect_seconds", &p.Connect, 10, 1, 600}, {n, "header_seconds", &p.Header, 15, 1, 600}, {n, "metadata_seconds", &p.Metadata, 30, 1, 600}, {n, "stall_seconds", &p.Stall, 15, 1, 600}} {
		if *x.ptr, err = configInt(x.m, x.k, x.def, x.lo, x.hi); err != nil {
			return p, err
		}
	}
	if p.Agent, err = optionalString(n, "user_agent"); err != nil || len(p.Agent) > 256 || strings.IndexFunc(p.Agent, func(r rune) bool { return r < 32 || r > 126 }) >= 0 {
		return p, inputErr("invalid user_agent")
	}
	if p.Agent == "" {
		p.Agent = "GoUpdateCore/" + version
	}
	if p.Sidecar, err = configBool(s, "auto_sha256", false); err != nil {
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
		return "", inputErr("%s must be a string", key)
	}
	return s, nil
}
func resolveParams(user, explicit map[string]any, p corePolicy) (taskParams, error) {
	var out taskParams
	if keys := section(user, "trusted_manifest_keys"); keys != nil {
		for id, value := range keys {
			encoded, ok := value.(string)
			if !ok || id == "" {
				return out, inputErr("invalid trusted key")
			}
			raw, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil || len(raw) != 32 {
				return out, inputErr("trusted Ed25519 key must decode to 32 bytes")
			}
		}
	}
	if raw, present := user["trusted_manifest_keys"]; present {
		if _, ok := raw.(map[string]any); !ok {
			return out, inputErr("trusted_manifest_keys must be an object")
		}
	}
	out.TrustedManifestKeys = section(user, "trusted_manifest_keys")
	if err := checkKeys(explicit, "task", "url", "filename", "asset_pattern", "threads", "current_version", "target_version", "expected_sha256", "manifest_url", "latest_version", "version_source", "version_location", "version_json_key"); err != nil {
		return out, err
	}
	defaults := section(user, "defaults")
	fields := []struct {
		key string
		dst *string
	}{{"url", &out.URL}, {"filename", &out.Filename}, {"asset_pattern", &out.AssetPattern}, {"current_version", &out.CurrentVersion}, {"target_version", &out.TargetVersion}, {"expected_sha256", &out.ExpectedSHA256}, {"manifest_url", &out.ManifestURL}}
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
			return out, inputErr("version.location required for selected source")
		}
	default:
		return out, inputErr("unsupported version.source")
	}
	if out.VersionSource == "json" || out.VersionSource == "txt" {
		location := out.VersionLocation
		if strings.HasPrefix(location, "http://") || strings.HasPrefix(location, "https://") {
			if err := safeURLPolicy(location, p.Hosts, p.HTTPS, p.AllowPrivate); err != nil {
				return out, fmt.Errorf("version.location: %w", err)
			}
		} else if strings.Contains(location, "://") || !filepath.IsAbs(location) && (filepath.Clean(location) == ".." || strings.HasPrefix(filepath.Clean(location), ".."+string(filepath.Separator))) {
			return out, inputErr("invalid version.location")
		}
	}
	if out.VersionSource == "github_release" && out.VersionLocation != "" {
		if err := safeURLPolicy(out.VersionLocation, p.Hosts, p.HTTPS, p.AllowPrivate); err != nil {
			return out, fmt.Errorf("version.location: %w", err)
		}
		if _, ok, err := parseReleaseURL(out.VersionLocation); err != nil || !ok {
			return out, inputErr("version.location must be a GitHub Release page or API URL")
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
			return out, inputErr("expected_sha256 must be 64 hex digits")
		}
	}
	if out.URL == "" && out.ManifestURL == "" && out.ExpectedSHA256 != "" {
		return out, inputErr("expected_sha256 requires a default URL")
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
		if err := validResourceName(out.Filename); err != nil {
			return out, err
		}
	}
	if out.URL != "" && out.ManifestURL != "" {
		return out, inputErr("choose URL or manifest_url")
	}
	return out, nil
}
