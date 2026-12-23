package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/rknightion/opnsense2otel/v6/internal/metricsnap"
)

func TestServerBackgroundLifecycle(t *testing.T) {
	t.Run("immediate repeated close", func(t *testing.T) {
		// Race the shutdown path against the first iteration of all three samplers.
		for range 16 {
			srv := NewServer(Deps{})
			srv.StartBackground()
			srv.Close()
			srv.Close()
		}
	})

	t.Run("independent sampling", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var grow atomic.Bool
			var trendReads int
			unblock := make(chan struct{})
			releaseTrend := sync.OnceFunc(func() { close(unblock) })
			const metric = "test_background_total"
			srv := NewServer(Deps{
				Capture: func() metricsnap.Capture {
					series := []*dto.Metric{counterMetric(1, "kind", "first")}
					if grow.Load() {
						series = append(series, counterMetric(1, "kind", "second"))
					}
					return metricsnap.Capture{Families: []*dto.MetricFamily{{Name: sp(metric), Metric: series}}}
				},
				LogThroughput: func() (uint64, uint64) {
					trendReads++
					if trendReads > 1 {
						<-unblock
					}
					return 0, 0
				},
			})
			defer srv.Close()
			defer releaseTrend()
			handler := srv.Handler()
			readStatus := func() Status {
				t.Helper()
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status.json", nil))
				if rec.Code != http.StatusOK {
					t.Fatalf("status response = %d, want 200", rec.Code)
				}
				var status Status
				if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
					t.Fatalf("decode status: %v", err)
				}
				return status
			}

			srv.StartBackground()
			synctest.Wait()
			initial := readStatus()
			if len(initial.Runtime.GoroutinesSeries) != 1 || !slices.Equal(initial.Trend.SeriesCountSeries, []int{1}) {
				t.Fatalf("first sample missing: runtime = %v, trend = %v", initial.Runtime.GoroutinesSeries, initial.Trend.SeriesCountSeries)
			}

			grow.Store(true)
			// Leave time for several ticks on the fake clock while trend is blocked.
			time.Sleep(2 * time.Minute)
			synctest.Wait()
			blocked := readStatus()
			if !slices.Equal(blocked.Trend.SeriesCountSeries, []int{1}) || len(blocked.Runtime.GoroutinesSeries) <= 1 {
				t.Fatalf("runtime did not advance independently: runtime = %v, trend = %v", blocked.Runtime.GoroutinesSeries, blocked.Trend.SeriesCountSeries)
			}
			if rows := blocked.Cardinality.Growth; len(rows) != 1 || rows[0].Name != metric || rows[0].Series != 2 || rows[0].PerMin <= 0 {
				t.Fatalf("growth did not advance independently: %+v", rows)
			}

			releaseTrend()
			synctest.Wait()
			beforeClose := readStatus()
			if beforeClose.Trend.SeriesCount != 2 {
				t.Fatalf("unblocked trend series count = %d, want 2", beforeClose.Trend.SeriesCount)
			}
			srv.Close()
			time.Sleep(2 * time.Minute)
			synctest.Wait()
			afterClose := readStatus()
			if !slices.Equal(beforeClose.Runtime.GoroutinesSeries, afterClose.Runtime.GoroutinesSeries) ||
				!slices.Equal(beforeClose.Trend.SeriesCountSeries, afterClose.Trend.SeriesCountSeries) ||
				!slices.Equal(beforeClose.Cardinality.Growth, afterClose.Cardinality.Growth) {
				t.Fatal("samples changed after close")
			}
		})
	})
}
