package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestPositionalArguments(t *testing.T) {
	ours := manifestEndpoints()
	for _, tc := range []struct {
		name, command string
		supplied      int
	}{
		{"services", "api/core/service/search", 0},
		{"pfStatsInfo", "api/diagnostics/firewall/pf_statistics", 1},
		{"backupHistory", "api/core/backup/backups", 1},
		{"unboundQueryStatsTotals", "api/unbound/overview/totals", 1},
		{"backupDiff", "api/core/backup/diff", 3},
		{"captivePortalVoucherGroups", "api/captiveportal/voucher/list_voucher_groups", 1},
		{"captivePortalVouchers", "api/captiveportal/voucher/list_vouchers", 2},
		{"trafficTop", "api/diagnostics/traffic/top", 1},
		{"zerotierNetworkInfo", "api/zerotier/network/info", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := slices.IndexFunc(ours, func(o Endpoint) bool { return o.Name == tc.name })
			if i < 0 {
				t.Fatal("missing exporter call")
			}
			params := make([]Parameter, tc.supplied+1)
			for j := range tc.supplied {
				params[j].Required = true
			}
			params[tc.supplied].Name = "$extra"
			compare := func() []Report {
				return []Report{Diff(ours[i:i+1], []UpstreamEndpoint{{Path: tc.command, Parameters: params, Repository: "core"}}, nil)}
			}
			if reps := compare(); HasWarnings(reps) || HasErrors(reps) || len(reps[0].Unresolved) > 0 {
				t.Fatal(RenderMarkdown(reps))
			}
			params[tc.supplied].Required = true
			reps := compare()
			if GitHubOutputs(reps) != "drift=false\nwarnings=true\n" || len(reps[0].Warnings) != 1 || reps[0].Warnings[0].Kind != KindArguments || !strings.Contains(RenderMarkdown(reps), "$extra") {
				t.Fatalf("missing advisory for new argument: %s", RenderMarkdown(reps))
			}
		})
	}
}

func TestPositionalLegacyAndShared(t *testing.T) {
	var rows []UpstreamEndpoint
	if err := json.Unmarshal([]byte(`[
        {"path":"api/core/service/search"},
        {"path":"api/core/service/search","parameters":[]},
        {"path":"api/core/service/search","plugin":"sample","parameters":[{"name":"$a","required":false},{"name":"$b","required":true}]}
    ]`), &rows); err != nil {
		t.Fatal(err)
	}
	ours := []Endpoint{{Name: "services", Path: "api/core/service/search/1", Method: "GET"}}
	legacy := []Report{Diff(ours, rows[:2], nil)}
	if HasWarnings(legacy) || HasErrors(legacy) || len(legacy[0].Unresolved) != 1 || !strings.Contains(RenderMarkdown(legacy), "unverified") {
		t.Fatal(RenderMarkdown(legacy))
	}
	rep := Diff(ours, rows, nil)
	if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0].Detail, "sample") || !strings.Contains(rep.Warnings[0].Detail, "$b") {
		t.Fatal(rep)
	}
}
