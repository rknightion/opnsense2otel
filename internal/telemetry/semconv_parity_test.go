package telemetry

import (
	"testing"

	"github.com/rknightion/opnsense2otel/v5/internal/telemetry/semconv"
)

func TestSemconvMetricAndAttributeParity(t *testing.T) {
	if semconv.UpName != "up" {
		t.Fatalf("semconv.UpName = %q, want %q", semconv.UpName, "up")
	}
	if semconv.UpUnit != "1" {
		t.Fatalf("semconv.UpUnit = %q, want %q", semconv.UpUnit, "1")
	}
	if semconv.UpDescription == "" {
		t.Fatal("semconv.UpDescription is empty")
	}

	g, err := newSyntheticUpGatherer("fw1")
	if err != nil {
		t.Fatalf("newSyntheticUpGatherer: %v", err)
	}
	mfs, err := g.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	if len(mfs) != 1 {
		t.Fatalf("metric family count = %d, want 1", len(mfs))
	}
	if got := mfs[0].GetName(); got != semconv.UpName {
		t.Errorf("emitted metric name = %q, want semconv.UpName %q", got, semconv.UpName)
	}
	if got := mfs[0].GetHelp(); got != semconv.UpDescription {
		t.Errorf("emitted metric help = %q, want semconv.UpDescription %q", got, semconv.UpDescription)
	}

	attrCases := []struct {
		name string
		got  string
		want string
	}{
		{"SourceKey", string(semconv.SourceKey), "opnsense.source"},
		{"SubsystemKey", string(semconv.SubsystemKey), "opnsense.subsystem"},
		{"ActionKey", string(semconv.ActionKey), "opnsense.action"},
		{"ActionPass", semconv.ActionPass.Value.AsString(), "pass"},
		{"ActionBlock", semconv.ActionBlock.Value.AsString(), "block"},
		{"DeviceCategoryKey", string(semconv.DeviceCategoryKey), "opnsense.device_category"},
		{"InterfaceKey", string(semconv.InterfaceKey), "opnsense.interface"},
	}
	for _, tc := range attrCases {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}
