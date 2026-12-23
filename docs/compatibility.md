---
title: Compatibility
description: Which OPNsense releases the exporter supports, how it handles cross-version payload changes, and which metrics and labels upstream OPNsense stopped serving
tags:
  - compatibility
  - upgrading
kind: reference
reader: operator
---

# Compatibility

## Support policy

The exporter targets the **current stable OPNsense release**: today that means **26.7.x**.
Older releases are best-effort - they generally keep working, and this page records the
differences we know about, but a payload change that only affects them will not hold up a
release.

One binary handles every payload shape it knows at once: no compatibility flags, no
version-detection switch, nothing to configure. The API client resolves payload differences
**by shape**, reading whichever field a given firewall actually sends, so an older box keeps
scraping correctly for as long as its shapes are still handled.

### What is actually verified, and how

Two different kinds of evidence sit behind this page, and they are not equally strong:

- **Live-verified.** A canary probes two lab firewalls - one on the development channel, one on
  the current stable release - and diffs their real responses against the exporter's own structs.
  This is the only evidence that a payload is really shaped the way we think. It covers the
  current stable release and the next one in development, and nothing else.
- **Source-derived.** Everything else, including every statement on this page about a release
  older than the current stable, is read from the
  [opnsense/core](https://github.com/opnsense/core) controllers at the relevant branch. It is
  careful, but no box confirms it.

The narrowing to current-stable-only is deliberate: the policy previously claimed a two-release
window that no live box exercised, which promised more than the evidence supported.

Canary results, and every compatibility decision behind this page, are tracked in the
[GitHub issue tracker](https://github.com/rknightion/opnsense2otel/issues). If your release is
not handled correctly, [open an issue](https://github.com/rknightion/opnsense2otel/issues/new)
with the OPNsense version and the raw API response - for an unsupported release that report is
the only way the shape gets known at all.

When a release drops out of the support window, the shims that carried its payload shape become
candidates for pruning. That is a normal release change, not a breaking one. Shims are not
ripped out the moment a release ages out, though: a shape that costs nothing to keep reading is
usually kept, because tolerant-reader parsing is what lets an older box work at all.

The pre-25.1 `healthCheck` response is no longer interpreted. The last release emitting the
legacy shape was 24.7.12; upstream refactor `1fc5a6335` landed on 2024-12-12 and 25.1 carries
the replacement. Boxes running 24.7.12 or older still report API reachability through
`opnsense_up`, but the exporter no longer reads their legacy top-level `System`,
`CrashReporter` and `Firewall` blocks, so the health-status metrics cannot be used to assess
those boxes. Upgrade the firewall to 25.1 or newer to retain healthCheck interpretation.

A shim also gets pruned when it turns out never to have been needed. Reading whichever field a
firewall actually sends only works if both spellings are real, so each alternate field name is
checked against upstream's own history before it is trusted, and one that no release ever emitted
is deleted rather than carried. The OSPF per-area fully-adjacent-neighbour count was one: it was
read from `nbrFullAdjacentCounter` with a fallback to `nbrFullAdjacencyCount`, and the second name
appears nowhere in FRR's history - `nbrFullAdjacentCounter` has been the only spelling since OSPF
JSON output was added in 2015, present in every FRR release the `os-frr` plugin has ever shipped.
Removing that fallback changes no metric, because the branch could never run. It does fix one
reading: an area with interfaces up but no neighbour reaching `Full` now reports 0 rather than
falling through to the fallback, and 0 is the number that matters there.

## Version-dependent data availability

Some data is gone from the OPNsense API. Where upstream stopped serving a field, the
metric or label built from it reads absent, empty or zero **on newer firewalls regardless of
which exporter version you run**. Upgrading or downgrading the exporter cannot bring it back.

| Metric / label | Behaviour | From |
| --- | --- | --- |
| `opnsense_ndp_entries` - `type` label | Empty string. OPNsense stopped populating the NDP table's `type` column, so the label survives but carries no value. Series still emitted (with `--exporter.enable-ndp-details`); the `opnsense_ndp_table_entries` aggregate is unaffected. | 26.1.11 |
| `opnsense_kea_dhcp4_pool_size` - `interface` label | Empty string. The `%interface` column was removed from the Kea DHCPv4 subnet rows, so the subnet's interface name is no longer available to join on. `subnet` and the metric value are unaffected, as are the `interface`-labelled *lease* metrics (`opnsense_kea_dhcp4_leases_by_interface`), which take their interface from the lease rows. | 26.7 |
| `opnsense_unbound_dns_queries_by_type_total`<br>`opnsense_unbound_dns_answers_by_rcode_total`<br>`opnsense_unbound_dns_query_flags_total`<br>`opnsense_unbound_dns_edns_total`<br>`opnsense_unbound_dns_answers_secure_total`<br>`opnsense_unbound_dns_answers_bogus_total`<br>`opnsense_unbound_dns_rrset_bogus_total`<br>`opnsense_unbound_dns_cache_count`<br>`opnsense_unbound_dns_memory_bytes`<br>`opnsense_unbound_dns_unwanted_total` | Not emitted on a **default** install. Unbound now ships with `extended-statistics: no`, and these series are all built from its extended statistics. Re-enable *Services > Unbound DNS > Advanced > Extended Statistics* on the firewall and they come back. The exporter detects the extended block's presence on each scheduled poll and needs no flag or restart. | 26.7 |

Unbound's core totals - `opnsense_unbound_dns_queries_total`, `opnsense_unbound_dns_cache_hits_total`,
`opnsense_unbound_dns_cache_miss_total`, the `recursion_time_*` and `request_list_*` series and
`opnsense_unbound_dns_uptime_seconds` - are not part of the extended block and are unaffected.

### Metrics introduced with OPNsense 26.7 APIs

Two collector families use core API endpoints that OPNsense first added in 26.7. On 26.1 and
earlier - now outside the support window, so best-effort - the exporter treats the endpoint's
404 as feature absence and emits no series from that family; the rest of the scrape remains
healthy.

| Metric | Behaviour before 26.7 |
| --- | --- |
| `opnsense_gateway_groups_member` | Not emitted. The gateway-group settings endpoint does not exist. Existing per-gateway status metrics remain available. |
| `opnsense_firewall_migration_legacy_rules`<br>`opnsense_firewall_migration_legacy_outbound_nat_rules` | Not emitted. The firewall migration-count endpoints do not exist; absence is not reported as zero migration debt. |

### API-key permissions after the 26.7 ACL merge

OPNsense 26.7 consolidates the local user-management ACL entries. In 26.1,
`api/auth/group/*` belonged to `page-system-groupmanager` (System: Access: Groups),
while `api/auth/user/*` - including `search_api_key` - belonged to
`page-system-usermanager` (System: Access: Users). In 26.7 the separate group-manager
and privilege entries are gone: the user, group and privilege API paths are all under
`page-system-usermanager`, renamed System: Access: Management. Compare the
[26.1 ACL definition](https://github.com/opnsense/core/blob/stable/26.1/src/opnsense/mvc/app/models/OPNsense/Core/ACL/ACL.xml#L540-L580)
with the [26.7 ACL definition](https://github.com/opnsense/core/blob/stable/26.7/src/opnsense/mvc/app/models/OPNsense/Core/ACL/ACL.xml#L550-L575).

After upgrading a restricted monitoring user, check **System > Access > Users > Effective
Privileges** and re-grant/save `System: Access: Management`
(`page-system-usermanager`) if it is absent. That is the consolidated grant needed by the
`authUsers`, `authGroups` and `authAPIKeys` searches. A 403 from one of these endpoints
after the upgrade is an ACL grant issue; no exporter compatibility switch is needed. The
[security matrix](security.md#generated-collector-to-acl-matrix) records the same
cross-release difference for `authGroups`.

### Unbound query-log blocklist identity

The opt-in Unbound query-log source also spans two response shapes. Legacy
`search_queries` rows carry the backend blocklist short code, so the exporter
ships it as `blocklist` in the JSON body and Loki structured metadata. OPNsense
26.7 adds `category` and replaces that code with a configured display value; the
original code is not present and cannot be recovered. For that shape the
exporter omits `blocklist` from both places rather than inventing a stable-looking
display-valued identity. Downstream consumers must allow this attribute to be
absent on 26.7; use the [Unbound log-shipping contract](log-shipping.md#unbound-per-query-dns-log)
for the record-level details.

Several other fields disappeared from OPNsense payloads in the same window without any metric
impact, because the exporter never exposed them: the mbuf pool's `mbuf-max`, `percentage` and
`mbuf-and-cluster` keys, and the per-counter `rate` values in the pf state-table and
source-tracking statistics (both 26.1.11). There is nothing to do about these; they are listed
here only so a payload diff against an older firewall does not read as a regression.

## How drift is caught

Two canaries, on different schedules and with different reach.

The **API contract canary** runs daily against the OPNsense source tree (both `master` and
`stable`), diffing the exporter's endpoint set to catch renamed, removed and GET→POST-flipped
endpoints before anyone's firewall upgrades into them. It needs no hardware, so nothing stops it
running every day.

The **live schema canary** validates actual payload structure - key paths and JSON types - against
the exporter's structs, which is what catches a field quietly changing type or vanishing from a
response body. It probes the two lab firewalls named above, one on the development channel and one
on the current stable release. It runs on demand rather than daily, because the lab is powered up
for a run and shut down afterwards.

Genuine drift lands as an `api-drift` issue on the repository. If you hit a payload problem the
canaries have not already filed, open an issue with the release version and the raw API response.
