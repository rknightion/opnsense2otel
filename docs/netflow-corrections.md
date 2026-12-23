---
title: NetFlow corrections
description: How the NetFlow receiver corrects duplicate, translated and misattributed OPNsense flow records, and what its interface label means
kind: explanation
reader: operator
---

# How the NetFlow lane corrects flow data

This page explains what the [NetFlow receiver](flow.md#the-netflow-receiver) repairs before it counts a
record, what it cannot decode, and what the `interface` label means on that lane.

## What this lane repairs

A generic flow collector gets three things wrong on OPNsense, and only something
holding the firewall's own configuration can fix them.

**VLAN traffic is captured twice.** ng_netflow captures the trunk *and* each VLAN
child, so every tagged packet appears on both - and the trunk copy attributes it to
the parent interface. On the reference box that is 9,657 of 80,275 flow instances,
~4% of bytes, all of it silently inflating LAN. The exporter keeps the child copy and
drops the parent, counting each as
`records_dropped_total{reason="vlan_duplicate"}`. A flat zero there on a VLAN'd
network means the de-dup is not firing and your volume is double-counted. Separately,
`records_dropped_total{reason="nat_duplicate"}` counts suppressed post-NAT copies and
conversation duplicates; it is not a VLAN de-dup health check.

Which copy survives is not a detail. The box flushes the trunk hook's records and
the child hook's records in separate consecutive datagrams, trunk first, so keeping
whichever arrived first keeps the trunk copy every time and collapses every VLAN
onto the parent interface.

**The subnet is the evidence that settles it.** A trunk-named record whose relevant
address falls inside exactly one VLAN child's configured subnet is moved onto that
child immediately, so which copy the exporter flushed first stops mattering at all.
The address pairing is physical: a record that ARRIVED on the trunk came from the
VLAN, so its source address is the VLAN host's, while one LEAVING by the trunk is
heading toward the VLAN, so its destination is. `opnsense_flow_vlan_subnet_attributed_total`
counts it. This also reaches something no timing could: records with no second copy
anywhere - 247,105 of them in an 18h35m measurement, which no hold window of any size
could have attributed, because there is nothing to prefer.

The two-second hold remains as the fallback for an address that matches no child
subnet or several of them, and a record with a trunk-named side the evidence could not
place still waits for a better copy. `opnsense_flow_vlan_child_preferred_total` counts
the swaps the hold contest wins; on a box whose VLANs have configured subnets, expect
subnet attribution to carry the work and this to sit near zero.
`opnsense_flow_repair_held_records` is the queue itself: it should track the record
rate and never grow without bound, and `records_dropped_total{reason="hold_overflow"}`
means the buffer filled and those records fell back to first-arrival.

Timing alone could never have been enough, and the measurement says why: the pair-gap
p50 is 954 ms but p95 is 5.7 s, p99 is 31.2 s and the observed maximum is 108.5 s, so
a two-second window covers 70.8% of real pairs. Enlarging it is not the lever either -
covering p99 projects to several times the hold buffer's capacity, past which it
degrades to first-arrival anyway, and the widest observed gap is already 90% of the
de-duplication TTL, so a window reaching into that tail starts double-counting instead
of misattributing. What remains is counted rather than hidden:
`opnsense_flow_vlan_late_child_copies_total` is a better copy that arrived after the
first was already emitted and counted, which cannot be corrected without
double-counting real bytes. A sustained non-zero rate there means a VLAN is missing a
configured subnet, or two children's subnets overlap.

**Policy-routed egress is mislabelled - the big one.** ng_netflow derives the egress
interface from a FIB route lookup, but OPNsense multi-WAN policy routing happens in
pf, which ng_netflow never sees. On the reference capture this reported 3.36 GB of
WAN2 traffic as WAN1: WAN2 read 37.8 MB against ~3.4 GB actual, a 99% under-report.
Every generic collector on that network is wrong about this today. Where a record's
source address is a known WAN address, that WAN is the true egress regardless of what
the export said; corrections are counted by `opnsense_flow_egress_corrected_total`,
and the correction only fires when the two actually disagree, so it cannot mask
ng_netflow starting to get it right.

**The pre-NAT copy of a policy-routed flow needs pf itself.** The correction above
keys on the record's *source* address, so it can only ever fix the **post-NAT** copy
- and that copy's 5-tuple is the firewall's own WAN address, which matches nothing
Zenarmor ever saw. The **pre-NAT** copy is the only one that can correlate, and its
source is a private LAN address, so it inherits `OUTPUT_SNMP` untouched and is
labelled with the default-route WAN whatever pf did. On the reference box that put
every inspected byte that actually left by WAN2 onto WAN1, while WAN2's correlated
series stayed empty against 11.1 GB of real traffic.

The exporter resolves this from **pf's own state table**
(`api/diagnostics/firewall/query_states`, polled every minute and held as a lookup
map - never a per-flow call). pf keeps both states for a NAT'd conversation, and the
`direction: "in"` state is the pre-NAT view: its 5-tuple *is* the pre-NAT record's
5-tuple, and it already carries pf's `route-to` - the routing decision verbatim, not
an inference about it. Corrections are counted by
`opnsense_flow_policy_route_corrected_total`, and the record carries
`flow.policy_route_corrected` so a single flow can be checked against `pfctl -ss`.

Its limits, which are counted rather than hidden:

- **A state that carries no `route-to` is left alone.** That means pf used the FIB,
  which is precisely when `OUTPUT_SNMP` is already right.
- **A short flow may have no state to resolve against.** The window has two halves,
  and they behave differently.

  A state can **expire before its record arrives**: OPNsense's `inactiveTimeout` lets
  a record land 15-30 s after the conversation ended. The lookup map handles this by
  carrying a tuple forward for **three minutes** after it was last seen in a snapshot,
  so an expired state stays answerable. That carried subset is published as
  `opnsense_flow_pf_state_entries{kind="carried"}`; a fresh snapshot always overrides
  a carried entry, so a re-routed flow is corrected on the next poll rather than
  pinned by its own history.

  A state can also be **created after the last poll** - born, used and closed entirely
  between two snapshots, so it appears in none of them. Nothing but a poll faster than
  the state lifetime reaches that, and no interval reaches the shortest states. Those
  records are emitted exactly as reported and counted under
  `opnsense_flow_policy_route_refused_total{reason="no_state"}`.

  **How much of that counter is really floor, measured.** Replaying 15 minutes of a real
  production export (85,919 records) against real pf snapshots at the real one-minute
  cadence: of 24,203 pre-NAT outbound candidates, **81.6% resolved against the table at
  the moment they arrived** and **18.3% had no state in any snapshot at all**. Deferring a
  refused record by a whole extra poll and re-asking would recover **18 records, 0.1%**.
  So the miss window really is the floor the two paragraphs above describe, and a faster
  or later lookup is not the lever.

  Split the counter by `interface` to see where your own refusals sit. Refusals piling up
  on the default-route WAN are consistent with policy-routed traffic hiding inside them;
  spread evenly, they are structural.

  **Where the rest of the records go is now countable too.**
  `opnsense_flow_policy_route_skipped_total` splits the four ways the repair correctly
  declines to act, three of which previously moved no counter at all - so a box where the
  repair was never running produced the same telemetry as one where it had nothing to
  correct. `not_wan_egress` is about half of all records and healthy, but it is also
  exactly what a wrong interface map looks like, so watch it as a *share* of decoded
  records; a step change there with no configuration change is the alarm.

  The reference replay's full split, for comparison against your own box:

  | bucket | records | share of decoded |
  | --- | ---: | ---: |
  | decoded | 85,919 | |
  | `skipped{not_wan_egress}` | 43,791 | 51.0% |
  | `skipped{already_on_wan}` | 20,570 | 23.9% |
  | `refused{no_state}` | 8,391 | 9.8% |
  | `skipped{fib_agreed}` | 6,423 | 7.5% |
  | `corrected` | 402 | 0.5% |
  | `skipped{post_nat}` | 297 | 0.3% |

  One thing does not add up yet and is tracked as
  [#624](https://github.com/rknightion/opnsense2otel/issues/624): in that replay the repair
  made 402 corrections, while the live exporter processing the byte-identical export
  stream over the same window made about 45. The input is confirmed identical, so the
  difference is somewhere in the running exporter's own state - which is what the split
  above was added to find.

  The one-minute poll is sized for this. It was five minutes on the reasoning that
  the flows this repair recovers are long ones - which measurement disproved: on the
  reference box 18 of the 19 policy-routed states are sub-90-second TCP connections,
  one arriving about every ten seconds, and roughly 30% of decoded records were being
  refused. A minute reaches a ~90-second state most of the time and a 30-second one
  never. The cost is real - the full table is ~3 MB and ~650 ms, and every API request
  also costs two configd RPCs - so it is not tunable: the only thing tuning it changes
  is firewall load.
- **Ambiguity cannot arise.** The key is the tuple pf itself keys states by, so two
  LAN hosts to the same destination over different WANs get their own answers. A
  duplicate key would be a signal, not an input: it is counted as
  `opnsense_flow_pf_state_entries{kind="conflict"}` and the first row wins.

## NAT-pair de-duplication

A conversation that crosses a captured LAN interface **and** a captured ethernet WAN is
exported **twice**: pre-NAT where it entered, post-NAT where it left. They are the same
bytes, and nothing in either record says so, because the whole point of NAT is that the
5-tuples differ.

The repair pairs them from pf's own translation. The `direction="out"` state row carries
`nat_addr`/`nat_port` holding the pre-NAT endpoint, so the mapping is stated rather than
inferred - the same class of evidence the policy-route repair rests on, read from the same
snapshot on the same poll.

**Only the post-NAT copy is ever suppressed.** The pre-NAT copy carries the LAN host's own
5-tuple, which is the only tuple Zenarmor ever saw, so it is the only copy that can reach a
merged record. Suppressing it to keep the post-NAT one would trade a double count, which
shows up against the interface counter, for a hole in correlation coverage, which does not.

Measured against a live production box on 2026-08-01 - 15 minutes, 4,257 export datagrams,
85,919 flow records, 14 one-minute pf snapshots, with a 100 Mbit/s backup running over the
policy-routed WAN:

- **399 of 399 pairs matched bytes and packets exactly.** NAT does not change a packet's
  size, so volume is conserved and is what the key rests on.
- **Only 61% also matched the flow timestamps.** The two copies are expired by two
  independent `ng_netflow` nodes, so `first`/`last` differ by up to a second. The key
  deliberately omits them; including them would miss two pairs in five.
- **The copies arrive p50 20 s, p90 49 s, p99 60 s apart** (max 7m11s). A hold buffer is
  therefore the wrong mechanism - the 2-second VLAN window would pair 15.8%. **That
  distribution does not generalise; see the second proof below.**
- **The pf mapping was available when the post-NAT copy arrived in 98.8% of pairs**, with
  the live one-minute poll and three-minute retention. That is much better than the
  policy-route repair manages, for a structural reason: this repair needs the state when
  the *later* copy lands, by which time it has been through a poll.
- **1,009 records carried a WAN address but had no twin at all** - the firewall's own
  traffic, never translated. Keying on "has a WAN address" instead of on pf's mapping
  would have destroyed every one of them.

### The second proof: a captured conversation

Matching one export against its exact twin needs both copies in flight at once, and that
assumption held only because of how the measurement above was taken. **The backup running
over the policy-routed WAN is what put enough flows on the WAN-side `ng_netflow` node to
keep its export datagrams filling.** Off that load the WAN node carries a handful of flows,
its datagram does not fill, and it holds records until its own flush.

Measured at the exporter's socket on the production box on 2026-08-04 (tcpdump on udp/2055,
v9 decoded, pairs matched on exact bytes and packets):

| node | export cadence |
| --- | --- |
| LAN (`ixl0`) | one record every 324 s, promptly at each window's close |
| WAN (`ixl1`) | **batches ~609 s apart, two windows at a time** |

The resulting pre-NAT to post-NAT arrival gaps were **266 s and 591 s** - every pair past
the two-minute window. The WAN read **1.79x** the kernel's own byte counter for three days
while all five of the repair's numbers looked healthy: the translation index was populated,
the identity table was populated, conflicts were in band, and the two de-dup counters simply
read zero, which is indistinguishable from a box with nothing to de-duplicate.

The batching interval is set by the WAN node's **flow rate**, which nothing here controls
and which rises as the box gets quieter, so no fixed window is safe. A post-NAT copy is
therefore suppressed on **either** of two proofs:

1. `outcome="suppressed"` - the pre-NAT copy of this **exact export** (same canonical tuple,
   same bytes, same packets) was already emitted.
2. `outcome="suppressed_by_conversation"` - a pre-NAT record for this **conversation** was
   seen within the last 15 minutes, so its LAN side is demonstrably being captured and its
   bytes reach the rollup by that copy regardless.

The second is weaker on purpose. It infers that this export's twin exists from the fact that
the conversation's other copies do, and it is wrong only if the pre-NAT copy of this
particular window never arrives - a lost datagram - in which case that window is
under-counted rather than double-counted. The split between the two counters is the
diagnostic: a busy WAN pairs almost everything exactly, a quiet one is carried entirely by
the second.

**The guard is `outcome="unpaired"`**: a post-NAT copy pf calls a translation that was
emitted anyway because neither proof was available. Read it as a share -

```promql
sum(rate(opnsense_flow_nat_pair_deduped_total{outcome="unpaired"}[15m]))
  /
sum(rate(opnsense_flow_nat_pair_deduped_total{outcome=~"unpaired|suppressed|suppressed_by_conversation"}[15m]))
```

\- and it goes to 1 when the mechanism breaks, instead of everything reading zero. A moderate
value is normal: a post-NAT copy that legitimately arrives first is unpaired at that instant
and is counted again as `late_pre_nat` when its twin lands.

**It is a share of records, not of bytes**, and the two come apart badly when a WAN's NAT'd
traffic sits in a few large flows. Measured on the reference box straight after the fix
landed: 55% unpaired while the byte ratio against the kernel counter was 0.94 - because the
unpaired remainder is the firewall's own ICMP and DNS, and the duplicated *gigabytes* are all
paired. Read it **with** the interface-counter ratio, never instead of it: this number says
whether the mechanism is alive, that ratio says whether the bytes are right.

Its limits, counted rather than hidden:

- **The conversation table expires too.** Fifteen minutes without a pre-NAT record and the
  conversation stops being evidence, so the stage returns to over-counting - visible against
  the interface counter - rather than suppressing on a stale memory. A live conversation
  refreshes its own entry on every pre-NAT export.
- **It is one entry per translated conversation, not per record.** The table is gated on pf
  calling the tuple translated, so it scales with how much the box NATs rather than with its
  record rate. That does **not** make it the smaller table - its TTL is 7.5x longer, and on
  the reference box it measured 4,039 (`kind="conversations"`) against 3,026
  (`kind="identities"`) 40 minutes after a restart. Both sit against the same bound.
- **The residual is arrival order.** The pre-NAT copy arrives first in 89.2% of pairs. In
  the rest the post-NAT copy is already through the rollup and shipped by the time its twin
  lands, and it cannot be taken back; the pair is emitted and counted as
  `opnsense_flow_nat_pair_deduped_total{outcome="late_pre_nat"}`. Suppressing the pre-NAT
  copy at that point would fix the byte total at the cost of the correlatable record.
- **A PPPoE WAN has nothing to de-duplicate**, because it exports nothing at all. Every one
  of these counters flat at zero on such a box is correct, not a fault.
- **A box that captures its WAN but not the LAN behind it is untouched.** It exports no
  pre-NAT records, so neither proof applies and the exporter suppresses nothing.
- **Conflicts fail safe.** A post-NAT tuple already mapped to a different conversation is
  counted as `kind="conflict"` (6-14 per build against ~7,000 entries, measured) and
  resolves to the wrong conversation, so the exact proof cannot fire on it.

**Direction is not exported at all.** Field 61 is absent, so direction is inferred
from the firewall's own topology and the ifIndex evidence, by the same rules the
Zenarmor lane uses. `unknown` is emitted honestly rather than guessed.

## What the decoder could not interpret

A NetFlow export can carry things this decoder does not model: a template element it
has nowhere to put, an options template, a control flowset in the reserved range.
Each is stepped over by its *template-declared* length, which is the only safe thing
to do - assuming a width shifts every following field and corrupts records with no
parse error to show for it. What changed is that it no longer happens in silence.

`opnsense_flow_netflow_unidentified_total` counts them by `kind`. On a healthy box it
reads **zero**, so any non-zero value means the export gained something new. This is a
change: until #630 the box's own templates declared four elements the decoder did not
read (TOS, the two masks, the next hop), which made a non-zero count and its warning
permanent on every install and therefore impossible to act on. All four are now
modelled. It is counted once per element when a
template shape is first learned or changes, never on the roughly two-minutely
re-send, so the counter is a drift signal rather than a clock. Alongside it, a
rate-limited log line names the element or flowset ids and the exporter that sent
them - those ids are deliberately not metric labels, because the socket is
unauthenticated and a sender could mint as many as it liked.

## Capturing datagrams

| Flag | Default | Purpose |
|---|---|---|
| `--flow.netflow.debug-capture` | `off` | `unidentified` or `all` - write raw datagrams to the shared capture dir |
| `--logs.debug-capture.dir` | *(unset)* | where captures are written; shared with the log receivers |
| `--logs.debug-capture.max-bytes` | `256MiB` | total cap across the whole dir |

`unidentified` writes only datagrams carrying something the decoder could not
interpret, including one that would not decode at all. On a healthy box that is a
couple of datagrams around startup and nothing after, which is what makes it the mode
worth leaving on. A data flowset arriving before its template is deliberately *not*
counted as surprising - it is the expected state for the first two minutes after
either end restarts, and treating it as surprising would spend the whole byte cap on
a condition that resolves itself.

`all` writes every datagram. That is the mode for regenerating a replay fixture or
measuring the export, and it is deliberately heavy: turn it on for a window. The byte
cap governs the whole capture dir and *stops* capture when reached, keeping the
oldest samples rather than rotating them away, so a debug capture can never fill the
disk.

Captures are NDJSON under `<dir>/netflow/`, one line per datagram with the payload
base64-encoded, at mode 0600 - they carry real addresses and the traffic pattern of
the whole network. `cmd/flowanon` reads them (a file or a whole rotated directory)
and builds an anonymised replay fixture from a selection of them.

## ifIndex is positional, and that is fragile

The `ifIndex` in a record is **not** an OS or SNMP index. It is a **1-based position in
the device list `/usr/local/sbin/ifinfo` prints**, so **adding or removing any interface
renumbers everything** and silently remaps historical series.

OPNsense derives that position twice, and both agree. `src/etc/rc.d/netflow` counts the
list to name the netgraph hook - `ngctl mkpeer $iface: netflow lower ifaceN` - and
OPNsense's own flowd reporting counts it again to read those names back
(`scripts/netflow/lib/parse.py`). One ng_netflow node is created per captured interface,
each with a single `ifaceN` hook, rather than one node with many hooks.

The exporter reads each device's **kernel interface index** from
**`api/diagnostics/interface/get_interface_statistics`** (`netstat -i --libxo json`, where
each interface's AF_LINK row carries `network` as the literal `<Link#N>` and N is the kernel
index), sorts by it, and takes the **rank** as the ifIndex.

Rank, not the index itself. `ifinfo` walks the kernel's interface table by row number and
skips absent rows, so its position is the rank over live indexes - and rank equals index only
while the index space is dense. A permanently removed interface leaves a gap, past which they
diverge, and `rc.d/netflow` counts the position.

This endpoint is the only one that carries an index for **every** device. `get_interface_config`
has no index at all, and `interfaces_info` omits `pfsync0` outright - which is disqualifying,
because `pfsync0` sits in the middle of the index space, so dropping it shifts every device
above it. The flow refresher uses the device **count** from `get_interface_config` to
cross-check the number of devices. It reuses the interfaces collector's list when it is
less than 15 seconds old. It fetches a live list when the shared list is missing, stale or
disagrees with the kernel count. A confirmed mismatch keeps the previous mapping.

To monitor IPv6 address flags, set `--collector.interface-ipv6-states` or
`OPN2OTEL_COLLECTOR_INTERFACE_IPV6_STATES=true`. This setting defaults to off and
requires explicit opt-in even with `--exporter.enable-all-available`.
When enabled, the interfaces collector makes one extra GET to `get_interface_config` per poll even
with flow capture disabled. At the default 15-second interval that adds 5,760 requests
per day. Scrapes replay the snapshot. If the API account lacks access to this route,
other interface metrics remain available but the IPv6 flag counts are absent. Check the
[required permission](security.md#generated-collector-to-acl-matrix) for `interfaceConfig`.

The Interfaces dashboard shows `opnsense_interfaces_ipv6_addresses` by device and flag.
Counts include link-local addresses. A single address can be both tentative and detached,
so adding counts can double-count addresses. Deprecated addresses may still work.
Zero means every IPv6 address reported the flag as false. A missing flag reading on any
address leaves that count absent. Devices without IPv6 addresses have no series.

`api/diagnostics/traffic/interface` states an index for the *configured* interfaces and is kept
as a genuinely independent second opinion - a different producer (`ifinfo` via PHP, against
netstat) - never as an input to the derivation. Under a dense index space the derived rank must
equal the stated index for every configured device, so a divergence is direct evidence of a gap.

Every guard **refuses rather than guesses**: no `<Link#N>` rows at all, a device with two
different indexes, two devices sharing one, or a count the enumeration disagrees with. A refusal
keeps the previous map and lets `opnsense_flow_ifindex_map_age_seconds` rise.

Interface metadata - names, addresses, WAN flags, VLAN parents - comes from
`api/interfaces/overview/interfaces_info` and is joined onto the enumeration **by device
name, never by position**. A device in the enumeration that the metadata does not know
(`pfsync0` is the common one) still occupies its slot and falls back to labelling itself with
its device name, which is what keeps every later index correct.

The enumeration and that metadata are **two separate API calls made in sequence**, so for a
moment after every restart the map has every index right and not one name, and each record is
labelled with its device (`ixl0`) instead of its description (`LAN`). The map is still published
immediately - a device label is honest and joinable, where withholding the map would leave the
records unlabelled - but it is treated as **provisional**: the rebuild stays on its one-second
cold retry until names land, instead of settling to the sixty-second interval on a map that is
merely populated. A box that genuinely reports no interface descriptions is taken at its word
after five minutes, with one log line saying so. Before this, the degraded labelling lasted a
full minute on every restart and split every affected series in two.

That split exists because the alternative was tried and was wrong. The map used to be
derived by counting `interfaces_info` rows, which **omits `pfsync0`** - 15 rows where the
kernel has 16 - so every index from 10 upward came out one too low. On the reference box
that put 93% of measured NetFlow byte volume under the wrong interface (index 15,
`pppoe0`, the PPPoE WAN, labelled as the interface belonging to index 16) and left a
further 0.9% with an empty label, for months, with every health metric reading clean.

So the guards matter more here than the mechanism:

- an index that resolves to nothing yields an **empty** `interface` label and
  increments `opnsense_flow_ifindex_unmapped_total` - a wrong interface name is worse
  than a missing one;
- `opnsense_flow_netflow_records_unmapped_total` counts the **records** that came out of
  that with no interface at all. It is not the same number as the lookup counter above and
  cannot be swapped for it: that one counts failed lookups against a map that exists, and
  is attached to the map object, so it stays at zero for the whole cold-start window
  between the receiver starting and the first interface fetch landing. This one is the only
  thing counting during that window. Those records are still **emitted** and still counted
  in the volume totals - an empty label is honest, and dropping them would lose data - so
  this is deliberately not a `reason` on `opnsense_flow_netflow_records_dropped_total` and
  the funnel identity `decoded = emitted + dropped` is unaffected by it. A burst right after
  a restart is the cold window and should stop; a sustained rate means the enumeration
  moved;
- `opnsense_flow_ifindex_source_disagreements` cross-checks the enumeration two ways.
  `reason="stated_index"` counts devices where the ifIndex the API states differs from the
  position we derived. The two are equal only while the index space has no gaps: **remove an
  interface permanently** and every device above it shifts down a position while its kernel
  index stays put, so the position `rc.d/netflow` counts stops matching the number the kernel
  reports. `reason="unlisted_device"` counts interfaces the box reports that the enumeration
  does not contain at all. Either one non-zero means every label is suspect;
- `--flow.netflow.ifindex-map` pins any index outright, and
  `opnsense_flow_ifindex_conflicts` reports how many of your pins disagree with the
  derivation. Unlisted indices keep using the derivation, so pin every index that carries
  traffic:

  ```
  --flow.netflow.ifindex-map=1=ixl0,2=ixl1,7=lo0,15=pppoe0,16=tailscale0
  ```

  The two reasons are different problems. `reason="derived_absent"` means you pinned an
  index the derivation produced nothing for, which is expected when you pin beyond the
  enumeration and says nothing about the ordering. `reason="derived_differs"` means the
  two name different interfaces at the same index - and it does **not** tell you which is
  right. A pin is a static assertion against a *positional* index, so adding or removing
  any interface renumbers everything above it and a once-correct pin goes stale on its
  own, while still winning. That is exactly what #516 was: a VLAN added on the firewall
  shifted three pins by one, and the pin kept labelling the PPPoE WAN - 91% of the box's
  volume - as the tailnet interface, which is #361's failure reintroduced from the other
  direction. Settle it on the box, never from the metric:

  ```
  ifinfo | awk '$1 == "Interface" { n++; print n, $2 }'   # the enumeration
  ngctl show netflow_pppoe0:                              # ifaceN = the index actually stamped
  ```

  The `ifaceN` hook name is decisive: it is the number `rc.d/netflow` passed to
  `ngctl mkpeer` and therefore the number that arrives in every record. If it agrees with
  the derivation, delete the pin rather than correcting it - an unpinned index cannot go
  stale.

- `opnsense_flow_ifindex_map_age_seconds` tracks the map's freshness, which is a
  correctness signal here rather than a staleness nuisance. On a failed fetch or a
  tripped guard the exporter **keeps the last good map** and lets the age rise. It never
  falls back to the old row-counting derivation.

The enumeration is re-read hourly, and immediately on either of two triggers: an
interface appearing that the enumeration does not contain, or an ifIndex arriving that
the map cannot resolve. The second is rate-limited, because the NetFlow socket is
unauthenticated and an unbounded trigger there would let any sender drive the firewall's
API load.

A **reconnect does not renumber `ifinfo`**, and therefore does not change what the netgraph
hooks mean. Bouncing a PPPoE WAN was tested live: the interface was genuinely destroyed and
recreated, reclaimed the lowest free index - its own, because nothing else had taken it - and
`ifinfo` still listed it in its old slot. `rc.d/netflow` re-derived the hook as `iface15`,
confirming it.

What a reconnect *does* change is the **key order** of the endpoints that list devices without
an index: those are in attach order, so the recreated device moves to the end. Deriving the
enumeration from that order mislabels the WAN after every reconnect while `ifinfo`, the hooks
and the records all still agree with each other - which is exactly what happened, and why the
enumeration is built from kernel indexes instead.

Only a permanent removal leaves the gap that shifts everything above it - and that is the case
the correction refuses rather than guesses at.

The resolved map is rendered on the operator console's **ifIndex** tab, so
`index → device → name` can be read straight down against `ifinfo` output without
decoding a capture.

## What `interface` means on this lane

A NetFlow record crosses two interfaces and the label names one: the **WAN-facing**
side - egress for outbound, ingress for inbound. That is what makes per-WAN volume
answerable, which is the entire point of the egress repair.

The cost is deliberate: a LAN host's internet traffic is attributed to the WAN it
left by, **not** to its own VLAN. Per-VLAN volume is
therefore visible for internal traffic only, and the two lanes describe the same flow
differently - Zenarmor keeps naming the VLAN child. This is a second reason, on top of
the [double-counting](flow.md#never-sum-the-two-sources), to pin `source` in every query.
