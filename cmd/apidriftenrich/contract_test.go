package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/rknightion/opnsense2otel/v5/opnsense"
)

// Use the real producer so changes to section headings cannot silently
// reclassify warnings as missing endpoints in the enrichment workflow.
func TestContractReportKinds(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		missing, verb, arguments, shared bool
		want                             []string
	}{
		{"verb", false, true, false, false, []string{"verb"}},
		{"arguments", false, false, true, false, []string{"arguments"}},
		{"combined", true, true, true, true, []string{"missing", "verb", "arguments"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rows []map[string]any
			for name, endpoint := range opnsense.ContractManifest() {
				if tc.missing && name == "services" {
					continue
				}
				row := map[string]any{"path": string(endpoint.Path)}
				if tc.verb && name == "backupHistory" {
					row["methods"] = []string{"POST"}
				}
				if tc.arguments && name == "dnsmasqRanges" {
					row["parameters"] = []map[string]any{{"name": "$scope", "required": true}}
				}
				if tc.shared && name == "dyndnsAccounts" {
					rows = append(rows, map[string]any{"path": string(endpoint.Path), "plugin": "second"})
				}
				rows = append(rows, row)
			}
			data, err := json.Marshal(rows)
			if err != nil {
				t.Fatal(err)
			}
			manifest := filepath.Join(t.TempDir(), "source.json")
			if err := os.WriteFile(manifest, data, 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("go", "run", "../apicontract", "--ref", "master="+manifest)
			cmd.Env = append(os.Environ(), "GITHUB_OUTPUT=")
			report, err := cmd.Output()
			if err != nil && (!tc.missing || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1) {
				t.Fatal(err)
			}
			parsed, err := ParseReport(string(report))
			if err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for _, f := range parsed.Findings {
				kinds = append(kinds, f.Kind)
			}
			if !slices.Equal(kinds, tc.want) {
				t.Fatalf("findings = %+v, want kinds %v", parsed.Findings, tc.want)
			}
		})
	}
}
