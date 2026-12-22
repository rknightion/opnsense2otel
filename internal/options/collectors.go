package options

import (
	"os"
	"strings"

	"github.com/alecthomas/kingpin/v2"
)

// CollectorFlag is the one description of a collector switch: its flag, the
// collector it controls, the switch it sets and what main logs about it.
// TestCollectorFlagsCoverAllSwitchFlags fails when an exporter.disable-*/enable-*
// flag is registered outside this list.
type CollectorFlag struct {
	Flag      string // kingpin flag name without leading --
	Subsystem string // collector.XxxSubsystem constant
	Detail    bool   // true when the flag toggles extra detail metrics rather than the collector itself
	Help      string // flag help text
	// Reason is why an enable-* flag defaults to off: extra per-poll API cost,
	// high/unbounded cardinality, or exposing sensitive data. Populated only for
	// enable-* entries. --exporter.enable-all-available (#517) surfaces it in the
	// per-collector log line it emits for every switch it turns on.
	Reason string
	// Field selects the switch this flag sets.
	Field func(*CollectorsDisableSwitch) *bool
	// OnLog and OffLog are logged at startup when the switch is on or off.
	OnLog, OffLog string

	value, userSet *bool
}

// OptIn reports whether the switch is off until the operator enables it.
func (f CollectorFlag) OptIn() bool { return strings.HasPrefix(f.Flag, "exporter.enable-") }

// envar is the environment variable that sets the flag.
func (f CollectorFlag) envar() string {
	return "OPN2OTEL_" + strings.ToUpper(strings.ReplaceAll(strings.TrimPrefix(f.Flag, "exporter."), "-", "_"))
}

// CollectorFlags lists every collector switch, in the order --help shows them.
// The Subsystem values must match the XxxSubsystem constants in internal/collector/collector.go.
// (collector cannot be imported here: opnsense/client.go already imports options, which
// would create a cycle.)
var CollectorFlags = registerCollectorFlags([]CollectorFlag{
	{Flag: "exporter.disable-arp-table", Subsystem: "arp_table", Field: func(s *CollectorsDisableSwitch) *bool { return &s.ARP },
		Help:   "Disable the scraping of the ARP table",
		OffLog: "arp collector disabled"},
	{Flag: "exporter.disable-interfaces", Subsystem: "interfaces", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Interfaces },
		Help:   "Disable the interfaces collector (per-interface traffic/link metrics)",
		OffLog: "interfaces collector disabled"},
	{Flag: "exporter.disable-protocol", Subsystem: "protocol", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Protocol },
		Help:   "Disable the protocol-statistics collector (TCP/UDP/IP/ICMP/ARP/CARP/pfsync counters)",
		OffLog: "protocol collector disabled"},
	{Flag: "exporter.disable-services", Subsystem: "services", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Services },
		Help:   "Disable the services collector (per-service running state)",
		OffLog: "services collector disabled"},
	{Flag: "exporter.enable-arp-details", Subsystem: "arp_table", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.ArpDetails },
		Help:   "Enable per-entry ARP metrics (ip/mac/hostname labels - high, churning cardinality). Off by default; the low-cardinality table_entries aggregate is always emitted.",
		Reason: "high, churning cardinality (per-entry ip/mac/hostname labels)",
		OnLog:  "arp per-entry details enabled"},
	{Flag: "exporter.disable-cron-table", Subsystem: "cron", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Cron },
		Help:   "Disable the scraping of the cron table",
		OffLog: "cron collector disabled"},
	{Flag: "exporter.disable-wireguard", Subsystem: "wireguard", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Wireguard },
		Help:   "Disable the scraping of Wireguard service",
		OffLog: "wireguard collector disabled"},
	{Flag: "exporter.disable-ipsec", Subsystem: "ipsec", Field: func(s *CollectorsDisableSwitch) *bool { return &s.IPsec },
		Help:   "Disable the scraping of IPSec service",
		OffLog: "ipsec collector disabled"},
	{Flag: "exporter.enable-ipsec-lease-details", Subsystem: "ipsec", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.IPsecLeaseDetails },
		Help:   "Enable per-lease IPsec mode-cfg detail metrics (opnsense_ipsec_lease_online with an unbounded road-warrior user label). Off by default; the per-pool lease aggregates stay always-on.",
		Reason: "unbounded road-warrior user label on the per-lease metric",
		OnLog:  "ipsec per-lease details enabled"},
	{Flag: "exporter.disable-unbound", Subsystem: "unbound_dns", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Unbound },
		Help:   "Disable the scraping of Unbound service",
		OffLog: "unbound collector disabled"},
	{Flag: "exporter.enable-unbound-infra", Subsystem: "unbound_dns", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.UnboundInfra },
		Help:   "Enable per-upstream infra cache RTT metrics from Unbound (cardinality scales with the resolver's infra cache; one series pair per upstream ip/host)",
		Reason: "cardinality scales with the resolver's infra cache (one series pair per upstream)",
		OnLog:  "unbound per-upstream infra cache metrics enabled"},
	{Flag: "exporter.enable-unbound-qstats", Subsystem: "unbound_dns", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.UnboundQStats },
		Help:   "Enable Unbound DNSBL query-stats totals and blocklist size metrics, plus local-zone/data/insecure-domain counts. Off by default: the query-stats totals call is backed by an expensive configd+python+pandas+DuckDB query (~1s per scheduled poll) - skipped entirely while query-stats logging (general.stats) is off on the box, but still paid for on every scheduled poll once it is on.",
		Reason: "backed by an expensive configd+python+pandas+DuckDB query (~1s per scheduled poll)",
		OnLog:  "unbound DNSBL query-stats totals and blocklist size metrics enabled"},
	{Flag: "exporter.disable-openvpn", Subsystem: "openvpn", Field: func(s *CollectorsDisableSwitch) *bool { return &s.OpenVPN },
		Help:   "Disable the scraping of OpenVPN service",
		OffLog: "openvpn collector disabled"},
	{Flag: "exporter.enable-openvpn-details", Subsystem: "openvpn", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.OpenVPNDetails },
		Help:   "Enable per-session detail metrics for OpenVPN (exposes usernames and per-client tunnel addresses)",
		Reason: "exposes usernames and per-client tunnel addresses",
		OnLog:  "openvpn per-session details enabled"},
	{Flag: "exporter.disable-firewall", Subsystem: "firewall", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Firewall },
		Help:   "Disable the scraping of the firewall (pf) metrics",
		OffLog: "firewall collector disabled"},
	// NAT rule inventory counts are opt-in (default-off, #221): each scheduled poll does
	// four extra GETs (one per MVC-managed NAT rule type: source_nat, d_nat,
	// one_to_one, npt) on top of the always-on pf/GeoIP calls, matching the
	// AGENTS.md convention that reserves enable-* for collectors with extra
	// per-poll API cost.
	{Flag: "exporter.enable-firewall-nat-counts", Subsystem: "firewall", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.FirewallNATCounts },
		Help:   "Enable the NAT rule inventory count metric (opnsense_firewall_nat_rules), broken down by type (source_nat, d_nat, one_to_one, npt) and enabled state. Off by default: each scheduled poll does four extra GETs, one per NAT rule type. Rules created before an admin migrated to the MVC-managed NAT backend are not counted; NAT rule pf hit/byte statistics do not exist upstream.",
		Reason: "four extra GETs per scheduled poll, one per NAT rule type",
		OnLog:  "firewall NAT rule inventory counts enabled"},
	{Flag: "exporter.disable-firmware", Subsystem: "firmware", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Firmware },
		Help:   "Disable the scraping of the firmware metrics",
		OffLog: "firmware collector disabled"},
	{Flag: "exporter.enable-firmware-package-details", Subsystem: "firmware", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.FirmwarePackageDetails },
		Help:   "Enable per-package firmware detail metrics (pending package updates and installed plugin inventory; adds one extra API call per scheduled poll)",
		Reason: "one extra API call per scheduled poll",
		OnLog:  "firmware per-package details enabled"},
	{Flag: "exporter.disable-system", Subsystem: "system", Field: func(s *CollectorsDisableSwitch) *bool { return &s.System },
		Help:   "Disable the scraping of system resource metrics (memory, uptime, disk, swap)",
		OffLog: "system collector disabled"},
	{Flag: "exporter.disable-temperature", Subsystem: "temperature", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Temperature },
		Help:   "Disable the scraping of temperature metrics",
		OffLog: "temperature collector disabled"},
	{Flag: "exporter.disable-dnsmasq", Subsystem: "dnsmasq", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Dnsmasq },
		Help:   "Disable the scraping of Dnsmasq DHCP leases",
		OffLog: "dnsmasq collector disabled"},
	{Flag: "exporter.enable-dnsmasq-details", Subsystem: "dnsmasq", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.DnsmasqDetails },
		Help:   "Enable per-lease detail metrics for Dnsmasq DHCP (high cardinality on large networks)",
		Reason: "high cardinality on large networks (per-lease detail metrics)",
		OnLog:  "dnsmasq per-lease details enabled"},
	{Flag: "exporter.disable-firewall-rules", Subsystem: "firewall_rule", Field: func(s *CollectorsDisableSwitch) *bool { return &s.FirewallRules },
		Help:   "Disable the scraping of firewall rule statistics",
		OffLog: "firewall rules collector disabled"},
	{Flag: "exporter.enable-firewall-rules-details", Subsystem: "firewall_rule", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.FirewallRulesDetails },
		Help:   "Enable per-rule detail metrics for firewall rules (high cardinality on large rulesets)",
		Reason: "high cardinality on large rulesets (per-rule detail metrics)",
		OnLog:  "firewall rules per-rule details enabled"},
	{Flag: "exporter.disable-mbuf", Subsystem: "mbuf", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Mbuf },
		Help:   "Disable the scraping of mbuf statistics",
		OffLog: "mbuf collector disabled"},
	{Flag: "exporter.disable-kernel-memory", Subsystem: "kernel_memory", Field: func(s *CollectorsDisableSwitch) *bool { return &s.KernelMemory },
		Help:   "Disable the kernel-memory collector (every FreeBSD UMA zone and malloc type from api/diagnostics/system/memory). On by default: UMA fail/sleep is the kernel's canonical could-not-allocate signal, covering pf state, socket and mbuf exhaustion, and a failure counter nobody has switched on is a failure counter nobody sees. About 2,600 series on a live 26.1 firewall (228 zones + 258 malloc types), against a 100k global budget, fetched by one extra GET on the 5-minute poll tier.",
		OffLog: "kernel memory collector disabled"},
	{Flag: "exporter.disable-ntp", Subsystem: "ntp", Field: func(s *CollectorsDisableSwitch) *bool { return &s.NTP },
		Help:   "Disable the scraping of NTP peer metrics",
		OffLog: "ntp collector disabled"},
	{Flag: "exporter.disable-certificates", Subsystem: "certificate", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Certificates },
		Help:   "Disable the scraping of certificate expiry metrics",
		OffLog: "certificates collector disabled"},
	{Flag: "exporter.disable-carp", Subsystem: "carp", Field: func(s *CollectorsDisableSwitch) *bool { return &s.CARP },
		Help:   "Disable the scraping of CARP/VIP status metrics",
		OffLog: "carp collector disabled"},
	{Flag: "exporter.disable-activity", Subsystem: "activity", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Activity },
		Help:   "Disable the scraping of system activity metrics (CPU percentages, thread counts)",
		OffLog: "activity collector disabled"},
	{Flag: "exporter.disable-cpu", Subsystem: "cpu", Field: func(s *CollectorsDisableSwitch) *bool { return &s.CPU },
		Help: "Disable CPU metrics. These come from a long-lived Server-Sent Events connection to " +
			"api/diagnostics/cpu_usage/stream, not from polling: the exporter holds one stream open and " +
			"accumulates its 1-second samples into cumulative cpu_seconds_total{mode} counters. Disabling " +
			"this closes that connection and leaves the firewall with no CPU utilisation series at all.",
		OffLog: "cpu collector disabled"},
	{Flag: "exporter.disable-kea", Subsystem: "kea", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Kea },
		Help:   "Disable the scraping of Kea DHCP lease metrics",
		OffLog: "kea collector disabled"},
	{Flag: "exporter.enable-kea-details", Subsystem: "kea", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.KeaDetails },
		Help:   "Enable per-lease detail metrics for Kea DHCP (high cardinality on large networks)",
		Reason: "high cardinality on large networks (per-lease detail metrics)",
		OnLog:  "kea per-lease details enabled"},
	{Flag: "exporter.enable-network-diagnostics", Subsystem: "network_diag", Field: func(s *CollectorsDisableSwitch) *bool { return &s.NetworkDiagnostics },
		Help:   "Enable the network diagnostics collector (netisr, sockets, routes). Disabled by default.",
		Reason: "not needed by every deployment; adds netisr/socket/route diagnostics collection",
		OnLog:  "network diagnostics collector enabled"},
	// The only default-ON detail flag. Every other Detail entry is an enable-*
	// opt-in; this one is a disable-* opt-out because the dimension it controls is
	// the diagnosis rather than an extra. It is deliberately absent from
	// enableFlagBindings: --exporter.enable-all-available has nothing to turn on here.
	{Flag: "exporter.disable-netisr-percpu", Subsystem: "network_diag", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.NetisrPerCPU },
		Help:   "Disable the per-workstream netisr series, keeping only the per-protocol aggregates and derived summaries. On by default: the per-CPU dimension is the diagnosis for a netisr drop - one saturated workstream beside eleven idle ones is a CPU-affinity problem, and collapsed to protocol alone it is indistinguishable from uniform overload, which has the opposite remedy. Costs roughly 7 series per protocol per CPU.",
		OffLog: "netisr per-CPU series disabled"},
	{Flag: "exporter.enable-netflow", Subsystem: "netflow", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Netflow },
		Help:   "Enable the netflow collector (enabled status, service status, cache stats). Disabled by default.",
		Reason: "only relevant when NetFlow capture is configured on the firewall",
		OnLog:  "netflow collector enabled"},
	{Flag: "exporter.enable-pftop", Subsystem: "pftop", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Pftop },
		Help:   "Enable the pfTop diagnostics collector (capped top-100 pf states and two-second traffic-top talkers). Disabled by default: the sampled API view can run an iftop shell-out for up to ten seconds per interface and overlaps the NetFlow receiver when that is enabled.",
		Reason: "sampled iftop shell-out can run up to ten seconds per interface and overlaps the NetFlow receiver",
		OnLog:  "pftop collector enabled"},
	{Flag: "exporter.disable-pf-stats", Subsystem: "pf_stats", Field: func(s *CollectorsDisableSwitch) *bool { return &s.PFStats },
		Help:   "Disable the scraping of PF statistics (state table, counters, memory limits, timeouts)",
		OffLog: "pf stats collector disabled"},
	{Flag: "exporter.disable-ndp", Subsystem: "ndp", Field: func(s *CollectorsDisableSwitch) *bool { return &s.NDP },
		Help:   "Disable the scraping of the NDP (IPv6 neighbor discovery) table",
		OffLog: "ndp collector disabled"},
	{Flag: "exporter.enable-ndp-details", Subsystem: "ndp", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.NdpDetails },
		Help:   "Enable per-entry NDP metrics (ip/mac labels - high, churning cardinality from IPv6 privacy-address rotation). Off by default; the low-cardinality table_entries aggregate is always emitted.",
		Reason: "high, churning cardinality from IPv6 privacy-address rotation (per-entry ip/mac labels)",
		OnLog:  "ndp per-entry details enabled"},
	{Flag: "exporter.disable-dhcpv4", Subsystem: "dhcpv4", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Dhcpv4 },
		Help:   "Disable the scraping of ISC DHCPv4 leases (silent when the legacy ISC DHCP backend is absent)",
		OffLog: "dhcpv4 collector disabled"},
	{Flag: "exporter.enable-dhcpv4-details", Subsystem: "dhcpv4", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.Dhcpv4Details },
		Help:   "Enable per-lease detail metrics for ISC DHCPv4 (high cardinality on large networks)",
		Reason: "high cardinality on large networks (per-lease detail metrics)",
		OnLog:  "dhcpv4 per-lease details enabled"},
	{Flag: "exporter.disable-acme", Subsystem: "acme", Field: func(s *CollectorsDisableSwitch) *bool { return &s.ACME },
		Help:   "Disable the scraping of ACME client certificate renewal status and expiry metrics (silent when the os-acme-client plugin is absent)",
		OffLog: "acme collector disabled"},
	// SMART is opt-in (default-off): each scheduled poll does a per-disk POST fanout that makes
	// OPNsense shell out `smartctl -a` per disk, with no standby guard — so a default-on
	// collector would spin up power-saving disks every poll interval. This matches the
	// AGENTS.md convention that reserves enable-* for collectors with extra per-poll API
	// cost (#139).
	{Flag: "exporter.enable-smart", Subsystem: "smart", Field: func(s *CollectorsDisableSwitch) *bool { return &s.SMART },
		Help:   "Enable the SMART disk health collector. Off by default: each scheduled poll does a per-disk POST fanout that runs `smartctl -a` on the firewall (extra API/latency cost, and wakes spun-down disks). Silent when the os-smart plugin is absent.",
		Reason: "each scheduled poll runs `smartctl -a` per disk on the firewall and can wake spun-down disks",
		OffLog: "smart collector disabled (opt-in via --exporter.enable-smart)"},
	// Tor is opt-in (default-off, #206): each scheduled poll costs two extra configd execs
	// (a Ruby script dialing the Tor control port for circuit-status and
	// stream-status) on top of the plugin/control-port setup dependency, matching
	// the AGENTS.md convention that reserves enable-* for collectors with extra
	// per-poll API cost.
	{Flag: "exporter.enable-tor", Subsystem: "tor", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Tor },
		Help:   "Enable the Tor circuit/stream telemetry collector (control-port GETINFO via the os-tor plugin). Off by default: each scheduled poll does two extra configd execs to query the control port, and requires the plugin's control port + password to be configured. Silent when the os-tor plugin is absent.",
		Reason: "each scheduled poll does two extra configd execs to query the Tor control port",
		OnLog:  "tor collector enabled",
		OffLog: "tor collector disabled (opt-in via --exporter.enable-tor)"},
	{Flag: "exporter.disable-dyndns", Subsystem: "dyndns", Field: func(s *CollectorsDisableSwitch) *bool { return &s.DynDNS },
		Help:   "Disable the scraping of DynDNS (ddclient) account update status metrics (silent when the os-ddclient plugin is absent)",
		OffLog: "dyndns collector disabled"},
	{Flag: "exporter.disable-gateways", Subsystem: "gateways", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Gateways },
		Help:   "Disable the scraping of gateway status metrics (RTT, packet loss, gateway state)",
		OffLog: "gateways collector disabled"},
	{Flag: "exporter.disable-gateway-groups", Subsystem: "gateway_groups", Field: func(s *CollectorsDisableSwitch) *bool { return &s.GatewayGroups },
		Help:   "Disable gateway failover-group membership metrics (silent on pre-26.7 OPNsense)",
		OffLog: "gateway groups collector disabled"},
	{Flag: "exporter.disable-firewall-migration", Subsystem: "firewall_migration", Field: func(s *CollectorsDisableSwitch) *bool { return &s.FirewallMigration },
		Help:   "Disable firewall legacy-rule migration debt metrics (silent on pre-26.7 OPNsense)",
		OffLog: "firewall migration collector disabled"},
	{Flag: "exporter.disable-syslog", Subsystem: "syslog", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Syslog },
		Help:   "Disable the scraping of syslog-ng statistics",
		OffLog: "syslog collector disabled"},
	{Flag: "exporter.disable-qfeeds", Subsystem: "qfeeds", Field: func(s *CollectorsDisableSwitch) *bool { return &s.QFeeds },
		Help:   "Disable the scraping of Q-Feeds threat intelligence statistics (silent when the os-q-feeds-connector plugin is absent)",
		OffLog: "qfeeds collector disabled"},
	{Flag: "exporter.disable-tailscale", Subsystem: "tailscale", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Tailscale },
		Help:   "Disable the scraping of Tailscale node-local metrics (silent when the os-tailscale plugin is absent; complementary to tailscale2otel)",
		OffLog: "tailscale collector disabled"},
	{Flag: "exporter.enable-tailscale-peer-details", Subsystem: "tailscale", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.TailscalePeerDetails },
		Help:   "Enable per-peer detail metrics for Tailscale (per-peer cardinality; peer hostname labels)",
		Reason: "per-peer cardinality; peer hostname labels",
		OnLog:  "tailscale per-peer details enabled"},
	{Flag: "exporter.disable-alias", Subsystem: "alias", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Alias },
		Help:   "Disable the scraping of firewall alias table sizes",
		OffLog: "alias collector disabled"},
	{Flag: "exporter.enable-alias-details", Subsystem: "alias", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.AliasDetails },
		Help:   "Enable per-table pf evaluation/packet/byte counters for firewall aliases (~10 series per alias table)",
		Reason: "~10 series per alias table",
		OnLog:  "alias per-table details enabled"},
	{Flag: "exporter.disable-haproxy", Subsystem: "haproxy", Field: func(s *CollectorsDisableSwitch) *bool { return &s.HAProxy },
		Help:   "Disable the scraping of HAProxy statistics (silent when the os-haproxy plugin is absent)",
		OffLog: "haproxy collector disabled"},
	{Flag: "exporter.disable-nginx", Subsystem: "nginx", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Nginx },
		Help:   "Disable the scraping of nginx VTS statistics (silent when the os-nginx plugin is absent)",
		OffLog: "nginx collector disabled"},
	{Flag: "exporter.disable-frr", Subsystem: "frr", Field: func(s *CollectorsDisableSwitch) *bool { return &s.FRR },
		Help:   "Disable the scraping of FRR routing metrics (BGP/OSPF/BFD; silent when the os-frr plugin is absent)",
		OffLog: "frr collector disabled"},
	{Flag: "exporter.enable-frr-routes", Subsystem: "frr", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.FRRRoutes },
		Help: "Enable FRR routing-state volume gauges (zebra RIB, OSPF routes and LSDBs, BGP routes " +
			"and BFD static route records by installation state - never per-prefix or per-LSA series). Off by " +
			"default: the underlying bootgrid endpoints have no success-body caching and their " +
			"payload size scales with route-table size (up to 9 extra API requests per scheduled poll before retries).",
		Reason: "up to 9 extra API requests per scheduled poll before retries; payload scales with route-table size",
		OnLog:  "frr routing-state volume gauges enabled"},
	{Flag: "exporter.disable-monit", Subsystem: "monit", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Monit },
		Help:   "Disable the scraping of Monit service check status (silent when Monit is not running)",
		OffLog: "monit collector disabled"},
	{Flag: "exporter.disable-crowdsec", Subsystem: "crowdsec", Field: func(s *CollectorsDisableSwitch) *bool { return &s.CrowdSec },
		Help:   "Disable the scraping of CrowdSec alert/decision/bouncer/machine counts (silent when the os-crowdsec plugin is absent)",
		OffLog: "crowdsec collector disabled"},
	{Flag: "exporter.disable-nut", Subsystem: "nut", Field: func(s *CollectorsDisableSwitch) *bool { return &s.NUT },
		Help:   "Disable the scraping of NUT UPS metrics (silent when the os-nut plugin is absent)",
		OffLog: "nut collector disabled"},
	{Flag: "exporter.disable-apcupsd", Subsystem: "apcupsd", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Apcupsd },
		Help:   "Disable the scraping of APC UPS (apcupsd) metrics (silent when the os-apcupsd plugin is absent)",
		OffLog: "apcupsd collector disabled"},
	{Flag: "exporter.disable-captiveportal", Subsystem: "captiveportal", Field: func(s *CollectorsDisableSwitch) *bool { return &s.CaptivePortal },
		Help:   "Disable the scraping of captive portal zone/session metrics (silent when no zones are configured)",
		OffLog: "captiveportal collector disabled"},
	{Flag: "exporter.disable-trafficshaper", Subsystem: "trafficshaper", Field: func(s *CollectorsDisableSwitch) *bool { return &s.TrafficShaper },
		Help:   "Disable the scraping of traffic shaper pipe/queue/rule statistics (silent when the shaper is unconfigured)",
		OffLog: "trafficshaper collector disabled"},
	{Flag: "exporter.enable-hasync", Subsystem: "hasync", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Hasync },
		Help:   "Enable the HA sync status collector (performs a live XML-RPC call to the CARP peer on every scheduled poll). Disabled by default.",
		Reason: "performs a live XML-RPC call to the CARP peer on every scheduled poll",
		OffLog: "hasync collector disabled (opt-in via --exporter.enable-hasync)"},
	{Flag: "exporter.disable-chrony", Subsystem: "chrony", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Chrony },
		Help:   "Disable the scraping of chrony NTP tracking/source metrics (silent when the os-chrony plugin is absent)",
		OffLog: "chrony collector disabled"},
	{Flag: "exporter.disable-dhcpv6", Subsystem: "dhcpv6", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Dhcpv6 },
		Help:   "Disable the scraping of ISC DHCPv6 leases and delegated prefixes (silent when the legacy ISC DHCP backend is absent)",
		OffLog: "dhcpv6 collector disabled"},
	{Flag: "exporter.enable-dhcpv6-details", Subsystem: "dhcpv6", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.Dhcpv6Details },
		Help:   "Enable per-lease detail metrics for ISC DHCPv6 (high cardinality on large networks)",
		Reason: "high cardinality on large networks (per-lease detail metrics)",
		OnLog:  "dhcpv6 per-lease details enabled"},
	{Flag: "exporter.disable-bpf", Subsystem: "bpf", Field: func(s *CollectorsDisableSwitch) *bool { return &s.BPF },
		Help:   "Disable the scraping of BPF listener statistics",
		OffLog: "bpf collector disabled"},
	{Flag: "exporter.disable-backup", Subsystem: "backup", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Backup },
		Help:   "Disable the scraping of config backup freshness metrics (last backup timestamp/count/size)",
		OffLog: "backup collector disabled"},
	{Flag: "exporter.disable-snapshots", Subsystem: "snapshots", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Snapshots },
		Help:   "Disable the scraping of ZFS boot-environment inventory metrics (silent/zero on non-ZFS filesystems such as UFS)",
		OffLog: "snapshots collector disabled"},
	{Flag: "exporter.disable-clamav", Subsystem: "clamav", Field: func(s *CollectorsDisableSwitch) *bool { return &s.ClamAV },
		Help:   "Disable the scraping of ClamAV engine version and signature database freshness metrics (silent when the os-clamav plugin is absent)",
		OffLog: "clamav collector disabled"},
	{Flag: "exporter.disable-ids", Subsystem: "ids", Field: func(s *CollectorsDisableSwitch) *bool { return &s.IDS },
		Help:   "Disable the scraping of Suricata IDS/IPS metrics (service status, IPS mode, eve log and ruleset inventory, installed-rule count; silent structures when IDS is unconfigured)",
		OffLog: "ids collector disabled"},
	{Flag: "exporter.enable-ids-alerts", Subsystem: "ids", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.IDSAlerts },
		Help:   "Enable the Suricata recent-alerts gauge (opnsense_ids_recent_alerts by action). Off by default: each scheduled poll triggers a reverse read of eve.json on the box. Window set by --exporter.ids-alert-lookback.",
		Reason: "each scheduled poll triggers a reverse read of eve.json on the box"},
	{Flag: "exporter.disable-lldpd", Subsystem: "lldp", Field: func(s *CollectorsDisableSwitch) *bool { return &s.LLDPD },
		Help:   "Disable the scraping of LLDP neighbor table metrics (silent when the os-lldpd plugin is absent)",
		OffLog: "lldpd collector disabled"},
	{Flag: "exporter.disable-hardware", Subsystem: "hardware", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Hardware },
		Help:   "Disable the scraping of hardware identity/PSU metrics (DMI system info via os-dmidecode; Deciso DEC-series PSU status via os-dec-hw). Silent when neither plugin is installed.",
		OffLog: "hardware collector disabled"},
	// Vnstat is opt-in (default-off): each scheduled poll does one interface_list call plus one
	// get_json_data call PER interface vnstat tracks (a configd `vnstat --json` exec each
	// time), so it adds N extra API calls per scheduled poll rather than one. This matches the
	// AGENTS.md convention that reserves enable-* for collectors with extra per-poll
	// API cost (#215).
	{Flag: "exporter.enable-vnstat", Subsystem: "vnstat", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Vnstat },
		Help:   "Enable the vnstat persistent traffic accounting collector (day/month/total bytes per interface, survives reboots). Off by default: each scheduled poll does one interface_list call plus one get_json_data call per interface vnstat tracks. Silent when the os-vnstat plugin is absent.",
		Reason: "each scheduled poll does one interface_list call plus one get_json_data call per interface vnstat tracks",
		OffLog: "vnstat collector disabled (opt-in via --exporter.enable-vnstat)"},
	{Flag: "exporter.disable-netbird", Subsystem: "netbird", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Netbird },
		Help:   "Disable the scraping of NetBird management/signal connectivity, relay and peer metrics (silent when the os-netbird plugin is absent)",
		OffLog: "netbird collector disabled"},
	{Flag: "exporter.disable-beats", Subsystem: "beats", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Beats },
		Help:   "Disable the scraping of the Beats plugin service status (silent when the plugin is absent)",
		OffLog: "beats collector disabled"},
	{Flag: "exporter.disable-collectd", Subsystem: "collectd", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Collectd },
		Help:   "Disable the scraping of the collectd plugin service status (silent when the plugin is absent)",
		OffLog: "collectd collector disabled"},
	{Flag: "exporter.disable-munin-node", Subsystem: "munin_node", Field: func(s *CollectorsDisableSwitch) *bool { return &s.MuninNode },
		Help:   "Disable the scraping of the Munin Node plugin service status (silent when the plugin is absent)",
		OffLog: "munin-node collector disabled"},
	{Flag: "exporter.disable-net-snmp", Subsystem: "net_snmp", Field: func(s *CollectorsDisableSwitch) *bool { return &s.NetSNMP },
		Help:   "Disable the scraping of the Net-SNMP plugin service status (silent when the plugin is absent)",
		OffLog: "net-snmp collector disabled"},
	{Flag: "exporter.disable-netdata", Subsystem: "netdata", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Netdata },
		Help:   "Disable the scraping of the Netdata plugin service status (silent when the plugin is absent)",
		OffLog: "netdata collector disabled"},
	{Flag: "exporter.disable-node-exporter", Subsystem: "node_exporter", Field: func(s *CollectorsDisableSwitch) *bool { return &s.NodeExporter },
		Help:   "Disable the scraping of the node_exporter plugin service status (silent when the plugin is absent)",
		OffLog: "node-exporter collector disabled"},
	{Flag: "exporter.disable-nrpe", Subsystem: "nrpe", Field: func(s *CollectorsDisableSwitch) *bool { return &s.NRPE },
		Help:   "Disable the scraping of the NRPE plugin service status (silent when the plugin is absent)",
		OffLog: "nrpe collector disabled"},
	{Flag: "exporter.disable-puppet-agent", Subsystem: "puppet_agent", Field: func(s *CollectorsDisableSwitch) *bool { return &s.PuppetAgent },
		Help:   "Disable the scraping of the Puppet Agent plugin service status (silent when the plugin is absent)",
		OffLog: "puppet-agent collector disabled"},
	{Flag: "exporter.disable-qemu-guest-agent", Subsystem: "qemu_guest_agent", Field: func(s *CollectorsDisableSwitch) *bool { return &s.QemuGuestAgent },
		Help:   "Disable the scraping of the QEMU Guest Agent plugin service status (silent when the plugin is absent)",
		OffLog: "qemu-guest-agent collector disabled"},
	{Flag: "exporter.disable-telegraf", Subsystem: "telegraf", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Telegraf },
		Help:   "Disable the scraping of the Telegraf plugin service status (silent when the plugin is absent)",
		OffLog: "telegraf collector disabled"},
	{Flag: "exporter.disable-wazuh-agent", Subsystem: "wazuh_agent", Field: func(s *CollectorsDisableSwitch) *bool { return &s.WazuhAgent },
		Help:   "Disable the scraping of the Wazuh Agent plugin service status (silent when the plugin is absent)",
		OffLog: "wazuh-agent collector disabled"},
	{Flag: "exporter.disable-zabbix-agent", Subsystem: "zabbix_agent", Field: func(s *CollectorsDisableSwitch) *bool { return &s.ZabbixAgent },
		Help:   "Disable the scraping of the Zabbix Agent plugin service status (silent when the plugin is absent)",
		OffLog: "zabbix-agent collector disabled"},
	{Flag: "exporter.disable-zabbix-proxy", Subsystem: "zabbix_proxy", Field: func(s *CollectorsDisableSwitch) *bool { return &s.ZabbixProxy },
		Help:   "Disable the scraping of the Zabbix Proxy plugin service status (silent when the plugin is absent)",
		OffLog: "zabbix-proxy collector disabled"},
	{Flag: "exporter.disable-zerotier", Subsystem: "zerotier", Field: func(s *CollectorsDisableSwitch) *bool { return &s.ZeroTier },
		Help:   "Disable the scraping of ZeroTier network membership, status and assigned-address metrics (silent when the os-zerotier plugin is absent)",
		OffLog: "zerotier collector disabled"},
	{Flag: "exporter.enable-netbird-details", Subsystem: "netbird", Detail: true, Field: func(s *CollectorsDisableSwitch) *bool { return &s.NetbirdDetails },
		Help:   "Enable per-peer detail metrics for NetBird (per-peer cardinality; peer FQDN labels)",
		Reason: "per-peer cardinality; peer FQDN labels",
		OnLog:  "netbird per-peer details enabled"},
	{Flag: "exporter.disable-auth", Subsystem: "auth", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Auth },
		Help:   "Disable the scraping of local-auth security-posture metrics (user/group/API-key counts, aggregates only - no per-user data)",
		OffLog: "auth collector disabled"},
	{Flag: "exporter.disable-hostdiscovery", Subsystem: "hostdiscovery", Field: func(s *CollectorsDisableSwitch) *bool { return &s.HostDiscovery },
		Help:   "Disable the scraping of the discovered-host inventory (Interfaces > Host discovery / hostwatch): interface+source host counts, low-cardinality. A core OPNsense feature (not a plugin); reads absent/silent on releases predating it.",
		OffLog: "hostdiscovery collector disabled"},
	{Flag: "exporter.disable-relayd", Subsystem: "relayd", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Relayd },
		Help:   "Disable the scraping of relayd virtual server/table/host health (silent when the os-relayd plugin is absent)",
		OffLog: "relayd collector disabled"},
	{Flag: "exporter.disable-siproxd", Subsystem: "siproxd", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Siproxd },
		Help:   "Disable the scraping of the siproxd active SIP registration count (silent when the os-siproxd plugin is absent)",
		OffLog: "siproxd collector disabled"},
	// log_events is default-on but only produces series while the syslog receiver
	// (--logs.syslog.enabled) is running and feeding it; disabling it here both drops
	// the collector and stops the receiver deriving the counters (#258).
	{Flag: "exporter.disable-log-events", Subsystem: "log_events", Field: func(s *CollectorsDisableSwitch) *bool { return &s.LogEvents },
		Help:   "Disable the log_events collector (Prometheus counters derived from received syslog lines: firewall/haproxy/sshd/dhcp/audit/ids event totals). Silent until the syslog receiver is enabled and feeding it.",
		OffLog: "log_events collector disabled"},
	// flow is default-on and low-cardinality by construction: every dimension it
	// labels is a closed enumeration or a bounded taxonomy, and the accumulator
	// folds anything beyond --flow.top-n into a single __other__ series. Like
	// log_events it is silent until a flow source is feeding it, and disabling it
	// here also stops the receiver lanes deriving flow records at all (#346).
	{Flag: "exporter.disable-flow", Subsystem: "flow", Field: func(s *CollectorsDisableSwitch) *bool { return &s.Flow },
		Help:   "Disable the flow collector (Prometheus byte/packet volume counters rolled up from flow records, on bounded dimensions). Silent until a flow source - today the Zenarmor receiver - is enabled and feeding it.",
		OffLog: "flow collector disabled"},
	// feature_availability (#517) is default-on and low-cost: it probes the SAME
	// plugin-gated endpoints PluginGatedEndpoints() already answers "is the plugin
	// absent?" for (#495) - SMART, Tor, Vnstat today - on the cold poll tier
	// (15m), bypassing the negative-cache TTL so a plugin installed after startup
	// is noticed within that window rather than up to --exporter.cache-ttl later.
	{Flag: "exporter.disable-feature-availability", Subsystem: "feature", Field: func(s *CollectorsDisableSwitch) *bool { return &s.FeatureAvailability },
		Help:   "Disable the feature-availability collector (opnsense_feature_available; #517). It periodically probes the plugin-gated endpoints backing the opt-in SMART/Tor/Vnstat collectors and logs a one-shot line naming the flag to enable any that answer successfully but are not yet enabled.",
		OffLog: "feature-availability collector disabled"},
})

var interfaceIPv6States *bool

// enableAllAvailable is the single blanket opt-in switch (#517): it turns on
// every --exporter.enable-* collector switch (both whole-collector and
// *-details toggles) that the operator has not explicitly set themselves,
// so a plugin-gated collector that IS available (per the availability
// prober, internal/collector's feature_availability collector) starts
// producing data without hunting through the flag reference. It deliberately
// never touches the syslog/Zenarmor/NetFlow RECEIVERS: those are unauthenticated
// listening sockets, not collectors, and are out of scope entirely - see
// ApplyEnableAllAvailable's doc comment.
var enableAllAvailable *bool

// registerCollectorFlags registers the flags behind the descriptions. --help lists
// flags in registration order: the disable-* switches, then the blanket switch,
// then the enable-* switches.
func registerCollectorFlags(flags []CollectorFlag) []CollectorFlag {
	register := func(f *CollectorFlag) {
		clause := kingpin.Flag(f.Flag, f.Help).Envar(f.envar()).Default("false")
		if f.OptIn() {
			f.userSet = new(bool)
			clause = clause.IsSetByUser(f.userSet)
		}
		f.value = clause.Bool()
	}
	for i := range flags {
		f := &flags[i]
		if f.OptIn() {
			continue
		}
		register(f)
		// Registered here so that --help lists it beside the interfaces switch.
		// It is not a collector switch, and stays outside exporter.enable-all-available
		// because it needs a privileged route.
		if f.Flag == "exporter.disable-interfaces" {
			interfaceIPv6States = kingpin.Flag(
				"collector.interface-ipv6-states",
				"Count IPv6 address flags by device. Requires the interfaces collector and access to get_interface_config. Adds one GET per poll (5,760 per day at the default interval), even without flow capture. Requires explicit opt-in.",
			).Envar("OPN2OTEL_COLLECTOR_INTERFACE_IPV6_STATES").Default("false").Bool()
		}
	}
	enableAllAvailable = kingpin.Flag(
		"exporter.enable-all-available",
		"Enable every opt-in collector switch (--exporter.enable-*) that is not explicitly set on the command line or via its own env var. A collector whose PLUGIN the startup availability probe finds absent is left off, so this enables what the box can actually serve; anything gated on cost or cardinality rather than a plugin is enabled regardless. If the firewall cannot be reached at startup the probe falls open and everything is enabled. NOTE: because availability is resolved once at startup, a plugin installed LATER does not self-activate under this flag until the next restart. Never enables the syslog/Zenarmor/NetFlow receivers - those open network sockets and are out of scope. Each collector this switches on is logged individually with the reason it defaults to off; an explicit --exporter.enable-<x>=false always wins over this blanket switch.",
	).Envar("OPN2OTEL_ENABLE_ALL_AVAILABLE").Default("false").Bool()
	for i := range flags {
		if flags[i].OptIn() {
			register(&flags[i])
		}
	}
	return flags
}

// EnableAllAvailable reports whether --exporter.enable-all-available is set. main
// needs it to decide whether the startup availability probe is worth making at all.
func EnableAllAvailable() bool { return *enableAllAvailable }

// CollectorsDisableSwitch hold the enabled/disabled state of the collectors
type CollectorsDisableSwitch struct {
	ARP                    bool
	Cron                   bool
	Wireguard              bool
	IPsec                  bool
	IPsecLeaseDetails      bool
	Unbound                bool
	UnboundInfra           bool
	UnboundQStats          bool
	OpenVPN                bool
	OpenVPNDetails         bool
	Firewall               bool
	FirewallNATCounts      bool
	Firmware               bool
	FirmwarePackageDetails bool
	Dnsmasq                bool
	DnsmasqDetails         bool
	FirewallRules          bool
	FirewallRulesDetails   bool
	System                 bool
	Temperature            bool
	Mbuf                   bool
	KernelMemory           bool
	NTP                    bool
	Certificates           bool
	CARP                   bool
	Activity               bool
	CPU                    bool
	Kea                    bool
	KeaDetails             bool
	NetworkDiagnostics     bool
	NetisrPerCPU           bool
	Netflow                bool
	Pftop                  bool
	PFStats                bool
	NDP                    bool
	Dhcpv4                 bool
	Dhcpv4Details          bool
	ACME                   bool
	SMART                  bool
	Tor                    bool
	DynDNS                 bool
	Gateways               bool
	GatewayGroups          bool
	FirewallMigration      bool
	Syslog                 bool
	QFeeds                 bool
	Tailscale              bool
	TailscalePeerDetails   bool
	Alias                  bool
	AliasDetails           bool
	HAProxy                bool
	Nginx                  bool
	FRR                    bool
	FRRRoutes              bool
	Monit                  bool
	CrowdSec               bool
	NUT                    bool
	Apcupsd                bool
	CaptivePortal          bool
	TrafficShaper          bool
	Hasync                 bool
	Chrony                 bool
	Dhcpv6                 bool
	Dhcpv6Details          bool
	BPF                    bool
	ClamAV                 bool
	Hardware               bool
	Vnstat                 bool
	Netbird                bool
	NetbirdDetails         bool
	Beats                  bool
	Collectd               bool
	MuninNode              bool
	NetSNMP                bool
	Netdata                bool
	NodeExporter           bool
	NRPE                   bool
	PuppetAgent            bool
	QemuGuestAgent         bool
	Telegraf               bool
	WazuhAgent             bool
	ZabbixAgent            bool
	ZabbixProxy            bool
	ZeroTier               bool
	Siproxd                bool
	ArpDetails             bool
	NdpDetails             bool
	Interfaces             bool
	InterfaceIPv6States    bool
	Protocol               bool
	Services               bool
	Backup                 bool
	Snapshots              bool
	IDS                    bool
	IDSAlerts              bool
	LLDPD                  bool
	Auth                   bool
	HostDiscovery          bool
	Relayd                 bool
	LogEvents              bool
	Flow                   bool
	FeatureAvailability    bool
}

// CollectorsSwitches returns configured instances of CollectorsDisableSwitch
func CollectorsSwitches() CollectorsDisableSwitch {
	s := CollectorsDisableSwitch{InterfaceIPv6States: *interfaceIPv6States}
	for _, f := range CollectorFlags {
		// A disable-* flag turns its switch off; an enable-* flag turns it on.
		*f.Field(&s) = *f.value == f.OptIn()
	}
	return s
}

// enableFlagBinding pairs one --exporter.enable-* flag with the state
// ApplyEnableAllAvailable needs to decide, per flag, whether the operator has
// already made a choice: its live value, the CLI-tracking bool wired via
// IsSetByUser above, its env var name, and the setter that flips the
// corresponding CollectorsDisableSwitch field. Deliberately excludes
// --exporter.enable-all-available itself (nothing to bind it to) and every
// receiver flag (--logs.syslog.enabled &c, in a different options file
// entirely) - see ApplyEnableAllAvailable's doc comment.
type enableFlagBinding struct {
	flag    string
	envar   string
	value   *bool
	userSet *bool
	apply   func(*CollectorsDisableSwitch)
}

var enableFlagBindings = func() []enableFlagBinding {
	var bindings []enableFlagBinding
	for _, f := range CollectorFlags {
		if f.OptIn() {
			bindings = append(bindings, enableFlagBinding{f.Flag, f.envar(), f.value, f.userSet, func(s *CollectorsDisableSwitch) { *f.Field(s) = true }})
		}
	}
	return bindings
}()

// explicitlySet reports whether the operator supplied b's flag themselves,
// either as a CLI token (tracked via userSet, wired through IsSetByUser at flag
// registration) or through its own env var (checked directly via os.LookupEnv,
// since kingpin's IsSetByUser callback never fires for an Envar-sourced value -
// see flags.go: isSetByUser() is only called from the CLI token parse path).
func (b enableFlagBinding) explicitlySet() bool {
	if b.userSet != nil && *b.userSet {
		return true
	}
	if b.envar != "" {
		if _, ok := os.LookupEnv(b.envar); ok {
			return true
		}
	}
	return false
}

// AutoEnabledFeature is one collector switch --exporter.enable-all-available
// turned on that the operator had not already set themselves. main logs each
// one individually with its Reason (#517 decision C: "log every feature
// enabled and why it was gated"), plus a --exporter.series-budget reminder
// once more than 5 are enabled in one run.
type AutoEnabledFeature struct {
	Flag      string
	Subsystem string
	Reason    string
}

// ApplyEnableAllAvailable is --exporter.enable-all-available's entire effect:
// when set, every --exporter.enable-* switch the operator left untouched is
// flipped to true, and the list of what changed is returned so main can log it.
//
// "AVAILABLE" in the flag's name distinguishes what it touches (opt-in
// COLLECTORS, all 24 of them) from what it never touches (the syslog/Zenarmor/
// NetFlow receivers): a collector left on is harmless when its plugin turns
// out to be absent - every plugin-gated Fetch* already treats a 404 as
// "feature absent" and stays silent (mirroring the disable-* default-on
// collectors' existing self-activation behaviour, e.g. ACME lighting up the
// moment os-acme-client is installed, #517's own motivating example) - but a
// receiver LISTENS ON A NETWORK SOCKET, which is never something a blanket
// switch should open unattended.
//
// An operator's own choice always wins, whether given on the command line or
// via the flag's env var (enableFlagBinding.explicitlySet): this only fills in
// switches nobody has touched, never overrides one somebody set.
func ApplyEnableAllAvailable(switches CollectorsDisableSwitch) (CollectorsDisableSwitch, []AutoEnabledFeature) {
	return applyEnableAllAvailable(*enableAllAvailable, enableFlagBindings, switches, nil, false)
}

// ApplyEnableAllAvailableProbed is the same thing once availability is actually
// known: a collector whose plugin the prober found ABSENT is left off, so the flag
// means what its name says (#525 decision 4).
//
// available maps a collector subsystem to whether its plugin answered. A subsystem
// MISSING from the map is enabled: most opt-in collectors are gated on API cost or
// cardinality rather than on a plugin, and there is nothing to discover about
// those — treating "not probed" as "not available" would silently disable
// everything the prober does not cover.
//
// Passing a nil map (ApplyEnableAllAvailable above) fails OPEN and enables
// everything, which is both the pre-#525 behaviour and the only honest answer
// where availability cannot be established: the --config.check preflight, which
// must not touch the network, and a firewall that was unreachable at boot. A box
// that is briefly down must never come back up as a smaller exporter than the
// operator asked for.
func ApplyEnableAllAvailableProbed(switches CollectorsDisableSwitch, available map[string]bool) (CollectorsDisableSwitch, []AutoEnabledFeature) {
	return applyEnableAllAvailable(*enableAllAvailable, enableFlagBindings, switches, available, available != nil)
}

// applyEnableAllAvailable is ApplyEnableAllAvailable's testable core: it takes
// the blanket flag's value and the binding table as plain parameters instead
// of reading the package-level kingpin flags directly, so collectors_test.go
// can exercise the precedence rules (explicit CLI flag wins, explicit env var
// wins, an untouched flag gets enabled) against synthetic bindings without
// mutating the real global flags kingpin owns for the whole test binary.
func applyEnableAllAvailable(enableAll bool, bindings []enableFlagBinding, switches CollectorsDisableSwitch, available map[string]bool, probed bool) (CollectorsDisableSwitch, []AutoEnabledFeature) {
	if !enableAll {
		return switches, nil
	}

	reasons := make(map[string]string, len(CollectorFlags))
	subsystems := make(map[string]string, len(CollectorFlags))
	for _, cf := range CollectorFlags {
		reasons[cf.Flag] = cf.Reason
		subsystems[cf.Flag] = cf.Subsystem
	}

	var enabled []AutoEnabledFeature
	for _, b := range bindings {
		if b.explicitlySet() {
			continue
		}
		if probed {
			// Only skip on a POSITIVE finding of absence. An unprobed subsystem, or
			// one whose probe could not be answered, is enabled as before.
			if got, known := available[subsystems[b.flag]]; known && !got {
				continue
			}
		}
		b.apply(&switches)
		enabled = append(enabled, AutoEnabledFeature{
			Flag:      b.flag,
			Subsystem: subsystems[b.flag],
			Reason:    reasons[b.flag],
		})
	}
	return switches, enabled
}
