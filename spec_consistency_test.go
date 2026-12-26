package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type specColumn struct {
	Name string `json:"name"`
	Type string `json:"type"`
}
type specEvent struct {
	Name     string   `json:"name"`
	Required []string `json:"required_fields"`
}
type logSpec struct {
	SchemaVersion int          `json:"schema_version"`
	CoreVersion   string       `json:"core_version"`
	Modules       []string     `json:"modules"`
	Columns       []specColumn `json:"columns"`
	Events        []specEvent  `json:"events"`
}
type codeSpec struct {
	Code     string `json:"code"`
	Category string `json:"category"`
}
type errorSpec struct {
	SchemaVersion int        `json:"schema_version"`
	CoreVersion   string     `json:"core_version"`
	Protocol      int        `json:"protocol_version"`
	Categories    []string   `json:"categories"`
	Codes         []codeSpec `json:"codes"`
	LogOnlyCodes  []codeSpec `json:"log_only_codes"`
}

func TestDiagnosticSpecsMatchSource(t *testing.T) {
	logData, err := os.ReadFile(filepath.Join("docs", "spec", "log_schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ls logSpec
	if err := json.Unmarshal(logData, &ls); err != nil {
		t.Fatal(err)
	}
	errData, err := os.ReadFile(filepath.Join("docs", "spec", "error_codes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var es errorSpec
	if err := json.Unmarshal(errData, &es); err != nil {
		t.Fatal(err)
	}
	if ls.SchemaVersion != logSchema || ls.CoreVersion != version {
		t.Fatalf("log spec version mismatch: %d %s vs %d %s", ls.SchemaVersion, ls.CoreVersion, logSchema, version)
	}
	if es.SchemaVersion != 1 || es.CoreVersion != version || es.Protocol != protocolVersion {
		t.Fatalf("error spec version mismatch: %+v", es)
	}
	if len(ls.Columns) != len(columns) {
		t.Fatalf("column count %d vs %d", len(ls.Columns), len(columns))
	}
	for i, c := range ls.Columns {
		if c.Name != columns[i] {
			t.Fatalf("column %d: %s vs %s", i, c.Name, columns[i])
		}
	}
	modules := map[string]bool{}
	for _, m := range ls.Modules {
		modules[m] = true
	}
	events := map[string]bool{}
	for _, e := range ls.Events {
		prefix, _, ok := strings.Cut(e.Name, "_")
		if !ok {
			t.Fatal("event name must have a module prefix:", e.Name)
		}
		if !modules[prefix] {
			t.Fatal("event module not declared:", e.Name)
		}
		if events[e.Name] {
			t.Fatal("duplicate event", e.Name)
		}
		for _, key := range e.Required {
			if !strings.Contains(" "+strings.Join(columns, " ")+" ", " "+key+" ") {
				t.Fatal("unknown CSV requirement", e.Name, key)
			}
		}
		events[e.Name] = true
	}
	codes := map[string]bool{}
	for _, c := range es.Codes {
		if codes[c.Code] {
			t.Fatal("duplicate code", c.Code)
		}
		codes[c.Code] = true
	}
	for _, c := range es.LogOnlyCodes {
		if codes[c.Code] {
			t.Fatal("duplicate log-only code", c.Code)
		}
		codes[c.Code] = true
	}
	cats := map[string]bool{}
	for _, c := range es.Categories {
		cats[c] = true
	}
	for _, c := range es.Codes {
		if !cats[c.Category] {
			t.Fatal("unknown category", c.Category)
		}
	}
	for _, c := range es.LogOnlyCodes {
		if !cats[c.Category] {
			t.Fatal("unknown log-only category", c.Category)
		}
	}

	emitRe := regexp.MustCompile(`emit\("(?:DEBUG|INFO|WARN|ERROR|FATAL)", "([a-z_]+)"`)
	stageRe := regexp.MustCompile(`stage\("([a-z_]+)"`)
	eventAssignRe := regexp.MustCompile(`event := "([a-z_]+)"`)
	codeRe := regexp.MustCompile(`"(ValueError|Busy|Cancelled|NetworkError|HTTPError|RateLimited|VerificationFailed|DiskFull|FileError|Internal|Retry|HostLost|CorruptState|PostPublishState|PostPublishCleanup)"`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	foundEvents, foundCodes := map[string]bool{}, map[string]bool{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, re := range []*regexp.Regexp{emitRe, stageRe, eventAssignRe} {
			for _, m := range re.FindAllStringSubmatch(s, -1) {
				foundEvents[m[1]] = true
			}
		}
		for _, m := range codeRe.FindAllStringSubmatch(s, -1) {
			foundCodes[m[1]] = true
		}
	}
	for e := range foundEvents {
		if !events[e] {
			t.Fatalf("source event %q missing from log_schema.json", e)
		}
	}
	for c := range foundCodes {
		if !codes[c] {
			t.Fatalf("source code %q missing from error_codes.json", c)
		}
	}
	for c := range codes {
		if !foundCodes[c] {
			t.Fatalf("spec code %q not used in source", c)
		}
	}
}
