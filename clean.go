package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type cleanResult struct {
	Paths  []string `json:"paths"`
	Bytes  int64    `json:"bytes"`
	DryRun bool     `json:"dry_run"`
}

var taskDirPattern = regexp.MustCompile(`^task_[0-9a-f]{16}$`)
var partNamePattern = regexp.MustCompile(`^part_[0-9]{2}\.part$`)
var stateWritePattern = regexp.MustCompile(`^\.state-[0-9]+\.tmp$`)
var stateCorruptPattern = regexp.MustCompile(`^state\.json\.corrupt\.[0-9]+$`)

func cacheSize(path string) (int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if redirected(info) {
		return 0, tagErr(errFile, "cache link refused")
	}
	if !info.IsDir() {
		return info.Size(), nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, entry := range entries {
		size, err := cacheSize(filepath.Join(path, entry.Name()))
		if err != nil {
			return 0, err
		}
		total += size
	}
	return total, nil
}
func validTaskCache(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if !info.IsDir() || redirected(info) {
		return false, tagErr(errFile, "unsafe task cache path")
	}
	stateName := "resume.json"

	entries, err := os.ReadDir(path)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name != stateName && !stateWritePattern.MatchString(name) && name != "merged.tmp" && !partNamePattern.MatchString(name) {
			return false, tagErr(errFile, "unknown task cache entry %q", name)
		}
		entryInfo, err := os.Lstat(filepath.Join(path, name))
		if err != nil {
			return false, err
		}
		if !entryInfo.Mode().IsRegular() || redirected(entryInfo) {
			return false, tagErr(errFile, "task cache contains a link or directory")
		}
	}
	resume, err := readResume(filepath.Join(path, stateName))
	if err != nil && !errors.Is(err, errCorruptResume) {
		return false, err
	}
	if err != nil || resume.Schema != 1 || resume.Asset.URL == "" || resume.Asset.Size <= 0 || resume.Threads < 1 || resume.Threads > 64 || resume.Asset.Size > 1<<40 {
		return false, nil
	}
	if resume.ETag == "" {
		return false, nil
	}
	for i := 0; i < resume.Threads; i++ {
		part := filepath.Join(path, fmt.Sprintf("part_%02d.part", i))
		info, err := os.Lstat(part)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		bound := resume.Asset.Size*int64(i+1)/int64(resume.Threads) - resume.Asset.Size*int64(i)/int64(resume.Threads)
		if info.Size() > bound {
			return false, nil
		}
	}
	return true, nil
}

// taskCacheDelivered reports whether a complete Range task cache can be
// reliably attributed to a file that was already published. Evidence required:
// a valid resume state, no merged.tmp (the merge result is moved by publish),
// every expected part complete at its exact boundary, and an existing regular
// final file with the recorded size and, when configured, matching SHA-256.
// A missing state.json or an unlisted directory is never treated as proof.
func taskCacheDelivered(path, downloadRoot string) (bool, error) {
	resume, err := readResume(filepath.Join(path, "resume.json"))
	if err != nil || resume.Schema != 1 || resume.Asset.Name == "" || resume.Asset.Size <= 0 || resume.Threads < 1 || resume.Threads > 64 || resume.Asset.Size > 1<<40 {
		return false, nil
	}
	if !validStrongETag(resume.ETag) || resume.Asset.URL == "" {
		return false, nil
	}
	if err := validResourceName(resume.Asset.Name); err != nil {
		return false, nil
	}
	if err := validateExpectedHash(resume.Asset.SHA256, true); err != nil {
		return false, nil
	}
	if _, err := os.Lstat(filepath.Join(path, "merged.tmp")); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	for i := 0; i < resume.Threads; i++ {
		start := resume.Asset.Size * int64(i) / int64(resume.Threads)
		end := resume.Asset.Size*int64(i+1)/int64(resume.Threads) - 1
		bound := end - start + 1
		info, err := os.Lstat(filepath.Join(path, fmt.Sprintf("part_%02d.part", i)))
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.Mode().IsRegular() || redirected(info) || info.Size() != bound {
			return false, nil
		}
	}
	final := filepath.Join(downloadRoot, resume.Asset.Name)
	info, err := os.Lstat(final)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || redirected(info) || info.Size() != resume.Asset.Size {
		return false, nil
	}
	digest, err := verifyDigest(context.Background(), final, resume.Asset)
	if err != nil || !strings.EqualFold(digest, resume.Asset.SHA256) {
		return false, nil
	}
	return true, nil
}

func removeTaskCache(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || redirected(info) {
		return tagErr(errFile, "unsafe task cache path")
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, item := range entries {
		name := item.Name()
		if name != "resume.json" && name != "merged.tmp" && !stateWritePattern.MatchString(name) && !partNamePattern.MatchString(name) {
			return tagErr(errFile, "unexpected cache entry")
		}
		entryInfo, err := os.Lstat(filepath.Join(path, name))
		if err != nil {
			return err
		}
		if !entryInfo.Mode().IsRegular() || redirected(entryInfo) {
			return tagErr(errFile, "unsafe cache entry")
		}
		if err := os.Remove(filepath.Join(path, name)); err != nil {
			return err
		}
	}
	return os.Remove(path)
}

// sweepDeliveredTaskCaches removes only caches proven to have completed
// publication. The caller must hold the shared download lock.
func sweepDeliveredTaskCaches(root string) ([]string, error) {
	downloadRoot := filepath.Join(root, "download")
	temp := filepath.Join(downloadRoot, "temp")
	tempInfo, err := os.Lstat(temp)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !tempInfo.IsDir() || redirected(tempInfo) {
		return nil, tagErr(errFile, "download temp is unsafe")
	}
	entries, err := os.ReadDir(temp)
	if err != nil {
		return nil, err
	}
	var cleaned []string
	for _, entry := range entries {
		if !taskDirPattern.MatchString(entry.Name()) {
			continue
		}
		candidate := filepath.Join(temp, entry.Name())
		valid, err := validTaskCache(candidate)
		if err != nil {
			return cleaned, err
		}
		if !valid {
			continue
		}
		delivered, err := taskCacheDelivered(candidate, downloadRoot)
		if err != nil {
			return cleaned, err
		}
		if !delivered {
			continue
		}
		if err := removeTaskCache(candidate); err != nil {
			return cleaned, err
		}
		cleaned = append(cleaned, candidate)
	}
	return cleaned, nil
}

func runClean(root string, all, dry bool) (cleanResult, error) {
	return runCleanWithPolicy(root, all, dry, true)
}

func runCleanWithPolicy(root string, all, dry, clearTempOnSuccess bool) (cleanResult, error) {
	result := cleanResult{Paths: []string{}, DryRun: dry}
	downloadRoot := filepath.Join(root, "download")
	err := checkExistingDir(downloadRoot)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	err = withTryFileLock(filepath.Join(downloadRoot, ".download.lock"), func() error {
		var candidates []string
		temp := filepath.Join(downloadRoot, "temp")
		if tempInfo, err := os.Lstat(temp); err == nil {
			if !tempInfo.IsDir() || redirected(tempInfo) {
				return tagErr(errFile, "download temp is unsafe")
			}
			entries, err := os.ReadDir(temp)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if !taskDirPattern.MatchString(entry.Name()) {
					continue
				}
				candidate := filepath.Join(temp, entry.Name())
				valid, err := validTaskCache(candidate)
				if err != nil {
					return err
				}
				delivered, err := taskCacheDelivered(candidate, downloadRoot)
				if err != nil {
					return err
				}
				if all || !valid || delivered && clearTempOnSuccess {
					candidates = append(candidates, candidate)
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		statePath := filepath.Join(downloadRoot, "state.json")
		if _, err := os.Lstat(statePath); err == nil {
			if st, e := os.Lstat(statePath); e != nil || !st.Mode().IsRegular() || redirected(st) {
				return tagErr(errFile, "unsafe state path")
			}
			state, stateErr := readDownloadState(root)
			if stateErr != nil && !errors.Is(stateErr, errCorruptState) {
				return stateErr
			}
			if all || stateErr != nil || state["status"] == "completed" {
				candidates = append(candidates, statePath)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		// M8: only strictly named core-produced quarantine files directly in
		// download/ are eligible, and only for clean --all.
		if all {
			entries, err := os.ReadDir(downloadRoot)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if !stateCorruptPattern.MatchString(entry.Name()) && !stateWritePattern.MatchString(entry.Name()) {
					continue
				}
				candidate := filepath.Join(downloadRoot, entry.Name())
				info, err := os.Lstat(candidate)
				if err != nil {
					return err
				}
				if !info.Mode().IsRegular() || redirected(info) {
					return tagErr(errFile, "unsafe corrupt state quarantine path")
				}
				candidates = append(candidates, candidate)
			}
		}
		for _, path := range candidates {
			size, err := cacheSize(path)
			if err != nil {
				return err
			}
			result.Paths = append(result.Paths, path)
			result.Bytes += size
			if dry {
				continue
			}
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			if info.IsDir() {
				if err = removeTaskCache(path); err != nil {
					return err
				}
			} else {
				if err = os.Remove(path); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return result, err
}
