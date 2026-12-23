package main

import (
	"slices"
	"testing"

	"github.com/rknightion/opnsense2otel/v6/internal/telemetry/sharednames"
)

// TestSelfMetricScan_SharedCollectorMetrics: the metrics whose names every
// exporter shares are the exporter's own too, so the inventory must list them.
func TestSelfMetricScan_SharedCollectorMetrics(t *testing.T) {
	got := names(collect(t, "../.."))
	for _, want := range []string{
		sharednames.LastSuccessMetric,
		sharednames.DurationMetric,
		sharednames.ErrorsMetric,
	} {
		if !slices.Contains(got, want) {
			t.Errorf("self-metric inventory lacks %s", want)
		}
	}
}
