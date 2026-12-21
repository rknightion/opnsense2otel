package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestActionHistory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "history.json")
	input := filepath.Join(dir, "manifest.json")
	replay := func(branch, component, revision, fallback, manifest string, wantError bool) string {
		t.Helper()
		if err := os.WriteFile(input, []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		var summary strings.Builder
		err := history([]string{"--state", file, "--branch", branch, "--component", component, "--revision", revision, "--parser", "parser-one", "--fallback", fallback, input}, &summary)
		if (err != nil) != wantError {
			t.Fatalf("replay %s: %v, want error %t", revision, err, wantError)
		}
		return summary.String()
	}
	const first = `[{"path":"api/sample/demo/get_status","methods":["GET"]}]`
	const second = `[
 {"path":"api/sample/demo/getStatus/42","methods":["GET"]},
 {"path":"api/sample/demo/new_action","methods":["GET"]},
 {"path":"api/sample/demo/newAction/arg","methods":["get"]},
 {"path":"api/core/firmware/status","methods":[]}
 ]`
	if got := replay("master", "core", "one", "", first, false); !strings.Contains(got, "First baseline") || strings.Contains(got, "getstatus") {
		t.Fatal(got)
	}
	for _, scope := range [][2]string{{"master", "plugins"}, {"stable/example", "core"}} {
		if got := replay(scope[0], scope[1], "other", "", second, false); !strings.Contains(got, "First baseline") {
			t.Fatal(got)
		}
	}
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, failed := range []string{
		`[]`,
		`[{"path":"api/sample/demo/bad"}]`,
		`[{"path":"api/sample/demo/bad","methods":null}]`,
		`[{"path":"api/sample/demo/bad","methods":[""]}]`,
		`[{"path":"api/sample/demo","methods":[]}]`,
		`[{`,
	} {
		replay("master", "core", "failed", "", failed, true)
		if after, err := os.ReadFile(file); err != nil || string(after) != string(before) {
			t.Fatalf("failed extraction changed baseline: %v", err)
		}
	}
	got := replay("master", "core", "two", "", second, false)
	if strings.Count(got, "GET sample/demo/newaction") != 1 || !strings.Contains(got, "(unused)") || strings.Contains(got, "getstatus") || !strings.Contains(got, "`one`") {
		t.Fatal(got)
	}
	if strings.Count(got, "UNKNOWN core/firmware/status` (already consumed)") != 1 ||
		strings.Contains(got, "GET core/firmware/status") || strings.Contains(got, "POST core/firmware/status") {
		t.Fatal(got)
	}
	if got := replay("master", "core", "three", "", second, false); !strings.Contains(got, "Additions: 0") {
		t.Fatal(got)
	}
	got = replay("master", "plugins", "plugin-tip", "default", `[{"path":"api/diagnostics/system/system_disk","methods":["GET","POST"]}]`, false)
	if !strings.Contains(got, "GET diagnostics/system/systemdisk` (already consumed)") || !strings.Contains(got, "POST diagnostics/system/systemdisk` (unused)") {
		t.Fatal(got)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"plugin-tip", "parser-one", "default", "three", "other"} {
		if !strings.Contains(string(data), part) {
			t.Errorf("missing %s in %s", part, data)
		}
	}
}
