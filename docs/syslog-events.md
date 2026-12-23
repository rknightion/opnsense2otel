---
title: Syslog events by program
description: The syslog line forms the receiver recognises for each program, with the attributes and counters each one produces
kind: reference
reader: operator
---

# Syslog events by program

This page lists, program by program, the lines the [syslog receiver](syslog-receiver.md) recognises, the
attributes it adds to them and the counters they move.

## Gateway monitor (`dpinger`) alarms

On OPNsense `27.1.a_40`, the recognised RFC5424 form is:

```text
<PRI>1 <timestamp> <host> dpinger <pid> - [meta sequenceId="<sequence>"] MONITOR: <gateway> (Addr: <address> Alarm: none -> down RTT: <milliseconds> ms RTTd: <milliseconds> ms Loss: <percent> %)
```

The clear form is identical except for `Alarm: down -> none`. These are the only
two transition directions currently counted: `none -> down` becomes
`event="alarm_started"`; `down -> none` becomes `event="alarm_cleared"`.
`opnsense_log_events_gateway_total` carries only `event` and `gateway` (along with
the exporter's standard `opnsense_instance` attribution). The address, RTT, RTTd,
loss, sequence ID and message text are deliberately not metric labels.

Matching lines are enriched with `gateway.event`, `gateway.name`, `gateway.address`,
`gateway.alarm.previous`, `gateway.alarm.current`, `gateway.rtt_ms`,
`gateway.rttd_ms` and `gateway.loss_percent`. A `dpinger` line that does not match
this grammar still ships as a generic record; it is not counted as an inferred
gateway transition.

## CARP state changes and demotion (kernel)

CARP transitions come from the **FreeBSD kernel**, not from OPNsense, under the
RFC5424 APP-NAME `kernel`. They require `net.inet.carp.log=1`, which is the FreeBSD
default. On OPNsense `27.1.a_40` (FreeBSD 15) the two recognised forms are:

```text
<PRI>1 <timestamp> <host> kernel - - [meta sequenceId="<sequence>"] <<kpri>>[<kuptime>] carp: <vhid>@<device>: INIT -> BACKUP (initialization complete)
<PRI>1 <timestamp> <host> kernel - - [meta sequenceId="<sequence>"] <<kpri>>[<kuptime>] carp: demoted by <delta> to <total> (pfsync bulk start)
```

The `<6>[754] ` prefix ahead of `carp:` is the kernel's own priority and monotonic
counter. It is part of the message, both numbers vary freely, and the receiver
tolerates it being absent.

`event` is closed to three values. A `<FROM> -> <TO>` line is `state_changed`, with
`from` and `to` closed to `master`, `backup` or `init` (lowercased) and the OS device
and VHID in `interface` and `vhid`. A `demoted by` line is `demoted` when the delta is
positive and `promoted` when it is negative — FreeBSD has no separate promotion line,
so the **sign of the delta** is the whole distinction. A demotion is global to the
node and names neither an interface nor a VHID, so `from`, `to`, `interface` and
`vhid` are all **empty** on those series.

The kernel's **cause** — `initialization complete`, `master timed out`, `hardware
interface up`, `pfsync bulk start`, `pfsync bulk fail`, `service disruption`, and
whatever a future FreeBSD adds — is deliberately **not a metric label**, and is not
bucketed into a `reason_class` either: it is open-ended free text across FreeBSD
versions. It ships on the record as `carp.reason`, alongside `carp.event`,
`carp.state.previous`, `carp.state.current`, `carp.interface`, `carp.vhid`,
`carp.demotion.delta` and `carp.demotion.total`. Those last two are the numbers that
explain *why* a node demoted, which the `opnsense_carp_demotion` current-state gauge
cannot retain.

Because this parser claims `kernel`, it sees every kernel line on the box. Anything
that is not one of the two forms above — link-state changes, watchdog resets, ZFS,
USB, arp — is **not** claimed: it ships as a generic record exactly as it did before,
and is never counted as an inferred CARP transition.

OPNsense's own CARP syshook also logs transitions under APP-NAME `opnsense`, carrying
the admin's VIP description. That source is deliberately not parsed: `opnsense` is the
catch-all app-name for every `log_msg()` call on the box, so claiming it would put an
unbounded variety of unrelated lines through a CARP matcher.

## UPnP / NAT-PMP mapping events (`miniupnpd`)

The `os-upnp` plugin's daemon logs under the RFC5424 APP-NAME `miniupnpd`. Five forms
are recognised, and all five are **failures or expiries** - see the warning below about
what is *not* here:

```text
<PRI>1 <timestamp> <host> miniupnpd <pid> - [meta sequenceId="<sequence>"] remove port mapping <external_port> UDP because it has expired
<PRI>1 <timestamp> <host> miniupnpd <pid> - [meta sequenceId="<sequence>"] could not find nat rule to delete iport=<internal_port> addr=<token>
<PRI>1 <timestamp> <host> miniupnpd <pid> - [meta sequenceId="<sequence>"] could not find redirect rule to delete eport=<external_port>
<PRI>1 <timestamp> <host> miniupnpd <pid> - [meta sequenceId="<sequence>"] Unauthorized to remove PCP mapping internal port <internal_port>, protocol UDP
<PRI>1 <timestamp> <host> miniupnpd <pid> - [meta sequenceId="<sequence>"] could not open lease file: <path>
```

They map onto `opnsense_log_events_upnp_total{event,result,protocol}` (plus the standard
`opnsense_instance` label) with fully closed values:

| Attribute | Closed values |
| --- | --- |
| `upnp.event` | `expired`, `cleanup_failed`, `unauthorized`, `lease_file_error` |
| `upnp.result` | `ok` (only for `expired`), `failure` |
| `upnp.protocol` | `tcp`, `udp`, or **empty** on the three forms that name no protocol |

`expired` is a mapping reaching the end of its lease and being torn down - the
lifecycle working. `cleanup_failed` means the daemon and pf disagree about which rules
exist. `unauthorized` is a PCP client trying to remove a mapping it does not own, which
the plugin's default `secure_mode` refuses.

!!! warning "There is no active-mapping count, and no successful add or delete"

    **No gauge of currently-active mappings is exported and none can be derived from
    this family.** The plugin's own status page lists mappings by running `pfctl`
    rather than exposing them through an API; an event stream cannot see mappings that
    already existed, and it cannot survive a daemon restart. `expired` is a decrement
    with no matching increment, so anything gauge-shaped built from it would drift
    negative without bound.

    **A successful add and a successful delete are also absent.** `miniupnpd` logs
    those at a verbosity `os-upnp` does not expose a setting for, so no captured
    grammar proves one. The daemon's request lines (`AddPortMapping:`, `redirecting
    port`, `DeletePortMapping:`, `removing redirect rule port`) and its
    `Returning UPnPError <code>: <text>` responses are deliberately **not** parsed: a
    request is not an outcome, and in a live capture a real add logged
    `AddPortMapping`, then `redirecting port`, then `Returning UPnPError 501: Action
    Failed`, having created no rule at all. `shutting down MiniUPnPd` and `Listening
    for NAT-PMP/PCP traffic on port <n>` are not parsed either - daemon lifecycle, not
    mapping lifecycle. All of them still ship as generic records with the body verbatim.

Ports ship on the record as `upnp.port.external` and `upnp.port.internal` alongside
`upnp.event`, `upnp.result` and `upnp.protocol`, and are deliberately **not** metric
labels - an ephemeral client port is unbounded and would mint a series per mapping. The
raw record is therefore the only place the *specific* mapping behind a failure can be
identified. The daemon's opaque `addr=` token and the lease-file path are not even
attributes: they stay in the message body.

Recognised on OPNsense `26.7.1_1` and `27.1.a_40` with `miniupnpd 2.3.9_2,1` /
`os-upnp 1.9`.

## PPPoE link and negotiation events (`ppp`)

`ppp` is mpd5, the dialler that brings a PPPoE WAN up. Every shape below was taken
from a real capture of a single link flap; nothing here is inferred from mpd's
documentation.

```text
<PRI>1 <timestamp> <host> ppp <pid> - [meta sequenceId="<sequence>"] [<link>] Link: UP event
<PRI>1 <timestamp> <host> ppp <pid> - [meta sequenceId="<sequence>"] [<bundle>] IPCP: state change Ack-Sent --> Opened
<PRI>1 <timestamp> <host> ppp <pid> - [meta sequenceId="<sequence>"] ppp-linkup: executing on <interface> for <af>
```

Thirteen `ppp.event` values are recognised: `link_up`, `link_down`, `iface_up`,
`iface_down`, `reconnecting`, `bundle_status`, `negotiation_state_change`,
`terminate_requested`, `session_established`, `session_closed`, `session_failed`,
`auth_success` and `address_assigned`. Alongside them a matching line carries
whichever of `ppp.bundle`, `ppp.link`, `ppp.interface`, `ppp.protocol`,
`ppp.state.previous`, `ppp.state.current`, `ppp.links_up`, `ppp.bandwidth_bps`,
`ppp.retry_attempt`, `ppp.retry_delay_seconds`, `ppp.address.local`,
`ppp.address.peer`, `ppp.address_family` and `ppp.error` the line stated.

Two details of the grammar are worth knowing, because both are places a
plausible-looking parser goes wrong:

LCP is always bracketed under the **link** (`opt7_link0`) while IPCP and IPV6CP are
bracketed under the **bundle** (`opt7`). That is mpd's own architecture — LCP
negotiates per physical link, the network-layer protocols per bundle, which may stack
several links — so the scope is decided by which protocol produced the line, not by
pattern-matching the bracketed name.

The `[<bundle>]   <x> -> <y>` shape carries **either** an address assignment **or** an
IPv6 interface-identifier pair (`9ab7:85ff:fe21:aff2 -> 9e89:1eff:fe2e:0000`). The two
are told apart by whether both sides parse as IP addresses; the identifier form has
four hex groups and no `::`, so it fails to parse and ships as a generic record with
no `ppp.address.*` attributes rather than as a fabricated address.

The CHAP authname, the `MESG:` circuit identifier and the link magic number are
subscriber-identifying and are **never** captured into an attribute. Only the
`LCP: authorization successful` outcome is parsed. A test walks every attribute value
looking for the authname and fails if it appears.

No derived counter yet. A link-flap rate is the obvious follow-up, but the three
layers (Link, LCP, IPCP) each report a state change for one physical event, so a naive
counter would treble every flap.

## Alias and table maintenance (`firewall`)

The program name is misleading and the mistake it invites is worth stating plainly:
`firewall` is OPNsense's **alias and table maintenance** logger, not packet filtering.
Packet filtering logs under `filterlog` and is parsed separately.

```text
<PRI>1 <timestamp> <host> firewall <pid> - [meta sequenceId="<sequence>"] resolving <n> hostnames (<m> addresses) for <alias> took <seconds> seconds
<PRI>1 <timestamp> <host> firewall <pid> - [meta sequenceId="<sequence>"] fetch alias url <url> (bytes: <n>)
<PRI>1 <timestamp> <host> firewall <pid> - [meta sequenceId="<sequence>"] processing alias url <url> took <seconds>s
```

Five `alias.event` values are recognised: `resolved`, `fetched`, `processed`,
`geoip_updated` and `archive_detected`. Matching lines carry whichever of
`alias.name`, `alias.hostnames`, `alias.addresses`, `alias.duration_seconds`,
`alias.url`, `alias.bytes`, `alias.lines`, `geoip.files` and `geoip.lines` applies.

The `fetch` grammar reports **either** a byte count **or** a line count depending on
the payload, and only the one present is emitted — a text list reports lines, a JSON
or archive body reports bytes.

Note that the two duration forms differ: `resolving ... took 0.08 seconds` has a space
and the full word, while `processing ... took 0.14s` has neither. They come from
different subsystems and are matched by separate grammars; a test pins them apart,
because conflating them is the natural bug here. Both are emitted as the bare number
of seconds exactly as it appeared on the wire, with no unit conversion.

This is where a slow or failing alias URL becomes visible. A URL is an
operator-configured value and is kept in full as structured metadata; it is never a
metric label.

## Certificate lifecycle (`acme.sh` and the ACME plugin)

Two programs feed one parser. The OPNsense ACME plugin logs its own lifecycle under
the catch-all program `opnsense`, and the `acme.sh` client logs its progress under
`acme.sh`. Records from the two are told apart by `cert.source`, which is `plugin` or
`acme.sh`.

```text
<PRI>1 <timestamp> <host> opnsense <pid> - [meta sequenceId="<sequence>"] AcmeClient: successfully issued/renewed certificate: <domain>
<PRI>1 <timestamp> <host> acme.sh <pid> - [meta sequenceId="<sequence>"] [<client timestamp>] Cert success.
```

**`opnsense` is a catch-all**: every OPNsense PHP log line on the box arrives under
it, not just the ACME plugin's. The parser therefore refuses anything outside a
captured `AcmeClient: ` shape, exactly as the kernel grammars do, so unrelated PHP
lines still degrade to generic records. Loosening that match would relabel every PHP
log line on the box as certificate activity.

Recognised `cert.event` values are `renewal_not_required`, `renewal_required`,
`issue_started`, `issue_succeeded`, `config_wiped`, `removal_failed`,
`account_registered`, `ca_imported`, `ca_selected`, `challenge_type_selected`,
`challenge_added`, `challenge_removed`, `validation_pending`, `validation_succeeded`,
`signing_started`, `cert_downloaded`, `cert_installed`, `domain_skipped` and
`shell_command`. Alongside them a line may carry `cert.domain`, `cert.ca`,
`cert.challenge_type`, `cert.challenge_domain`, `cert.result`, `cert.exit_code`,
`cert.attempt` and `cert.attempt_max`.

There is deliberately **no `issue_failed`**: no failure has been captured from a real
box, and inventing a grammar for one would pin a shape upstream may never produce. It
should be added from a real capture when one occurs.

The `acme.sh` lines are prefixed with the client's own bracketed local timestamp. It
is stripped and never emitted — the syslog envelope already carries the record's time,
and a second, differently-formatted, differently-zoned time would only be a trap.

These lines carry secrets, and several are handled by refusing to match them at all:
the ACME account thumbprint, the `Le_OrderFinalize=` and `Le_LinkCert=` order URLs,
and every filesystem path to a private key produce no attributes whatsoever. On the
TXT challenge lines the challenge **domain** is captured but the challenge **value**
is matched non-capturing and discarded. A test asserts that the thumbprint and a TXT
value never appear in any attribute across the whole captured corpus.

## DNS blocklist and service lifecycle (`unbound`)

Beyond the local-zone query log and SERVFAIL lines listed in [What you get](syslog-receiver.md#what-you-get), the DNSBL
subsystem and unbound's own start/stop are parsed.

```text
<PRI>1 <timestamp> <host> unbound <pid> - [meta sequenceId="<sequence>"] [<pid>:<thread>] info: dnsbl_module: blocklist loaded. length is <n>
<PRI>1 <timestamp> <host> unbound <pid> - [meta sequenceId="<sequence>"] blocklist parsing done in <seconds> seconds (<n> records)
```

Seven `dnsbl.event` values are recognised: `blocklist_updating`, `blocklist_loaded`,
`blocklist_parsed`, `pipe_opening`, `pipe_opened`, `pipe_closed` and
`backend_missing`. The start/stop pair emits `dns.event` (`service_started` or
`service_stopped`) with `dns.version`.

`dnsbl.entries` is emitted for **both** the `blocklist loaded. length is <n>` and the
`blocklist parsing done ... (<n> records)` lines. They report the same quantity by two
routes, and a consumer should not have to know which line it came from.
`dnsbl.parse_duration_seconds` comes from the parsing-done line.

Note that the parsing-done line carries **no** `[<pid>:<thread>]` prefix while the
`dnsbl_module:` lines do. That asymmetry is real and is pinned by a test. Where the
prefix exists, only the thread number is kept as `unbound.thread`; the pid changes on
every restart and carries no operational meaning.

The multi-line statistics dump — `server stats for thread <n>`, the recursion
histogram, the percentile line and the `lower(secs) upper(secs) recursions` header —
is deliberately **not** parsed. Its shape varies per thread, and half-parsing a
multi-line report yields records that look complete and are not.

**These metrics answer different questions and are easy to confuse.**
`opnsense_unbound_dns_dnsbl_blocklist_size` is the number of entries currently loaded
in unbound's DNSBL module. `opnsense_unbound_dns_blocklist_enabled` reports whether
any DNSBL **policy** is enabled in OPNsense's own Unbound configuration. A box whose
blocklist is populated by a third-party plugin — Q-Feeds, for instance — will report a
large size alongside `blocklist_enabled=0`, because the plugin loads the list into the
module without going through core's blocklist configuration. That combination is not a
bug in either metric; it means core Unbound has no blocklist selected and no policy,
and what is loaded got there another way.

## FreeRADIUS access outcomes and credential handling

OPNsense `27.1.a_40` with `os-freeradius 1.10.2` emits authentication outcomes
under the RFC5424 APP-NAME `radiusd`. The captured normal-service forms are
`Login OK` and `Login incorrect`. They become:

| Attribute | Closed values |
| --- | --- |
| `radius.event` | `access` |
| `radius.result` | `accepted`, `rejected` |
| `radius.client_scope` | `configured` |

The corresponding counter is
`opnsense_log_events_radius_total{event,result,client_scope}` (plus the standard
`opnsense_instance` label). Usernames and the configured RADIUS client name are
not attributes or labels.

FreeRADIUS is a stricter confidentiality boundary than the other syslog parsers.
For every `radiusd` frame, the exporter replaces the original hostname, PID,
structured data and message before parser dispatch, generic enrichment, debug
capture, shape-key calculation, metric derivation, sampling or queue admission.
Recognised access outcomes become fixed code-defined messages. Any other
`radiusd` message becomes a fixed sanitized generic record and is not counted.
A malformed RFC5424 or RFC3164 frame with a recognizable `radiusd` program token
also fails closed to that safe generic record. This prevents an enabled
FreeRADIUS password-log option from reaching the raw generic or debug-capture
paths.

Configure the plugin and target manually on OPNsense:

1. In the FreeRADIUS general settings, select `syslog` as the log destination
   and enable authentication-request logging.
2. Leave both accepted-password (`auth_goodpass`) and rejected-password
   (`auth_badpass`) logging disabled.
3. Add an OPNsense syslog Target for program `radiusd` pointing at the exporter's
   syslog listener.

The exporter does not create that Target or write firewall rules.

Normal Accounting Start, Interim-Update and Stop requests returned
Accounting-Response in the capture but emitted no syslog records. Accounting
therefore remains unsupported and is not inferred from request traffic.

## IPsec and OpenVPN tunnel lifecycle events

The `vpn` family counts tunnel lifecycle transitions for both VPN backends, from
`charon` (IPsec) and from the per-instance `openvpn_*` programs. Its vocabularies are
closed and resolved in code:

| Label | Closed values |
| --- | --- |
| `backend` | `ipsec`, `openvpn` |
| `event` | `established`, `terminated`, `authentication_failed`, `liveness_failed`, `certificate_failed` |
| `result` | `success` (established, terminated), `failure` (the three failure events) |

`connection` is the fourth label and the only one that is not code-defined. It is the
**configured name** of the IPsec connection or OpenVPN instance, resolved from the id
in the log line against the inventory the exporter already fetches for its IPsec and
OpenVPN collectors (the same enrichment that adds `ipsec.connection` /
`openvpn.instance` to every record). It is **empty when the id could not be resolved**,
and it is never the raw UUID.

**`connection` is populated for IPsec and is ALWAYS EMPTY for OpenVPN. That is by
design, not a fault.** Read this before reporting an empty label as a bug:

- **IPsec: populated.** Every captured `charon` line carries the connection id, so the
  label resolves whenever the tunnel is still in the fetched inventory. It is empty
  only for a tunnel deleted since the last inventory refresh, or before the first
  refresh completes.
- **OpenVPN: always empty.** None of the four captured OpenVPN lines contains the
  instance id — OpenVPN prints it only on its `MANAGEMENT: Client connected from
  /var/etc/openvpn/instance-<uuid>.sock` line, which is not one of the four shapes
  this family parses. There is therefore nothing on those lines to resolve, and the
  label will never populate.
  **Operator workaround:** attribute those events using the `program` attribute on the
  raw log record (`openvpn_server40`, `openvpn_client2`), which names the instance.
  Nothing is inferred from the program-name suffix: the exporter's OpenVPN instance
  inventory has no numeric key to match `40` against, so guessing would be a
  fabrication rather than a resolution.

### Recognised grammar

Only the grammar captured on an isolated testbed running OPNsense `27.1.a_40` with
strongSwan `6.0.7` and the OpenVPN **server** package `2.7.5` is counted. The shapes,
with every value replaced by a placeholder:

```text
charon:  <thread>[<tag>] <<connection-id>|<n>> generating IKE_AUTH response <n> [ N(AUTH_FAILED) ]
charon:  <thread>[<tag>] <<connection-id>|<n>> IKE_SA <id>[<n>] established between <local>[<local-id>]...<remote>[<remote-id>]
charon:  <thread>[<tag>] <<connection-id>|<n>> giving up after <n> retransmits
charon:  <thread>[<tag>] <<connection-id>|<n>> IKE_SA deleted

openvpn: <peer-context> [<common-name>] Peer Connection Initiated with [AF_INET]<address>:<port>
openvpn: <peer-context> SENT CONTROL [<common-name>]: 'AUTH_FAILED' (status=<n>)
openvpn: <peer-context> VERIFY ERROR: depth=<n>, error=<error text>
openvpn: <peer-context> SIGUSR1[soft,ping-restart] received, client-instance restarting
```

The strongSwan `<thread>` number and `<tag>` subsystem vary line to line and are not
anchored on. Mapping: `N(AUTH_FAILED)` in a **generated** `IKE_AUTH` response is
`authentication_failed`; `IKE_SA … established between …` is `established`; `giving up
after N retransmits` is `liveness_failed`; `IKE_SA deleted` is `terminated`. On the
OpenVPN side `Peer Connection Initiated with` is `established`, `'AUTH_FAILED'` is
`authentication_failed`, a `VERIFY ERROR:` in OpenVPN's `depth=<n>, error=<text>` form
is `certificate_failed`, and the `ping-restart` SIGUSR1 is `terminated`.

Three points of tolerance, so the recognised set is neither narrower nor wider than it
looks:

- `N(AUTH_FAILED)` is counted wherever it appears in the response's payload list, not
  only when it is the sole notify. Only **generated** responses count — the box
  rejecting a peer. The initiator-side `parsed IKE_AUTH response … N(AUTH_FAILED)`
  (the far end rejecting *our* credentials) is a different event, was not captured, and
  is deliberately not counted.
- `certificate_failed` matches OpenVPN's format string, so expired, revoked and
  depth-N rejections all count as the same event class. A line that merely mentions
  the words does not.
- `[AF_INET6]` is accepted alongside the captured `[AF_INET]`, derived from OpenVPN's
  own address-family tag rather than from a capture, so an IPv6 peer's establishment is
  not silently uncounted.

### What is deliberately not counted

**Anything else, including every stable-release form.** A read-only search of a
production OPNsense `26.7.1_1`'s retained logs found zero usable lifecycle or failure
records, so no stable-release grammar exists to parse and none is inferred from the
development formats. Unmatched and version-new lines still **ship in full as generic
records with the body verbatim**, and still appear in the debug capture as unmodelled
signal — they are simply not counted as a transition the exporter did not witness.

These lines were captured for real and are deliberately left generic:

| Line | Why it is not an event |
| --- | --- |
| `SIGUSR1[soft,tls-error] received, client-instance restarting` | A control-channel failure, often for a session that never established. Counting it as `terminated` would mint terminations with no matching `established`. |
| `SIGTERM[soft,delayed-exit] received, client-instance exiting` | The instance being shut down by an administrator, not the peer going away. |
| `TLS Error: TLS handshake failed` / `TLS Error: TLS object -> incoming plaintext read error` | Companions to the rejection `VERIFY ERROR:` already counts; counting them too would report three failures for one rejected client. |
| `Inactivity timeout (--ping-restart), restarting` | The first of the two lines OpenVPN logs for one ping-restart. The SIGUSR1 line is the second, and exactly one of the pair may be counted. |
| IPsec CHILD_SA establishment, rekeys, DPD probes, individual retransmits, `deleting IKE_SA` | Not part of the captured lifecycle vocabulary; rekey and daemon shutdown were explicitly excluded from it. |

### Identity handling

The captured lines carry usernames, certificate subjects and serials, IKE identities,
peer addresses and ports. The parsers extract **none** of them: the only attributes
they add are `vpn.backend`, `vpn.event` and `vpn.result`. Those values stay in the
record **body**, which ships verbatim exactly as it did before this family existed, so
an investigation still has the detail while the metric stays bounded and non-identifying.

A matched line keeps everything it had while it was generic: the `peer.*` address
resolution, the interface resolution, the tunnel-id resolution and the verbatim body
are all still there, with the VPN attributes added on top. Structured parsers normally
skip the address scan — a parser that reports its own source and destination would
otherwise report them twice — but these two extract no address at all, so the scan
still runs for them and no existing query on `peer.*` for `charon` or `openvpn_*` lines
changes behaviour.

## WireGuard, Tailscale and NetBird tunnel lifecycle attributes

`wireguard`, `tailscaled` and `/usr/local/bin/netbird` lines also carry `vpn.backend`,
`vpn.event` and `vpn.result`, so the dashboard's **Tunnel lifecycle** annotation layer
marks them the same way it marks IPsec and OpenVPN. They are **not counted into
`opnsense_log_events_vpn_total`**: that counter's `backend` label stays `ipsec` or
`openvpn`, and its `connection` label is resolved from an IPsec or OpenVPN id that
these lines do not contain. The records are unaffected, and because they are not
counted, sampling never drops them.

The granularity is different and it matters when you read a marker: these are
**service-level** events for a tunnel instance or for the whole node, never per peer.

| Program | Line | `vpn.event` |
| --- | --- | --- |
| `wireguard` | `wireguard instance <name> (<dev>) started` | `established` |
| `wireguard` | `wireguard instance <name> (<dev>) stopped` | `terminated` |
| `wireguard` | `wireguard instance <name> (<dev>) switching to UP` (CARP promotion) | `established` |
| `wireguard` | `wireguard instance <name> (<dev>) switching to DOWN` (CARP demotion) | `terminated` |
| `tailscaled` | `Switching ipn state <from> -> Running (WantRunning=…, nm=…)` | `established` |
| `tailscaled` | `Switching ipn state Running -> <to> (WantRunning=…, nm=…)` | `terminated` |
| `tailscaled` | `Destroying <dev> adapter` (the rc script's service-stop teardown) | `terminated` |
| `/usr/local/bin/netbird` | `Netbird engine started, the IP is: <addr>` | `established` |
| `/usr/local/bin/netbird` | `stopped NetBird client` | `terminated` |

`vpn.result` is always `success`: none of these app-names states an authentication,
certificate or liveness verdict.

Four things to know before expecting these to appear:

- **WireGuard's per-peer handshakes are not events, and they are not even here.** They
  come from the FreeBSD kernel driver, so they arrive under program `kernel`, and they
  are behind the per-instance **Debug Log** flag, which is off by default. They also
  repeat roughly every two minutes for a *healthy* peer, and there is no
  "handshake completed" line at all — so the tunnel-up edge is not expressible from
  them, and treating them as one would paint the dashboard with markers. The exporter's
  WireGuard **peer** handshake data comes from the API poll lane instead.
- **Tailscale's own log is not routed to syslog on a stock box.** The FreeBSD rc script
  runs `tailscaled` under `daemon(8)` and only forwards its output to syslog when
  `tailscaled_syslog_output_enable="YES"`, which defaults to NO and which the OPNsense
  plugin does not set. Until you set it (in `/etc/rc.conf.local`, which survives
  OPNsense's config regeneration), the only line you will see is the service-stop
  teardown. The two never double-count one event: a `service tailscaled stop` produces
  no ipn state line, and `tailscale down` produces no teardown line.
- **NetBird's app-name is a PATH, not a program name, and that is not a typo above.**
  The daemon passes an empty syslog tag, Go's `log/syslog` substitutes `argv[0]`, and
  the rc script starts it as `/usr/local/bin/netbird` — so that is what arrives on the
  wire, confirmed against an enrolled box. If you filter your own log pipeline by
  program name, `netbird` matches only the rc script's service-start notice; the
  daemon's several thousand lines a day are under the path.
- **NetBird's markers are the ENGINE, and its per-peer lines are deliberately not
  events.** `client/internal/lazyconn` closes and reopens an idle peer on a 15-minute
  inactivity threshold, and whether it does so at all is decided by a **server-side
  management feature flag** the firewall cannot see, so `peer connection closed` means
  different things on different tenants and the log cannot tell them apart. The engine
  pair above is immune to that: both lines come from one function, and the terminated
  line sits strictly downstream of the established one, so a teardown marker can never
  appear without a matching bring-up. Note also that `starting`/`stopped NetBird
  service` are the **daemon process**, not the overlay — an unenrolled box logs those
  all day and never establishes a tunnel — and `stopped Netbird Engine` is logged
  **twice** per teardown from two call sites upstream. Neither is an event here.
