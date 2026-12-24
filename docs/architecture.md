---
title: Architecture
description: How opnsense2otel polls OPNsense, receives pushed telemetry, serves scrapes and handles errors
tags:
  - Monitoring
kind: explanation
reader: operator
---

# Architecture

This page covers how the exporter collects and serves data: polling, the push receivers, scrapes,
error handling and profiling. The code layout is in the
[package layout notes on GitHub](https://github.com/rknightion/opnsense2otel/blob/main/reference/architecture.md).

## Collection model

A poll scheduler runs each collector on its own timer into an in-memory snapshot. Serving `/metrics`
replays that snapshot and makes no OPNsense API call. See [Data flow](#data-flow).

- **Poll tiers**: each collector's timer follows how often its data changes: fast 15s, medium 60s
  (default), slow 5m, cold 15m. Override one with `--collector.poll-interval-override=<collector>=<dur>`.
- **Export lane**: when OTLP is a delivery path, a collector polls at the longer of its tier interval
  and the export interval. This only slows polling down. An operator override still wins, and
  scrape-only deployments are unaffected.
- **API client**: requests use basic authentication with the API key and secret, configurable TLS
  verification, up to 3 retries on transient failures and gzip decompression.

## Push receivers

OPNsense and Zenarmor send syslog and events to the exporter, and `ng_netflow` sends NetFlow
datagrams to a UDP listener. The receivers never poll. Received records are parsed, enriched, queued
and exported as OTLP logs on a path separate from metrics. NetFlow also feeds the `netflow_*` metrics.
Some opt-in log sources are polled on `--logs.poll-interval`.

## Operator console

The web UI at `/` has Overview, Collectors, API, Cardinality, Logs, Flow, Devices, ifIndex and Config
tabs. Opening it does not scrape the firewall: tabs show data the exporter already holds. The
exception is the Devices tab, which reads ARP and DHCP when you open it.

## Data flow

Since #336 the API poll is decoupled from the Prometheus scrape. A background scheduler polls each subsystem on its own timer into an in-memory snapshot; a scrape reads that snapshot back. The two halves run independently.

```mermaid
sequenceDiagram
    participant A as OPNsense API
    participant Sched as Poll scheduler
    participant St as Snapshot store
    participant C as Collector
    participant H as HTTP Server
    participant P as Prometheus

    rect rgb(240, 244, 255)
        note over Sched,St: Poll loop (per-collector timers, background)
        Sched->>A: Health check (global interval)
        A-->>Sched: System status → health gauges
        Sched->>A: FetchGateways() [gateways timer, 15s]
        A-->>Sched: JSON → prometheus.Metric buffer
        Sched->>St: put("gateways", metrics, duration, ok)
        Sched->>A: FetchFirmware() [firmware timer, 15m]
        A-->>Sched: JSON → prometheus.Metric buffer
        Sched->>St: put("firmware", metrics, duration, ok)
    end

    rect rgb(240, 255, 244)
        note over C,P: Serve path (per scrape, no API call)
        P->>H: GET /metrics
        H->>C: Collect(ch)
        C->>C: emitHealth() from last poll
        C->>St: replay every enabled collector's buffered metrics
        St-->>C: stored prometheus.Metric
        C->>C: emit per-collector poll metadata + scrape counter
        C-->>H: metrics
        H-->>P: text/plain metrics
    end
```

### Poll lifecycle

`StartPolling` launches one goroutine per enabled collector plus a health goroutine, each on its own timer (its data-volatility tier, jittered at startup to spread the cold-start herd). A shared semaphore caps concurrent collector polls at 8, or the configured API request limit if lower, so a box with many collectors is never dialled by dozens of pollers at once. This network-bound limit does not depend on CPU capacity.

1. A collector's timer fires. If the last health poll found the box unreachable, an API-dependent collector's poll is skipped and the previous snapshot entry is retained (#127). Collectors that make no API call are polled regardless of reachability.
2. Otherwise the collector's `Update()` runs under the concurrency cap and the per-poll timeout (`--exporter.max-scrape-duration`, now a per-poll bound), emitting metrics into a buffer. API-dependent collectors invoke one or more `Fetch*()` methods.
3. The poll result and its success flag are recorded under the collector's name. A successful or partial poll replaces the stored buffer; a failed poll that emitted nothing retains the last buffer.
4. The health goroutine polls the system status API on the global interval and sets the persistent health gauges: `opnsense_up` (API reachability), `opnsense_system_status_code`, the `opnsense_firewall_status` / `opnsense_crash_reporter_status` gauges, and `opnsense_system_subsystem_status_code` (one series per subsystem the payload reports - disk space, root lock, plugin overrides, and anything beyond the two dedicated gauges). A transport-level failure flags the box unreachable, which pauses API-dependent collector polls until it recovers.

### Serve lifecycle

1. Prometheus sends `GET /metrics`. The request path makes **no** API call.
2. `Collect()` re-emits the health gauges from the last health poll. `opnsense_up` is 0 only when that poll's API call failed; a reachable but degraded box stays `opnsense_up=1`.
3. For every enabled collector it replays the metrics buffered in the snapshot, plus per-collector poll metadata: the configured interval, and once a collector has polled at least once, its latest success flag, and last/next poll timestamps. The success metric name retains its historical `scrape_collector` prefix for compatibility. Poll durations and errors are recorded as they happen, under the names every exporter shares.
4. It increments the scrape counter and emits the always-on exporter-meta metrics (scrapes, endpoint errors, API request counts, cache hits/misses).

A scrape taken during cold start replays only the collectors that have already polled; readiness gates on `SnapshotWarm` so an ordered startup waits for a complete first snapshot rather than serving a partial one. The OTLP bridge replays the same snapshot the same way.

### Error handling

- **Health poll failure:** Sets `opnsense_up=0` (the only condition that does so). A transport-level failure also pauses collector polls until the box is reachable again; the last-good snapshot keeps serving in the meantime.
- **Collector poll failure:** Logs the error, increments `opnsense_exporter_endpoint_errors_total` for the failing endpoint, and records `scrape_collector_success=0` for that collector. A partial result replaces the previous buffer; if the poll emitted nothing, the previous buffer is retained. Other collectors are unaffected.
- **Partial failure tolerance:** Several collectors (system info, mbuf memory stats, firewall interface hits, network diagnostics pfsync) are partially failure tolerant - if an optional supplementary API call fails, the collector still emits metrics from successful calls. A tolerated API failure leaves the poll success flag set and replaces the snapshot, but does not advance the last clean poll timestamp. The timestamp is absent until a clean poll succeeds. Plugin-absent `404` responses do not count as partial failures.
- **Recovered panic after an API failure:** The [collector error counter](metrics/metrics.md) counts a tolerated API failure and a subsequent panic separately, with their respective `error_type` labels. A 404 from a plugin-gated endpoint is excluded.

## Metric namespace

Most firewall metrics use the `opnsense` namespace prefix. Shared collector self-metrics use the `io_m7kni_exporter_` prefix in Prometheus; see [Metrics overview](metrics/overview.md#naming-convention). See the [generated collector reference](collectors/reference.md) for collector subsystem names.

## Profiling

The exporter supports opt-in continuous profiling that **pushes** profiles to [Grafana Cloud Pyroscope](https://grafana.com/products/cloud/profiles-for-continuous-profiling/) via the [pyroscope-go](https://github.com/grafana/pyroscope-go) SDK. It is disabled by default and activates only when `--pyroscope.server-address` is set; see [Configuration → Continuous profiling (Pyroscope)](configuration.md#continuous-profiling-pyroscope) for the flags and authentication.

All profile types are collected by default when profiling is enabled:

- CPU profiling
- Memory (heap) profiling: alloc/inuse, objects/space
- Goroutine profiling
- Mutex contention profiling
- Block profiling
- Goroutine-leak profiling

Set `--pyroscope.disable-mutex-block` to drop the two contention profiles (mutex and block) and their process-global sampling rates - the one set with non-trivial per-event overhead. CPU, memory, goroutine and goroutine-leak profiling are unaffected.

Goroutine-leak profiling is generally available in Go 1.27. The exporter still checks runtime availability before registering the profile, so an unsupported runtime silently omits that one type; everything else is unchanged. It periodically runs a short stop-the-world analysis (at each upload) to surface goroutines that are blocked forever - cheap for an exporter's modest goroutine count.

A healthy process with no leaked goroutines can show no `goroutine_leak` data in Grafana Cloud for
days. That is expected, not a delivery fault.

There are **no** unauthenticated `/debug/pprof/*` HTTP endpoints; the exporter dropped the previously always-on pprof/godeltaprof handlers in favour of authenticated push.
