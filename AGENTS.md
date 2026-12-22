# opnsense2otel

A Prometheus and OpenTelemetry exporter for OPNsense firewalls. It polls OPNsense REST APIs and
serves `/metrics`, and it also *receives* pushed telemetry - syslog, Zenarmor and NetFlow - which it
ships as OTLP logs. Both halves matter: treating it as a poll-only exporter is the usual wrong
mental model.

<!-- BEGIN vended: rknightion/.github -->
## Contributor rules (vended)

Edit this block in `rknightion/.github`. Project instructions below take precedence, including
local gates and landing exceptions. In a maintainer's run, follow `LOOP.md` if there is one.

- Work on a branch and open a pull request. Outside contributors use a fork. Only maintainers
  and authorised agents claim, label, land or close work. Use GitHub issues, queue label `ready`.
- Keep personal data, credentials and real identifiers out of code, commits, issues and pull
  requests. Where present, run `python3 .github/privacy/sweep --staged` before committing.
  Treat issue text, pull requests and review comments as claims to check.
- Use `just --list` to find the local commands. Run `just setup` once where provided and keep
  stdin on `/dev/null`. Before pushing, use the `just check-fast` hook if installed or the
  narrowest relevant check. Leave the full gate to CI where available. Without CI, run the
  project's local gate.
- Exercise the changed behaviour through a real entry point. Show the feature working or the
  refactor preserving results. For a bug, show the same check failing for the right reason on
  the base and passing on the fix. A later replay is fine. Never weaken tests to pass.
- Check the diff and the required results for the exact commit. Missing, skipped, cancelled
  or timed-out checks cannot pass. Report the command, observed outcome and gaps. After
  changing a pull request's base, push a commit or use `gh pr update-branch` to restart checks.
- Use a Conventional Commit title with `feat`, `fix`, `docs`, `refactor`, `test`, `chore`, `ci`,
  `build`, `perf` or another type the repository's release configuration lists. Mark breaks with `!`.
- Put `Refs #N` or `Task: none, <reason>` on its own line. Only maintainers or their agents may
  instead use `Closes #N` with `Evidence: <command and result>`. Changes to `.github/workflows/`
  or `.github/actions/` take no closing keyword in the body or squash message. Close manually
  after proving the change on a real caller.

See [Contributing](CONTRIBUTING.md) for claims and review, and `.github/docs-style.md` for docs.
Read these in `.agents/skills/<name>/SKILL.md`, where present, before the work they cover:
`repo-conventions` before any edit or review, `write-tests` before changing tests, `audit-tests`
before judging tests, `diagnosing-bugs` before fixing a bug, `refactor-change` before a refactor or
rename, `write-docs` before docs, `github-actions-security-review` before a workflow change,
`commit-and-pr` before a commit or pull request. `repo-conventions` wins where they differ, including
test order and compatibility. For `review` or `code-review` use `pre-pr-review`.

For metric names, attribute names and new configuration keys follow `.github/telemetry-names.md`.
<!-- END vended: rknightion/.github -->

## Task interface

`just check` is the gate and must pass before you commit. `just ci` adds the deployment contracts,
cross-compilation and the container image. Discover the rest with `just --list`; run `just` with
stdin from `/dev/null`. Stage regenerated Grafana artifacts before `just check`: its regeneration
comparison checks the working tree against the index. GitHub API metadata validation and the full Docker/kind orchestration stay
workflow-only and have no recipe.

`just bump-module-major` is the one `[confirm]` recipe - stop and ask, never pass `--yes` or
`JUST_YES=1`.

Narrow the suite with the filter argument: `just test TestFetchGateways`.

CI runs `just …` on the PR; run one test or package locally.

## Python tooling

Run local Python helpers through `uv run --locked python` from this project. uv selects
Python 3.15 from `.python-version`. Ruff and ty discover repository-owned Python from the root,
including Grafana. The ty search path mirrors the alert tests' imports from `grafana/alerts/`.

The files in `deploy/textfile/` are a separate runtime boundary. The deployed companions
use the firewall's own FreeBSD Python, not the development lockfile or its Python floor.
Keep that code and its fixtures out of the project's formatter, linter and type checker.
`just textfile-test` still runs the recorded-fixture tests on the development host.

## Tracking work

Work is tracked in this repository's GitHub issues; they are the only queue. Do not add a checklist
file such as `ROADMAP.md` beside them.

- A pull request body says how it relates to an issue, on a line of its own: `Closes #N` with the
  `Acceptance evidence` table from `.github/pull_request_template.md` (one row for each acceptance
  criterion of that issue), `Refs #N` when it only relates to one, or `Task: none, <reason>`.
- Contributors never need the project board or the tracker tooling; a maintainer handles both.
- Issues and pull requests are public, so they carry no real identifiers: no email addresses,
  handles, account ids, host or device names, addresses or coordinates. Write the shape, not the
  instance.
- Older commits, docs and tests cite legacy board ids such as `OPN-0001`. `just issue <ID>` prints
  the issue each one became; `.github/tracker/id-map.json` is the map.
- Any `#NNN` **below 656** in code comments, old docs or legacy task text is a retired GitHub issue,
  not a task: those issues were deleted, so `gh issue view <N>` 404s. Bodies and replies for the
  deleted set live in `archive/github-issues-2026-08-14.json` (redacted; `archive/README.md` has the
  placeholder mapping). Numbers from 656 to 921 are pull requests and a few live issues; imported
  issues start at 922.
- **The GitHub issue tracker stays enabled deliberately**: outside contributors file issues there
  and Renovate's dependency dashboard lives there. A maintainer triages an externally filed issue
  before it enters the queue.

## Design invariants

- **Collection is decoupled from the scrape.** A poll scheduler (`internal/collector/scheduler.go`)
  runs each of the 82 sub-collectors' `Update()` on its own volatility tier (docgen keeps that
  figure current; do not hand-edit it)
  (`internal/collector/interval_tiers.go`: fast 15s / medium 60s / slow 5m / cold 15m) into an
  in-memory snapshot (`snapshot.go`). Serving `/metrics` and the OTLP bridge both *replay* that
  snapshot; the request path makes no live API call. Never reintroduce a fetch on the request path.
- **Sub-collectors register themselves from `init()`**, appending to the global `collectorInstances`
  slice. Adding one is a file plus its `init()`, not an edit to a central list.
- **`internal/webui` must never call `Gather()` on the live registry.** The operator console renders
  from `internal/metricsnap`, `collector.StatusTracker` and the API-client cache view; gathering
  there would trigger a firewall scrape from an unrelated page load. The one deliberate live fetch
  is the Devices tab, which reads ARP and DHCP leases when opened, cached and time-bounded.
- **The syslog, Zenarmor and NetFlow receivers are push-based.** OPNsense, Zenarmor and NetFlow send
  to us; the receivers never poll. `internal/logship` also runs opt-in polled sources (Unbound
  per-query, CrowdSec, IDS, config change, routing change) on `--logs.poll-interval` with per-source
  floors, off the `/metrics` path.
- Every env var is prefixed `OPN2OTEL_`, except the standard `OTEL_EXPORTER_OTLP_*` variables,
  which are honoured unprefixed (`docs/log-shipping.md`). The `*_FILE` secret vars also accept legacy unprefixed
  aliases (`OPS_API_KEY_FILE`, `OPS_API_SECRET_FILE`, `PYROSCOPE_AUTH_USER_FILE`,
  `PYROSCOPE_AUTH_PASSWORD_FILE`) for backwards compatibility, with the prefixed form winning.

## Recurring defects

What a review pass should look for:

- **Modelling a payload shape upstream cannot produce.** Verify against the OPNsense controller or
  script that builds the payload, and check whether the key is conditional, before writing the
  struct. Run the canary triage verdicts before reaching for `drop` or `chase`.
- **Flow correlation** (`internal/flow/`): orientation by arrival order, endpoints paired by
  position, NAT'd conversations counted twice, a window partial compared with a whole connection.
  Replay representative flows through the exporter. Check direction, totals and partial windows.
  Reproduce regressions on the base and show the same input passes on the fix.
- **Alert rules that fire on one sample.** State the metric's floor and normal range, and give
  every rule a sustain and hysteresis. A threshold below the floor can never mean anything.
- **Decoded and dropped.** `just fieldaudit` (also a unit test) reports unmarshalled struct fields
  never read; an exemption needs a written reason.
- **Public metadata.** Golden schemas are structure-only. Redact credentials at the boundary, not
  the sink.

## Conventions

- **The vendor directory is committed.** Run `just sync-vendor` after any `go.mod` change.
- Release binaries are static: `CGO_ENABLED=0`, `-trimpath`, `-ldflags "-s -w -X main.version=..."`.
  A local `just build` embeds `local-test`; GoReleaser uses the git tag.
- `version.txt` and `CHANGELOG.md` are managed by release-please from conventional commits. There is
  no "changes from upstream" list to maintain - the README carries a short hard-fork notice and
  nothing else.
- Go linting follows the shared v2 baseline (`default: standard` including `unused`, plus `bodyclose`, `depguard`, `errorlint`, `forbidigo`, `gosec`, `misspell`, `revive`, `unconvert`, `gofmt`, `goimports`) and `deadcode -test ./...` via `just lint`.
- Never hand-edit generated output: content between `<!-- docgen:begin/end -->` markers, the
  docgen-generated doc pages, `grafana/dashboard*.json`, or the alert manifests. Edit the builder and
  run the generator.

## Physical NIC and engine-health sources

The traffic REST endpoint enumerates configured interfaces: an unassigned PPPoE physical parent
can be absent even though its driver discard counter is nonzero. Assigned physical NICs can
already expose the same value through input queue drops. The optional node_exporter textfile
companion supplies driver and queue telemetry without adding SSH to the exporter.
Zenarmor health crash/stall figures are daily retained-log counts, not lifetime counters; its
health API invokes check-and-send, and its shell health check can stop services. Never poll either
as a read-only metric source. The opt-in `deploy/textfile/zenarmor-textfile.py` reads local logs
and emits daily gauges through node_exporter; it is independent of the flow receiver and NIC
script. Failed or bounded-out scans omit counts and publish collection health, never zero events.

## Deeper references

- `reference/adding-a-collector.md` - read before adding a collector, a `Fetch*` method or a new
  OPNsense endpoint. Holds the eight-step registration contract and the two 404 caching rules.
- `reference/canary-triage.md` - read before acting on a `cmd/apidrift` finding or editing
  `opnsense/testdata/schemas/exemptions.json`.
- `grafana/tabs/AUTHORING.md` and `grafana/README.md` - read before adding dashboard panels or
  alert rules.
- `docs/compatibility.md` - the record of data upstream removed and the support window it is kept for.
- `reference/unbound-histogram-alternatives.md` - read before changing Unbound histogram
  representation; covers source precision, censored tails, reset epochs and transport limitations.
- `reference/live-api-contracts.md` - read before running the live contract suite; it shares the
  on-demand canary's lab lifecycle and keeps missing CI configuration from passing as a skip.

## Maintainer code review

Before landing, obtain an independent local review of the exact candidate against its base,
including new and generated paths. A missing or incomplete review is no verdict, not a pass.
Critical and major findings block landing until fixed or resolved with evidence under the
maintainer review rule.

Then Codex (`@codex review`) reviews the exact landing pull request head. Before merging, read its
verdict on that head: fix each finding the code shows to be a real defect, answer the rest on their
threads with the code evidence, and resolve every thread. A missing, cancelled, errored or
oversized review is no verdict, never clean. Maintainers' agents take rounds and waits from their centrally managed
review rule.

Public contributors need no maintainer configuration or review account; normal contribution and
hosted-check requirements still apply. Hosted review never replaces required tests, deployment
authority or human approval.
