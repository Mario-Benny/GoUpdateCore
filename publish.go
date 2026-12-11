package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var publishLink = os.Link
var publishRemove = os.Remove

func publishVerified(source, final string, a asset) error {
	if _, err := os.Lstat(final); err == nil {
		return errors.New("output file already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// The caller has verified source and holds the download lock. A hard link
	// publishes those exact bytes without another full copy on the same volume.
	if err := publishLink(source, final); err == nil {
		if verifyErr := verifyFile(final, a); verifyErr != nil {
			if cleanupErr := os.Remove(final); cleanupErr != nil {
				return fmt.Errorf("linked output verification failed: %w; rollback failed: %v", verifyErr, cleanupErr)
			}
			return fmt.Errorf("linked output verification failed: %w", verifyErr)
		}
		// Unlink the cache name so a later retry cannot truncate the published
		// inode through merged.tmp or part_00.
		if cleanupErr := publishRemove(source); cleanupErr != nil {
			if rollbackErr := os.Remove(final); rollbackErr != nil {
				return fmt.Errorf("cache unlink failed: %w; rollback failed: %v", cleanupErr, rollbackErr)
			}
			return fmt.Errorf("cache unlink failed: %w", cleanupErr)
		}
		return nil
	} else if _, exists := os.Lstat(final); exists == nil {
		return errors.New("output file already exists")
	}
	// Cross-volume links and filesystems without hard-link support use the
	// original verified copy path. Never replace an existing target.
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	temp := filepath.Join(filepath.Dir(final), ".goupdate-"+hex.EncodeToString(nonce[:])+".tmp")
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(temp)
	_, copyErr := io.Copy(output, input)
	syncErr := output.Sync()
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err = verifyFile(temp, a); err != nil {
		return fmt.Errorf("copied output verification: %w", err)
	}
	// The temporary file is on the destination volume. Link is atomic and refuses an existing target.
	if err = os.Link(temp, final); err != nil {
		if _, present := os.Lstat(final); present == nil {
			return errors.New("output file already exists")
		}
		return fmt.Errorf("atomic no-overwrite publish unavailable: %w", err)
	}
	return nil
}

func migrateLegacyParts(root, dir string, a asset, threads int) error {
	old := filepath.Join(root, filepath.Base(dir))
	info, err := os.Lstat(old)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("legacy resume path is unsafe; preserved")
	}
	if _, err = os.Lstat(dir); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	state, err := readResume(filepath.Join(old, "state.json"))
	if err == nil && state.Schema == 1 && identity(state.Asset, a) && state.Threads != threads {
		// Preserve the old parts. The caller will create fresh parts under temp/.
		return nil
	}
	if err != nil || state.Schema != 1 || !identity(state.Asset, a) || state.Threads != threads || state.ETag == "" {
		return errors.New("legacy resume identity cannot be confirmed; preserved")
	}
	for i := 0; i < threads; i++ {
		part := filepath.Join(old, fmt.Sprintf("part_%02d", i))
		partInfo, err := os.Lstat(part)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		length := a.Size*int64(i+1)/int64(threads) - a.Size*int64(i)/int64(threads)
		if !partInfo.Mode().IsRegular() || partInfo.Size() > length {
			return errors.New("legacy resume part is unsafe; preserved")
		}
	}
	entries, err := os.ReadDir(old)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "state.json" || strings.HasPrefix(name, "part_") {
			continue
		}
		return errors.New("legacy resume contains unknown files; preserved")
	}
	if err = os.Rename(old, dir); err != nil {
		return err
	}
	if err = os.Rename(filepath.Join(dir, "state.json"), filepath.Join(dir, "resume.json")); err != nil {
		_ = os.Rename(dir, old)
		return fmt.Errorf("legacy resume migration failed: %w", err)
	}
	return nil
}
