package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	// The temporary file is on the destination volume. A hard link is atomic
	// and refuses an existing target; on filesystems without hard-link support
	// publishMove uses a no-replace atomic move instead.
	if err = publishLink(temp, final); err != nil {
		if _, present := os.Lstat(final); present == nil {
			return errors.New("output file already exists")
		}
		if err = publishMove(temp, final); err != nil {
			if _, present := os.Lstat(final); present == nil {
				return errors.New("output file already exists")
			}
			return fmt.Errorf("atomic no-overwrite publish unavailable: %w", err)
		}
	}
	return nil
}
