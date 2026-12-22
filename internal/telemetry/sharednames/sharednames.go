// Package sharednames holds the Prometheus spellings of the names every exporter
// uses to report on itself. They are built from the constants Weaver generates
// from the shared registry, so a change there reaches the code that registers
// the metrics. internal/telemetry turns them back into the dotted names for OTLP.
package sharednames

import (
	"strings"

	"github.com/rknightion/opnsense2otel/v6/internal/telemetry/semconv"
)

func prometheusName(name string) string { return strings.ReplaceAll(name, ".", "_") }

var (
	// CollectorLabel is the label that names a collector.
	CollectorLabel = prometheusName(string(semconv.IoM7kniExporterCollectorNameKey))
	// ErrorTypeLabel is the label that classes a failed collection or an error.
	ErrorTypeLabel = prometheusName(errorTypeKey)

	// LastSuccessMetric is the Unix time of a collector's last clean poll.
	LastSuccessMetric = prometheusName(semconv.IoM7kniExporterCollectorLastSuccessTimestampName) + "_seconds"
	// DurationMetric is the histogram of collection times.
	DurationMetric = prometheusName(semconv.IoM7kniExporterCollectorDurationName) + "_seconds"
	// ErrorsMetric counts errors met while collecting.
	ErrorsMetric = prometheusName(semconv.IoM7kniExporterCollectorErrorsName) + "_total"
)

// errorTypeKey is the OpenTelemetry error.type attribute, which the shared
// registry references from the OpenTelemetry conventions.
const errorTypeKey = "error.type"

// OTLPMetric is the name and unit a shared metric is exported with.
type OTLPMetric struct{ Name, Unit string }

// OTLPMetrics maps each Prometheus metric name above to its OTLP form.
func OTLPMetrics() map[string]OTLPMetric {
	return map[string]OTLPMetric{
		LastSuccessMetric: {semconv.IoM7kniExporterCollectorLastSuccessTimestampName, semconv.IoM7kniExporterCollectorLastSuccessTimestampUnit},
		DurationMetric:    {semconv.IoM7kniExporterCollectorDurationName, semconv.IoM7kniExporterCollectorDurationUnit},
		ErrorsMetric:      {semconv.IoM7kniExporterCollectorErrorsName, semconv.IoM7kniExporterCollectorErrorsUnit},
	}
}

// OTLPAttributes maps each Prometheus label above to its OTLP attribute key.
func OTLPAttributes() map[string]string {
	return map[string]string{
		CollectorLabel: string(semconv.IoM7kniExporterCollectorNameKey),
		ErrorTypeLabel: errorTypeKey,
	}
}
