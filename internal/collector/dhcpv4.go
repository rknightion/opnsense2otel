package collector

import (
	"context"
	"log/slog"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rknightion/opnsense2otel/v6/opnsense"
)

type dhcpv4Collector struct {
	log *slog.Logger

	leaseGauges dhcpLeaseGauges
	leaseInfo   *prometheus.Desc

	subsystem      string
	instance       string
	detailsEnabled bool
}

func init() {
	collectorInstances = append(collectorInstances, &dhcpv4Collector{
		subsystem: Dhcpv4Subsystem,
	})
}

func (c *dhcpv4Collector) Name() string {
	return c.subsystem
}

func (c *dhcpv4Collector) Register(namespace, instanceLabel string, log *slog.Logger) {
	c.log = log
	c.instance = instanceLabel
	c.log.Debug("Registering collector", "collector", c.Name())

	c.leaseGauges.total = buildPrometheusDesc(c.subsystem, "leases",
		"Current number of ISC DHCPv4 leases",
		nil,
	)
	c.leaseGauges.byInterface = buildPrometheusDesc(c.subsystem, "leases_by_interface",
		"Number of ISC DHCPv4 leases per interface",
		[]string{"interface"},
	)
	c.leaseGauges.reserved = buildPrometheusDesc(c.subsystem, "leases_reserved",
		"Current number of reserved (static) ISC DHCPv4 leases",
		nil,
	)
	c.leaseGauges.dynamic = buildPrometheusDesc(c.subsystem, "leases_dynamic",
		"Current number of dynamic ISC DHCPv4 leases",
		nil,
	)
	c.leaseInfo = buildPrometheusDesc(c.subsystem, "lease_info",
		"Per-lease ISC DHCPv4 information (value is always 1; use labels). Only emitted when "+
			"--exporter.enable-dhcpv4-details is set. `device` is the raw logical interface id and "+
			"`interface` the assigned description; they diverge on VLAN children and bridges, and "+
			"only `device` joins against the interfaces metrics (the #544 item-5 pattern).",
		[]string{"address", "hostname", "mac", "interface", "type", "state", "status", "device"},
	)
}

func (c *dhcpv4Collector) SetDetailsEnabled(enabled bool) {
	c.detailsEnabled = enabled
}

func (c *dhcpv4Collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.leaseGauges.total
	ch <- c.leaseGauges.byInterface
	ch <- c.leaseGauges.reserved
	ch <- c.leaseGauges.dynamic
	ch <- c.leaseInfo
}

func (c *dhcpv4Collector) Update(ctx context.Context, client *opnsense.Client, ch chan<- prometheus.Metric) *opnsense.APICallError {
	data, err := client.FetchDHCPv4Leases()
	if err != nil {
		return err
	}

	// The legacy ISC DHCPv4 plugin is deprecated and absent on modern boxes; a 404
	// yields Present=false. Stay completely silent then, so leases=0 (plugin
	// absent) is never confused with a present-but-empty server (#87).
	if !data.Present {
		return nil
	}

	c.leaseGauges.emit(ch, c.instance, data.TotalLeases, data.ReservedCount, data.DynamicCount, data.LeasesByInterface)

	if c.detailsEnabled {
		for _, lease := range data.Leases {
			ch <- prometheus.MustNewConstMetric(
				c.leaseInfo,
				prometheus.GaugeValue,
				1,
				lease.Address,
				lease.Hostname,
				lease.MAC,
				lease.IfDescr,
				lease.Type,
				lease.State,
				lease.Status,
				lease.Device,
				c.instance,
			)
		}
	}

	return nil
}
