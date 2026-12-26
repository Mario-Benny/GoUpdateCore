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
func validTaskCache(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false, errors.New("unsafe task cache path")
	}
	stateName := "resume.json"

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
				return errors.New("unsafe state path")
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
					if name != "resume.json" && name != "merged.tmp" && name != "resume.json.new" && !partNamePattern.MatchString(name) {
						return errors.New("unexpected cache entry")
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
