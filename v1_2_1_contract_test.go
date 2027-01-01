package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func decodedLines(t *testing.T, out string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("stdout line is not JSON: %s", line)
		}
		records = append(records, record)
	}
	return records
}

func TestV121VersionIdentitySharedByCLIAndIPC(t *testing.T) {
	info := versionInfo()
	wantInfo := map[string]any{
		"engine_name":      engineName,
		"engine_version":   version,
		"protocol_version": protocolVersion,
		"config_schema":    configSchema,
		"log_schema":       logSchema,
		"platform":         runtime.GOOS,
		"arch":             runtime.GOARCH,
	}
	wantJSON := map[string]any{
		"engine_name":      engineName,
		"engine_version":   version,
		"protocol_version": float64(protocolVersion),
		"config_schema":    float64(configSchema),
		"log_schema":       float64(logSchema),
		"platform":         runtime.GOOS,
		"arch":             runtime.GOARCH,
	}
	if len(info) != len(wantInfo) {
		t.Fatalf("versionInfo fields: %+v", info)
	}
	for key, value := range wantInfo {
		if info[key] != value {
			t.Fatalf("versionInfo[%s]=%v want %v", key, info[key], value)
		}
	}
	if versionInfo()["engine_name"] != "GoUpdateCore" {
		t.Fatalf("engine name: %v", info["engine_name"])
	}
	// version --json uses reorderFlags so --json may appear before or after the
	// command token; the boolean map must treat it as a flag, not an argument.
	for _, args := range [][]string{{"version", "--json"}, {"--json", "version"}} {
		reordered := reorderFlags(args)
		if strings.Join(reordered, " ") != "--json version" {
			t.Fatalf("reorderFlags(%v)=%v", args, reordered)
		}
	}

	root := t.TempDir()
	if _, err := initConfig(root); err != nil {
		t.Fatal(err)
	}
	user, core, err := loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	section(core, "update")["auto_check"] = false
	for name, value := range map[string]any{"userdata.json": user, "coredata.json": core} {
		b, _ := json.Marshal(value)
		if err := os.WriteFile(filepath.Join(root, "data", name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	input := `{"protocol_version":4,"type":"request","request_id":"v","command":"get_version"}` + "\n" +
		`{"protocol_version":4,"type":"request","request_id":"q","command":"shutdown"}` + "\n"
	var out bytes.Buffer
	server := &ipcServer{root: root, in: strings.NewReader(input), out: &out, startup: true}
	server.serve()
	records := decodedLines(t, out.String())
	if len(records) != 3 {
		t.Fatalf("records=%d: %s", len(records), out.String())
	}
	ready := records[0]
	data, ok := ready["data"].(map[string]any)
	if ready["event"] != "ready" || !ok || data["ready"] != true || data["engine_name"] != engineName ||
		data["engine_version"] != version || data["protocol_version"] != float64(protocolVersion) ||
		data["config_schema"] != float64(configSchema) || data["log_schema"] != float64(logSchema) {
		t.Fatalf("ready event: %+v", ready)
	}
	versionResponse := records[1]
	result, ok := versionResponse["result"].(map[string]any)
	if versionResponse["success"] != true || !ok {
		t.Fatalf("get_version response: %+v", versionResponse)
	}
	for key, value := range wantJSON {
		if result[key] != value {
			t.Fatalf("get_version[%s]=%v want %v", key, result[key], value)
		}
	}
	if server.exit != "shutdown" {
		t.Fatalf("exit=%s", server.exit)
	}
}

func TestV121ProtocolMismatchIsStructuredAndSessionSurvives(t *testing.T) {
	input := `{"protocol_version":3,"type":"request","request_id":"old","command":"get_version"}` + "\n" +
		`{"protocol_version":4,"type":"request","request_id":"new","command":"get_version"}` + "\n"
	var out bytes.Buffer
	root := t.TempDir()
	(&ipcServer{root: root, in: strings.NewReader(input), out: &out}).serve()
	records := decodedLines(t, out.String())
	if len(records) < 2 {
		t.Fatalf("records: %s", out.String())
	}
	first := records[0]
	if first["type"] != "response" || first["request_id"] != "old" || first["success"] != false {
		t.Fatalf("mismatch response: %+v", first)
	}
	errObj, ok := first["error"].(map[string]any)
	if !ok {
		t.Fatalf("missing error object: %+v", first)
	}
	if errObj["code"] != "ProtocolMismatch" || errObj["category"] != "protocol" || errObj["retryable"] != false ||
		errObj["http_status"] != nil || errObj["supported_protocol_version"] != float64(protocolVersion) ||
		errObj["message"] == "" {
		t.Fatalf("protocol error: %+v", errObj)
	}
	second := records[1]
	if second["type"] != "response" || second["request_id"] != "new" || second["success"] != true {
		t.Fatalf("session did not survive mismatch: %+v", second)
	}
}

func TestV121ReadyFailureUsesStructuredConfigError(t *testing.T) {
	writeConfig := func(t *testing.T, root string, mutate func(user, core map[string]any)) {
		t.Helper()
		if _, err := initConfig(root); err != nil {
			t.Fatal(err)
		}
		user, core, err := loadConfig(root)
		if err != nil {
			t.Fatal(err)
		}
		mutate(user, core)
		for name, value := range map[string]any{"userdata.json": user, "coredata.json": core} {
			b, _ := json.Marshal(value)
			if err := os.WriteFile(filepath.Join(root, "data", name), b, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	cases := []struct {
		name     string
		prepare  func(t *testing.T, root string)
		wantCode string
	}{
		{"not_initialized", func(t *testing.T, root string) {}, "ConfigNotInitialized"},
		{"missing_file", func(t *testing.T, root string) {
			if err := os.MkdirAll(filepath.Join(root, "data"), 0700); err != nil {
				t.Fatal(err)
			}
		}, "ConfigMissing"},
		{"invalid_json", func(t *testing.T, root string) {
			if err := os.MkdirAll(filepath.Join(root, "data"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "data", "userdata.json"), []byte("{bad"), 0600); err != nil {
				t.Fatal(err)
			}
		}, "ConfigInvalidJSON"},
		{"schema_mismatch", func(t *testing.T, root string) {
			if err := os.MkdirAll(filepath.Join(root, "data"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "data", "userdata.json"), []byte(`{"schema_version":4}`), 0600); err != nil {
				t.Fatal(err)
			}
		}, "ConfigSchemaMismatch"},
		{"invalid_value", func(t *testing.T, root string) {
			writeConfig(t, root, func(user, core map[string]any) {
				section(core, "download")["unknown_option"] = true
			})
		}, "ConfigInvalid"},
		{"invalid_parameter", func(t *testing.T, root string) {
			writeConfig(t, root, func(user, core map[string]any) {
				section(core, "download")["max_threads"] = 0
			})
		}, "ConfigInvalid"},
		{"read_failed", func(t *testing.T, root string) {
			if err := os.MkdirAll(filepath.Join(root, "data", "userdata.json"), 0700); err != nil {
				t.Fatal(err)
			}
		}, "ConfigReadFailed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.prepare(t, root)
			_, _, loadErr := loadConfig(root)
			if loadErr == nil {
				t.Fatal("expected loadConfig failure")
			}
			if d := diagnostic(loadErr); d["code"] != tc.wantCode || d["category"] != "config" || d["retryable"] != false {
				t.Fatalf("diagnostic=%+v want code %s", d, tc.wantCode)
			}
			var out bytes.Buffer
			server := &ipcServer{root: root, in: strings.NewReader(""), out: &out, startup: true}
			server.serve()
			if server.exit != "config_error" {
				t.Fatalf("exit=%s", server.exit)
			}
			records := decodedLines(t, out.String())
			if len(records) != 1 || records[0]["event"] != "ready" {
				t.Fatalf("records: %s", out.String())
			}
			data, ok := records[0]["data"].(map[string]any)
			if !ok || data["ready"] != false {
				t.Fatalf("ready data: %+v", records[0])
			}
			if _, legacy := data["reason"]; legacy {
				t.Fatalf("legacy reason field present: %+v", data)
			}
			errObj, ok := data["error"].(map[string]any)
			if !ok {
				t.Fatalf("ready failure lacks structured error: %+v", data)
			}
			if errObj["code"] != tc.wantCode || errObj["category"] != "config" || errObj["retryable"] != false ||
				errObj["http_status"] != nil || errObj["message"] == "" {
				t.Fatalf("ready error=%+v", errObj)
			}
		})
	}
}

func TestV121CheckFailedParityBetweenDirectAndIPC(t *testing.T) {
	root := t.TempDir()
	if _, err := initConfig(root); err != nil {
		t.Fatal(err)
	}
	user, core, err := loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	versionSection := section(user, "version")
	versionSection["current_version"] = "1.0.0"
	versionSection["source"] = "json"
	versionSection["location"] = "missing-version.json"
	section(core, "update")["auto_check"] = false
	for name, value := range map[string]any{"userdata.json": user, "coredata.json": core} {
		b, _ := json.Marshal(value)
		if err := os.WriteFile(filepath.Join(root, "data", name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	user, core, err = loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := parsePolicy(core)
	if err != nil {
		t.Fatal(err)
	}
	params, err := resolveParams(user, nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	direct, err := runVersionCheck(context.Background(), root, params, core, policy)
	if err != nil {
		t.Fatal(err)
	}
	if direct.Status != "check_failed" || direct.Error == nil || direct.Reason == "" {
		t.Fatalf("direct check result: %+v", direct)
	}
	if direct.Reason != direct.Error["message"] {
		t.Fatalf("reason differs from error message: %+v", direct)
	}
	if d := diagnosticForCode(direct.Error["code"].(string), direct.Error["message"].(string)); d["category"] != direct.Error["category"] {
		t.Fatalf("check_failed code/category mismatch: %+v vs %+v", direct.Error, d)
	}

	// Exercise the same task path used by the IPC check command.
	var out bytes.Buffer
	server := &ipcServer{root: root, out: &out, lost: make(chan struct{}), policy: policy, tasks: map[string]*ipcTask{}}
	id, err := newTaskID()
	if err != nil {
		t.Fatal(err)
	}
	server.tasks[id] = &ipcTask{Request: "check-1", Status: "running", Command: "check"}
	server.task(context.Background(), id, "check", params, core, policy)
	records := decodedLines(t, out.String())
	var checkEvent, finished map[string]any
	for _, record := range records {
		if record["event"] == "version_check_result" && record["task_id"] == id {
			checkEvent = record
		}
		if record["event"] == "task_finished" && record["task_id"] == id {
			finished = record
		}
	}
	if checkEvent == nil || finished == nil {
		t.Fatalf("missing IPC check events: %s", out.String())
	}
	ipcResult, ok := checkEvent["data"].(map[string]any)
	if !ok {
		t.Fatalf("version_check_result data: %+v", checkEvent)
	}
	if ipcResult["status"] != "check_failed" || ipcResult["reason"] != direct.Reason {
		t.Fatalf("IPC check result differs: %+v direct=%+v", ipcResult, direct)
	}
	ipcError, ok := ipcResult["error"].(map[string]any)
	if !ok {
		t.Fatalf("IPC check_failed lacks error object: %+v", ipcResult)
	}
	for _, field := range []string{"code", "category", "retryable", "http_status", "message"} {
		if ipcError[field] != direct.Error[field] {
			t.Fatalf("check_failed field %s differs: IPC=%v direct=%v", field, ipcError[field], direct.Error[field])
		}
	}
	finishData, ok := finished["data"].(map[string]any)
	if !ok || finishData["status"] != "completed" {
		t.Fatalf("task_finished=%+v", finished)
	}
}
