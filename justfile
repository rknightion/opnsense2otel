set shell := ["bash", "-euo", "pipefail", "-c"]

import 'semconv.just'

binary_name := "opnsense2otel-local"
python_excludes := "deploy/textfile,upstream,vendor,.venv,.venv-dev,.github/privacy"
tools_dir := justfile_directory() / ".tools"
version := env('VERSION', `git describe --tags --always --dirty 2>/dev/null || echo dev`)

# ── pinned release-tooling versions ─────────────────────────────────────────
# GO_LICENSES_VERSION is the one source of truth for the go-licenses version and
# module path shared by `just notices`, the Dockerfile image build, and Renovate.
# The Dockerfile has no default for these build args: CI and publish resolve the
# values via the private print recipes below, so the two paths cannot diverge.
# renovate: datasource=go depName=github.com/google/go-licenses/v2
go_licenses_version := "v2.0.1"
go_licenses_module := "github.com/google/go-licenses/v2"
# renovate: datasource=go depName=github.com/anchore/syft
syft_version := "v1.58.0"
# renovate: datasource=github-releases depName=yannh/kubeconform
kubeconform_version := "v0.8.0"
# renovate: datasource=go depName=golang.org/x/vuln
govulncheck_version := "v1.11.0"
# renovate: datasource=go depName=github.com/goreleaser/goreleaser/v2
goreleaser_version := "v2.20.7"
# renovate: datasource=github-releases depName=golangci/golangci-lint
golangci_lint_version := "v2.16.0"
export GOLANGCI_LINT_PIN := golangci_lint_version
# renovate: datasource=go depName=golang.org/x/tools
deadcode_version := "v0.54.0"

# show the task surface
default:
    @just --list

# install locked development tooling and warm the Go module cache (idempotent)
setup: _tool-go-licenses _tool-syft _tool-kubeconform _tool-govulncheck _tool-goreleaser _tool-golangci-lint _tool-deadcode
    go mod download
    uv sync --locked
    @echo "setup: .tools populated, modules downloaded, Python tooling synced"

# ── check ───────────────────────────────────────────────────────────────────

# format Go sources, Python helpers and the justfile in place
[group('check')]
fmt: _tool-golangci-lint
    {{ quote(tools_dir / "golangci-lint") }} fmt
    just --fmt
    uv run --locked ruff format . --force-exclude --extend-exclude '*.md,{{ python_excludes }}'

# verify formatting without writing
[group('check')]
[no-exit-message]
fmt-check: _tool-golangci-lint
    just --fmt --check
    {{ quote(tools_dir / "golangci-lint") }} fmt --diff
    uv run --locked ruff format --check . --force-exclude --extend-exclude '*.md,{{ python_excludes }}'

# report unreachable functions across the module including tests
[group('check')]
[no-exit-message]
deadcode: _tool-deadcode
    @out=$({{ quote(tools_dir / "deadcode") }} -test ./...); if [ -n "$out" ]; then echo "deadcode found unreachable functions:"; echo "$out"; exit 1; fi

# run the pinned Go linter and deadcode check over every package (read-only)
[group('check')]
[no-exit-message]
lint: _tool-golangci-lint deadcode
    {{ quote(tools_dir / "golangci-lint") }} version
    {{ quote(tools_dir / "golangci-lint") }} run ./...

# lint repository-owned Python
[group('check')]
python-lint:
    uv run --locked ruff check . --force-exclude --extend-exclude '{{ python_excludes }}'

# type-check repository-owned Python
[group('check')]
typecheck:
    uv run --locked ty check . --force-exclude --extra-search-path grafana/alerts \
        --exclude .venv/ --exclude .venv-dev/ --exclude .github/privacy/

# run the full Go suite under the race detector; pass a filter to narrow it
[group('check')]
[no-exit-message]
test filter="":
    CGO_ENABLED=1 go test -race -timeout 15m {{ if filter != "" { "-run " + filter } else { "" } }} ./...

# verify registered API contracts against an explicitly configured live lab
[group('dev')]
live-contract:
    go test -tags live -run 'TestLive' -count=1 -timeout 20m ./cmd/apidrift

# run one bounded fuzz target
[group('check')]
[no-exit-message]
fuzz-one package target fuzztime="10s" timeout="3m":
    @target={{ quote(target) }}; [[ "$target" == Fuzz* && "$target" != *$'\n'* ]] || { echo 'invalid fuzz target' >&2; exit 1; }; GOFLAGS=' ' go test {{ quote(package) }} -list="^${target}$" | grep -Fx -- "$target" >/dev/null || { if [[ "$target" =~ ^Fuzz[[:alnum:]_]*$ ]]; then printf 'fuzz target not found: %q\n' "$target" >&2; else echo 'fuzz target not found' >&2; fi; exit 1; }; GOFLAGS=' ' go test {{ quote(package) }} -run='^$' -fuzz="^${target}$" -fuzztime={{ quote(fuzztime) }} -parallel=1 -timeout={{ quote(timeout) }}

# run every fuzz target for 10s as a deterministic smoke gate
[group('check')]
fuzz-smoke: (fuzz-one "./internal/flow/netflow" "FuzzDecodePacketAndTemplate") (fuzz-one "./internal/logship/syslog" "FuzzParseEnvelope") (fuzz-one "./internal/logship/syslog" "FuzzTCPFrames") (fuzz-one "./internal/logship/syslog" "FuzzSkipStructuredData") (fuzz-one "./internal/logship/zenarmor" "FuzzParseDocument")

# reject globally routable IP literals that are not in scripts/public-ip-allowlist.json (#565)
[group('check')]
[no-exit-message]
check-public-ips:
    uv run --locked python scripts/check_public_ips.py --selftest
    uv run --locked python scripts/check_public_ips.py

# enforce Prometheus metric naming contracts and the release migration ledger
[group('check')]
[no-exit-message]
metric-lint:
    go run ./cmd/metriclint

# unit-test the Grafana GitSync verifier's repository and live-apply seams
[group('check')]
[no-exit-message]
gitsync-test:
    uv run --locked python -m unittest scripts/verify_gitsync_test.py -q

# unit-test the API extractor using the pinned upstream parser checkout
[group('check')]
api-contract-test:
    uv run --locked --group api-contract python -m pytest tools/opnsense_api_contract/ -q

# run the executable deployment contracts (Compose, systemd, k8s manifests, Helm chart)
[group('infra')]
[no-exit-message]
deployment-test: _tool-kubeconform
    bash -n scripts/deployment/test_examples.sh scripts/systemd/*.sh
    scripts/deployment/test_examples.sh
    scripts/systemd/test_documentation.sh
    scripts/systemd/test_secret_permissions.sh
    scripts/systemd/test_unit.sh
    {{ tools_dir }}/kubeconform -strict -summary deploy/k8s/deployment.yaml
    PATH="{{ tools_dir }}:$PATH" charts/opnsense2otel/tests/test-chart.sh

# unit-test the rule deciding which commits cut an RC or publish the :main image
[group('check')]
[no-exit-message]
release-gate-test:
    bash -n scripts/shipped-change.sh scripts/edge-diff-base.sh scripts/test_shipped_change.sh
    scripts/test_shipped_change.sh

# unit-test the testbed tooling's host-independent seams (#504, #625)
[group('check')]
[no-exit-message]
[working-directory('scripts/testbed')]
testbed-test:
    bash -n opnsense-testbed-power.sh
    uv run --locked python -m unittest discover -p '*_test.py' -q

# run the grafana/ builders' own unit tests plus the promqlcheck tool's
[group('check')]
[no-exit-message]
grafana-test:
    cd grafana && uv run --locked python -m unittest discover -s tests -t . -q
    go test -C tools/promqlcheck ./...

# scan Go dependencies against the vulnerability database
[group('check')]
[no-exit-message]
vuln: _tool-govulncheck
    {{ tools_dir }}/govulncheck ./...

# THE PRE-COMMIT GATE — every leg that needs only the language toolchains.
# CI-only GitHub API metadata validation and the full docker/kind orchestration
# stay in workflows; the heavy local counterparts are collected by `just ci`.
# run the bare-toolchain pre-commit gate
[group('check')]
check: textfile-test release-gate-test fmt-check lint python-lint typecheck test metric-lint fuzz-smoke check-public-ips testbed-test gitsync-test grafana-test gen-check vuln

# deployment-test needs a Docker daemon for the containerised systemd contracts.
# snapshot needs cross-compilation for the release archive matrix.
# image needs a Docker daemon to build the container image.
# Run the sanctioned CI superset after `check` when those prerequisites are available.
[group('check')]
ci: check deployment-test snapshot image

# GitHub issues and the rknightion Project; maintainers only (needs the tracker tools and credentials)
[group('tracker')]
[positional-arguments]
tracker *args:
    #!/usr/bin/env bash
    set -euo pipefail
    export TRACKER_REPO=rknightion/opnsense2otel TRACKER_PROJECT_OWNER=rknightion TRACKER_PROJECT=7
    export TRACKER_ISSUE_IDENTITY=app TRACKER_PROJECT_IDENTITY=user
    exec tracker-with-token "$@"

# print the issue a legacy board id (OPN-0001) became
[group('tracker')]
issue id:
    TRACKER_REPO=rknightion/opnsense2otel tracker legacy {{ quote(id) }}

# ── gen ─────────────────────────────────────────────────────────────────────

# regenerate every committed generated artifact. The first docs pass refreshes the
# metric catalogue before dashboard coverage; the second refreshes docs' dashboard
# and rule statistics after those generators have produced their artifacts.
[group('gen')]
gen:
    just docs
    just dashboard
    just rules
    just docs
    just schemas

# fail if any committed generated artifact is stale — the drift gate
[group('gen')]
gen-check: docs-check grafana-check

# regenerate the metrics/collector/config docs, .env.example and the doc-token lint
[group('gen')]
docs:
    go run ./scripts/docgen

# fail if the generated docs are stale or a doc flag/env token is invalid
[group('gen')]
[no-exit-message]
docs-check:
    go run ./scripts/docgen -check

# rebuild grafana/dashboard*.json + sentinel-contract.json + the AUTHORING.md region
[group('gen')]
[working-directory('grafana')]
dashboard:
    uv run --locked python build_dashboard.py

# rebuild the Grafana-managed alert/recording manifests and grafana/runbooks.md
[group('gen')]
[working-directory('grafana/alerts')]
rules:
    uv run --locked python build_rules.py

# regenerate the structure-only golden schemas in opnsense/testdata/schemas/
[group('gen')]
schemas:
    go run ./cmd/apischema

# coverage gate + regeneration staleness + manifest validity for grafana/ (#84)
[group('gen')]
[no-exit-message]
grafana-check:
    cd grafana && uv run --locked python build_dashboard.py --check
    cd grafana && uv run --locked python build_dashboard.py
    cd grafana/alerts && uv run --locked python build_rules.py
    cd tools/promqlcheck && go run . ../../grafana/dashboard.json ../../grafana/dashboard-health.json ../../grafana/alerts/grafana-managed/*.json
    git diff --exit-code -- grafana/dashboard.json grafana/dashboard-health.json grafana/dashboard-stats.json grafana/sentinel-contract.json grafana/runbooks.md grafana/tabs/AUTHORING.md grafana/alerts/grafana-managed/
    uv run --locked python grafana/alerts/validate_manifests.py

# re-tidy and re-vendor after a go.mod change (the vendor dir is committed)
[group('gen')]
sync-vendor:
    go mod tidy
    go mod vendor

# redownload the IEEE OUI registry and rebuild internal/webui/oui_data.txt (network)
[group('gen')]
gen-oui:
    scripts/gen_oui.sh

# ── build ───────────────────────────────────────────────────────────────────

# build the local static test binary
[group('build')]
build:
    go build -tags osusergo,netgo -ldflags '-w -extldflags "-static" -X main.version=local-test' -v -o {{ binary_name }}

# build the dispatched exporter and the delivered-body verifier for the live proof
[group('build')]
build-live-proof exporter verifier:
    CGO_ENABLED=0 go build -o '{{ exporter }}' .
    CGO_ENABLED=0 go build -o '{{ verifier }}' ./cmd/configredactionverify

# build the container image locally (same required build-args the release build uses)
[group('build')]
image tag="opnsense2otel:dev":
    docker build --build-arg VERSION='{{ version }}' --build-arg GO_LICENSES_VERSION='{{ go_licenses_version }}' --build-arg GO_LICENSES_MODULE='{{ go_licenses_module }}' -t '{{ tag }}' .

# cross-compile the release matrix without publishing it (Syft emits archive SBOMs)
[group('build')]
snapshot: _tool-goreleaser _tool-syft
    PATH="{{ tools_dir }}:$PATH" {{ tools_dir }}/goreleaser release --snapshot --clean --skip=sign

# build the linux/amd64 binary only (no archives or SBOMs); CI uses it on pull requests
[group('build')]
snapshot-one: _tool-goreleaser
    GOOS=linux GOARCH=amd64 {{ tools_dir }}/goreleaser build --snapshot --clean --single-target

# remove build output, the coverage profile and the .tools/ toolchain (all reproducible)
[group('build')]
clean:
    go clean
    rm -f {{ binary_name }} coverage.out
    rm -rf bin dist/sbom {{ tools_dir }}

# ── dev ─────────────────────────────────────────────────────────────────────

# Credentials go via the exporter's env vars, NOT the --api-key/--api-secret flags:
# argv is world-readable (ps, /proc/<pid>/cmdline), so flag-passed creds leak to every
# local user for the process lifetime. The env is only owner-readable (#160).
# Reads OPS_ADDRESS (required), OPS_API_KEY, OPS_API_SECRET, OPS_EXPORTER_PORT,
# OPS_INSTANCE, OPS_ADDITIONAL_ARGS.

# run the exporter locally against a real OPNsense box (long-running; ctrl-c to stop)
[group('dev')]
run: build
    OPN2OTEL_OPS_API_KEY="${OPS_API_KEY:-}" OPN2OTEL_OPS_API_SECRET="${OPS_API_SECRET:-}" ./{{ binary_name }} --log.level=debug --log.format=logfmt --web.telemetry-path=/metrics --web.listen-address=":{{ env('OPS_EXPORTER_PORT', '8080') }}" --exporter.instance-label="{{ env('OPS_INSTANCE', 'opnsense-local1') }}" --opnsense.protocol=https --opnsense.address="{{ env('OPS_ADDRESS') }}" --web.disable-exporter-metrics ${OPS_ADDITIONAL_ARGS:-}

# capture live-box responses into the gitignored opnsense/testdata/captures/ (#157, #160)
[group('dev')]
capture args="":
    OPN2OTEL_OPS_API_KEY="${OPS_API_KEY:-}" OPN2OTEL_OPS_API_SECRET="${OPS_API_SECRET:-}" go run ./cmd/apicapture --base-url "{{ env('OPS_BASE_URL', 'https://' + env('OPS_ADDRESS', '')) }}" ${OPS_INSECURE:+--insecure} {{ args }}

# ship read-only testbed configuration telemetry and verify delivered bodies in m7kni
[group('dev')]
live-delivery-proof exporter verifier:
    uv run --locked python scripts/testbed/live_delivery_proof.py --exporter '{{ exporter }}' --redaction-verifier '{{ verifier }}'

# report opnsense struct fields decoded from the API and then never read (#544)
[group('dev')]
fieldaudit args="":
    go run ./cmd/fieldaudit {{ args }}

# install the docs-staleness pre-commit hook into the git hooks directory
[group('dev')]
install-hooks:
    mkdir -p "$(git rev-parse --git-path hooks)"
    cp scripts/hooks/pre-commit "$(git rev-parse --git-path hooks)/pre-commit"
    chmod +x "$(git rev-parse --git-path hooks)/pre-commit"
    @echo "pre-commit hook installed"

# ── release ─────────────────────────────────────────────────────────────────

# regenerate THIRD_PARTY_NOTICES.md from the shipped binary's import graph
[group('release')]
notices: _tool-go-licenses
    GO_LICENSES={{ tools_dir }}/go-licenses bash scripts/notices.sh

# build a static binary and emit SPDX + CycloneDX SBOMs for it
[group('release')]
sbom target="bin/opnsense2otel" out_dir="dist/sbom" name="opnsense2otel": _tool-syft
    CGO_ENABLED=0 go build -mod=vendor -tags osusergo,netgo -trimpath -ldflags "-s -w -X main.version={{ version }}" -o '{{ target }}' .
    mkdir -p '{{ out_dir }}'
    {{ tools_dir }}/syft '{{ target }}' -q -o "spdx-json={{ out_dir }}/{{ name }}.spdx.json" -o "cyclonedx-json={{ out_dir }}/{{ name }}.cdx.json"
    @echo "sbom: wrote {{ out_dir }}/{{ name }}.spdx.json + {{ out_dir }}/{{ name }}.cdx.json"

# rewrite the Go module path to a new major (release-please does not do this)
[confirm('rewrite the Go module path to a new major version? this edits every tracked file that references it.')]
[group('release')]
bump-module-major major="":
    scripts/bump-module-major.sh {{ major }}

# ── private helpers ─────────────────────────────────────────────────────────

[private]
_tool-golangci-lint:
    #!/usr/bin/env bash
    set -euo pipefail
    dir={{ quote(tools_dir) }}
    version="$GOLANGCI_LINT_PIN"
    module=github.com/golangci/golangci-lint/v2
    package="$module/cmd/golangci-lint"
    [[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || {
        printf 'Invalid golangci-lint release pin: %s\n' "$version" >&2
        exit 1
    }
    awk -v expected="\"$version\"" '
        /^[[:space:]]*golangci_lint_version[[:space:]]*:=/ {
            count++
            line = $0
            sub(/^[[:space:]]*golangci_lint_version[[:space:]]*:=[[:space:]]*/, "", line)
            sub(/[[:space:]]*$/, "", line)
            if (line == expected) match_pin++
        }
        END { exit !(count == 1 && match_pin == 1) }
    ' {{ quote(justfile_directory() / "justfile") }} || {
        echo 'Malformed golangci_lint_version declaration' >&2
        exit 1
    }
    go_version="$(go env GOVERSION)"
    valid() {
        [[ -x "$dir/golangci-lint" ]] || return 1
        go version -m "$dir/golangci-lint" 2>/dev/null | awk -v package="$package" -v module="$module" -v version="$version" -v go_version="$go_version" '
            NR == 1 { header = $0; sub(/^.*: /, "", header); split(header, built, " "); g = (built[1] == go_version) }
            $1 == "path" && $2 == package { p = 1 }
            $1 == "mod" && $2 == module && $3 == version { m = 1 }
            END { exit !(g && p && m) }
        '
    }
    if ! valid; then
        mkdir -p "$dir"
        rm -f "$dir/golangci-lint"
        GOBIN="$dir" GOTOOLCHAIN="$go_version" go install "$package@$version"
        valid || {
            printf 'Installed golangci-lint does not match %s@%s\n' "$module" "$version" >&2
            exit 1
        }
    fi

[private]
_tool-go-licenses:
    @mkdir -p '{{ tools_dir }}'
    @{ test -x '{{ tools_dir }}/go-licenses' && test "$(cat '{{ tools_dir }}/go-licenses.pin' 2>/dev/null)" = '{{ go_licenses_module }}@{{ go_licenses_version }}' && '{{ tools_dir }}/go-licenses' --help >/dev/null 2>&1; } || { GOBIN='{{ tools_dir }}' go install {{ go_licenses_module }}@{{ go_licenses_version }} && printf '%s\n' '{{ go_licenses_module }}@{{ go_licenses_version }}' > '{{ tools_dir }}/go-licenses.pin'; }

[private]
_tool-syft:
    @mkdir -p '{{ tools_dir }}'
    @{ test -x '{{ tools_dir }}/syft' && test "$(cat '{{ tools_dir }}/syft.pin' 2>/dev/null)" = 'github.com/anchore/syft/cmd/syft@{{ syft_version }}' && '{{ tools_dir }}/syft' version >/dev/null 2>&1; } || { GOBIN='{{ tools_dir }}' go install github.com/anchore/syft/cmd/syft@{{ syft_version }} && printf '%s\n' 'github.com/anchore/syft/cmd/syft@{{ syft_version }}' > '{{ tools_dir }}/syft.pin'; }

[private]
_tool-kubeconform:
    @mkdir -p '{{ tools_dir }}'
    @{ test -x '{{ tools_dir }}/kubeconform' && test "$(cat '{{ tools_dir }}/kubeconform.pin' 2>/dev/null)" = 'github.com/yannh/kubeconform/cmd/kubeconform@{{ kubeconform_version }}' && '{{ tools_dir }}/kubeconform' -v >/dev/null 2>&1; } || { GOBIN='{{ tools_dir }}' go install github.com/yannh/kubeconform/cmd/kubeconform@{{ kubeconform_version }} && printf '%s\n' 'github.com/yannh/kubeconform/cmd/kubeconform@{{ kubeconform_version }}' > '{{ tools_dir }}/kubeconform.pin'; }

[private]
_tool-govulncheck:
    @mkdir -p '{{ tools_dir }}'
    @{ test -x '{{ tools_dir }}/govulncheck' && test "$(cat '{{ tools_dir }}/govulncheck.pin' 2>/dev/null)" = 'golang.org/x/vuln/cmd/govulncheck@{{ govulncheck_version }}' && '{{ tools_dir }}/govulncheck' -version >/dev/null 2>&1; } || { GOBIN='{{ tools_dir }}' go install golang.org/x/vuln/cmd/govulncheck@{{ govulncheck_version }} && printf '%s\n' 'golang.org/x/vuln/cmd/govulncheck@{{ govulncheck_version }}' > '{{ tools_dir }}/govulncheck.pin'; }

[private]
_tool-goreleaser:
    @mkdir -p '{{ tools_dir }}'
    @{ test -x '{{ tools_dir }}/goreleaser' && test "$(cat '{{ tools_dir }}/goreleaser.pin' 2>/dev/null)" = 'github.com/goreleaser/goreleaser/v2@{{ goreleaser_version }}' && '{{ tools_dir }}/goreleaser' --version >/dev/null 2>&1; } || { GOBIN='{{ tools_dir }}' go install github.com/goreleaser/goreleaser/v2@{{ goreleaser_version }} && printf '%s\n' 'github.com/goreleaser/goreleaser/v2@{{ goreleaser_version }}' > '{{ tools_dir }}/goreleaser.pin'; }

[private]
_tool-deadcode:
    @mkdir -p '{{ tools_dir }}'
    @{ test -x '{{ tools_dir }}/deadcode' && test "$(cat '{{ tools_dir }}/deadcode.pin' 2>/dev/null)" = 'golang.org/x/tools/cmd/deadcode@{{ deadcode_version }}' && '{{ tools_dir }}/deadcode' -help >/dev/null 2>&1; } || { GOBIN='{{ tools_dir }}' go install golang.org/x/tools/cmd/deadcode@{{ deadcode_version }} && printf '%s\n' 'golang.org/x/tools/cmd/deadcode@{{ deadcode_version }}' > '{{ tools_dir }}/deadcode.pin'; }

# Emit release tool pins so CI and releases resolve the same versions.
[private]
print-syft-version:
    @printf '%s\n' {{ quote(syft_version) }}

[private]
print-goreleaser-version:
    @printf '%s\n' {{ quote(goreleaser_version) }}

# Emit the pinned go-licenses version/module so CI and publish resolve the same pin.
[private]
print-go-licenses-version:
    @echo {{ go_licenses_version }}

[private]
print-go-licenses-module:
    @echo {{ go_licenses_module }}

# validate the shipped FreeBSD textfile companion with recorded command fixtures
[group('check')]
textfile-test:
    uv run --locked python deploy/textfile/test_nic_textfile.py
    uv run --locked python deploy/textfile/test_zenarmor_textfile.py

# Compile the packages under the race detector so CI can save the race build cache when the tests are skipped.
[group('build')]
warm-race-cache:
    CGO_ENABLED=1 go build -race ./...
