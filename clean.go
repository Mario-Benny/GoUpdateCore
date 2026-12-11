package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

type cleanResult struct {
	Paths  []string `json:"paths"`
	Bytes  int64    `json:"bytes"`
	DryRun bool     `json:"dry_run"`
}

var taskDirPattern = regexp.MustCompile(`^task_[0-9a-f]{16}$`)
var partNamePattern = regexp.MustCompile(`^part_[0-9]{2}$`)
var taskLogPattern = regexp.MustCompile(`^task_[0-9a-f]{32}\.jsonl$`)

func cacheSize(path string) (int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return 0, errors.New("cache link refused")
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
func validTaskCache(path string, legacy bool) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false, errors.New("unsafe task cache path")
	}
	stateName := "resume.json"
	if legacy {
		stateName = "state.json"
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return false, err
	}
	staleWrite := false
	for _, entry := range entries {
		name := entry.Name()
		if name == stateName+".new" {
			staleWrite = true
		}
		if name != stateName && name != stateName+".new" && name != "merged.tmp" && !partNamePattern.MatchString(name) {
			return false, fmt.Errorf("unknown task cache entry %q", name)
		}
		entryInfo, err := os.Lstat(filepath.Join(path, name))
		if err != nil {
			return false, err
		}
		if !entryInfo.Mode().IsRegular() {
			return false, errors.New("task cache contains a link or directory")
		}
	}
	resume, err := readResume(filepath.Join(path, stateName))
	if err != nil || resume.Schema != 1 || resume.Asset.URL == "" || resume.Asset.Size <= 0 || resume.Threads < 1 || resume.Threads > 32 {
		return false, nil
	}
	if resume.ETag == "" {
		return false, nil
	}
	for i := 0; i < resume.Threads; i++ {
		part := filepath.Join(path, fmt.Sprintf("part_%02d", i))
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
	return !staleWrite, nil
}
func runClean(root string, all, dry bool) (cleanResult, error) {
	result := cleanResult{Paths: []string{}, DryRun: dry}
	downloadRoot := filepath.Join(root, "download")
	info, err := os.Lstat(downloadRoot)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return result, errors.New("download directory is unsafe")
	}
	err = withTryFileLock(filepath.Join(downloadRoot, ".download.lock"), func() error {
		var candidates []string
		temp := filepath.Join(downloadRoot, "temp")
		if tempInfo, err := os.Lstat(temp); err == nil {
			if !tempInfo.IsDir() || tempInfo.Mode()&os.ModeSymlink != 0 {
				return errors.New("download temp is unsafe")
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
				valid, err := validTaskCache(candidate, false)
				if err != nil {
					return err
				}
				if all || !valid {
					candidates = append(candidates, candidate)
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if all {
			entries, err := os.ReadDir(downloadRoot)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if !taskDirPattern.MatchString(entry.Name()) {
					continue
				}
				candidate := filepath.Join(downloadRoot, entry.Name())
				if _, err := validTaskCache(candidate, true); err != nil {
					return err
				}
				candidates = append(candidates, candidate)
			}
		}
		statePath := filepath.Join(downloadRoot, "state.json")
		if _, err := os.Lstat(statePath); err == nil {
			if all {
				candidates = append(candidates, statePath)
			} else if state, stateErr := readDownloadState(root); stateErr != nil || state["status"] == "completed" {
				candidates = append(candidates, statePath)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if all {
			recovery := filepath.Join(downloadRoot, "state_recovery.log")
			if info, err := os.Lstat(recovery); err == nil {
				if !info.Mode().IsRegular() {
					return errors.New("state recovery log is unsafe")
				}
				candidates = append(candidates, recovery)
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			logs := filepath.Join(root, "logs")
			if logInfo, err := os.Lstat(logs); err == nil {
				if !logInfo.IsDir() || logInfo.Mode()&os.ModeSymlink != 0 {
					return errors.New("logs directory is unsafe")
				}
				entries, err := os.ReadDir(logs)
				if err != nil {
					return err
				}
				for _, entry := range entries {
					name := entry.Name()
					if name == "runtime.jsonl" || name == "runtime.jsonl.1" || taskLogPattern.MatchString(name) {
						candidates = append(candidates, filepath.Join(logs, name))
					}
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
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
				if err = os.RemoveAll(path); err != nil {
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
