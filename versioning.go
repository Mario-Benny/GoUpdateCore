package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"strings"
)

func number(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		value, err := n.Int64()
		return value, err == nil && value > 0
	case float64:
		if n <= 0 || n != float64(int64(n)) {
			return 0, false
		}
		return int64(n), true
	case int64:
		return n, n > 0
	case int:
		return int64(n), n > 0
	}
	return 0, false
}

var versionPattern = regexp.MustCompile(`(?i)^v?([0-9]+(?:\.[0-9]+)*)(?:-?(alpha|beta|rc)(?:[.-]?([0-9]+))?)?(?:\+[a-z0-9-]+(?:\.[a-z0-9-]+)*)?$`)

type parsedVersion struct {
	parts [64]string
	pre   []string
}

func parseVersion(raw string) (parsedVersion, error) {
	var v parsedVersion
	if len(raw) > 256 {
		return v, errors.New("version too long")
	}
	m := versionPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return v, errors.New("unsupported version")
	}
	parts := strings.Split(m[1], ".")
	if len(parts) > len(v.parts) {
		return v, errors.New("too many version segments")
	}
	for i, s := range parts {
		v.parts[i] = strings.TrimLeft(s, "0")
	}
	if m[2] != "" {
		v.pre = []string{strings.ToLower(m[2]), strings.TrimLeft(m[3], "0")}
	}
	return v, nil
}
func allDigits(value string) bool {
	for _, c := range value {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// Compare decimal segments without integer conversion.
func compareVersions(a, b string) (int, error) {
	left, err := parseVersion(a)
	if err != nil {
		return 0, fmt.Errorf("latest version: %w", err)
	}
	right, err := parseVersion(b)
	if err != nil {
		return 0, fmt.Errorf("current version: %w", err)
	}
	for i := range left.parts {
		if d := len(left.parts[i]) - len(right.parts[i]); d > 0 {
			return 1, nil
		} else if d < 0 {
			return -1, nil
		}
		if left.parts[i] > right.parts[i] {
			return 1, nil
		}
		if left.parts[i] < right.parts[i] {
			return -1, nil
		}
	}
	if len(left.pre) == 0 && len(right.pre) > 0 {
		return 1, nil
	}
	if len(right.pre) == 0 && len(left.pre) > 0 {
		return -1, nil
	}
	for i := 0; i < len(left.pre) && i < len(right.pre); i++ {
		a, b := left.pre[i], right.pre[i]
		if a == b {
			continue
		}
		aNum, bNum := allDigits(a), allDigits(b)
		if aNum && bNum {
			if len(a) > len(b) || len(a) == len(b) && a > b {
				return 1, nil
			}
			return -1, nil
		}
		if aNum {
			return -1, nil
		}
		if bNum || a > b {
			return 1, nil
		}
		return -1, nil
	}
	if len(left.pre) > len(right.pre) {
		return 1, nil
	}
	if len(left.pre) < len(right.pre) {
		return -1, nil
	}
	return 0, nil
}

func isNewer(remote, current string) (bool, error) {
	order, err := compareVersions(remote, current)
	return order > 0, err
}
