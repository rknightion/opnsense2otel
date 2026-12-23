package collector

import "github.com/prometheus/client_golang/prometheus"

type dhcpLeaseGauges struct {
	total       *prometheus.Desc
	byInterface *prometheus.Desc
	reserved    *prometheus.Desc
	dynamic     *prometheus.Desc
}

func (g dhcpLeaseGauges) emit(ch chan<- prometheus.Metric, instance string, total, reserved, dynamic int, byInterface map[string]int) {
	ch <- prometheus.MustNewConstMetric(g.total, prometheus.GaugeValue, float64(total), instance)
	ch <- prometheus.MustNewConstMetric(g.reserved, prometheus.GaugeValue, float64(reserved), instance)
	ch <- prometheus.MustNewConstMetric(g.dynamic, prometheus.GaugeValue, float64(dynamic), instance)
	for iface, count := range byInterface {
		ch <- prometheus.MustNewConstMetric(g.byInterface, prometheus.GaugeValue, float64(count), iface, instance)
	}
}
