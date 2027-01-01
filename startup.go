package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const configSchema = 5

// resolveExecutable is a test seam for locating the running core binary.
var resolveExecutable = os.Executable

// executableRoot returns the directory that contains the running core binary.
// Runtime data always lives beside the executable regardless of the caller's
// working directory. Chinese characters and spaces need no special handling.
func executableRoot() (string, error) {
	exe, err := resolveExecutable()
	if err != nil || exe == "" {
		return "", fmt.Errorf("%w: cannot locate executable: %v", errFile, err)
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", tagErr(errFile, "cannot resolve executable path: %v", err)
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return "", fmt.Errorf("%w: cannot resolve executable path: %v", errFile, err)
	}
	return filepath.Dir(filepath.Clean(abs)), nil
}

// checkWritableRoot verifies the fixed runtime directory is writable without
// elevating privileges or falling back to another directory.
func checkWritableRoot(root string) error {
	f, err := os.CreateTemp(root, ".goupdate-write-test-*")
	if err != nil {
		return fmt.Errorf("%w: runtime directory is not writable: %s: %v", errFile, root, err)
	}
	name := f.Name()
	closeErr := f.Close()
	removeErr := os.Remove(name)
	if closeErr != nil {
		return fmt.Errorf("%w: runtime directory is not writable: %s: %v", errFile, root, closeErr)
	}
	if removeErr != nil {
		return fmt.Errorf("%w: runtime directory probe cleanup failed: %s: %v", errFile, root, removeErr)
	}
	return nil
}

func resolveDataRoot() (string, error) {
	root, err := executableRoot()
	if err != nil {
		return "", err
	}
	if err := checkExistingDir(root); err != nil {
		return "", err
	}
	for _, name := range []string{"data", "download", "download/temp", "logs"} {
		if err := checkExistingDir(filepath.Join(root, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	if err := checkWritableRoot(root); err != nil {
		return "", err
	}
	return root, nil
}

func usage() string {
	return "GoUpdateCore v" + version + " — update and resource download core\nCommands: version [--json], init, validate, check, download, clean, serve --stdio\nRuntime data is stored beside the executable (data/, download/, logs/).\n"
}

func initConfig(root string) ([]string, error) {
	for _, dir := range []string{filepath.Join(root, "data"), filepath.Join(root, "download"), filepath.Join(root, "download", "temp")} {
		if err := safeDir(dir); err != nil {
			return nil, err
		}
	}
	user := map[string]any{"schema_version": configSchema, "defaults": map[string]any{
		"url": "", "filename": "", "asset_pattern": "",
		"target_version": "", "expected_sha256": "", "manifest_url": ""},
		"trusted_manifest_keys": map[string]string{},
		"version":               map[string]any{"current_version": "", "latest_version": "", "source": "manual", "location": "", "json_key": "version"}}
	core := map[string]any{"schema_version": configSchema,
		"download": map[string]any{"default_threads": 4, "max_threads": 32,
			"retry_count": 3, "max_file_size_mb": 2048},
		"security": map[string]any{"auto_sha256": false, "require_https": true, "require_sha256": false, "verify_etag": true,
			"signature_required": false, "allow_private_hosts": false, "allowed_hosts": []string{}},
		"network": map[string]any{"proxy_mode": "system", "proxy_url": "", "user_agent": "", "connect_seconds": 10, "header_seconds": 15, "metadata_seconds": 30, "stall_seconds": 15},
		"host":    map[string]any{"heartbeat_seconds": 0, "write_seconds": 5},
		"logging": map[string]any{"enabled": true, "delete_on_success": true, "remove_info_on_failure": true, "record_heartbeat": true, "console_output": false},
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
			if _, err := readBounded(path); err != nil {
				return created, err
			}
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
