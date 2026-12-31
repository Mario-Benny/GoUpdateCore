package main

import (
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

func validResourceName(name string) error {
	if !utf8.ValidString(name) || !filepath.IsLocal(name) || filepath.Base(name) != name || strings.ContainsAny(name, "/\\") || name == "." || !platformName(name) {
		return inputErr("unsafe resource filename")
	}
	lower := strings.ToLower(name)
	if lower == "temp" || lower == "state.json" || lower == ".state.lock" || lower == ".download.lock" || strings.HasPrefix(lower, ".state-") || stateCorruptPattern.MatchString(lower) {
		return inputErr("reserved resource filename")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return inputErr("unsafe resource filename")
		}
	}
	return nil
}
