package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func updateState(root string, patch map[string]any) error {
	return withStateLock(root, func() error {
		path := filepath.Join(root, "download", "state.json")
		state := map[string]any{"schema_version": 2}
		b, e := os.ReadFile(path)
		if e == nil {
			if e = json.Unmarshal(b, &state); e != nil {
				quarantine := fmt.Sprintf("%s.corrupt.%d", path, time.Now().UnixNano())
				if moveErr := os.Rename(path, quarantine); moveErr != nil {
					return fmt.Errorf("corrupt state: %w; quarantine: %v", e, moveErr)
				}
				state = map[string]any{"schema_version": 2}
				if log, e := os.OpenFile(filepath.Join(root, "download", "state_recovery.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); e == nil {
					log.Write([]byte(quarantine + "\n"))
					log.Close()
				}
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		if state["schema_version"] != float64(2) && state["schema_version"] != 2 {
			return errors.New("unsupported state schema")
		}
		for k, v := range patch {
			state[k] = v
		}
		return atomicJSON(path, state)
	})
}
func readDownloadState(root string) (map[string]any, error) {
	path := filepath.Join(root, "download", "state.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{"schema_version": 2, "status": "idle"}, nil
	}
	if err != nil {
		return nil, err
	}
	var state map[string]any
	if err = json.Unmarshal(b, &state); err != nil {
		return nil, fmt.Errorf("corrupt download state: %w", err)
	}
	if state["schema_version"] != float64(2) {
		return nil, errors.New("unsupported download state schema")
	}
	return state, nil
}
func clearDownloadState(root string) error {
	return withStateLock(root, func() error {
		err := os.Remove(filepath.Join(root, "download", "state.json"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	})
}
