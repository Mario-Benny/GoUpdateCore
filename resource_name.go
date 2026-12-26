package main

import (
	"errors"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

func validResourceName(name string, _ corePolicy) error {
	if !utf8.ValidString(name) || !filepath.IsLocal(name) || filepath.Base(name) != name || strings.ContainsAny(name, "/\\") || name == "." || !platformName(name) {
		return errors.New("unsafe resource filename")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errors.New("unsafe resource filename")
		}
	}
	return nil
}
