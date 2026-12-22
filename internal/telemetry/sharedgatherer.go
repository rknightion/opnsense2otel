package telemetry

import (
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	"github.com/rknightion/opnsense2otel/v5/internal/telemetry/sharednames"
)

// sharedNameGatherer gives the shared exporter metrics and attributes their
// dotted OTLP names. The Prometheus registries hold the underscore spelling that
// /metrics serves, and the bridge would otherwise export that spelling.
type sharedNameGatherer struct{ inner prometheus.Gatherer }

// Gather copies what it changes. The families it receives are also kept by the
// web UI's metric capture, so they must not be edited in place.
func (g sharedNameGatherer) Gather() ([]*dto.MetricFamily, error) {
	families, err := g.inner.Gather()
	metrics := sharednames.OTLPMetrics()
	attributes := sharednames.OTLPAttributes()
	out := make([]*dto.MetricFamily, len(families))
	for i, family := range families {
		out[i] = renameFamily(family, metrics, attributes)
	}
	return out, err
}

func renameFamily(family *dto.MetricFamily, metrics map[string]sharednames.OTLPMetric, attributes map[string]string) *dto.MetricFamily {
	name, unit := family.Name, family.Unit
	if shared, ok := metrics[family.GetName()]; ok {
		name, unit = &shared.Name, &shared.Unit
	}
	series := make([]*dto.Metric, len(family.Metric))
	for i, metric := range family.Metric {
		labels := make([]*dto.LabelPair, 0, len(metric.Label))
		for _, label := range metric.Label {
			key, renamed := attributes[label.GetName()]
			switch {
			case !renamed:
				labels = append(labels, label)
			// An empty label is Prometheus for "not set", so a successful
			// collection carries no error.type attribute.
			case label.GetValue() != "":
				labels = append(labels, &dto.LabelPair{Name: &key, Value: label.Value})
			}
		}
		series[i] = &dto.Metric{
			Label:       labels,
			Gauge:       metric.Gauge,
			Counter:     metric.Counter,
			Summary:     metric.Summary,
			Untyped:     metric.Untyped,
			Histogram:   metric.Histogram,
			TimestampMs: metric.TimestampMs,
		}
	}
	return &dto.MetricFamily{Name: name, Help: family.Help, Type: family.Type, Unit: unit, Metric: series}
}
