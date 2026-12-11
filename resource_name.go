package main

import (
	"errors"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"
)

var defaultExtensions = []string{".exe", ".msi", ".msix", ".msixbundle", ".app", ".dmg", ".pkg", ".apk", ".deb", ".rpm", ".appimage", ".zip", ".7z", ".tar.gz"}

// validResourceName checks Windows path safety independently of type policy.
func validResourceName(name string, p corePolicy) error {
	if name == "" || name == "." || name == ".." || filepath.IsAbs(name) || filepath.VolumeName(name) != "" || filepath.Base(name) != name ||
		strings.ContainsAny(name, `\/:*?"<>|`) || strings.TrimRight(name, " .") != name || len(utf16.Encode([]rune(name))) > 255 {
		return errors.New("unsafe resource filename")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errors.New("unsafe resource filename")
		}
	}
	stem := strings.ToUpper(strings.TrimRight(strings.SplitN(name, ".", 2)[0], " ."))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return errors.New("reserved Windows filename")
	}
	runes := []rune(stem)
	if len(runes) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && strings.ContainsRune("123456789¹²³", runes[3]) {
		return errors.New("reserved Windows filename")
	}
	if p.StrictType {
		for _, ext := range p.Extensions {
			if strings.HasSuffix(strings.ToLower(name), strings.ToLower(ext)) {
				return nil
			}
		}
		return errors.New("resource extension is not allowed")
	}
	return nil
}
