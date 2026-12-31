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
func runClean(root string, all, dry bool) (cleanResult, error) {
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
				if all || !valid {
					candidates = append(candidates, candidate)
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		statePath := filepath.Join(downloadRoot, "state.json")
		if _, err := os.Lstat(statePath); err == nil {
			if st, e := os.Lstat(statePath); e != nil || !st.Mode().IsRegular() {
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
				entries, e := os.ReadDir(path)
				if e != nil {
					return e
				}
				for _, item := range entries {
					name := item.Name()
					if name != "resume.json" && name != "merged.tmp" && !stateWritePattern.MatchString(name) && !partNamePattern.MatchString(name) {
						return tagErr(errFile, "unexpected cache entry")
					}
					if err = os.Remove(filepath.Join(path, name)); err != nil {
						return err
					}
				}
				if err = os.Remove(path); err != nil {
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
