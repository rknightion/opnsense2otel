package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prometheus/prometheus/promql/promqltest"
)

func netflowCaptureDashboardQueries(t *testing.T) []panelQuery {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "grafana", "dashboard.json"))
	if err != nil {
		t.Fatalf("read dashboard: %v", err)
	}
	var doc dashboard
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode dashboard: %v", err)
	}
	for _, panel := range doc.Spec.Elements {
		if panel.Spec.Title == "Configured Capture and Reception" {
			return panel.Spec.Data.Spec.Queries
		}
	}
	t.Fatal("shipped dashboard has no configured capture and reception panel")
	return nil
}

func TestNetflowCaptureDashboardShowsLatestState(t *testing.T) {
	queries := netflowCaptureDashboardQueries(t)
	// Keep prior-process samples within the Prometheus lookback, as with OTLP
	// delivery when a disappeared series has no stale marker.
	const fixture = `load 1m
  opnsense_netflow_capture_config_info{opnsense_instance="edge-a",interface="WAN",version="v5",direction="egress_only"} 1
  opnsense_netflow_capture_config_info{opnsense_instance="edge-a",interface="WAN",version="v9",direction="ingress_and_egress"} _ 1 1
  opnsense_netflow_capture_config_info{opnsense_instance="edge-a",interface="LAN",version="v9",direction="egress_only"} _ 1 1
  opnsense_netflow_capture_last_record_seconds{opnsense_instance="edge-a",interface="WAN"} 15
  opnsense_netflow_capture_expected{opnsense_instance="edge-a",interface="WAN"} 1 1 1
  opnsense_netflow_capture_expected{opnsense_instance="edge-a",interface="LAN"} _ 1 1
  opnsense_netflow_capture_export_version{opnsense_instance="edge-a",interface="WAN"} 5 9 9
  opnsense_netflow_capture_export_version{opnsense_instance="edge-a",interface="LAN"} _ 9 9
  opnsense_netflow_capture_direction{opnsense_instance="edge-a",interface="WAN"} 1 2 2
  opnsense_netflow_capture_direction{opnsense_instance="edge-a",interface="LAN"} _ 1 1
  opnsense_netflow_capture_record_seen{opnsense_instance="edge-a",interface="WAN"} 1 0 0
  opnsense_netflow_capture_record_seen{opnsense_instance="edge-a",interface="LAN"} _ 0 0
`
	evaluate := func(t *testing.T, q panelQuery, want string) {
		t.Helper()
		expr := strings.NewReplacer("$opnsense_instance", "edge-a", "$interface", "WAN|LAN").Replace(q.Spec.Query.Spec.Expression)
		script := fixture + "\neval instant at 2m " + expr + "\n" + want
		promqltest.RunTest(t, script, promqltest.NewTestEngine(t, false, 0, promqltest.DefaultMaxSamplesPerQuery))
	}
	if len(queries) == 1 {
		// The original candidate supplies one result set with three text labels.
		// Replay that query on the same transition and require the same outcome.
		evaluate(t, queries[0], `  {opnsense_instance="edge-a",interface="WAN",version="v9",direction="ingress_and_egress",reception="Never seen since start"} 1
  {opnsense_instance="edge-a",interface="LAN",version="v9",direction="egress_only",reception="Never seen since start"} 1
`)
		return
	}
	if len(queries) != 3 {
		t.Fatalf("capture table has %d queries, want version, direction and reception", len(queries))
	}
	for i, column := range []struct{ label, want string }{
		{"version", `  {opnsense_instance="edge-a",interface="WAN"} 9
  {opnsense_instance="edge-a",interface="LAN"} 9
`},
		{"direction", `  {opnsense_instance="edge-a",interface="WAN"} 2
  {opnsense_instance="edge-a",interface="LAN"} 1
`},
		{"reception", `  {opnsense_instance="edge-a",interface="WAN"} 0
  {opnsense_instance="edge-a",interface="LAN"} 0
`},
	} {
		t.Run(column.label, func(t *testing.T) { evaluate(t, queries[i], column.want) })
	}
}
