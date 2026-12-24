package collector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/promslog"
	"github.com/rknightion/opnsense2otel/v6/internal/telemetry/sharednames"
	"github.com/rknightion/opnsense2otel/v6/opnsense"
)

// TestPartialFetchFailuresCountsSwallowedSubFetch proves the observability gap
// tracked by OPN-0009. FetchChronyStatus deliberately keeps valid tracking data
// when its independent sources request fails, so Update returns nil and the
// scheduler must retain scrape success. The failure still needs a collector-level
// counter for alerting without enumerating the endpoint path.
func TestPartialFetchFailuresCountsSwallowedSubFetch(t *testing.T) {
	cases := []struct {
		name         string
		writeSources func(http.ResponseWriter)
	}{
		{name: "HTTP failure", writeSources: func(w http.ResponseWriter) { w.WriteHeader(http.StatusInternalServerError) }},
		{name: "decode failure behind HTTP 200", writeSources: func(w http.ResponseWriter) { _, _ = w.Write([]byte(`not JSON`)) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/chrony/service/chronytracking":
					_, _ = w.Write([]byte(`{"response":"` + escapeCollectorJSON(chronyTestTrackingFixture) + `"}`))
				case "/api/chrony/service/chronysources":
					tc.writeSources(w)
				case "/api/chrony/service/chronysourcestats":
					_, _ = w.Write([]byte(`{"response":"` + escapeCollectorJSON(chronyTestSourceStatsFixture) + `"}`))
				case "/api/chrony/service/status":
					_, _ = w.Write([]byte(`{"status":"running"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			client := newCollectorTestClient(t, server)
			c, chrony := newPartialFetchTestCollector(t, client)
			c.pollOnce(context.Background(), chrony)

			if got := counterValue(t, c.endpointErrors.WithLabelValues("api/chrony/service/chronysources", "test")); got != 0 {
				t.Fatalf("endpoint_errors_total = %v, want 0: the nested fetch is deliberately tolerated", got)
			}
			if got := collectMetricValue(t, c, "opnsense_exporter_scrape_collector_success", "chrony"); got != 1 {
				t.Fatalf("scrape_collector_success{collector=chrony} = %v, want 1", got)
			}
			if got := collectMetricValue(t, c, "opnsense_exporter_partial_fetch_failures_total", "chrony"); got != 1 {
				t.Fatalf("partial_fetch_failures_total{collector=chrony} = %v, want 1", got)
			}
		})
	}
}

// TestCollectionErrorsCountReturnedAPIErrorOnce: the error that fails a poll is
// one of the calls the poll observed, so it must not be booked a second time.
func TestCollectionErrorsCountReturnedAPIErrorOnce(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/chrony/service/chronytracking" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"status":"running"}`))
	}))
	defer server.Close()

	c, chrony := newPartialFetchTestCollector(t, newCollectorTestClient(t, server))
	c.pollOnce(context.Background(), chrony)

	if got := collectMetricValue(t, c, "opnsense_exporter_scrape_collector_success", "chrony"); got != 0 {
		t.Fatalf("scrape_collector_success{collector=chrony} = %v, want 0: the poll must have failed", got)
	}
	if got := counterValue(t, c.collectionErrors.WithLabelValues("chrony", "500", "test")); got != 1 {
		t.Errorf("errors{error_type=500} = %v, want 1", got)
	}
}

// TestCollectionErrorsClassExpiredPollAsTimeout: a request cut off by the poll
// deadline carries no HTTP status, so only the poll's context can tell it from a
// connection failure. Both shared metrics must say timeout.
func TestCollectionErrorsClassExpiredPollAsTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()

	c, chrony := newPartialFetchTestCollector(t, newCollectorTestClient(t, server))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	c.pollOnce(ctx, chrony)

	if got := counterValue(t, c.collectionErrors.WithLabelValues("chrony", "connection_error", "test")); got != 0 {
		t.Errorf("errors{error_type=connection_error} = %v, want 0", got)
	}
	if got := counterValue(t, c.collectionErrors.WithLabelValues("chrony", "timeout", "test")); got == 0 {
		t.Error("errors{error_type=timeout} = 0, want the expired poll counted")
	}
}

func TestPartialFetchFailuresCountsToleratedZeroTierInfo404(t *testing.T) {
	server, mux, client := newZeroTierCollectorTestClient(t)
	defer server.Close()
	client.Endpoints()["zerotierNetworks"] = "api/zerotier/network/search"
	client.Endpoints()["zerotierNetworkInfo"] = "api/zerotier/network/info"

	// This is the first row from the source-derived ZeroTier search fixture in
	// opnsense/zerotier_test.go. The info route deliberately returns the stale
	// UUID failure that the client tolerates while retaining the search result.
	mux.HandleFunc("/api/zerotier/network/search", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"total":1,
			"rowCount":1,
			"current":1,
			"rows":[{"uuid":"network-uuid-1","enabled":"1","networkId":"8056c2e21c000001","description":"primary mesh"}]
		}`))
	})
	mux.HandleFunc("/api/zerotier/network/info/network-uuid-1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("info method = %s, want GET", r.Method)
		}
		http.NotFound(w, r)
	})

	c, err := New(client, promslog.NewNopLogger(), "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var zeroTier *zeroTierCollector
	for _, instance := range c.collectors {
		if candidate, ok := instance.(*zeroTierCollector); ok {
			zeroTier = candidate
			break
		}
	}
	if zeroTier == nil {
		t.Fatal("zeroTier collector was not registered")
	}

	c.pollOnce(context.Background(), zeroTier)

	if got := collectMetricValue(t, c, "opnsense_exporter_scrape_collector_success", "zerotier"); got != 1 {
		t.Fatalf("scrape_collector_success{collector=zerotier} = %v, want 1", got)
	}
	if got := collectMetricValue(t, c, "opnsense_exporter_partial_fetch_failures_total", "zerotier"); got != 1 {
		t.Fatalf("partial_fetch_failures_total{collector=zerotier} = %v, want 1", got)
	}

	// The dynamic UUID route is used for the request but must be collapsed to
	// the registered endpoint in request metrics, keeping endpoint labels bounded.
	observed := make(map[string]string)
	requests := make(chan prometheus.Metric, 8)
	c.apiRequests.Collect(requests)
	close(requests)
	for metric := range requests {
		labels := getMetricLabels(metric)
		observed[labels["endpoint"]] = labels["code"]
	}
	if got := observed["api/zerotier/network/search"]; got != "200" {
		t.Errorf("search request endpoint/code = %q, want 200", got)
	}
	if got := observed["api/zerotier/network/info"]; got != "404" {
		t.Errorf("info request endpoint/code = %q, want static endpoint with 404", got)
	}
	if _, ok := observed["api/zerotier/network/info/network-uuid-1"]; ok {
		t.Errorf("dynamic ZeroTier info endpoint leaked into request metrics: %v", observed)
	}
}

func TestPartialFetchFailuresExcludesCachedPluginAbsence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chrony/service/chronytracking" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	client := newCollectorTestClient(t, server)
	client.SetEndpointAbsentTTL("chronyTracking", time.Hour)
	c, chrony := newPartialFetchTestCollector(t, client)
	c.pollOnce(context.Background(), chrony)
	c.pollOnce(context.Background(), chrony)

	if got := collectMetricValue(t, c, "opnsense_exporter_partial_fetch_failures_total", "chrony"); got != 0 {
		t.Fatalf("partial_fetch_failures_total{collector=chrony} = %v, want 0 for plugin absence", got)
	}
}

// TestPartialFetchFailuresDoNotAdvanceLastSuccessTimestamp proves #1625: when a
// collector tolerates a secondary API failure and returns nil, snapshot_timestamp
// advances and scrape_collector_success stays 1, while last_success_timestamp and
// StatusTracker.LastSuccessAt stay pinned until a subsequent poll completes cleanly.
func TestPartialFetchFailuresDoNotAdvanceLastSuccessTimestamp(t *testing.T) {
	newChronyServer := func(failSources *atomic.Bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/chrony/service/chronytracking":
				_, _ = w.Write([]byte(`{"response":"` + escapeCollectorJSON(chronyTestTrackingFixture) + `"}`))
			case "/api/chrony/service/chronysources":
				if failSources.Load() {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				_, _ = w.Write([]byte(`{"response":"` + escapeCollectorJSON(chronyTestSourcesFixture) + `"}`))
			case "/api/chrony/service/chronysourcestats":
				_, _ = w.Write([]byte(`{"response":"` + escapeCollectorJSON(chronyTestSourceStatsFixture) + `"}`))
			case "/api/chrony/service/status":
				_, _ = w.Write([]byte(`{"status":"running"}`))
			default:
				http.NotFound(w, r)
			}
		}))
	}

	t.Run("prior clean poll pinned on degraded then advances on recovery", func(t *testing.T) {
		var failSources atomic.Bool
		server := newChronyServer(&failSources)
		defer server.Close()

		tracker := NewStatusTracker()
		c, chrony := newPartialFetchTestCollector(t, newCollectorTestClient(t, server))
		c.statusTracker = tracker

		// 1. Clean poll advances both clocks.
		c.pollOnce(context.Background(), chrony)
		cleanSnap := collectMetricValue(t, c, "opnsense_exporter_collector_snapshot_timestamp_seconds", "chrony")
		cleanSucc := collectMetricValue(t, c, sharednames.LastSuccessMetric, "chrony")
		stat1 := findCollectorStat(t, tracker, "chrony")
		if stat1.SnapshotAt.IsZero() || stat1.LastSuccessAt.IsZero() {
			t.Fatalf("clean poll must populate both tracker clocks, got %+v", stat1)
		}

		// 2. Tolerated secondary fetch error: buffer refreshes and scrape succeeds,
		//    but last_success_timestamp and LastSuccessAt must NOT advance.
		waitForNextUnixSecond(t, int64(cleanSnap))
		failSources.Store(true)
		c.pollOnce(context.Background(), chrony)

		if got := collectMetricValue(t, c, "opnsense_exporter_scrape_collector_success", "chrony"); got != 1 {
			t.Fatalf("scrape_collector_success{collector=chrony} = %v, want 1", got)
		}
		if got := collectMetricValue(t, c, "opnsense_exporter_partial_fetch_failures_total", "chrony"); got != 1 {
			t.Fatalf("partial_fetch_failures_total{collector=chrony} = %v, want 1", got)
		}
		degradedSnap := collectMetricValue(t, c, "opnsense_exporter_collector_snapshot_timestamp_seconds", "chrony")
		if degradedSnap <= cleanSnap {
			t.Fatalf("collector_snapshot_timestamp_seconds = %v, want > %v after degraded refresh", degradedSnap, cleanSnap)
		}
		degradedSucc := collectMetricValue(t, c, sharednames.LastSuccessMetric, "chrony")
		if degradedSucc != cleanSucc {
			t.Errorf("%s = %v, want %v (must not advance on partial-error poll)", sharednames.LastSuccessMetric, degradedSucc, cleanSucc)
		}
		stat2 := findCollectorStat(t, tracker, "chrony")
		if !stat2.LastOK {
			t.Errorf("StatusTracker.LastOK = false, want true for tolerated partial failure")
		}
		if !stat2.SnapshotAt.After(stat1.SnapshotAt) {
			t.Errorf("StatusTracker.SnapshotAt = %v, want after %v", stat2.SnapshotAt, stat1.SnapshotAt)
		}
		if !stat2.LastSuccessAt.Equal(stat1.LastSuccessAt) {
			t.Errorf("StatusTracker.LastSuccessAt = %v, want pinned at %v on partial-error poll", stat2.LastSuccessAt, stat1.LastSuccessAt)
		}

		// 3. Subsequent clean poll advances last_success_timestamp and LastSuccessAt normally.
		waitForNextUnixSecond(t, int64(degradedSnap))
		failSources.Store(false)
		c.pollOnce(context.Background(), chrony)

		if got := collectMetricValue(t, c, "opnsense_exporter_partial_fetch_failures_total", "chrony"); got != 1 {
			t.Fatalf("partial_fetch_failures_total{collector=chrony} = %v, want 1 (unchanged on clean poll)", got)
		}
		recoveredSnap := collectMetricValue(t, c, "opnsense_exporter_collector_snapshot_timestamp_seconds", "chrony")
		if recoveredSnap <= degradedSnap {
			t.Fatalf("collector_snapshot_timestamp_seconds = %v, want > %v", recoveredSnap, degradedSnap)
		}
		recoveredSucc := collectMetricValue(t, c, sharednames.LastSuccessMetric, "chrony")
		if recoveredSucc <= cleanSucc {
			t.Errorf("%s = %v, want > %v after clean recovery poll", sharednames.LastSuccessMetric, recoveredSucc, cleanSucc)
		}
		stat3 := findCollectorStat(t, tracker, "chrony")
		if !stat3.LastSuccessAt.After(stat1.LastSuccessAt) {
			t.Errorf("StatusTracker.LastSuccessAt = %v, want after %v on clean recovery poll", stat3.LastSuccessAt, stat1.LastSuccessAt)
		}
	})

	t.Run("first degraded poll leaves last_success absent until clean poll", func(t *testing.T) {
		var failSources atomic.Bool
		failSources.Store(true)
		server := newChronyServer(&failSources)
		defer server.Close()

		tracker := NewStatusTracker()
		c, chrony := newPartialFetchTestCollector(t, newCollectorTestClient(t, server))
		c.statusTracker = tracker

		c.pollOnce(context.Background(), chrony)
		if got := collectMetricValue(t, c, "opnsense_exporter_scrape_collector_success", "chrony"); got != 1 {
			t.Fatalf("scrape_collector_success{collector=chrony} = %v, want 1", got)
		}
		snap1 := collectMetricValue(t, c, "opnsense_exporter_collector_snapshot_timestamp_seconds", "chrony")
		if _, ok := findMetricValue(t, c, sharednames.LastSuccessMetric, "chrony"); ok {
			t.Errorf("%s must be absent before any fully clean poll", sharednames.LastSuccessMetric)
		}
		stat1 := findCollectorStat(t, tracker, "chrony")
		if stat1.SnapshotAt.IsZero() {
			t.Fatal("StatusTracker.SnapshotAt must be set after degraded poll with metrics")
		}
		if !stat1.LastSuccessAt.IsZero() {
			t.Errorf("StatusTracker.LastSuccessAt = %v, want zero before any clean poll", stat1.LastSuccessAt)
		}

		waitForNextUnixSecond(t, int64(snap1))
		failSources.Store(false)
		c.pollOnce(context.Background(), chrony)
		succ2, ok := findMetricValue(t, c, sharednames.LastSuccessMetric, "chrony")
		if !ok || succ2 <= 0 {
			t.Fatalf("%s must be published after clean poll, got (%v, %v)", sharednames.LastSuccessMetric, succ2, ok)
		}
		stat2 := findCollectorStat(t, tracker, "chrony")
		if stat2.LastSuccessAt.IsZero() {
			t.Error("StatusTracker.LastSuccessAt must be non-zero after clean poll")
		}
	})
}

// TestPluginAbsent404StillAdvancesLastSuccessTimestamp proves plugin-gated 404s
// are not treated as partial failures and continue advancing last_success.
func TestPluginAbsent404StillAdvancesLastSuccessTimestamp(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chrony/service/chronytracking" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	client := newCollectorTestClient(t, server)
	client.SetEndpointAbsentTTL("chronyTracking", time.Hour)
	tracker := NewStatusTracker()
	c, chrony := newPartialFetchTestCollector(t, client)
	c.statusTracker = tracker

	c.pollOnce(context.Background(), chrony)
	succ1 := collectMetricValue(t, c, sharednames.LastSuccessMetric, "chrony")
	stat1 := findCollectorStat(t, tracker, "chrony")
	if stat1.LastSuccessAt.IsZero() {
		t.Fatal("StatusTracker.LastSuccessAt must advance on plugin-absent 404")
	}

	waitForNextUnixSecond(t, int64(succ1))
	c.pollOnce(context.Background(), chrony)
	if got := collectMetricValue(t, c, "opnsense_exporter_partial_fetch_failures_total", "chrony"); got != 0 {
		t.Fatalf("partial_fetch_failures_total{collector=chrony} = %v, want 0 for plugin absence", got)
	}
	succ2 := collectMetricValue(t, c, sharednames.LastSuccessMetric, "chrony")
	if succ2 <= succ1 {
		t.Errorf("%s = %v, want > %v on cached plugin-absent 404", sharednames.LastSuccessMetric, succ2, succ1)
	}
	stat2 := findCollectorStat(t, tracker, "chrony")
	if !stat2.LastSuccessAt.After(stat1.LastSuccessAt) {
		t.Errorf("StatusTracker.LastSuccessAt = %v, want after %v on cached plugin-absent 404", stat2.LastSuccessAt, stat1.LastSuccessAt)
	}
}

func TestEndpointErrorsHelpNamesOnlyTopLevelAndPanicSites(t *testing.T) {
	client := newCollectorTestClient(t, healthOKServer(t))
	c, _ := newPartialFetchTestCollector(t, client)

	const want = "Total number of top-level sub-collector Update errors and recovered sub-collector panics. The endpoint label is normally an api/* path for a returned Update error, or 'panic:<collector>' for a recovered panic; tolerated secondary fetch failures are excluded and counted by opnsense_exporter_partial_fetch_failures_total."
	if got := c.endpointErrors.WithLabelValues("api/example", "test").Desc().String(); !strings.Contains(got, want) {
		t.Fatalf("endpoint_errors_total help = %s, want it to contain %q", got, want)
	}
}

func newPartialFetchTestCollector(t *testing.T, client *opnsense.Client) (*Collector, *chronyCollector) {
	t.Helper()
	c, err := New(client, promslog.NewNopLogger(), "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, instance := range c.collectors {
		if chrony, ok := instance.(*chronyCollector); ok {
			return c, chrony
		}
	}
	t.Fatal("chrony collector was not registered")
	return nil, nil
}

func findMetricValue(t *testing.T, c *Collector, fqName, collector string) (float64, bool) {
	t.Helper()
	ch := make(chan prometheus.Metric, 4096)
	done := make(chan struct{})
	var matches []prometheus.Metric
	go func() {
		defer close(done)
		for metric := range ch {
			if hasFqName(metric, fqName) && getMetricLabels(metric)[sharednames.CollectorLabel] == collector {
				matches = append(matches, metric)
			}
		}
	}()
	c.collect(context.Background(), ch, nil)
	close(ch)
	<-done

	if len(matches) == 0 {
		return 0, false
	}
	if len(matches) != 1 {
		t.Fatalf("%s{collector=%q}: got %d series, want 0 or 1", fqName, collector, len(matches))
	}
	return getMetricValue(matches[0]), true
}

func collectMetricValue(t *testing.T, c *Collector, fqName, collector string) float64 {
	t.Helper()
	v, ok := findMetricValue(t, c, fqName, collector)
	if !ok {
		t.Fatalf("%s{collector=%q}: got 0 series, want 1", fqName, collector)
	}
	return v
}

func findCollectorStat(t *testing.T, tracker *StatusTracker, name string) CollectorStat {
	t.Helper()
	for _, s := range tracker.Snapshot() {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("collector %q not found in StatusTracker", name)
	return CollectorStat{}
}

func waitForNextUnixSecond(t *testing.T, prevUnix int64) {
	t.Helper()
	for time.Now().Unix() <= prevUnix {
		target := time.Unix(prevUnix+1, 10*int64(time.Millisecond))
		if d := time.Until(target); d > 0 {
			time.Sleep(d)
		} else {
			time.Sleep(5 * time.Millisecond)
		}
	}
}
