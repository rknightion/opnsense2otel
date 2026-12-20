package logship

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rknightion/opnsense2otel/v5/internal/options"
	collogpb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	logpb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"
)

type queueAgePush chan Record

func (queueAgePush) Name() string { return "push" }

func (p queueAgePush) Run(ctx context.Context, emit func(Record)) error {
	for {
		select {
		case record := <-p:
			emit(record)
		case <-ctx.Done():
			return nil
		}
	}
}

type queueAgePoll chan Record

func (queueAgePoll) Name() string { return "poll" }

func (p queueAgePoll) Poll(ctx context.Context) ([]Record, error) {
	select {
	case record := <-p:
		return []Record{record}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestPipeline_QueueOldestAge(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	requests := make(chan *logpb.LogRecord)
	ack := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := readOTLPBody(r)
		var req collogpb.ExportLogsServiceRequest
		if err != nil || proto.Unmarshal(body, &req) != nil {
			http.Error(w, "invalid OTLP request", http.StatusBadRequest)
			return
		}
		var records []*logpb.LogRecord
		for _, resource := range req.GetResourceLogs() {
			for _, scope := range resource.GetScopeLogs() {
				records = append(records, scope.GetLogRecords()...)
			}
		}
		if len(records) != 1 {
			http.Error(w, "expected one record per export", http.StatusBadRequest)
			return
		}
		select {
		case requests <- records[0]:
		case <-ctx.Done():
			return
		}
		select {
		case <-ack:
			w.WriteHeader(http.StatusOK)
		case <-ctx.Done():
		}
	}))
	t.Cleanup(srv.Close)

	push, poll := make(queueAgePush, 1), make(queueAgePoll, 1)
	withPushRegistry(t, func(Deps) (PushSource, error) { return push, nil })
	withRegistry(t, func(Deps) (Source, error) { return poll, nil })
	started := time.Unix(1700000000, 0)
	var elapsed atomic.Int64
	deps := testDeps()
	deps.queueNow = func() time.Time { return started.Add(time.Duration(elapsed.Load())) }
	sourcesStopped := make(chan struct{})
	deps.AfterSourcesStopped = func() { close(sourcesStopped) }
	reg := prometheus.NewRegistry()
	cfg := &options.LogsConfig{Sink: "otlp", PollInterval: time.Hour, BufferSize: 2, BatchMax: 1}
	transport := &options.OTLPConfig{Protocol: "http/protobuf", Endpoint: srv.URL, Insecure: true}
	stop, err := Start(ctx, cfg, transport, deps, "test", "fixture", reg)
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	var stopErr error
	beginStop := sync.OnceFunc(func() {
		go func() {
			defer close(stopped)
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer stopCancel()
			stopErr = stop(stopCtx)
		}()
	})
	t.Cleanup(func() {
		beginStop()
		<-stopped
	})

	assertQueue := func(depth, age float64) {
		t.Helper()
		series := gatherSeries(t, reg)
		mustHave(t, series, `opnsense_exporter_logs_queue_length{opnsense_instance="fixture"}`, depth)
		mustHave(t, series, `opnsense_exporter_logs_queue_oldest_age_seconds{opnsense_instance="fixture"}`, age)
	}
	send := func(input chan<- Record, name, body string, age time.Duration, event time.Time) {
		t.Helper()
		elapsed.Store(int64(age))
		select {
		case input <- Record{Body: body, Timestamp: event}:
		case <-ctx.Done():
			t.Fatalf("send %q: %v", body, ctx.Err())
		}
		key := `opnsense_exporter_logs_last_received_timestamp_seconds{opnsense_instance="fixture",source="` + name + `"}`
		want := float64(started.Unix()) + age.Seconds()
		waitFor(t, func() bool { return gatherSeries(t, reg)[key] == want })
	}
	expectOnWire := func(body string, admitted time.Duration, event time.Time) {
		t.Helper()
		select {
		case got := <-requests:
			if got.GetBody().GetStringValue() != body ||
				got.GetObservedTimeUnixNano() != uint64(started.Add(admitted).UnixNano()) ||
				got.GetTimeUnixNano() != uint64(event.UnixNano()) {
				t.Fatalf("expected %q admitted at %v with event time %v, got %v",
					body, started.Add(admitted), event, got)
			}
		case <-ctx.Done():
			t.Fatalf("export %q: %v", body, ctx.Err())
		}
	}
	release := func() {
		t.Helper()
		select {
		case ack <- struct{}{}:
		case <-ctx.Done():
			t.Fatalf("acknowledge export: %v", ctx.Err())
		}
	}

	stale, future := started.Add(-time.Hour), started.Add(time.Hour)
	assertQueue(0, 0)
	send(push, "push", "first", 0, future)
	expectOnWire("first", 0, future)
	send(push, "push", "evicted", time.Second, future)
	send(poll, "poll", "polled", 3500*time.Millisecond, stale)
	elapsed.Store(int64(4500 * time.Millisecond))
	assertQueue(2, 3.5)

	send(push, "push", "pushed", 5*time.Second, future)
	elapsed.Store(int64(8 * time.Second))
	assertQueue(2, 4.5)
	mustHave(t, gatherSeries(t, reg),
		`opnsense_exporter_logs_dropped_total{opnsense_instance="fixture",reason="overflow",source="push"}`, 1)

	release()
	expectOnWire("polled", 3500*time.Millisecond, stale)
	assertQueue(1, 3)
	release()
	expectOnWire("pushed", 5*time.Second, future)
	assertQueue(0, 0)

	send(push, "push", "final", 8*time.Second, stale)
	beginStop()
	select {
	case <-sourcesStopped:
	case <-ctx.Done():
		t.Fatal("sources did not stop")
	}
	elapsed.Store(int64(9500 * time.Millisecond))
	assertQueue(1, 1.5)
	release()
	expectOnWire("final", 8*time.Second, stale)
	assertQueue(0, 0)
	release()
	select {
	case <-stopped:
		if stopErr != nil {
			t.Fatal(stopErr)
		}
	case <-ctx.Done():
		t.Fatal("pipeline did not drain during shutdown")
	}
	assertQueue(0, 0)
	series := gatherSeries(t, reg)
	mustHave(t, series, `opnsense_exporter_logs_shipped_total{opnsense_instance="fixture",source="push"}`, 3)
	mustHave(t, series, `opnsense_exporter_logs_shipped_total{opnsense_instance="fixture",source="poll"}`, 1)
}
