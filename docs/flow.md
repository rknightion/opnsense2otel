---
kind: guide
reader: operator
---

# Flow volume

Bounded byte and packet metrics derived from flow records, so volume questions -
how much traffic, on which interface, in which direction, for which application
category - are answerable from Prometheus for years instead of by scanning several
GB/day of logs with a 31-day retention.

There are two sources: the [Zenarmor receiver](log-shipping.md)'s per-connection
`conn` records, and a NetFlow v5/v9 receiver. Both produce the same normalized
record, and both feed the same bounded rollup.

This is **not** a flow browser. Arbitrary 5-tuple forensics stays a log query, and
addresses, ports, hostnames, application names and connection ids are deliberately
never metric labels - they stay as structured metadata on the shipped record, where
they are still filterable but cannot multiply series.

The rollup, the NetFlow receiver and the flow correlator are implemented in
[`internal/flow/` on GitHub](https://github.com/rknightion/opnsense2otel/tree/main/internal/flow).

## API pfTop fallback

`--exporter.enable-pftop` is a separate, default-off diagnostic fallback for boxes where the
NetFlow receiver is not used. It polls the firewall's current pfTop state view and a two-second
iftop sample on the slow tier, ranks separate state and talker boards deterministically, and
retains at most 100 identities per board for five minutes. Named series plus the overflow gauges
account for the fields in the successful endpoint response, but they do not prove completeness
beyond that sampled response. The simultaneous active ceiling is 611 series per target. It is not a
retention-window ceiling: after an identity expires, its slot can be reused by a different state or
talker, so Prometheus can retain many more distinct label sets over time on a busy firewall.

This opt-in collector puts endpoint-identifying data into metric labels: state series include source,
destination and gateway addresses and ports, and talker series include host addresses. Size remote
storage and retention for identity churn, and treat the resulting metrics as network-activity data
when setting access and retention policy. The in-process cap bounds each scrape, not the number of
identities stored by Prometheus across the retention window.

With the console and Devices tab enabled, opt in separately with `--web.ui-device-pf-states`
to show how many sampled states involve each listed IP. The default is off.
The exporter keeps one in-memory count per address from the full pfTop response before ranking.
Opening the tab makes no extra PF request. A state counts once for each distinct source,
destination or gateway IP, so adding rows overcounts shared states. The sample time can differ
from the device refresh time. A dash means no usable count: the device may lack a valid IP,
the PF poll may have failed, or the sample may be at least two pfTop poll intervals old.
The device report is cached for up to 8 seconds, including its PF sample. Zero means no match in that sample.
The Devices JSON exposes this activity alongside the inventory. Disable the tab with
`--web.ui-disable-devices` to hide both.

Prefer the NetFlow receiver for traffic accounting. pfTop state bytes are current per-state values
and the traffic-top values are short rate samples; NetFlow is a packet-flow feed. Enabling both can
observe overlapping traffic with incompatible units, so the exporter deliberately does not merge
their data or present the API fallback as a second flow pipeline.

## Enabling it

Flow rollups are **on by default** and cost nothing where no flow source is
configured: the metrics are silent, in the same way `log_events` is silent
without the syslog receiver. The Zenarmor `conn` record still ships exactly as it
did before on its own lane regardless of any flow setting below. Separately, by
default (`--flow.log-mode=per_flow`), each correlated flow **also** ships one OTLP
log record of its own on the shared log pipeline - see
[Flow log records](#flow-log-records) below for what that record contains and how
to turn it off.

| Flag | Default | Purpose |
|---|---|---|
| `--flow.enabled` | `true` | master switch for flow rollups |
| `--flow.zenarmor` | `true` | derive records from the Zenarmor receiver's `conn` documents |
| `--flow.top-n` | `10000` | maximum series emitted per scrape |
| `--flow.max-keys` | `100000` | maximum label combinations held in memory |
| `--exporter.disable-flow` | *(off)* | remove the collector entirely |

To get any flow data, leave the flow collector enabled - do not set
`--exporter.disable-flow` - and also run the Zenarmor receiver
(`--logs.zenarmor.enabled`), the NetFlow receiver below, or both.

## The NetFlow receiver

Unlike the Zenarmor lane this is **off by default**: the Zenarmor lane derives
counters from documents the exporter already receives, while this one opens a UDP
socket.

| Flag | Default | Purpose |
|---|---|---|
| `--flow.netflow.enabled` | `false` | enable the receiver |
| `--flow.netflow.listen` | `:2055` | bind address, bound eagerly at startup |
| `--flow.netflow.allowed-peers` | *(empty)* | CIDR allowlist, repeatable |
| `--flow.netflow.ifindex-map` | *(derived)* | pin the ifIndex map, e.g. `1=ixl0,5=igb0` |

!!! warning "NetFlow has no authentication"

    None. Anything that can reach the port can inject flow records and move every
    number on your dashboards. `--flow.netflow.allowed-peers` is the only control
    the protocol admits, so set it or firewall the port. Leaving it empty is a
    decision to trust the network; the exporter logs a warning at startup so it
    cannot be one you made by accident.

Point **Reporting ‣ NetFlow** at the exporter's address. v9 and v5 are both decoded;
OPNsense emits v9. No on-disk template cache is needed or kept - ng_netflow resends
its templates about every two minutes, so a cold start is blind for at most that
long, and records arriving before their template are counted as
`records_dropped_total{reason="no_template"}` rather than guessed at.

### Configuration reloads on OPNsense 26.7

On OPNsense 26.7, applying a NetFlow configuration stops the NetFlow service before
reloading the `OPNsense/Netflow` template and starts it again afterward (see the
[26.7 reconfigure action](https://github.com/opnsense/core/blob/stable/26.7/src/opnsense/mvc/app/controllers/OPNsense/Diagnostics/Api/NetflowController.php#L121-L140)).
That ordering creates a brief export gap while the configuration is applied. The
receiver may then also have its normal template warm-up: data that arrives before the
template is learned is counted as `records_dropped_total{reason="no_template"}` for
the expected short restart window. Treat a gap that lasts only for the configuration
reload as expected 26.7 behavior, not as a dead hook.

`opnsense_netflow_capture_last_record_seconds` is a raw age and has no built-in
threshold. The managed `OPNsenseNetFlowHookDead` alert requires no increase in the
hook's packet counter for 45 minutes, traffic on the same device, a configured active
timeout below 45 minutes, and then a five-minute hold. A configuration-reload-length
gap by itself cannot satisfy that evidence window; persistent silence still warrants
the hook-liveness investigation below.

[NetFlow corrections](netflow-corrections.md) explains how the receiver repairs duplicate and translated
records, how it derives `ifIndex`, how to capture datagrams and what `interface` means on this lane.

### Detecting an interface that is configured to export but exporting nothing

A netflow capture hook can die while everything around it keeps reporting healthy. Observed
on the reference box: a PPPoE WAN was bounced, the `ng_netflow` node for it survived but lost
its `ifaceN` hook, and the box captured nothing on its primary WAN for the best part of an
hour. The service read `running`, the export socket stayed connected, and
`api/diagnostics/netflow/getconfig` still listed the interface as selected. From the
exporter's side that is indistinguishable from an idle link - there is simply an **absence**,
and absence is what a counter cannot speak about.

The missing half is the **expected set**: which interfaces the firewall has been told to
capture on. `opnsense_netflow_capture_expected{interface}` is that set, straight from the
box's own netflow config - `1` for selected, `0` for listed-but-not-selected. The set is
closed and small, so this adds no cardinality risk.

`opnsense_netflow_capture_export_version` and `opnsense_netflow_capture_direction` report
the configured export format and direction for each selected interface. Egress-only capture
deliberately disables ingress. The NetFlow dashboard marks missing or ambiguous settings as
**Unknown**. Next to the settings, it uses `opnsense_netflow_capture_record_seen` to show
whether the exporter has received a record naming the interface since startup. The reception
gauge starts at `0` on restart so a retained age sample cannot mark the new process as having
received a record.

Paired with it, `opnsense_netflow_capture_last_record_seconds{interface}` is how long since
this exporter last received a record naming that interface. **It is a raw age, not a
verdict.** No threshold is baked in and no alert ships with it, for two reasons the issue
that drove this insisted on:

- a genuinely idle interface is not a fault. A guest VLAN with nothing on it is legitimately
  silent for hours, so the threshold has to be yours. Derive it from
  `opnsense_netflow_capture_active_timeout_seconds`, which is the box's own configured active
  flow timeout (1800s by default) - an interface cannot be judged silent until well past it;
- **"never seen since start" and "seen, then stopped" are different states.** An interface
  that has produced no record since the exporter started has **no age series at all**, rather
  than a large number. Every interface is silent before its first record arrives, and
  rendering that as a number would make a fresh boot look like a box-wide outage.

So the fault reads as: `capture_expected == 1`, an age series **present**, and that age well
past the active timeout.

These metrics come from the **netflow collector**, which is opt-in. Enable it with
`--exporter.enable-netflow` and run the receiver to observe both configuration and reception.

#### What a fresh age does *not* prove

`ng_netflow` stamps the capturing hook's index on **one** side of a flow and fills the other
side from a **FIB lookup**. So a record captured on the LAN hook also names the egress WAN,
and an interface can be named continuously while its own capture hook is producing nothing.

This was measured directly on the reference box on 2026-07-24: `ngctl msg netflow_pppoe0:
info` returned only its two timeouts - no packet or byte counters at all, meaning that node
had processed nothing - while the exporter attributed 11 GB, 92% of all volume, to that
interface over the same window. Every one of those records was captured by `netflow_ixl0` and
the VLAN nodes, which named the WAN from a route lookup.

A fresh age therefore proves the interface is being **named**, not that its hook is alive. It
still catches the cases where nothing names it at all: the receiver losing its feed, the
export target going wrong, netflow being stopped box-wide, or an interface dropping out of
the capture set.

For **per-hook** liveness, use the box's own view instead:
`opnsense_netflow_cache_packets_total{interface="<device>"}`, one series per `ng_netflow`
node. A node pinned at zero while its peers climb is the firewall itself saying that hook is
dead.

#### A PPPoE hook is dead by construction

`ng_netflow` attaches to **mpd's framing node**, not the `ng_iface` node `ng_pppoe` exposes,
so selecting a PPPoE interface for capture *succeeds* - `ngctl mkpeer` returns cleanly, the
node exists (`netflow_pppoe0`, with a real `ifaceN` hook) - and then counts **zero packets
forever**. No configuration clears it.

`opnsense_flow_interface_capture_unsupported{interface,device,reason="pppoe_framing_node"}`
marks these. The series is present only for a device that can never capture; **absent means
capable**, so it is an exception marker rather than a per-interface flag. It excludes those
interfaces from the dead-hook table and from `OPNsenseNetFlowHookDead`, because an alert that
can never be cleared is worse than no alert.

**Nothing is lost when it appears.** The FIB-lookup behaviour above is what saves it: the WAN's
traffic is captured by the *other* interfaces' hooks and still attributed to the WAN. Measured
on the reference box in one 45-minute window: 2.09 GB attributed to `AAISP` while
`opnsense_netflow_cache_packets_total{interface="pppoe0"}` read zero for the whole 7-day
retention window. Unticking the interface in **Reporting → NetFlow** stops asking for a capture
that cannot happen; leaving it selected costs only a dead netgraph node.

The match is on the **device** name and is a prefix (`pppoe*`), never the description - a device
name is the kernel's and is what netgraph attaches to, while an operator could call any
interface "pppoe-backup" and would then have silently disarmed the alert protecting it. `pptp`
and `l2tp` are built on the same mpd framing and are very likely identical, but that is
unverified and deliberately not claimed.

#### Joining the two label spaces

Three metric families describe the same interface under two different meanings of the
`interface` label:

| Family | `interface` holds | Source |
|---|---|---|
| `opnsense_netflow_cache_*` | kernel **device** - `pppoe0`, `ixl0_vlan25` | `flowctl` node names |
| `opnsense_netflow_capture_*` | configured **description** - `AAISP`, `CAM` | the netflow config model |
| `opnsense_flow_*` | configured **description** | the ifIndex map's `Name` |

`opnsense_flow_interface_info{device,interface,ifindex}` carries the correspondence on one
series - value always 1, bounded by the interface count - so the spaces join through it with
`group_left`. It is published by the flow collector whenever the NetFlow lane is running, and
it is the same map the operator console's **ifIndex** tab prints.

Two things to know before joining on it. The `interface` label is only unique across
**assigned** interfaces: OPNsense hands every unassigned device the same placeholder
description (`Unassigned Interface`), so several series can share that value and a `group_left`
whose left side carried it would fail the many-to-one uniqueness rule. Nothing worth joining
does - the capture config lists assigned interfaces only - and a query error there is a better
outcome than a plausible wrong device. Second, for the first seconds after a restart the
series exist with an empty `interface`: the enumeration and the interface metadata are separate
fetches, and the map is published as soon as the enumeration lands rather than waiting.

That makes the highest-value NetFlow health statement a single expression: **configured to
capture, real traffic passing on the device, and its own `ng_netflow` node counting nothing for
longer than the box's active timeout.**

```promql
max by (opnsense_instance, interface, device) (
  (opnsense_netflow_capture_expected == 1)
    * on (opnsense_instance, interface) group_left (device) opnsense_flow_interface_info
)
and on (opnsense_instance, device) max by (opnsense_instance, device) (
  label_join(increase(opnsense_netflow_cache_packets_total[45m]), "device", "", "interface") == 0
)
and on (opnsense_instance, device) max by (opnsense_instance, device) (
  label_join(increase(opnsense_firewall_in_ipv4_pass_bytes_total[45m]), "device", "", "interface") > 0
)
and on (opnsense_instance) (opnsense_netflow_capture_active_timeout_seconds < 2700)
unless on (opnsense_instance, interface) (opnsense_flow_interface_capture_unsupported == 1)
```

Every clause is load-bearing:

- **Clause 2** is the only signal a dead hook cannot hide from, for the FIB-lookup reason above.
- **Clause 3** separates a dead hook from an idle interface. A quiet guest VLAN's node is
  legitimately flat, and without pf confirming that bytes actually crossed the device the two
  read identically. `label_join` rather than `label_replace` because both the cache and pf
  families put a device in their `interface` label, and a `$1` capture reference would be
  eaten by Grafana's variable interpolation.
- **Clause 4** is the honesty check on the window: "exported nothing" means nothing until the
  active timeout has passed, so the query withdraws itself if the box's configured timeout is
  45m or more instead of letting `[45m]` quietly become a lie. 45m clears OPNsense's 1800s
  default.
- **Clause 5** drops any interface whose device can never capture at all - every PPPoE WAN, per
  the section above. Without it the expression is permanently non-empty on such a box, with no
  action available to clear it, which trains the reader to ignore a result whose whole contract
  is "a row here is a fault".

An interface with **no** `cache_packets_total` series at all - a hook that was never created -
is deliberately absent rather than reported; read it off the ifIndex map instead. Both the map
and this query are on the dashboard's **NetFlow → Hook Liveness** row.

Run against the reference box on 2026-07-25 the expression returned exactly one row,
`{interface="AAISP", device="pppoe0"}` - the hook whose death took a packet capture to find in
July. That row is exactly what clause 5 now suppresses: `pppoe0` is not a hook that broke, it is
a hook that could never have worked, and it had been firing continuously since.

This exact query is also a managed alert, `OPNsenseNetFlowHookDead`
(`grafana/alerts/build_rules.py`, rule `opnsense-netflow-hook-dead`) - `warning` severity, `for: 5m`
on top of the query's own 45m of evidence, one alert instance per `(opnsense_instance, interface,
device)`. It resolves on its own once `opnsense_netflow_cache_packets_total` starts counting again
on the device. See `grafana/README.md#alerts` for the full rule catalogue and deployment path.

## Flow log records

| Flag | Default | Purpose |
|---|---|---|
| `--flow.log-mode` | `per_flow` | `per_flow` ships one OTLP log record per correlated flow on the shared log pipeline; `off` ships none while still deriving all metrics above |
| `--flow.max-logs-per-window` | `10000` | cap on flow log records shipped per minute; excess is TRUNCATED, never sampled, and counted - a flood guard for the unauthenticated NetFlow ingress |

Flow-log emission also requires `--logs.enabled`, `--flow.enabled`,
`--flow.log-mode=per_flow`, and the flow collector to remain enabled (leave
`--exporter.disable-flow` unset). This is separate from, and in addition to, the
Zenarmor `conn` record's own lane (`--logs.zenarmor.enabled`), which ships regardless
of `--flow.log-mode`. Turning
`--flow.log-mode` off removes only the correlator's own per-flow record; it never
touches metrics or the Zenarmor lane.

**Record timestamp.** The shipped record's own timestamp is the flow's **End**
time - the correlator's authoritative close time, "when this conversation last had
traffic" - falling back to **Start**, then **Observed**, and finally the zero value
if none of the three is set (an incomplete or synthetic record). It is never the
time the exporter happened to process the record, which is what makes it usable for
"when did this actually happen" queries instead of just "when did we notice it."

**Direction of volume.** A NetFlow record is strictly unidirectional and all of its
volume lands in the transmit counters, so the two halves of a conversation are two
separate exports. On a **merged** record the correlator now keeps them apart: the
chosen orientation's volume is transmit, the reverse half's is receive, so a 2 GB
download reads as 2 GB received rather than 2 GB transmitted. The split is emitted as
`flow.nf.tx_bytes` / `flow.nf.rx_bytes` (and the packet equivalents), only on merged
records - on a raw NetFlow record it would merely restate `flow.nf.bytes` and say
nothing.

`opnsense_flow_bytes_total` is **unchanged** by this: it has always summed both
directions, so the total does not move for any existing consumer. Which half is which
is decided by the same evidence that decides the record's other dimensions, so the
answer does not depend on which datagram arrived first.

Zenarmor's own counters are deliberately left alone. They are never summed with the
NetFlow side, and whether the two sources agree on what "transmit" means has not been
checked against a real conn document.

**Interval attributes.** Every record additionally carries, as Loki structured
metadata (never a label):

| Attribute | Present when | Value |
|---|---|---|
| `flow.start_time` | `Start` is set | RFC3339Nano, UTC |
| `flow.end_time` | `End` is set | RFC3339Nano, UTC |
| `flow.duration_ms` | both `Start` and `End` are set **and** `End >= Start` | `End - Start` in milliseconds |

`flow.start_time` and `flow.end_time` are each reported independently - a record
missing one still reports the other rather than withholding both.
`flow.duration_ms` is the one derived value and is held to a stricter rule: a
malformed or synthetic record with `End` before `Start` omits *only*
`flow.duration_ms` rather than reporting a negative duration, while `flow.start_time`
and `flow.end_time` themselves are still reported since each is independently a real,
directly-observed timestamp. Nothing here is ever fabricated - an absent time or
interval means the data was not there, not that the exporter guessed a value.

**Connection-shape attributes.** Two more, on the same terms - structured metadata,
never a label:

| Attribute | Present when | Value |
|---|---|---|
| `netflow.tcp_flags` | any TCP flag bit was set on the flow | comma-separated set in wire bit order, e.g. `SYN`, `SYN,ACK`, `RST,ACK` |
| `zenarmor.encryption` | Zenarmor reported it | Zenarmor's own string, e.g. `Clear`, `TLS-Encrypted` |

`netflow.tcp_flags` is what separates a port scan (SYN, nothing back, no bytes) from
a refused service (RST) from a clean short session - a distinction nothing else in
the pipeline expresses, since Zenarmor's `IsBlocked` is the *firewall's* verdict
rather than the peer's response. The flags are **OR-unioned across every NetFlow
fragment of a connection-window**, not taken from the first: each direction is a
separate record and a long flow re-reports on the inactive timeout, so a single
fragment would render `SYN` on practically every TCP flow and destroy the
distinction. That union is not an invention - FreeBSD's `ng_netflow` already ORs the
flag byte per packet within a fragment, so extending it across the window keeps the
field meaning one thing.

A flow with no flags set emits **no attribute at all** rather than an empty one. Zero
is unambiguous here (no legal TCP segment carries an empty flag byte), so an empty
value would cost bytes on every UDP line and, because Loki distinguishes absent from
`""`, would also match records that reported nothing.

`zenarmor.encryption` answers "which internal hosts still send cleartext to the
internet" as one query joined against NetFlow volume. It rides the correlated record
specifically, that being the only one carrying both a Zenarmor verdict and NetFlow
byte counts.

## The label set, and why each dimension is on it

Every flow metric carries exactly these, and nothing else:

| Label | Values |
|---|---|
| `interface` | the OPNsense interface description (`LAN`, `IOT`), or the kernel device when unnamed |
| `direction` | `inbound` \| `outbound` \| `internal` \| `unknown` |
| `transport` | `tcp` \| `udp` \| `icmp` \| `icmpv6` \| `gre` \| `esp` \| `sctp` \| `other` |
| `category` | the application category taxonomy (24 values observed live) |
| `action` | `pass` \| `block` \| empty when the source stated no verdict |
| `source` | `zenarmor` \| `netflow` \| `merged` |
| `scope` | destination scope: `self` \| `local` \| `remote` \| empty |

Each is a closed enumeration or a bounded taxonomy. An unrecognised transport
protocol folds to `other` rather than being echoed as a number, so a misbehaving
sender cannot mint label values.

### `interface` splits VLANs off the parent

Zenarmor reports the **parent** device on every `conn` record - verified across
20,476 live documents, all of which say `ixl0` - and puts the tag in a separate
field. Read naively, the label would have a single value and every VLAN's traffic
would be attributed to the LAN. The exporter reconstructs the child device
(`ixl0` + tag `50` → `ixl0_vlan50`) before resolving the name, so IOT traffic reads
as `IOT`. On the capture box that is 20.5% of flows.

### `unresolved` is a real interface value

The flow lanes are **push**-based: Zenarmor and ng_netflow send records on their own
schedule, while the interface descriptions come from the enrichment snapshot, which
the exporter fetches on its. So there is a window after every restart where a record
arrives naming a kernel device we cannot yet turn into a description.

Falling back to the raw device there is wrong in a specific way: the box **does** have
a description, it just had not been read, so `interface="ixl0"` appeared beside the
`interface="LAN"` the same interface got a minute later - one interface split across
two series, and every `sum by (interface)` short on both. Those records are now
labelled `interface="unresolved"` instead, counted by
`opnsense_flow_interface_unresolved_total`, and the kernel device still travels on the
log record as `flow.in_device` / `flow.out_device` so nothing is lost.

It is a startup artifact and it closes on its own. Measured over 7 days and 51
restarts on the reference box, **every** byte ever attributed to a raw kernel device
landed with the process less than **300 seconds** old, and past that the raw-device
series were completely flat. A rate that keeps climbing past a few minutes of uptime
means the interface fetch itself is failing, not that a restart happened.

A device the box genuinely has no description for is a different case and keeps its
raw name: the sentinel is for "we could not ask", not for "there is no answer".

### `direction` uses the firewall's own topology

Two sources of truth, each used for what it actually knows. The firewall's
configured subnets decide whether a flow is **internal**; the flow source's own
direction field decides **inbound** versus **outbound**. Multicast and link-local
destinations are internal by inspection - SSDP and mDNS never leave the L2 domain,
even though a group address sits in no configured subnet.

`internal` includes traffic to the firewall itself (DNS, the web UI, NTP): the box
is not a remote endpoint.

`unknown` is a real, emitted value. Where neither the topology nor the source can
classify a flow, that is what it says, rather than inventing a direction to avoid an
empty label.

## `__other__` - the folded remainder

`--flow.top-n` bounds how many series are emitted. Everything beyond it folds into a
single `__other__` series **per source**, so:

- **the family always sums exactly**, at any `top-n`. A dashboard's total does not
  change when the limit is retuned;
- an `interface`, `category` or `direction` of `__other__` is the remainder, **not a
  real interface or category**;
- the `source` label survives the fold, because a query that does not pin it will
  double-count once the NetFlow lane lands (see below).

One deliberate cost: a series that drops out of the top-N and later returns
**resumes from the volume it accumulated while folded**, so it
reads as a counter reset on that series. The alternative - leaving a fallen-out
series frozen at its last value forever - is the failure mode that makes a top-K
exporter quietly lie, so this trade is taken on purpose. Ranking is by cumulative
lifetime bytes, which is stable: displacing a series requires overtaking its
total since process start, not merely its recent rate.

`--flow.max-keys` is a **separate** bound and neither substitutes for the other.
`top-n` caps what is emitted; `max-keys` caps what is held in memory between
scrapes. A combination first seen when the accumulator is already at `max-keys`
folds into `__other__` and is counted by `opnsense_flow_rollup_capped_total`.
On collection, keys idle for more than 24 hours retire and free space; their residual
volume moves into the source remainder. The cumulative family totals remain exact,
but individual series disappear and can restart when observed again. Prometheus
rates across these transitions are not guaranteed to conserve the family total.
Keys with no observation timestamp cannot retire until a timestamp is known.

## Multi-WAN: what per-WAN attribution can and cannot tell you

On a box with more than one WAN, per-WAN byte totals on this lane are **approximate,
and currently biased in a known direction**. Two open defects drive it, both measured
against a production multi-WAN OPNsense on 2026-08-01, and neither is a Zenarmor
problem — they live entirely in the NetFlow lane and its repairs.

!!! warning "Do not treat `interface` on a NetFlow record as ground truth for WAN volume"

    For per-WAN billing, capacity or failover questions, read
    `opnsense_interfaces_transmitted_bytes_total` /
    `opnsense_interfaces_received_bytes_total` instead. Those come from the kernel's own
    counters and are exact. This lane's value is *what the traffic was* — hosts,
    applications, destinations, ports — not how many bytes crossed a link.

**A NAT'd conversation used to be counted twice on a WAN — fixed in #623.**
`ng_netflow` exports one record where the flow enters (LAN, pre-NAT) and another where it
leaves (WAN, post-NAT). Where both copies resolved to the same WAN, that WAN's bytes
doubled: the reference box's policy-routed WAN read **62.40 GB against 45.05 GB actual,
+38.5%**, while the WAN whose capture hook does not work at all — a PPPoE link, see below
— read +6.2%, ordinary overhead. This is now repaired; see
[NAT-pair de-duplication](netflow-corrections.md#nat-pair-de-duplication).

**A policy-routed flow can be labelled with the wrong WAN.** The pre-NAT copy inherits
`OUTPUT_SNMP` from a FIB lookup, so it names the default-route WAN whatever pf did. Repair
4 corrects that from pf's `route-to`, but it resolves each record against a route table
built up to a minute earlier, and short connections are typically resolved before their
state has ever appeared in a snapshot. On the reference box that refuses about 78% of
candidates — and because the pre-NAT copy is the only one that correlates with Zenarmor,
the mislabel lands specifically on **merged** records. Tracked as
[#624](https://github.com/rknightion/opnsense2otel/issues/624).

The two interact, and the direction matters: fixing the second without the first would make
the first worse, by moving more bytes into the doubled bucket.

**How to tell whether your box is affected.** Split the refusal counter by the interface
the bytes are currently attributed to:

```promql
sum by (interface) (rate(opnsense_flow_policy_route_refused_total{reason="no_state"}[5m]))
```

A large `interface="<your default WAN>"` share means candidates are being left on the
default-route WAN — some of which really did leave by another one. Then compare the lane
against the kernel:

```promql
sum by (interface) (increase(opnsense_flow_bytes_total{source="netflow",direction="outbound"}[24h]))
  / on (interface)
sum by (interface) (increase(opnsense_interfaces_transmitted_bytes_total[24h]))
```

A ratio near 1.05 is normal overhead. A ratio well under 1 means the WAN's traffic is
being attributed to a different WAN. A ratio of 1.4 or more was the NAT double count, and on
a current build means the de-duplication is not firing — check
`opnsense_flow_nat_pair_deduped_total{outcome="unpaired"}` as a share of the whole family,
which is the one number that reads high rather than reading zero when the mechanism has
stopped.

#### Three ways this ratio lies, all of them learned the hard way

Every one of these has produced a confident wrong verdict on this repo, twice costing most of
a day. Check all three **before** believing any number this query returns.

1. **A quiet WAN's ratio is noise.** The query is a ratio of two sums, so it is dominated by
   whatever the biggest flows in the window were doing — and on an idle WAN there aren't any.
   A doubled 3 MB of synthetic-monitoring pings still reads 2.0, and a 14-minute window that
   mostly missed a burst once returned 2.002 on 0.8 MB and looked like a finding. **Locate the
   traffic first, then measure over it**, and if there is none, do not read this ratio at all —
   ask whether `outcome="suppressed"` and `outcome="suppressed_by_conversation"` are still
   moving instead. That is the question a quiet window can answer.
2. **A short window under-reads by roughly (pipeline lag ÷ window).** Records sit in the
   correlator for about three minutes before they are emitted, while the kernel counter is
   instantaneous, so a 30-minute window loses ~10% and reads ~0.9 **when it is correct**. Over
   21 hours the same lag is 0.2% and invisible. Compare two windows of the *same length* rather
   than trusting an absolute figure from a short one.
3. **`increase()` across a container restart is meaningless**, and the counters restart at
   zero. Confirm uptime with `process_start_time_seconds` and keep the whole window inside one
   lifetime. On a box where a watchtower-style agent pulls a tag on a timer, that bound moves
   without warning.

And one that is not about this ratio but reliably gets substituted for it: **never compare a
correction *count* across two traffic windows.** The counters weight a 4 GB flow and a
one-packet ping equally, so a count that halves usually means the traffic mix changed, not
that a repair broke. The byte ratio is the health metric; the counts say whether a mechanism
is alive.

**A PPPoE WAN exports nothing at all**, whatever the GUI says. Selecting a PPPoE interface
for NetFlow capture is silently a no-op upstream: `ng_netflow` attaches to mpd's framing
node rather than the `ng_iface` node, and `ng_pppoe` accepts the hooks without complaint.
The node appears in `ngctl list` and exports zero records. On such a box there is no
post-NAT copy, so #623 cannot bite — and equally, nothing on the WAN side to cross-check
against.

## Never sum the two sources

With both lanes enabled the family carries **two independent measurements of the
same traffic**. Zenarmor measures what it inspects; NetFlow measures the packet
path. They will legitimately disagree, and adding them is meaningless:

```promql
# WRONG with both lanes enabled - counts the same bytes twice
sum by (interface) (rate(opnsense_flow_bytes_total[5m]))

# Right: pin the source, or aggregate by it
sum by (interface) (rate(opnsense_flow_bytes_total{source="zenarmor"}[5m]))
sum by (source, interface) (rate(opnsense_flow_bytes_total[5m]))
```

The shipped dashboard panels already aggregate by `source` for this reason.

## Byte counts and the payload fallback

Zenarmor reports two byte figures per direction: wire bytes and payload bytes. Wire
bytes are the right answer and are used wherever they are present. But Zenarmor only
starts accumulating them once it has tracked a flow past its first packets, so short
UDP flows - DNS, STUN, SSDP - report zero. On the reference capture that was 27.6%
of flow-sides with a non-zero packet count, and 8.6% of documents would have
reported **zero bytes while still being counted** as records.

The exporter therefore falls back to the payload figure when the wire figure is zero
and the payload figure is not, and counts every fallback in
`opnsense_flow_payload_byte_fallback_total`. A steady rate there is normal and is the
repair working, not a fault. The byte impact is negligible - these are one and two
packet flows - the point is not reporting zero for traffic that plainly happened.

### What `source_byte_delta_ratio` actually measures

`opnsense_flow_source_byte_delta_ratio` divides NetFlow bytes by Zenarmor bytes on a
merged record, and 1.0 is documented as agreement. Most of the deviation from 1.0 is
**accounting basis, not a source disagreement**, in two independent ways.

**Wire bytes against payload bytes.** NetFlow always counts wire bytes. Zenarmor's
figure is wire bytes when it has them and payload bytes when it does not, and the
fallback above fires on roughly **half** of all Zenarmor flow records. On that
population the ratio is reporting per-packet header overhead: the gap clusters at 28
bytes, the IPv4 IP+UDP header, and the p90 there alone is 1.96. Those records stay in
the histogram - excluding half the data would be worse - but each one carries
`flow.zen_bytes_are_payload`, so the two bases can be told apart.

**A window partial against a whole connection.** The correlator buckets by flow-end,
so a connection longer than `--flow.correlate.window` emits one record per window
carrying only *that window's* NetFlow bytes, while the single Zenarmor conn document
carries the *whole connection's* counters and merges into one of them. With the
reference box's 1800-second active timeout this is routine, and it reads as ratios
near 0.01 - "the firewall counted 75x fewer bytes than crossed the wire", which is
impossible. Those records are **excluded from the histogram entirely** and counted in
`opnsense_flow_source_byte_delta_excluded_total`; they still ship, with both sides'
volume and a `flow.window_partial` marker. Only the comparison is dropped.

If the underlying question is "is traffic evading inspection", use a **byte-weighted**
comparison - summed NetFlow bytes over summed Zenarmor bytes across merged records -
rather than a percentile of per-flow ratios. Byte-weighted, the reference box reads
1.22-1.36, i.e. no blind spot.

## Watching the accumulator

Four self-metrics, all published from zero so a healthy exporter reads a flat line
rather than nothing:

| Metric | Read it as |
|---|---|
| `opnsense_flow_rollup_keys` | label combinations currently tracked |
| `opnsense_flow_rollup_keys_max` | the `--flow.max-keys` ceiling |
| `opnsense_flow_rollup_keys_folded` | combinations outside the top-N right now |
| `opnsense_flow_rollup_capped_total` | records lost to the memory cap, not merely folded |
| `opnsense_flow_rollup_retired_total` | idle keys retired on collection |

`keys` approaching `keys_max` is the one to act on: at the ceiling, every **new**
combination folds into `__other__` until idle keys retire and free space.
`keys_folded` being non-zero is
ordinary top-N overflow and is expected.

## Troubleshooting

For the shared reject, parse, and delivery checks, see
[Push receivers: nothing arrives](troubleshooting.md#push-receivers-nothing-arrives).
The [Zenarmor receiver troubleshooting](zenarmor-receiver.md#troubleshooting) section
covers its Elasticsearch and syslog transports.

**Nothing arrives.** First check which source is meant to feed the rollup. For
Zenarmor `conn` records, `--logs.enabled`, `--logs.zenarmor.enabled`,
`--flow.enabled`, and `--flow.zenarmor` must be enabled, and the flow collector
must not be removed with `--exporter.disable-flow`. Check
`opnsense_exporter_logs_shipped_total{source="zenarmor"}` for acknowledged input
and the Zenarmor receiver's reject/parse metrics for an ingress problem.

For NetFlow, `opnsense_flow_netflow_datagrams_total{result="accepted"}` proves
that datagrams passed the exporter listener's peer check. If it is flat, enable
`--flow.netflow.enabled`, publish the UDP `--flow.netflow.listen` port, and point
OPNsense **Reporting → NetFlow** at the exporter's address and port. A rising
`result="peer_rejected"` count means `--flow.netflow.allowed-peers` is blocking
the sender. If accepted datagrams do not decode, compare
`opnsense_flow_netflow_records_decoded_total` with
`opnsense_flow_netflow_records_dropped_total{reason="no_template"}`; a short
no-template window after either end restarts is normal, while a sustained count
means template datagrams are not arriving. Finally,
`opnsense_flow_netflow_records_emitted_total` should follow decoded records;
the other drop reasons identify repair-stage exclusions.

## Related

- [Log shipping](log-shipping.md) - the Zenarmor receiver that feeds this
- [Native log export](log-export-native.md) - when a dedicated flow pipeline is the
  better tool
- [Metrics reference](metrics/metrics.md) - the full `opnsense_flow_*` family
- [Push receivers: nothing arrives](troubleshooting.md#push-receivers-nothing-arrives) -
  the shared metric-first decision tree
