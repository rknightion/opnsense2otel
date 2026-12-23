package syslog

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Connection-slot self-metrics (#592 item 4).
//
// Before these, pressure on the listener's per-transport connection budget was
// observable only through logs_rejected_total{reason="conn_limit"} — a WALL-HIT
// counter. It tells an operator they have already run out of slots, never that they
// are about to, so there is no way to see a budget filling up and raise MaxConns
// before senders start being refused. Headroom needs the occupancy and the ceiling.
//
// The names carry `syslog` because the budget is this receiver's, not a pipeline-wide
// resource: the zenarmor HTTP receiver has its own, differently-shaped limits. A
// `source` label would be a constant here and would invite the two to be summed.
//
// Full names rather than Namespace+Name so there is exactly one spelling of each,
// shared with the tests. scripts/docgen/selfmetrics.go resolves a constant Name and
// errors loudly (never silently skips) on one it cannot, so this stays visible to the
// self-metric inventory and therefore to the Grafana coverage gate.
const (
	connSlotsInUseName = "opnsense_exporter_logs_syslog_conn_slots_in_use"
	connSlotsLimitName = "opnsense_exporter_logs_syslog_conn_slots_limit"
)

// registerSlotGauges reports a configured transport's budget directly from its
// semaphore. Reading occupancy at observation time avoids publishing a sample
// that a concurrent acquire or release has already made stale.
func registerSlotGauges(reg prometheus.Registerer, transport string, slots <-chan struct{}) {
	if reg == nil {
		return
	}
	labels := prometheus.Labels{"transport": transport}
	reg.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: connSlotsInUseName,
			Help: "Syslog receiver connection slots currently held, by transport. Each accepted " +
				"connection holds one slot for as long as it is served; a TLS connection holds one " +
				"from accept, BEFORE it has authenticated, which is why the pre-handshake deadline " +
				"exists. Read against logs_syslog_conn_slots_limit for headroom: this reaching the " +
				"limit is the point at which new senders start being refused and " +
				"logs_rejected_total{reason=\"conn_limit\"} begins to climb.",
			ConstLabels: labels,
		}, func() float64 { return float64(len(slots)) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: connSlotsLimitName,
			Help: "Syslog receiver connection-slot ceiling, by transport (--logs.syslog.max-conns). " +
				"The budget is PER TRANSPORT, not a shared pool: plain TCP and TLS hold separate " +
				"budgets of this size, so an unauthenticated plaintext flood cannot starve the mTLS " +
				"senders an operator trusts.",
			ConstLabels: labels,
		}, func() float64 { return float64(cap(slots)) }),
	)
}
