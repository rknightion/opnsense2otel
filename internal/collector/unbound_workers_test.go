package collector

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/promslog"
)

func TestUnboundWorkerIntervals(t *testing.T) {
	var body atomic.Value
	var requests atomic.Int32
	mux := unboundTestMux(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/unbound/diagnostics/stats" {
			requests.Add(1)
			fmt.Fprint(w, body.Load())
			return
		}
		mux.ServeHTTP(w, r)
	}))
	defer server.Close()
	u := &unboundDNSCollector{subsystem: UnboundDNSSubsystem}
	u.Register(namespace, "test", promslog.NewNopLogger())
	c := newScrapeTestCollector(t, newCollectorTestClient(t, server), u)

	const prefix = "opnsense_unbound_dns_"
	const absent = -1
	var polls int32
	var series int
	poll := func(description string, counts []int64, change func(string) string, wantShare float64) {
		t.Helper()
		polls++
		var fields strings.Builder
		var total int64
		for i, n := range counts {
			total += n
			fmt.Fprintf(&fields, `"thread%d":{"num":{"queries":"%d"}},`, i, n)
		}
		wire := fmt.Sprintf(`{"status":"ok","data":{%s"total":{"num":{"queries":"%d"}},"time":{"now":"%d.123456","up":"%d.123456","elapsed":"%d.123456"}}}`, fields.String(), total, 10000+polls, 500+polls, 200+polls)
		if change != nil {
			wire = change(wire)
		}
		body.Store(wire)
		c.pollOnce(t.Context(), u)
		for range 2 {
			ch := make(chan prometheus.Metric, 512)
			c.Collect(ch)
			close(ch)
			var metrics []prometheus.Metric
			for m := range ch {
				if strings.Contains(m.Desc().String(), prefix) {
					metrics = append(metrics, m)
				}
			}
			if requests.Load() != polls {
				t.Fatalf("%s: got %d stats requests for %d polls", description, requests.Load(), polls)
			}
			aggregate := metricsByDesc(metrics, prefix+"queries_total")
			if len(aggregate) != 1 || getMetricValue(aggregate[0]) != float64(total) {
				t.Fatalf("%s: lost aggregate %d", description, total)
			}
			var counter dto.Metric
			if err := aggregate[0].Write(&counter); err != nil || counter.Counter == nil {
				t.Fatalf("%s: invalid aggregate counter: %v", description, err)
			}
			for name, want := range map[string]float64{"workers": float64(len(counts)), "busiest_worker_query_ratio": wantShare} {
				got := metricsByDesc(metrics, prefix+name)
				if want == absent && len(got) == 0 {
					continue
				}
				if len(got) != 1 || want == absent {
					t.Fatalf("%s: %s: got %d series, expected value %v", description, name, len(got), want)
				}
				var sample dto.Metric
				if err := got[0].Write(&sample); err != nil || sample.Gauge == nil || sample.GetGauge().GetValue() != want {
					t.Fatalf("%s: %s: got %v, want gauge %v (err %v)", description, name, &sample, want, err)
				}
				if labels := getMetricLabels(got[0]); len(labels) != 1 || labels["opnsense_instance"] != "test" {
					t.Fatalf("%s: unexpected labels %v", description, labels)
				}
			}
			if wantShare != absent {
				if series == 0 {
					series = len(metrics)
				}
				if len(metrics) != series {
					t.Fatalf("%s: %d series, want %d", description, len(metrics), series)
				}
			}
		}
	}

	for _, size := range []int{4, 12} {
		counts := make([]int64, size)
		for i := range counts {
			counts[i] = 1 << 54
		}
		poll("first or resized", counts, nil, absent)
		for i := range counts {
			counts[i]++
		}
		poll("balanced", counts, nil, 1/float64(size))
		counts[size-1] += 9
		counts[0]++
		poll("skewed", counts, nil, 0.9)
		poll("idle", counts, nil, absent)
		counts[0]--
		counts[1] += 10
		poll("one counter reset", counts, nil, absent)
		counts[1]++
		poll("same size, new identity", counts, func(s string) string { return strings.Replace(s, "thread0", "thread42", 1) }, absent)
	}
	// A full reload can recreate workers without changing either time
	// origin. These observations are identical to genuine skew. Refusing
	// them would hide that skew too. A visible decrease must still suppress
	// the ratio even when growth on another worker offsets the decrease.
	poll("before possible reload", []int64{1, 100, 100, 100}, nil, absent)
	poll("recovered counters or genuine skew", []int64{101, 101, 101, 101}, nil, 100.0/103)
	poll("visible discontinuity", []int64{100, 110, 101, 101}, nil, absent)
	poll("after discontinuity", []int64{101, 111, 102, 102}, nil, 0.25)
	counts := []int64{10, 20}
	poll("resized", counts, nil, absent)
	counts[0]++
	poll("missing counter", counts, func(s string) string { return strings.Replace(s, `"queries":"11"`, `"queries":null`, 1) }, absent)
	counts[0]++
	poll("rebuild baseline", counts, nil, absent)
	counts[0]++
	poll("recovered", counts, nil, 1)
	counts[0]++
	poll("statistics reset with rising counters", counts, func(s string) string { return strings.Replace(s, `"elapsed":"2`, `"elapsed":"1`, 1) }, absent)
	counts[0]++
	poll("reset epoch restored", counts, nil, absent)
	counts[0]++
	poll("restart with rising counters", counts, func(s string) string { return strings.Replace(s, `"up":"5`, `"up":"4`, 1) }, absent)
}

// Concurrent callers must consume each interval exactly once, including when
// two callers would otherwise observe the same initial baseline.
func TestUnboundWorkerConcurrentUpdates(t *testing.T) {
	var sequence atomic.Int32
	mux := unboundTestMux(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/unbound/diagnostics/stats" {
			mux.ServeHTTP(w, r)
			return
		}
		n := sequence.Add(1)
		fmt.Fprintf(w, `{"status":"ok","data":{"thread0":{"num":{"queries":"%[1]d"}},"total":{"num":{"queries":"%[1]d"}},"time":{"now":"%[1]d","up":"%[1]d","elapsed":"%[1]d"}}}`, n)
	}))
	defer server.Close()
	client := newCollectorTestClient(t, server)
	u := &unboundDNSCollector{subsystem: UnboundDNSSubsystem}
	u.Register(namespace, "test", promslog.NewNopLogger())
	const calls = 8
	results := make(chan []prometheus.Metric, calls)
	for range calls {
		go func() {
			ch := make(chan prometheus.Metric, 128)
			if err := u.Update(t.Context(), client, ch); err != nil {
				t.Errorf("update failed: %v", err)
			}
			close(ch)
			var metrics []prometheus.Metric
			for m := range ch {
				metrics = append(metrics, m)
			}
			results <- metrics
		}()
	}
	for range calls {
		metrics := <-results
		totals := metricsByDesc(metrics, "opnsense_unbound_dns_queries_total")
		if len(totals) != 1 {
			t.Errorf("got %d query totals", len(totals))
			continue
		}
		total := getMetricValue(totals[0])
		shares := metricsByDesc(metrics, "opnsense_unbound_dns_busiest_worker_query_ratio")
		if total == 1 && len(shares) == 0 {
			continue
		}
		if total == 1 || len(shares) != 1 || getMetricValue(shares[0]) != 1 {
			t.Errorf("unexpected share for observation %v: %v", total, shares)
		}
	}
}
