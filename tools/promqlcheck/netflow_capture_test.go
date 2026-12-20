package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prometheus/prometheus/promql/promqltest"
)

func TestNetflowCaptureDashboardShowsConfigurationAndReception(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "grafana", "dashboard.json"))
	if err != nil {
		t.Fatalf("read dashboard: %v", err)
	}
	var doc dashboard
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode dashboard: %v", err)
	}
	var expr string
	for _, panel := range doc.Spec.Elements {
		if panel.Spec.Title == "Configured Capture and Reception" {
			queries := panel.Spec.Data.Spec.Queries
			if len(queries) != 1 {
				t.Fatalf("capture table has %d queries, want one result set", len(queries))
			}
			expr = queries[0].Spec.Query.Spec.Expression
			break
		}
	}
	if expr == "" {
		t.Fatal("shipped dashboard has no configured capture and reception query")
	}
	expr = strings.NewReplacer("$opnsense_instance", "edge-a|edge-b", "$interface", "WAN|LAN").Replace(expr)
	script := `load 1m
  opnsense_netflow_capture_config_info{opnsense_instance="edge-a",interface="WAN",version="v9",direction="egress_only"} 1
  opnsense_netflow_capture_config_info{opnsense_instance="edge-a",interface="LAN",version="v9",direction="ingress_and_egress"} 1
  opnsense_netflow_capture_config_info{opnsense_instance="edge-b",interface="WAN",version="unknown",direction="unknown"} 1
  opnsense_netflow_capture_config_info{opnsense_instance="edge-b",interface="OPT",version="v5",direction="egress_only"} 1
  opnsense_netflow_capture_last_record_seconds{opnsense_instance="edge-a",interface="WAN"} 15

eval instant at 0m ` + expr + `
  {opnsense_instance="edge-a",interface="WAN",version="v9",direction="egress_only",reception="Seen"} 1
  {opnsense_instance="edge-a",interface="LAN",version="v9",direction="ingress_and_egress",reception="Never seen since start"} 1
  {opnsense_instance="edge-b",interface="WAN",version="unknown",direction="unknown",reception="Never seen since start"} 1
`
	promqltest.RunTest(t, script, promqltest.NewTestEngine(t, false, 0, promqltest.DefaultMaxSamplesPerQuery))
}
