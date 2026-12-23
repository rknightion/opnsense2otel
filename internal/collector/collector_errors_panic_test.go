package collector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rknightion/opnsense2otel/v6/opnsense"
)

// panicAfterUpdateCollector runs the wrapped collector and then panics, so a poll
// holds a tolerated API failure by the time it is recovered.
type panicAfterUpdateCollector struct{ *chronyCollector }

func (p panicAfterUpdateCollector) Update(ctx context.Context, client *opnsense.Client, ch chan<- prometheus.Metric) *opnsense.APICallError {
	_ = p.chronyCollector.Update(ctx, client, ch)
	panic("boom")
}

// TestCollectionErrorsCountPanicAfterAPIError: a panic is a failure of its own,
// so an API error earlier in the same poll must not hide it from the counter.
func TestCollectionErrorsCountPanicAfterAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	c, chrony := newPartialFetchTestCollector(t, newCollectorTestClient(t, server))
	c.pollOnce(context.Background(), panicAfterUpdateCollector{chrony})

	if got := counterValue(t, c.collectionErrors.WithLabelValues("chrony", "500", "test")); got == 0 {
		t.Error("errors{error_type=500} = 0, want the API error counted before the panic")
	}
	if got := counterValue(t, c.collectionErrors.WithLabelValues("chrony", "panic", "test")); got != 1 {
		t.Errorf("errors{error_type=panic} = %v, want 1", got)
	}
}
