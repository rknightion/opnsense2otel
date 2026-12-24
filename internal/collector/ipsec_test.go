package collector

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/promslog"
)

func TestIPsecCollector_Update(t *testing.T) {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/ipsec/sessions/search_phase1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"rows": [
				{
					"phase1desc": "Site-to-Site Tunnel",
					"connected": true,
					"ikeid": "1",
					"name": "con1",
					"install-time": "120",
					"bytes-in": 10240,
					"bytes-out": 20480,
					"packets-in": 100,
					"packets-out": 200
				}
			],
			"rowCount": 1,
			"total": 1,
			"current": 1
		}`))
	})

	mux.HandleFunc("/api/ipsec/sessions/search_phase2", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"rows": [
				{
					"phase2desc": "Child SA 1",
					"name": "child-1",
					"spi-in": "c1234567",
					"spi-out": "c7654321",
					"install-time": "60",
					"rekey-time": "3200",
					"life-time": "3600",
					"bytes-in": "5120",
					"bytes-out": "10240",
					"packets-in": "50",
					"packets-out": "100",
					"state": "INSTALLED"
				}
			]
		}`))
	})

	mux.HandleFunc("/api/ipsec/service/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status": "running"}`))
	})

	server := httptest.NewServer(mux)
	defer server.Close()

	client := newCollectorTestClient(t, server)

	c := &ipsecCollector{subsystem: IPsecSubsystem}
	c.Register(namespace, "test", promslog.NewNopLogger())

	metrics := collectMetrics(t, c, client)

	// Phase1: 6 metrics (status, install_time, bytes_in, bytes_out, packets_in, packets_out)
	// Phase2: 8 metrics (install_time, bytes_in, bytes_out, packets_in, packets_out, rekey_time,
	//                    life_time, established (#578))
	// 1 serviceRunning
	// Total: 6 + 8 + 1 = 15
	expectedCount := 15
	if len(metrics) != expectedCount {
		t.Errorf("expected %d metrics, got %d", expectedCount, len(metrics))
	}

	// #106: phase1 bytes/packets are cumulative counters (matching phase2).
	assertMetricsAreCounters(t, metrics,
		"opnsense_ipsec_phase1_bytes_in_total",
		"opnsense_ipsec_phase1_bytes_out_total",
		"opnsense_ipsec_phase1_packets_in_total",
		"opnsense_ipsec_phase1_packets_out_total",
	)
}

// TestIPsecCollector_CounterMetricsEndInTotal guards #464 (the same defect
// class #418 fixed for the firewall collector — see
// TestFirewallCollector_CounterMetricsEndInTotal): OTLP->Prometheus
// canonicalization appends `_total` to every monotonic sum regardless of the
// Go-declared name, so a CounterValue metric declared without `_total`
// produces two different names depending on backend (direct /metrics vs the
// supported OTLP-bridged live backend) and any consumer written against the
// unsuffixed name returns no data on the supported live backend.
func TestIPsecCollector_CounterMetricsEndInTotal(t *testing.T) {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/ipsec/sessions/search_phase1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"rows": [
				{
					"phase1desc": "Site-to-Site Tunnel",
					"connected": true,
					"ikeid": "1",
					"name": "con1",
					"install-time": "120",
					"bytes-in": 10240,
					"bytes-out": 20480,
					"packets-in": 100,
					"packets-out": 200
				}
			],
			"rowCount": 1,
			"total": 1,
			"current": 1
		}`))
	})

	mux.HandleFunc("/api/ipsec/sessions/search_phase2", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"rows": [
				{
					"phase2desc": "Child SA 1",
					"name": "child-1",
					"spi-in": "c1234567",
					"spi-out": "c7654321",
					"install-time": "60",
					"rekey-time": "3200",
					"life-time": "3600",
					"bytes-in": "5120",
					"bytes-out": "10240",
					"packets-in": "50",
					"packets-out": "100"
				}
			]
		}`))
	})

	mux.HandleFunc("/api/ipsec/service/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status": "running"}`))
	})

	server := httptest.NewServer(mux)
	defer server.Close()

	client := newCollectorTestClient(t, server)

	c := &ipsecCollector{subsystem: IPsecSubsystem}
	c.Register(namespace, "test", promslog.NewNopLogger())

	metrics := collectMetrics(t, c, client)

	checked := 0
	for _, m := range metrics {
		d := &dto.Metric{}
		_ = m.Write(d)
		if d.Counter == nil {
			continue
		}
		checked++
		name := descFQName(m.Desc().String())
		if name == "" {
			t.Fatalf("could not parse fqName from descriptor: %s", m.Desc().String())
		}
		if !strings.HasSuffix(name, "_total") {
			t.Errorf("counter metric %q is emitted with CounterValue but its name does not end in _total", name)
		}
	}
	if checked == 0 {
		t.Fatal("expected at least one CounterValue metric from the ipsec collector")
	}
}

func TestIPsecCollector_Update_NoPhase2(t *testing.T) {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/ipsec/sessions/search_phase1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"rows": [
				{
					"phase1desc": "Disconnected Tunnel",
					"connected": false,
					"ikeid": "2",
					"name": "con2",
					"install-time": "0",
					"bytes-in": 0,
					"bytes-out": 0,
					"packets-in": 0,
					"packets-out": 0
				}
			],
			"rowCount": 1,
			"total": 1,
			"current": 1
		}`))
	})

	mux.HandleFunc("/api/ipsec/sessions/search_phase2", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"rows": []
		}`))
	})

	mux.HandleFunc("/api/ipsec/service/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status": "running"}`))
	})

	server := httptest.NewServer(mux)
	defer server.Close()

	client := newCollectorTestClient(t, server)

	c := &ipsecCollector{subsystem: IPsecSubsystem}
	c.Register(namespace, "test", promslog.NewNopLogger())

	metrics := collectMetrics(t, c, client)

	// Phase1 only: 6 metrics + 1 serviceRunning
	expectedCount := 7
	if len(metrics) != expectedCount {
		t.Errorf("expected %d metrics, got %d", expectedCount, len(metrics))
	}

	// Verify connected=0
	foundConnected := false
	for _, m := range metrics {
		if getMetricValue(m) == 0 {
			foundConnected = true
			break
		}
	}
	if !foundConnected {
		t.Error("expected to find a metric with value 0 for disconnected tunnel")
	}
}

func TestIPsecCollector_Update_NoSPILabels(t *testing.T) {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/ipsec/sessions/search_phase1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"rows": [
				{
					"phase1desc": "Site-to-Site Tunnel",
					"connected": true,
					"ikeid": "1",
					"name": "con1",
					"install-time": "120",
					"bytes-in": 10240,
					"bytes-out": 20480,
					"packets-in": 100,
					"packets-out": 200
				}
			],
			"rowCount": 1,
			"total": 1,
			"current": 1
		}`))
	})

	mux.HandleFunc("/api/ipsec/sessions/search_phase2", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"rows": [
				{
					"phase2desc": "Child SA 1",
					"name": "child-1",
					"spi-in": "c1234567",
					"spi-out": "c7654321",
					"install-time": "60",
					"rekey-time": "3200",
					"life-time": "3600",
					"bytes-in": "5120",
					"bytes-out": "10240",
					"packets-in": "50",
					"packets-out": "100"
				}
			]
		}`))
	})

	mux.HandleFunc("/api/ipsec/service/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status": "running"}`))
	})

	server := httptest.NewServer(mux)
	defer server.Close()

	client := newCollectorTestClient(t, server)

	c := &ipsecCollector{subsystem: IPsecSubsystem}
	c.Register(namespace, "test", promslog.NewNopLogger())

	metrics := collectMetrics(t, c, client)

	phase2Seen := false
	for _, m := range metrics {
		labels := getMetricLabels(m)
		if _, ok := labels["spi_in"]; ok {
			t.Errorf("metric %s carries forbidden spi_in label", m.Desc().String())
		}
		if _, ok := labels["spi_out"]; ok {
			t.Errorf("metric %s carries forbidden spi_out label", m.Desc().String())
		}
		if labels["phase1_name"] == "con1" {
			phase2Seen = true
		}
	}
	if !phase2Seen {
		t.Error("expected phase2 metrics with phase1_name label to be emitted")
	}
}

func TestIPsecCollector_Update_DedupeRekeyOverlap(t *testing.T) {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/ipsec/sessions/search_phase1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"rows": [
				{
					"phase1desc": "Site-to-Site Tunnel",
					"connected": true,
					"ikeid": "1",
					"name": "con1",
					"install-time": "120",
					"bytes-in": 10240,
					"bytes-out": 20480,
					"packets-in": 100,
					"packets-out": 200
				}
			],
			"rowCount": 1,
			"total": 1,
			"current": 1
		}`))
	})

	// Two SAs for the same child (rekey overlap: old SA still installed) plus
	// one distinct child. Without dedupe this would emit duplicate label sets.
	// States mirror a real rekey transition: the old SA is winding down
	// (REKEYED), the new one has taken over (INSTALLED) -- #578's
	// phase2_established must follow the SAME "newest" dedupe winner as every
	// other phase2_* metric, i.e. read 1 (from the new row), not 0.
	mux.HandleFunc("/api/ipsec/sessions/search_phase2", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"rows": [
				{
					"phase2desc": "Child SA 1",
					"name": "child-1",
					"spi-in": "cOLD1111",
					"spi-out": "cOLD2222",
					"install-time": "7200",
					"rekey-time": "100",
					"life-time": "400",
					"bytes-in": "1000",
					"bytes-out": "2000",
					"packets-in": "10",
					"packets-out": "20",
					"state": "REKEYED"
				},
				{
					"phase2desc": "Child SA 1",
					"name": "child-1",
					"spi-in": "cNEW1111",
					"spi-out": "cNEW2222",
					"install-time": "60",
					"rekey-time": "3200",
					"life-time": "3600",
					"bytes-in": "5120",
					"bytes-out": "10240",
					"packets-in": "50",
					"packets-out": "100",
					"state": "INSTALLED"
				},
				{
					"phase2desc": "Child SA 2",
					"name": "child-2",
					"spi-in": "cAAA1111",
					"spi-out": "cAAA2222",
					"install-time": "30",
					"rekey-time": "3300",
					"life-time": "3700",
					"bytes-in": "999",
					"bytes-out": "888",
					"packets-in": "9",
					"packets-out": "8",
					"state": "INSTALLED"
				}
			]
		}`))
	})

	mux.HandleFunc("/api/ipsec/service/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status": "running"}`))
	})

	server := httptest.NewServer(mux)
	defer server.Close()

	client := newCollectorTestClient(t, server)

	c := &ipsecCollector{subsystem: IPsecSubsystem}
	c.Register(namespace, "test", promslog.NewNopLogger())

	metrics := collectMetrics(t, c, client)

	// Phase1: 6, Phase2: 8 per unique (desc, name) child (2 children, #578 adds
	// established), serviceRunning: 1.
	expectedCount := 6 + 8*2 + 1
	if len(metrics) != expectedCount {
		t.Errorf("expected %d metrics, got %d", expectedCount, len(metrics))
	}

	// established must come from the dedupe WINNER (the newest SA, install-time
	// 60, state INSTALLED) not the old REKEYED row it replaced.
	established := metricsByDesc(metrics, "opnsense_ipsec_phase2_established")
	if len(established) != 2 {
		t.Fatalf("expected 2 phase2_established metrics, got %d", len(established))
	}
	for _, m := range established {
		labels := getMetricLabels(m)
		if labels["name"] == "child-1" {
			if v := getMetricValue(m); v != 1 {
				t.Errorf("expected child-1 established=1 (newest SA state INSTALLED), got %v", v)
			}
		}
	}

	// Exactly one install_time series per child; child-1 values must come from the
	// row with the smallest install-time (newest SA).
	installTimes := metricsByDesc(metrics, "opnsense_ipsec_phase2_install_time")
	if len(installTimes) != 2 {
		t.Fatalf("expected 2 phase2_install_time metrics, got %d", len(installTimes))
	}
	for _, m := range installTimes {
		labels := getMetricLabels(m)
		if labels["name"] == "child-1" {
			if v := getMetricValue(m); v != 60 {
				t.Errorf("expected child-1 install_time from newest SA (60), got %v", v)
			}
		}
	}

	bytesIn := metricsByDesc(metrics, "opnsense_ipsec_phase2_bytes_in_total")
	if len(bytesIn) != 2 {
		t.Fatalf("expected 2 phase2_bytes_in metrics, got %d", len(bytesIn))
	}
	for _, m := range bytesIn {
		labels := getMetricLabels(m)
		switch labels["name"] {
		case "child-1":
			if v := getMetricValue(m); v != 5120 {
				t.Errorf("expected child-1 bytes_in from newest SA (5120), got %v", v)
			}
		case "child-2":
			if v := getMetricValue(m); v != 999 {
				t.Errorf("expected child-2 bytes_in 999, got %v", v)
			}
		}
	}
}

// ipsecKernelMux wires the full established-tunnel scenario: phase1 connected,
// empty phase2, running service, a pool with two leases, two kernel SAs (one per
// direction, reqid 1, no NAT-T), two SPD policies (in/out), and enabled+clean
// legacy status.
func ipsecKernelMux(t *testing.T) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/ipsec/sessions/search_phase1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows":[{"phase1desc":"devbox","connected":true,"ikeid":"1","name":"con1","install-time":"120","bytes-in":1,"bytes-out":1,"packets-in":1,"packets-out":1}],"rowCount":1,"total":1,"current":1}`))
	})
	mux.HandleFunc("/api/ipsec/sessions/search_phase2", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows":[]}`))
	})
	mux.HandleFunc("/api/ipsec/service/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"running"}`))
	})
	mux.HandleFunc("/api/ipsec/leases/pools", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"pools":{"testpool":{"name":"testpool","net":"10.97.0.1","online":1,"offline":0,"size":254}},"leases":[{"pool":"testpool","address":"10.97.0.1","online":true,"user":"ctclient"},{"pool":"testpool","address":"10.97.0.2","online":false,"user":"roamer"}]}`))
	})
	// bytes_current/allocated differ between the two rows in the reqid=1 group
	// (simulating the two SPIs a rekey briefly overlaps) so tests can pin that
	// the collector aggregates via max (#578), same as the existing addtime
	// fields already do for age. hard/soft limits are identical across both rows
	// (a real box's config doesn't vary per-SPI within one child SA).
	mux.HandleFunc("/api/ipsec/sad/search", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows":[{"src":"172.16.9.1","dst":"172.16.9.100","satype":"esp","spi":"c6524517","reqid":1,"state":"mature","addtime_diff":45,"addtime_hard":3960,"addtime_soft":3306,"ikeid":null,"phase1desc":null,"phase2desc":null,"bytes_current":500000,"bytes_hard":50000000,"bytes_soft":40000000,"allocated":500,"allocated_hard":100000,"allocated_soft":80000},{"src":"172.16.9.100","dst":"172.16.9.1","satype":"esp","spi":"cac34f73","reqid":1,"state":"mature","addtime_diff":30,"addtime_hard":3960,"addtime_soft":3548,"ikeid":null,"phase1desc":null,"phase2desc":null,"bytes_current":900000,"bytes_hard":50000000,"bytes_soft":40000000,"allocated":900,"allocated_hard":100000,"allocated_soft":80000}]}`))
	})
	mux.HandleFunc("/api/ipsec/spd/search", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows":[{"dir":"in","reqid":"1"},{"dir":"out","reqid":"1"}]}`))
	})
	mux.HandleFunc("/api/ipsec/legacy_subsystem/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"enabled":true,"isDirty":false}`))
	})
	return mux
}

func TestIPsecCollector_Update_Kernel(t *testing.T) {
	server := httptest.NewServer(ipsecKernelMux(t))
	defer server.Close()
	client := newCollectorTestClient(t, server)

	c := &ipsecCollector{subsystem: IPsecSubsystem}
	c.Register(namespace, "test", promslog.NewNopLogger())

	metrics := collectMetrics(t, c, client)

	// phase1:6, phase2:0, service:1, pools:3, lease_online:0 (details off),
	// sad_entries:1 (esp), sa age/hard/soft:3, nat:1, spd:2 (in/out),
	// config_dirty+legacy_enabled:2 => 19 (sad contributes 5: 1 entries + 3
	// age/lifetime + 1 nat), plus #578's 6 SA byte/allocation series (current +
	// soft + hard limit, for both bytes and allocations) => 25.
	if got := len(metrics); got != 25 {
		t.Errorf("expected 25 metrics with details off, got %d", got)
	}

	var forbidden []string
	for _, m := range metrics {
		labels := getMetricLabels(m)
		for _, banned := range []string{"spi", "spi_in", "spi_out", "src", "dst", "address"} {
			if _, ok := labels[banned]; ok {
				forbidden = append(forbidden, banned)
			}
		}
		desc := m.Desc().String()
		switch {
		case strings.Contains(desc, "ipsec_sad_entries"):
			if labels["satype"] != "esp" {
				t.Errorf("sad_entries satype wrong: %v", labels)
			}
			if v := getMetricValue(m); v != 2 {
				t.Errorf("expected sad_entries=2 (two SAs), got %v", v)
			}
		case strings.Contains(desc, "ipsec_sa_age_seconds"):
			if labels["reqid"] != "1" {
				t.Errorf("sa_age reqid label wrong: %v", labels)
			}
			if v := getMetricValue(m); v != 45 {
				t.Errorf("expected sa_age=45 (max age in reqid group), got %v", v)
			}
		case strings.Contains(desc, "ipsec_sa_lifetime_soft_seconds"):
			if v := getMetricValue(m); v != 3306 {
				t.Errorf("expected sa_lifetime_soft=3306 (min soft), got %v", v)
			}
		case strings.Contains(desc, "ipsec_sad_nat_traversal"):
			if v := getMetricValue(m); v != 0 {
				t.Errorf("expected nat_traversal=0 (no nat field), got %v", v)
			}
		case strings.Contains(desc, "ipsec_sa_bytes_current_total"):
			if v := getMetricValue(m); v != 900000 {
				t.Errorf("expected sa_bytes_current=900000 (max across the reqid group), got %v", v)
			}
		case strings.Contains(desc, "ipsec_sa_bytes_soft_limit"):
			if v := getMetricValue(m); v != 40000000 {
				t.Errorf("expected sa_bytes_soft_limit=40000000, got %v", v)
			}
		case strings.Contains(desc, "ipsec_sa_bytes_hard_limit"):
			if v := getMetricValue(m); v != 50000000 {
				t.Errorf("expected sa_bytes_hard_limit=50000000, got %v", v)
			}
		case strings.Contains(desc, "ipsec_sa_allocated_current_total"):
			if v := getMetricValue(m); v != 900 {
				t.Errorf("expected sa_allocated_current=900 (max across the reqid group), got %v", v)
			}
		case strings.Contains(desc, "ipsec_sa_allocated_soft_limit"):
			if v := getMetricValue(m); v != 80000 {
				t.Errorf("expected sa_allocated_soft_limit=80000, got %v", v)
			}
		case strings.Contains(desc, "ipsec_sa_allocated_hard_limit"):
			if v := getMetricValue(m); v != 100000 {
				t.Errorf("expected sa_allocated_hard_limit=100000, got %v", v)
			}
		case strings.Contains(desc, "ipsec_config_dirty"):
			if v := getMetricValue(m); v != 0 {
				t.Errorf("expected config_dirty=0, got %v", v)
			}
		case strings.Contains(desc, "ipsec_legacy_enabled"):
			if v := getMetricValue(m); v != 1 {
				t.Errorf("expected legacy_enabled=1, got %v", v)
			}
		}
	}
	if len(forbidden) > 0 {
		t.Errorf("metrics carry forbidden high-cardinality labels: %v", forbidden)
	}

	// spd_policies: one series per direction, each value 1.
	spd := metricsByDesc(metrics, "opnsense_ipsec_spd_policies")
	if len(spd) != 2 {
		t.Errorf("expected 2 spd_policies series, got %d", len(spd))
	}
}

func TestIPsecCollector_Update_LeaseDetailsOptIn(t *testing.T) {
	server := httptest.NewServer(ipsecKernelMux(t))
	defer server.Close()
	client := newCollectorTestClient(t, server)

	c := &ipsecCollector{subsystem: IPsecSubsystem}
	c.Register(namespace, "test", promslog.NewNopLogger())
	c.SetDetailsEnabled(true)

	metrics := collectMetrics(t, c, client)

	// 25 baseline (see TestIPsecCollector_Update_Kernel) + 2 lease_online series
	// (ctclient online, roamer offline).
	if got := len(metrics); got != 27 {
		t.Errorf("expected 27 metrics with lease details on, got %d", got)
	}

	leases := metricsByDesc(metrics, "opnsense_ipsec_lease_online")
	if len(leases) != 2 {
		t.Fatalf("expected 2 lease_online series, got %d", len(leases))
	}
	for _, m := range leases {
		labels := getMetricLabels(m)
		switch labels["user"] {
		case "ctclient":
			if getMetricValue(m) != 1 {
				t.Error("expected ctclient online=1")
			}
		case "roamer":
			if getMetricValue(m) != 0 {
				t.Error("expected roamer online=0")
			}
		default:
			t.Errorf("unexpected lease user label: %v", labels)
		}
	}
}

func TestIPsecCollector_Name(t *testing.T) {
	c := &ipsecCollector{subsystem: IPsecSubsystem}
	if c.Name() != IPsecSubsystem {
		t.Errorf("expected %s, got %s", IPsecSubsystem, c.Name())
	}
}

func TestIPsecCollector_Update_Pools(t *testing.T) {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/ipsec/sessions/search_phase1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"rows": [
				{
					"phase1desc": "Site-to-Site Tunnel",
					"connected": true,
					"ikeid": "1",
					"name": "con1",
					"install-time": "120",
					"bytes-in": 10240,
					"bytes-out": 20480,
					"packets-in": 100,
					"packets-out": 200
				}
			],
			"rowCount": 1,
			"total": 1,
			"current": 1
		}`))
	})

	mux.HandleFunc("/api/ipsec/sessions/search_phase2", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows": []}`))
	})

	mux.HandleFunc("/api/ipsec/service/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status": "running"}`))
	})

	mux.HandleFunc("/api/ipsec/leases/pools", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"pools": {
				"defaultv4": {"name": "defaultv4", "net": "10.18.0.0/24", "online": 1, "offline": 2, "size": 254}
			},
			"leases": []
		}`))
	})

	server := httptest.NewServer(mux)
	defer server.Close()

	client := newCollectorTestClient(t, server)

	c := &ipsecCollector{subsystem: IPsecSubsystem}
	c.Register(namespace, "test", promslog.NewNopLogger())

	metrics := collectMetrics(t, c, client)

	// Phase1: 6 metrics + serviceRunning: 1 + pools: 3 (online, offline, size)
	// No phase2 rows => 0 phase2 metrics
	expectedCount := 6 + 1 + 3
	if len(metrics) != expectedCount {
		t.Errorf("expected %d metrics, got %d", expectedCount, len(metrics))
	}

	// Spot-check pool metrics
	foundOnline, foundOffline, foundSize := false, false, false
	for _, m := range metrics {
		desc := m.Desc().String()
		labels := getMetricLabels(m)
		val := getMetricValue(m)
		switch {
		case strings.Contains(desc, "ipsec_pool_leases_online"):
			foundOnline = true
			if labels["pool"] != "defaultv4" || labels["net"] != "10.18.0.0/24" || val != 1 {
				t.Errorf("pool_leases_online wrong: labels=%v val=%v", labels, val)
			}
		case strings.Contains(desc, "ipsec_pool_leases_offline"):
			foundOffline = true
			if labels["pool"] != "defaultv4" || val != 2 {
				t.Errorf("pool_leases_offline wrong: labels=%v val=%v", labels, val)
			}
		case strings.Contains(desc, "ipsec_pool_size"):
			foundSize = true
			if labels["pool"] != "defaultv4" || val != 254 {
				t.Errorf("pool_size wrong: labels=%v val=%v", labels, val)
			}
		}
	}
	if !foundOnline {
		t.Error("expected ipsec_pool_leases_online metric to be emitted")
	}
	if !foundOffline {
		t.Error("expected ipsec_pool_leases_offline metric to be emitted")
	}
	if !foundSize {
		t.Error("expected ipsec_pool_size metric to be emitted")
	}
}

func TestIPsecCollector_Update_PoolsUnconfigured(t *testing.T) {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/ipsec/sessions/search_phase1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows": [], "rowCount": 0, "total": 0, "current": 1}`))
	})

	mux.HandleFunc("/api/ipsec/sessions/search_phase2", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows": []}`))
	})

	mux.HandleFunc("/api/ipsec/service/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status": "running"}`))
	})

	// Pools endpoint returns unconfigured (array) response
	mux.HandleFunc("/api/ipsec/leases/pools", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"pools": []}`))
	})

	server := httptest.NewServer(mux)
	defer server.Close()

	client := newCollectorTestClient(t, server)

	c := &ipsecCollector{subsystem: IPsecSubsystem}
	c.Register(namespace, "test", promslog.NewNopLogger())

	metrics := collectMetrics(t, c, client)

	// No phase1, no phase2, no pools; only serviceRunning
	expectedCount := 1
	if len(metrics) != expectedCount {
		t.Errorf("expected %d metrics (serviceRunning only), got %d", expectedCount, len(metrics))
	}
}

// #578: opnsense_ipsec_phase2_established closes the "phase1 up, one child SA
// dead" blind spot the issue was filed against -- Connected only exists at the
// phase1 (IKE SA) level, so a dashboard built only on today's metrics reads a
// tunnel as fully healthy even when one of its child SAs failed or never
// installed. Pins that state=="INSTALLED" reads 1 and every other state (here
// DESTROYING, a child SA actively tearing down) reads 0, per child SA.
func TestIPsecCollector_Update_Phase2Established(t *testing.T) {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/ipsec/sessions/search_phase1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows":[{"phase1desc":"Site-to-Site","connected":true,"ikeid":"1","name":"con1","install-time":"120","bytes-in":1,"bytes-out":1,"packets-in":1,"packets-out":1}],"rowCount":1,"total":1,"current":1}`))
	})
	mux.HandleFunc("/api/ipsec/sessions/search_phase2", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows":[
			{"phase2desc":"Healthy Child","name":"child-good","install-time":"60","rekey-time":"3200","life-time":"3600","bytes-in":"1","bytes-out":"1","packets-in":"1","packets-out":"1","state":"INSTALLED"},
			{"phase2desc":"Dead Child","name":"child-dead","install-time":"5","rekey-time":"3200","life-time":"3600","bytes-in":"0","bytes-out":"0","packets-in":"0","packets-out":"0","state":"DESTROYING"}
		]}`))
	})
	mux.HandleFunc("/api/ipsec/service/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status": "running"}`))
	})

	server := httptest.NewServer(mux)
	defer server.Close()
	client := newCollectorTestClient(t, server)

	c := &ipsecCollector{subsystem: IPsecSubsystem}
	c.Register(namespace, "test", promslog.NewNopLogger())

	metrics := collectMetrics(t, c, client)

	established := metricsByDesc(metrics, "opnsense_ipsec_phase2_established")
	if len(established) != 2 {
		t.Fatalf("expected 2 phase2_established series, got %d", len(established))
	}
	for _, m := range established {
		labels := getMetricLabels(m)
		switch labels["name"] {
		case "child-good":
			if v := getMetricValue(m); v != 1 {
				t.Errorf("expected child-good established=1 (state INSTALLED), got %v", v)
			}
		case "child-dead":
			if v := getMetricValue(m); v != 0 {
				t.Errorf("expected child-dead established=0 (state DESTROYING), got %v", v)
			}
		default:
			t.Errorf("unexpected phase2 name label: %v", labels)
		}
	}
}

// #578: a hard/soft byte or allocation limit of 0 means "unlimited" in
// strongSwan/setkey's own convention -- emitting it as a literal 0 gauge would
// read as "this SA has zero bytes of budget left", the exact opposite of the
// truth. Pins that an unconfigured limit produces NO series while the
// always-real "current usage" counter still does, at the same value the wire
// reported (no fabricated zero, no fabricated absence either way).
func TestIPsecCollector_Update_SABytesLimitGating(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/ipsec/sessions/search_phase1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows":[{"phase1desc":"devbox","connected":true,"ikeid":"1","name":"con1","install-time":"120","bytes-in":1,"bytes-out":1,"packets-in":1,"packets-out":1}],"rowCount":1,"total":1,"current":1}`))
	})
	mux.HandleFunc("/api/ipsec/sessions/search_phase2", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows":[]}`))
	})
	mux.HandleFunc("/api/ipsec/service/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"running"}`))
	})
	mux.HandleFunc("/api/ipsec/sad/search", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows":[{"src":"a","dst":"b","satype":"esp","spi":"deadbeef","reqid":9,"addtime_diff":5,"addtime_hard":3600,"addtime_soft":3000,"ikeid":null,"phase1desc":null,"phase2desc":null,"bytes_current":123,"bytes_hard":0,"bytes_soft":0,"allocated":7,"allocated_hard":0,"allocated_soft":0}]}`))
	})
	mux.HandleFunc("/api/ipsec/spd/search", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows":[]}`))
	})
	mux.HandleFunc("/api/ipsec/legacy_subsystem/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"enabled":true,"isDirty":false}`))
	})

	server := httptest.NewServer(mux)
	defer server.Close()
	client := newCollectorTestClient(t, server)

	c := &ipsecCollector{subsystem: IPsecSubsystem}
	c.Register(namespace, "test", promslog.NewNopLogger())

	metrics := collectMetrics(t, c, client)

	bytesCurrent := metricsByDesc(metrics, "opnsense_ipsec_sa_bytes_current_total")
	if len(bytesCurrent) != 1 || getMetricValue(bytesCurrent[0]) != 123 {
		t.Errorf("expected exactly one sa_bytes_current_total=123, got %v", bytesCurrent)
	}
	allocCurrent := metricsByDesc(metrics, "opnsense_ipsec_sa_allocated_current_total")
	if len(allocCurrent) != 1 || getMetricValue(allocCurrent[0]) != 7 {
		t.Errorf("expected exactly one sa_allocated_current_total=7, got %v", allocCurrent)
	}
	for _, name := range []string{
		"opnsense_ipsec_sa_bytes_soft_limit",
		"opnsense_ipsec_sa_bytes_hard_limit",
		"opnsense_ipsec_sa_allocated_soft_limit",
		"opnsense_ipsec_sa_allocated_hard_limit",
	} {
		if got := metricsByDesc(metrics, name); len(got) != 0 {
			t.Errorf("expected NO %s series when the wire value is 0 (unconfigured), got %d", name, len(got))
		}
	}
}

// #1618: Verify through the real ipsecCollector entry point that a mock
// honouring the posted search_phase2 id emits all Phase 2 metrics for both a
// legacy conN tunnel (ikeid "1", name "con1") and a swanctl UUID tunnel, with
// existing metric names and labels unchanged.
func TestIPsecCollector_Update_LegacyAndUUIDPhase2(t *testing.T) {
	const uuidConn = "5e891b0c-ca13-4e38-a7c0-a2aa891c30b4"

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ipsec/sessions/search_phase1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows":[
			{"phase1desc":"Legacy Site Tunnel","connected":true,"ikeid":"1","name":"con1","install-time":"120","bytes-in":100,"bytes-out":200,"packets-in":1,"packets-out":2},
			{"phase1desc":"Swanctl Tunnel","connected":true,"ikeid":"` + uuidConn + `","name":"` + uuidConn + `","install-time":"240","bytes-in":300,"bytes-out":400,"packets-in":3,"packets-out":4}
		],"rowCount":2,"total":2,"current":1}`))
	})

	phase2ByConn := map[string]string{
		"con1":   `{"rows":[{"phase2desc":"Legacy Child","name":"con1-child","install-time":"60","rekey-time":"3000","life-time":"3600","bytes-in":"50","bytes-out":"60","packets-in":"5","packets-out":"6","state":"INSTALLED"}]}`,
		uuidConn: `{"rows":[{"phase2desc":"Swanctl Child","name":"swanctl-child","install-time":"90","rekey-time":"3100","life-time":"3600","bytes-in":"70","bytes-out":"80","packets-in":"7","packets-out":"8","state":"INSTALLED"}]}`,
	}
	mux.HandleFunc("/api/ipsec/sessions/search_phase2", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode search_phase2 request body: %v", err)
		}
		if body, ok := phase2ByConn[req.ID]; ok {
			w.Write([]byte(body))
			return
		}
		w.Write([]byte(`{"rows":[]}`))
	})
	mux.HandleFunc("/api/ipsec/service/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"running"}`))
	})

	server := httptest.NewServer(mux)
	defer server.Close()
	client := newCollectorTestClient(t, server)

	c := &ipsecCollector{subsystem: IPsecSubsystem}
	c.Register(namespace, "test", promslog.NewNopLogger())

	metrics := collectMetrics(t, c, client)

	phase2Families := []string{
		"opnsense_ipsec_phase2_install_time",
		"opnsense_ipsec_phase2_bytes_in_total",
		"opnsense_ipsec_phase2_bytes_out_total",
		"opnsense_ipsec_phase2_packets_in_total",
		"opnsense_ipsec_phase2_packets_out_total",
		"opnsense_ipsec_phase2_rekey_time",
		"opnsense_ipsec_phase2_life_time",
		"opnsense_ipsec_phase2_established",
	}

	wantLabelKeys := []string{"description", "name", "phase1_name", "opnsense_instance"}
	for _, family := range phase2Families {
		got := metricsByDesc(metrics, family)
		if len(got) != 2 {
			t.Errorf("%s: expected 2 series (con1 + UUID), got %d", family, len(got))
			continue
		}
		seen := map[string]bool{}
		for _, m := range got {
			labels := getMetricLabels(m)
			if len(labels) != len(wantLabelKeys) {
				t.Errorf("%s: expected label keys %v, got %v", family, wantLabelKeys, labels)
			}
			for _, k := range wantLabelKeys {
				if _, ok := labels[k]; !ok {
					t.Errorf("%s: missing expected label %q in %v", family, k, labels)
				}
			}
			seen[labels["phase1_name"]] = true
			switch labels["phase1_name"] {
			case "con1":
				if labels["name"] != "con1-child" || labels["description"] != "Legacy Child" {
					t.Errorf("%s (con1): unexpected labels %v", family, labels)
				}
			case uuidConn:
				if labels["name"] != "swanctl-child" || labels["description"] != "Swanctl Child" {
					t.Errorf("%s (UUID): unexpected labels %v", family, labels)
				}
			default:
				t.Errorf("%s: unexpected phase1_name %q", family, labels["phase1_name"])
			}
		}
		if !seen["con1"] || !seen[uuidConn] {
			t.Errorf("%s: expected both con1 and UUID series, got %v", family, seen)
		}
	}
}

// #1535 (AC1): With mixed connected/disconnected Phase 1 rows, the collector
// must only POST search_phase2 for connected rows, while preserving tunnel
// order and all Phase 1 and Phase 2 metrics.
func TestIPsecCollector_Update_MixedConnectedSkipsDisconnectedPhase2(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/ipsec/sessions/search_phase1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"rows":[
			{"phase1desc":"Tunnel A","connected":true,"ikeid":"1","name":"con-up-1","install-time":"120","bytes-in":100,"bytes-out":200,"packets-in":1,"packets-out":2},
			{"phase1desc":"Tunnel B","connected":false,"ikeid":"2","name":"con-down","install-time":"0","bytes-in":0,"bytes-out":0,"packets-in":0,"packets-out":0},
			{"phase1desc":"Tunnel C","connected":true,"ikeid":"3","name":"con-up-2","install-time":"240","bytes-in":300,"bytes-out":400,"packets-in":3,"packets-out":4}
		],"rowCount":3,"total":3,"current":1}`))
	})

	var postedIDs []string
	mux.HandleFunc("/api/ipsec/sessions/search_phase2", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode search_phase2 request body: %v", err)
		}
		postedIDs = append(postedIDs, req.ID)
		if req.ID == "con-down" {
			w.Write([]byte(`{"rows":[]}`))
			return
		}
		w.Write([]byte(`{"rows":[{"phase2desc":"Child","name":"child-` + req.ID + `","install-time":"60","rekey-time":"3000","life-time":"3600","bytes-in":"50","bytes-out":"60","packets-in":"5","packets-out":"6","state":"INSTALLED"}]}`))
	})
	mux.HandleFunc("/api/ipsec/service/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"running"}`))
	})

	server := httptest.NewServer(mux)
	defer server.Close()
	client := newCollectorTestClient(t, server)

	c := &ipsecCollector{subsystem: IPsecSubsystem}
	c.Register(namespace, "test", promslog.NewNopLogger())

	metrics := collectMetrics(t, c, client)

	wantPosted := []string{"con-up-1", "con-up-2"}
	if !slices.Equal(postedIDs, wantPosted) {
		t.Errorf("search_phase2 POST ids = %v, want %v", postedIDs, wantPosted)
	}

	// 3 phase1 rows * 6 metrics + 2 connected phase2 rows * 8 metrics + 1 serviceRunning = 35
	if got := len(metrics); got != 35 {
		t.Errorf("expected 35 metrics, got %d", got)
	}

	var phase1Order []string
	for _, m := range metricsByDesc(metrics, "opnsense_ipsec_phase1_status") {
		labels := getMetricLabels(m)
		phase1Order = append(phase1Order, labels["name"])
		switch labels["name"] {
		case "con-up-1", "con-up-2":
			if v := getMetricValue(m); v != 1 {
				t.Errorf("phase1_status(%s) = %v, want 1", labels["name"], v)
			}
		case "con-down":
			if v := getMetricValue(m); v != 0 {
				t.Errorf("phase1_status(con-down) = %v, want 0", v)
			}
		default:
			t.Errorf("unexpected phase1 name %q", labels["name"])
		}
	}
	wantOrder := []string{"con-up-1", "con-down", "con-up-2"}
	if !slices.Equal(phase1Order, wantOrder) {
		t.Errorf("phase1_status metric order = %v, want %v", phase1Order, wantOrder)
	}

	var phase2Parents []string
	for _, m := range metricsByDesc(metrics, "opnsense_ipsec_phase2_established") {
		phase2Parents = append(phase2Parents, getMetricLabels(m)["phase1_name"])
		if v := getMetricValue(m); v != 1 {
			t.Errorf("phase2_established = %v, want 1", v)
		}
	}
	if !slices.Equal(phase2Parents, wantPosted) {
		t.Errorf("phase2 parents = %v, want %v", phase2Parents, wantPosted)
	}
}
