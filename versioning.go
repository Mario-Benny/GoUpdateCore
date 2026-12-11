package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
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

var semverPattern = regexp.MustCompile(`^[vV]?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$`)

type parsedVersion struct {
	parts [3]uint64
	pre   []string
}

func parseVersion(raw string) (parsedVersion, error) {
	var version parsedVersion
	match := semverPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if match == nil {
		return version, errors.New("unsupported semantic version")
	}
	for i := 0; i < 3; i++ {
		value, err := strconv.ParseUint(match[i+1], 10, 64)
		if err != nil {
			return version, err
		}
		version.parts[i] = value
	}
	if match[4] != "" {
		version.pre = strings.Split(match[4], ".")
		for _, part := range version.pre {
			if part == "" || len(part) > 1 && part[0] == '0' && allDigits(part) {
				return version, errors.New("invalid prerelease identifier")
			}
		}
	}
	return version, nil
}

func allDigits(value string) bool {
	for _, c := range value {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// compareVersions follows SemVer precedence; build metadata does not affect order.
func compareVersions(a, b string) (int, error) {
	left, err := parseVersion(a)
	if err != nil {
		return 0, fmt.Errorf("latest version: %w", err)
	}
	right, err := parseVersion(b)
	if err != nil {
		return 0, fmt.Errorf("current version: %w", err)
	}
	for i := 0; i < 3; i++ {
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
