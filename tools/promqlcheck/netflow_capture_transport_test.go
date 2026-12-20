package main

import (
	"strings"
	"testing"

	"github.com/prometheus/prometheus/promql/promqltest"
)

func TestNetflowCaptureDashboardFollowsFreshestTransport(t *testing.T) {
	queries := netflowCaptureDashboardQueries(t)
	if len(queries) != 3 {
		t.Fatalf("capture table has %d queries, want version, direction and reception", len(queries))
	}

	// A prior exporter can stay visible through the query lookback after its
	// transport labels change. WAN changes all three values, LAN is deselected,
	// GUEST has two conflicting sources tied, and DMZ's newer source has no
	// settings. Only WAN has an unambiguous, current set of values to show.
	const fixture = `load 1m
  opnsense_netflow_capture_expected{opnsense_instance="edge-a",interface="WAN",job="before"} 1
  opnsense_netflow_capture_expected{opnsense_instance="edge-a",interface="WAN",job="after"} _ 1 1
  opnsense_netflow_capture_export_version{opnsense_instance="edge-a",interface="WAN",job="before"} 9
  opnsense_netflow_capture_export_version{opnsense_instance="edge-a",interface="WAN",job="after"} _ 5 5
  opnsense_netflow_capture_direction{opnsense_instance="edge-a",interface="WAN",job="before"} 2
  opnsense_netflow_capture_direction{opnsense_instance="edge-a",interface="WAN",job="after"} _ 1 1
  opnsense_netflow_capture_record_seen{opnsense_instance="edge-a",interface="WAN",job="before"} 1
  opnsense_netflow_capture_record_seen{opnsense_instance="edge-a",interface="WAN",job="after"} _ 0 0
  opnsense_netflow_capture_expected{opnsense_instance="edge-a",interface="LAN",job="before"} 1
  opnsense_netflow_capture_expected{opnsense_instance="edge-a",interface="LAN",job="after"} _ 0 0
  opnsense_netflow_capture_export_version{opnsense_instance="edge-a",interface="LAN",job="before"} 9
  opnsense_netflow_capture_direction{opnsense_instance="edge-a",interface="LAN",job="before"} 2
  opnsense_netflow_capture_record_seen{opnsense_instance="edge-a",interface="LAN",job="before"} 1
  opnsense_netflow_capture_expected{opnsense_instance="edge-a",interface="GUEST",job="before"} 1 1 1
  opnsense_netflow_capture_expected{opnsense_instance="edge-a",interface="GUEST",job="after"} _ 1 1
  opnsense_netflow_capture_export_version{opnsense_instance="edge-a",interface="GUEST",job="before"} 9 9 9
  opnsense_netflow_capture_export_version{opnsense_instance="edge-a",interface="GUEST",job="after"} _ 5 5
  opnsense_netflow_capture_direction{opnsense_instance="edge-a",interface="GUEST",job="before"} 2 2 2
  opnsense_netflow_capture_direction{opnsense_instance="edge-a",interface="GUEST",job="after"} _ 1 1
  opnsense_netflow_capture_record_seen{opnsense_instance="edge-a",interface="GUEST",job="before"} 1 1 1
  opnsense_netflow_capture_record_seen{opnsense_instance="edge-a",interface="GUEST",job="after"} _ 0 0
  opnsense_netflow_capture_expected{opnsense_instance="edge-a",interface="DMZ",job="before"} 1
  opnsense_netflow_capture_expected{opnsense_instance="edge-a",interface="DMZ",job="after"} _ 1 1
  opnsense_netflow_capture_export_version{opnsense_instance="edge-a",interface="DMZ",job="before"} 9
  opnsense_netflow_capture_direction{opnsense_instance="edge-a",interface="DMZ",job="before"} 2
  opnsense_netflow_capture_record_seen{opnsense_instance="edge-a",interface="DMZ",job="before"} 1
`
	for i, column := range []struct{ name, want string }{
		{"version", `  {opnsense_instance="edge-a",interface="WAN"} 5`},
		{"direction", `  {opnsense_instance="edge-a",interface="WAN"} 1`},
		{"reception", `  {opnsense_instance="edge-a",interface="WAN"} 0`},
	} {
		t.Run(column.name, func(t *testing.T) {
			expr := strings.NewReplacer("$opnsense_instance", "edge-a", "$interface", "WAN|LAN|GUEST|DMZ").Replace(queries[i].Spec.Query.Spec.Expression)
			script := fixture + "\neval instant at 2m " + expr + "\n" + column.want + "\n"
			promqltest.RunTest(t, script, promqltest.NewTestEngine(t, false, 0, promqltest.DefaultMaxSamplesPerQuery))
		})
	}
}
