package main

import (
	"bytes"
	"encoding/json"
	"strings"
)

// canonicalManifest matches Python json.dumps(sort_keys=True,separators=(",",":"),ensure_ascii=False)
// for the manifest schema's strings, integers, booleans, arrays and objects.
func canonicalManifest(m map[string]any) ([]byte, error) {
	copy := make(map[string]any, len(m))
	for k, v := range m {
		if k != "signature" {
			copy[k] = v
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(copy); err != nil {
		return nil, err
	}
	b := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	b = []byte(unescapeSeparators(string(b)))
	return b, nil
}

func unescapeSeparators(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '\\' && i+6 <= len(s) && (s[i:i+6] == `\u2028` || s[i:i+6] == `\u2029`) {
			slashes := 0
			for j := i - 1; j >= 0 && s[j] == '\\'; j-- {
				slashes++
			}
			if slashes%2 == 0 {
				if s[i+5] == '8' {
					out.WriteRune('\u2028')
				} else {
					out.WriteRune('\u2029')
				}
				i += 6
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}
