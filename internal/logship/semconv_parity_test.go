package logship

import (
	"testing"

	"github.com/rknightion/opnsense2otel/v5/internal/telemetry/semconv"
)

func TestLogshipSemconvResourceAttributeParity(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"attrSource", attrSource, string(semconv.SourceKey)},
		{"AttrSubsystem", AttrSubsystem, string(semconv.SubsystemKey)},
		{"AttrAction", AttrAction, string(semconv.ActionKey)},
		{"ActionPass", ActionPass, semconv.ActionPass.Value.AsString()},
		{"ActionBlock", ActionBlock, semconv.ActionBlock.Value.AsString()},
		{"AttrDeviceCategory", AttrDeviceCategory, string(semconv.DeviceCategoryKey)},
		{"AttrInterface", AttrInterface, string(semconv.InterfaceKey)},
		{"AttrSecurityTag", AttrSecurityTag, string(semconv.SecurityTagKey)},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}

	exp := &fakeExporter{}
	sink := newTestSink(exp)
	shipAndDrain(t, sink, []Entry{{
		Source: "filterlog",
		Record: Record{
			Body: "test",
			Attributes: map[string]string{
				AttrSubsystem:      "firewall",
				AttrAction:         ActionBlock,
				AttrDeviceCategory: "laptop",
				AttrInterface:      "LAN",
			},
		},
	}})

	recs := exp.exported()
	if len(recs) != 1 {
		t.Fatalf("exported records = %d, want 1", len(recs))
	}
	gotResource := resourceAttrs(recs[0])
	expected := map[string]string{
		string(semconv.SourceKey):         "filterlog",
		string(semconv.SubsystemKey):      "firewall",
		string(semconv.ActionKey):         semconv.ActionBlock.Value.AsString(),
		string(semconv.DeviceCategoryKey): "laptop",
		string(semconv.InterfaceKey):      "LAN",
	}
	for k, want := range expected {
		if gotResource[k] != want {
			t.Errorf("emitted resource[%q] = %q, want %q", k, gotResource[k], want)
		}
	}
}
