package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type specLogEvent struct {
	Name    string `json:"name"`
	Level   string `json:"level"`
	Message string `json:"message"`
}
type logSpec struct {
	SchemaVersion int            `json:"schema_version"`
	CoreVersion   string         `json:"core_version"`
	ConfigSchema  int            `json:"config_schema"`
	Format        string         `json:"format"`
	Separator     string         `json:"separator"`
	Levels        []string       `json:"levels"`
	Events        []specLogEvent `json:"events"`
}
type codeSpec struct {
	Code             string `json:"code"`
	Category         string `json:"category"`
	DefaultRetryable bool   `json:"default_retryable"`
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
	if ls.SchemaVersion != logSchema || ls.CoreVersion != version || ls.ConfigSchema != configSchema {
		t.Fatalf("log spec version mismatch: %d %s %d vs %d %s %d", ls.SchemaVersion, ls.CoreVersion, ls.ConfigSchema, logSchema, version, configSchema)
	}
	if ls.Format != "text" || ls.Separator != " | " {
		t.Fatalf("log format mismatch: %q %q", ls.Format, ls.Separator)
	}
	if strings.Join(ls.Levels, ",") != "INFO,WARN,ERROR" {
		t.Fatalf("log levels mismatch: %v", ls.Levels)
	}
	for _, stale := range []string{`"columns"`, `"csv"`, "log_diagnostics_lost", "log_retention_exceeded", "clear_on_success", "max_total_mb"} {
		if strings.Contains(strings.ToLower(string(logData)), strings.ToLower(stale)) {
			t.Fatalf("stale CSV-era field in log spec: %s", stale)
		}
	}
	events := map[string]specLogEvent{}
	for _, e := range ls.Events {
		if _, exists := events[e.Name]; exists {
			t.Fatal("duplicate LOG event", e.Name)
		}
		events[e.Name] = e
	}
	for name, def := range logEvents {
		spec, ok := events[name]
		if !ok {
			t.Fatalf("source LOG event %q missing from log_schema.json", name)
		}
		if spec.Level != def.Level || spec.Message != def.Message {
			t.Fatalf("LOG event %q mismatch: spec=%+v source=%+v", name, spec, def)
		}
		delete(events, name)
	}
	if len(events) != 0 {
		t.Fatalf("unknown LOG events in spec: %v", events)
	}
	if es.SchemaVersion != 1 || es.CoreVersion != version || es.Protocol != protocolVersion {
		t.Fatalf("error spec version mismatch: %+v", es)
	}
	cats := map[string]bool{}
	for _, c := range es.Categories {
		cats[c] = true
	}
	wantCats := []string{"network", "http", "verification", "filesystem", "config", "protocol", "cancelled", "busy", "internal"}
	if len(cats) != len(wantCats) {
		t.Fatalf("category count %d vs %d", len(cats), len(wantCats))
	}
	codes := map[string]codeSpec{}
	for _, c := range es.Codes {
		if _, exists := codes[c.Code]; exists {
			t.Fatal("duplicate diagnostic code", c.Code)
		}
		if !cats[c.Category] {
			t.Fatal("unknown category", c.Category)
		}
		codes[c.Code] = c
	}
	for code, meta := range errorCategories {
		spec, ok := codes[code]
		if !ok {
			t.Fatalf("source diagnostic code %q missing from error_codes.json", code)
		}
		if spec.Category != meta.category || spec.DefaultRetryable != meta.retryable {
			t.Fatalf("diagnostic code %q mismatch: spec=%+v source=%+v", code, spec, meta)
		}
		delete(codes, code)
	}
	if len(codes) != 0 {
		t.Fatalf("unknown diagnostic codes in spec: %v", codes)
	}
	if len(es.LogOnlyCodes) != 0 {
		t.Fatalf("no log-only codes are defined: %v", es.LogOnlyCodes)
	}
	if strings.Contains(string(errData), "schema_version other than 3") {
		t.Fatal("error spec still references config schema 3")
	}
}
