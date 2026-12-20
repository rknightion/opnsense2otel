package main

import (
	"strings"
	"testing"

	"github.com/prometheus/prometheus/promql/promqltest"
)

func TestNetflowCaptureDashboardShowsConfigurationAndReception(t *testing.T) {
	queries := netflowCaptureDashboardQueries(t)
	if len(queries) != 3 {
		t.Fatalf("capture table has %d queries, want version, direction and reception", len(queries))
	}
	const fixture = `load 1m
  opnsense_netflow_capture_expected{opnsense_instance="edge-a",interface="WAN"} 1
  opnsense_netflow_capture_expected{opnsense_instance="edge-a",interface="LAN"} 1
  opnsense_netflow_capture_expected{opnsense_instance="edge-b",interface="WAN"} 1
  opnsense_netflow_capture_expected{opnsense_instance="edge-b",interface="OPT"} 1
  opnsense_netflow_capture_expected{opnsense_instance="edge-b",interface="OFF"} 0
  opnsense_netflow_capture_export_version{opnsense_instance="edge-a",interface="WAN"} 9
  opnsense_netflow_capture_export_version{opnsense_instance="edge-a",interface="LAN"} 9
  opnsense_netflow_capture_export_version{opnsense_instance="edge-b",interface="WAN"} 0
  opnsense_netflow_capture_export_version{opnsense_instance="edge-b",interface="OPT"} 5
  opnsense_netflow_capture_export_version{opnsense_instance="edge-b",interface="OFF"} 9
  opnsense_netflow_capture_direction{opnsense_instance="edge-a",interface="WAN"} 1
  opnsense_netflow_capture_direction{opnsense_instance="edge-a",interface="LAN"} 2
  opnsense_netflow_capture_direction{opnsense_instance="edge-b",interface="WAN"} 0
  opnsense_netflow_capture_direction{opnsense_instance="edge-b",interface="OPT"} 1
  opnsense_netflow_capture_direction{opnsense_instance="edge-b",interface="OFF"} 1
  opnsense_netflow_capture_record_seen{opnsense_instance="edge-a",interface="WAN"} 1
  opnsense_netflow_capture_record_seen{opnsense_instance="edge-a",interface="LAN"} 0
  opnsense_netflow_capture_record_seen{opnsense_instance="edge-b",interface="WAN"} 0
  opnsense_netflow_capture_record_seen{opnsense_instance="edge-b",interface="OPT"} 0
  opnsense_netflow_capture_record_seen{opnsense_instance="edge-b",interface="OFF"} 1
`
	for i, column := range []struct{ name, want string }{
		{"version", `  {opnsense_instance="edge-a",interface="WAN"} 9
  {opnsense_instance="edge-a",interface="LAN"} 9
  {opnsense_instance="edge-b",interface="WAN"} 0
`},
		{"direction", `  {opnsense_instance="edge-a",interface="WAN"} 1
  {opnsense_instance="edge-a",interface="LAN"} 2
  {opnsense_instance="edge-b",interface="WAN"} 0
`},
		{"reception", `  {opnsense_instance="edge-a",interface="WAN"} 1
  {opnsense_instance="edge-a",interface="LAN"} 0
  {opnsense_instance="edge-b",interface="WAN"} 0
`},
	} {
		t.Run(column.name, func(t *testing.T) {
			expr := strings.NewReplacer("$opnsense_instance", "edge-a|edge-b", "$interface", "WAN|LAN|OFF").Replace(queries[i].Spec.Query.Spec.Expression)
			script := fixture + "\neval instant at 0m " + expr + "\n" + column.want
			promqltest.RunTest(t, script, promqltest.NewTestEngine(t, false, 0, promqltest.DefaultMaxSamplesPerQuery))
		})
	}
}
