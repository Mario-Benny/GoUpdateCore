package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const configSchema = 3

func defaultDataRoot() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cannot resolve user config directory: %w", err)
	}
	return filepath.Join(base, "GoUpdateCore"), nil
}
func resolveDataRoot(input string) (string, error) {
	if input == "" {
		return defaultDataRoot()
	}
	root, err := filepath.Abs(input)
	if err != nil {
		return "", fmt.Errorf("invalid data root: %w", err)
	}
	return filepath.Clean(root), nil
}
func usage() string {
	return "GoUpdateCore v" + version + " — update and resource download core\nCommands: version, init, validate, check, download, clean, serve --stdio\nUse --data-root PATH to select a data directory.\n"
}
func initConfig(root string) ([]string, error) {
	for _, dir := range []string{filepath.Join(root, "data"), filepath.Join(root, "download", "temp")} {
		if err := safeDir(dir); err != nil {
			return nil, err
		}
	}
	user := map[string]any{"schema_version": configSchema, "defaults": map[string]any{
		"url": "", "destination": "", "filename": "", "asset_pattern": "",
		"target_version": "", "expected_sha256": "", "manifest_url": ""},
		"version": map[string]any{"current_version": "", "latest_version": "", "source": "manual", "location": "", "json_key": "version"}}
	core := map[string]any{"schema_version": configSchema,
		"download": map[string]any{"default_threads": 4, "max_threads": 32,
			"retry_count": 3, "max_file_size_mb": 2048},
		"security": map[string]any{"auto_sha256": false, "require_https": true, "require_sha256": false, "verify_etag": true,
			"signature_required": false, "allow_private_hosts": false, "allowed_hosts": []string{}, "trusted_manifest_keys": map[string]string{}},
		"network": map[string]any{"proxy_mode": "system", "proxy_url": "", "user_agent": "", "connect_seconds": 10, "header_seconds": 15, "metadata_seconds": 30, "stall_seconds": 15},
		"host":    map[string]any{"heartbeat_seconds": 0, "write_seconds": 5},
		"logging": map[string]any{"enabled": true, "level": "INFO", "file": true, "console": false, "max_mb": 10, "max_files": 5, "max_total_mb": 100, "clear_on_success": true, "clear_on_failure": false},
		"update":  map[string]any{"auto_check": true, "auto_download": false},
		"cleanup": map[string]any{"clear_state_on_success": true, "clear_temp_on_success": true}}
	var created []string
	for _, item := range []struct {
		name  string
		value any
	}{{"userdata.json", user}, {"coredata.json", core}} {
		path := filepath.Join(root, "data", item.name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return created, err
		}
		b, err := json.MarshalIndent(item.value, "", "  ")
		if err == nil {
			_, err = f.Write(append(b, '\n'))
		}
		closeErr := f.Close()
		if err != nil {
			return created, err
		}
		if closeErr != nil {
			return created, closeErr
		}
		created = append(created, path)
	}
	return created, nil
}
func validateDetailed(root string) error { _, _, err := loadConfig(root); return err }
