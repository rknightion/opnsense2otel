package telemetry_test

import (
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	colmetricpb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	metricpb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/protobuf/proto"

	"github.com/rknightion/opnsense2otel/v5/internal/collector"
	"github.com/rknightion/opnsense2otel/v5/internal/options"
	"github.com/rknightion/opnsense2otel/v5/internal/telemetry"
	"github.com/rknightion/opnsense2otel/v5/opnsense"
)

// TestSharedCollectorNamesOnBothOutputs polls a fake firewall that answers the
// health check and fails every other call, then reads the shared names from the
// Prometheus registry and from a real OTLP export of it.
func TestSharedCollectorNamesOnBothOutputs(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	firewall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/core/system/status" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"system":{"status":"OK"}}`))
	}))
	defer firewall.Close()
	client, err := opnsense.NewClient(options.OPNSenseConfig{
		Protocol: "http", Host: strings.TrimPrefix(firewall.URL, "http://"), APIKey: "k", APISecret: "s",
	}, "test", log)
	if err != nil {
		t.Fatal(err)
	}
	exporter, err := collector.New(&client, log, "fw")
	if err != nil {
		t.Fatal(err)
	}
	exporter.StartPolling(context.Background())
	defer exporter.StopPolling()
	for deadline := time.Now().Add(30 * time.Second); !exporter.SnapshotWarm(); {
		if time.Now().After(deadline) {
			t.Fatal("the first polls did not finish")
		}
		time.Sleep(50 * time.Millisecond)
	}
	reg := prometheus.NewRegistry()
	reg.MustRegister(exporter)

	// The /metrics spelling.
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	succeeded := map[string]bool{}
	seen := map[string]bool{}
	for _, f := range families {
		seen[f.GetName()] = true
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "collector" {
					t.Errorf("%s still has the label collector", f.GetName())
				}
				if f.GetName() == "io_m7kni_exporter_collector_last_success_timestamp_seconds" &&
					l.GetName() == "io_m7kni_exporter_collector_name" {
					succeeded[l.GetValue()] = true
					if m.GetGauge().GetValue() == 0 {
						t.Errorf("last success of %s is 0", l.GetValue())
					}
				}
			}
		}
	}
	for _, name := range []string{
		"io_m7kni_exporter_collector_last_success_timestamp_seconds",
		"io_m7kni_exporter_collector_duration_seconds",
		"io_m7kni_exporter_collector_errors_total",
	} {
		if !seen[name] {
			t.Errorf("/metrics has no %s", name)
		}
	}
	if succeeded["gateways"] {
		t.Error("gateways never succeeded, so it must have no last success series")
	}

	// The OTLP spelling.
	var mu sync.Mutex
	exported := map[string]*metricpb.Metric{}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := io.Reader(r.Body)
		if r.Header.Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			body = zr
		}
		raw, err := io.ReadAll(body)
		if err != nil {
			t.Error(err)
			return
		}
		var req colmetricpb.ExportMetricsServiceRequest
		if err := proto.Unmarshal(raw, &req); err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, rm := range req.ResourceMetrics {
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					exported[m.Name] = m
				}
			}
		}
	}))
	defer backend.Close()
	shutdown, err := telemetry.Start(context.Background(), []prometheus.Gatherer{reg}, &options.OTLPConfig{
		Protocol: "http/protobuf", Endpoint: backend.URL, Insecure: true,
		ExportInterval: time.Hour, ServiceName: "opnsense2otel",
	}, "v-test", "fw", nil, log)
	if err != nil {
		t.Fatal(err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()

	const nameKey, typeKey = "io.m7kni.exporter.collector.name", "error.type"
	lastSuccess := exported["io.m7kni.exporter.collector.last_success.timestamp"]
	duration := exported["io.m7kni.exporter.collector.duration"]
	collectionErrors := exported["io.m7kni.exporter.collector.errors"]
	if lastSuccess == nil || duration == nil || collectionErrors == nil {
		t.Fatalf("OTLP is missing a shared metric: %v %v %v", lastSuccess, duration, collectionErrors)
	}
	for got, want := range map[*metricpb.Metric]string{lastSuccess: "s", duration: "s", collectionErrors: "{error}"} {
		if got.Unit != want {
			t.Errorf("%s has unit %q, want %q", got.Name, got.Unit, want)
		}
	}
	find := func(points [][]*commonpb.KeyValue, collectorName string) map[string]string {
		for _, attributes := range points {
			got := map[string]string{}
			for _, kv := range attributes {
				got[kv.Key] = kv.Value.GetStringValue()
			}
			if got[nameKey] == collectorName {
				return got
			}
		}
		return nil
	}
	var durations, errorPoints [][]*commonpb.KeyValue
	for _, p := range duration.GetHistogram().GetDataPoints() {
		durations = append(durations, p.Attributes)
	}
	for _, p := range collectionErrors.GetSum().GetDataPoints() {
		errorPoints = append(errorPoints, p.Attributes)
	}
	for kind, points := range map[string][][]*commonpb.KeyValue{"duration": durations, "errors": errorPoints} {
		if got := find(points, "gateways"); got[typeKey] != "403" {
			t.Errorf("%s for the failing gateways collector has attributes %v, want error.type 403", kind, got)
		}
	}
	// log_events makes no API call, so it succeeds and carries no error.type.
	if got := find(durations, "log_events"); got == nil {
		t.Error("no duration for log_events")
	} else if _, ok := got[typeKey]; ok {
		t.Errorf("a successful collection carries error.type: %v", got)
	}
}
