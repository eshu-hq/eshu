# Developing and Testing Eshu

This document is for anyone writing or verifying code in this repo. It covers
package ownership, Go engineering defaults, parser/runtime boundaries, and the
test layers and common verification gates.

For general contribution rules, see [CONTRIBUTING.md](CONTRIBUTING.md).

## Canonical Docs

Use these as the primary source of truth while you work:

- [Local Testing Runbook](docs/public/reference/local-testing.md)
- [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
- [Service Runtimes](docs/public/deployment/service-runtimes.md)
- [Telemetry Overview](docs/public/reference/telemetry/index.md)

## Development Environment

Eshu validates the Go-owned platform directly (Python appears only in fixtures
or offline tooling, not as a normal runtime service). Build and test from the
Go module root:

```bash
go version
cd go && go test ./cmd/eshu-admin -count=1
```

## Tooling Layout

Three places hold repository tooling, and each has one job:

| Path | Module | Holds |
| --- | --- | --- |
| `tools/` | Four standalone modules (`tools/codemod`, `tools/go-mutate`, `tools/golangci-lint-eshu`, `tools/golangci-lint-filelength`) | AST rewrite and mutation utilities and the custom `golangci-lint` plugins |
| `go/tools/` | One nested module, `github.com/eshu-hq/eshu/go/tools` | Go CI gates, generators, verifiers, and test mocks (`cmd/`), plus their shared `internal/` packages. See [go/tools/README.md](go/tools/README.md) |
| `scripts/` | None (shell and Python) | Installers, hooks, Compose and image helpers, and operator proof runners. See [scripts/README.md](scripts/README.md) |

New gates belong in `go/tools/internal/devcmd/` as Go commands with tests, not
in multi-file shell scripts. Runtime binaries stay in `go/cmd/`, and the `go`
module never imports `go/tools` (`TestParentModuleNeverImportsToolsModule`
enforces it). Run `go/tools` tests from `go/tools`, for example
`(cd go/tools && go test ./...)`.

## Verification Gates And Git Hooks

| Command | When | What it does |
| --- | --- | --- |
| `make verify` | After your final edit, including doc or comment tweaks | Formats, vets, and tests the changed Go packages |
| `make pre-push` | Once per PR, before the push that opens it | Fast local floor: lint, build, vet, test, and exactness checks on changed packages |
| `make pre-pr` | To reproduce a CI red or check a package move | Local mirror of the CI gates, including the race detector |

CI stays the blocking authority; these targets give you the failure before the
push instead of after it.

Install the default contributor hooks once per clone:

```bash
pre-commit install --install-hooks
pre-commit install --hook-type pre-push
pre-commit install --hook-type commit-msg
```

`./scripts/dev/bootstrap-hooks.sh` runs the same three commands. The default
hooks need no API keys and no maintainer tooling. Never bypass them with
`--no-verify`.

Three hooks are opt-in in the `manual` stage:

```bash
pre-commit run --hook-stage manual naming-glue-gate               # glued-compound Go directory names (model-judged)
pre-commit run --hook-stage manual agent-doc-refs --all-files     # AGENTS.md paths and test names resolve
pre-commit run --hook-stage manual go-dir-gate --all-files        # Go directory-size and sibling-package naming gate
```

`review-attest-pre-push` stays on `pre-push` because it classifies pushes by
process ancestry: human terminal pushes pass automatically with no key,
trailer, or receipt, while agent-harness pushes require a matching review
receipt. CI enforces `agent-doc-refs` (`contracts.yml`, `Agent hygiene gate`),
`go-dir-gate` (`test.yml` / `dirgate`), and the `review-attest-pre-push`
self-test mirror (`contracts.yml`, `Verify ci-gate registry test mirror`), and
`make pre-push` runs both `agent-doc-refs` and `go-dir-gate` locally;
`naming-glue-gate` is local/manual-only and per-push receipt enforcement is
local-only. The full hook list is in
[pre-commit hooks](docs/internal/testing/pre-commit-hooks.md).

## Go Engineering Rules

This repository follows Google-aligned Go engineering defaults:

- start with tests for behavior changes
- write package and exported-symbol documentation that explains runtime intent,
  not just mechanics
- keep production Go files under 800 lines (`_test.go` files are exempt); split
  modules before they become hard to review
- run `gofmt`, focused `go test`, and `golangci-lint` before calling work ready

If you change local verification or deployment behavior, update the matching
runbook in `docs/public/` in the same slice.

## Package Ownership

The high-level flow is:

```text
sync -> discover -> parse -> emit facts -> enqueue work -> reducer -> graph/content projection -> query surface
```

Keep changes inside the package that owns the behavior:

- `go/internal/collector/` owns Git satellite host/client integration
  (`githost`/`gitsatellite`), collector registration, and parser inputs
  (tree-sitter parsing runs out-of-tree in `eshu-parser` and
  `eshu-collector-git`).
- `go/internal/facts/` owns durable fact models and queue contracts.
- `go/internal/storage/postgres/` owns facts, queues, status, content, recovery,
  and decision storage.
- `go/internal/storage/cypher/` owns backend-neutral graph write contracts.
- `go/internal/reducer/` owns cross-domain materialization and shared
  projection.
- `go/internal/runtime/apicontract/` owns shared HTTP/MCP tool-catalog and read-model
  contracts (HTTP query and OpenAPI serving ship from `eshu-api`).
- `go/internal/runtime/`, `go/internal/status/`, and `go/internal/telemetry/`
  own probes, status, retry policy, metrics, spans, and logs.

Use [Source Layout](docs/public/reference/source-layout.md) and package-local
`README.md` files for the directory-level map.

## Parser And IaC Work

Infrastructure parsing is split deliberately:

- `eshu-parser` (standalone repo) handles raw file parsing and semantic
  extraction across 20 programming languages and IaC formats
- `go/internal/relationships/` handles repo-to-repo and infra relationship
  discovery
- `go/internal/relationships/tfconfig/` reads Terraform and OpenTofu resource
  blocks with the pure-Go `hcl/v2` parser

Terraform provider schemas are runtime assets, not just generated fixtures.
They come from the pinned `github.com/eshu-hq/eshu-sdk/terraformschema`
module, which owns the bundles, identity-key inference, and the multi-major
resolver. If you change how Terraform extraction works, update the operator
docs in the same change. For language support, use
[Language Support](docs/public/contributing-language-support.md) and
`docs/public/languages/`.

### Adding A Parser Capability

1. Add or extend parser tests and implementation in
   [`eshu-parser`](https://github.com/eshu-hq/eshu-parser) (native Go engine).
2. Add or update fixture replay tests under `go/internal/replay/parserfixture/`.
3. Add tests under `go/internal/relationships/` or `go/internal/content/shape/`
   when relationship extraction or content shaping changes.
4. Update the affected docs under `docs/public/`.

## Runtime Development

The service boundary is explicit:

- `go/cmd/bootstrap-data-plane/` (one-shot Postgres migration and graph schema setup)
- `go/cmd/bootstrap-index/` (headless bootstrap seeding and one-shot indexing seed; HTTP query serving ships from the `eshu-api` satellite)
- `go/cmd/collector-component-extension/` (component-extension collector host)
- `go/cmd/derived-planner/` (derived-target workflow planner)
- `go/cmd/eshu-admin/` (operator admin CLI; `eshu-admin status` renders the local status report)
- `go/cmd/ingester/`
- `go/cmd/reducer/`

Shared runtime concerns live under `go/internal/runtime/`,
`go/internal/status/`, `go/internal/telemetry/`, and `go/internal/storage/`.
If a change affects probes, retries, admin/status, or recovery, update both the
runtime package tests and the operator docs.

### Building Core Binaries Locally

For routine local development, use Docker Compose with Neo4j from
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy)
(`compose/docker-compose.neo4j.yml` builds from a local `eshu` checkout). The
embedded local binary mode (`eshu graph start` and workspace-local
`eshu mcp start` over an embedded graph backend) is **not currently validated**
and remains deferred until an embedded graph backend is qualified.

If you need locally compiled host binaries — the 7 pure-Go core binaries
(`eshu-admin`, `eshu-ingester`, `eshu-bootstrap-index`, `eshu-reducer`,
`eshu-collector-component-extension`, `eshu-derived-planner`, and
`eshu-bootstrap-data-plane`) plus the pinned pure-Go `eshu-api` and
`eshu-mcp-server` satellites on `PATH` — you need Go 1.26.x (pinned in
`go/go.mod`) and outbound GitHub access (no C compiler is required):

```bash
./scripts/install-local-binaries.sh
export PATH="$(go env GOPATH)/bin:$PATH"
```

See [Local binaries](docs/public/run-locally/index.md#local-binaries-unvalidated)
for current status and details. User-facing CLI commands ship from
[`eshu-cli`](https://github.com/eshu-hq/eshu-cli) (`scripts/install.sh`), and
zero-Docker workspace-local SQLite MCP ships from
[`eshu-local`](https://github.com/eshu-hq/eshu-local).

## Testing Strategy And Common Gates

For the full verification matrix, use
[Local Testing Reference](docs/public/reference/local-testing.md).

### Fast Local Check

```bash
./tests/run_tests.sh fast
```

### Layer Breakdown

| Layer | What it proves | Where to look |
| --- | --- | --- |
| Go package tests | Parser extraction, query handlers, runtime wiring, storage contracts, and domain materialization. | `go/internal/*`, `go/cmd/*` |
| CLI and service wiring | Public CLI and service binaries build and keep focused contracts. | `go/cmd/README.md` |
| Deployment assets | Compose, Helm, and minimal manifest shape. | `docs/public/reference/local-testing.md` |
| Documentation | Public nav, links, and documentation truth claims. | `docs/mkdocs.yml`, `eshu docs verify` (`eshu-cli`) |

### Common Commands

Go package or command slice:

```bash
cd go
go test ./cmd/eshu-admin ./cmd/bootstrap-index ./internal/runtime/apicontract/... -count=1
(cd go/tools && go test ./internal/doctruth -count=1)
```

Deploy-contract packages (`go/tools/internal/deploy`, `go/internal/runtime`) read extracted deploy assets from an `eshu-hq/eshu-deploy`
checkout and fail closed without it:

```bash
export ESHU_DEPLOY_CHECKOUT=/path/to/eshu-deploy  # at the pinned commit in go/tools/internal/deploy/checkout_test.go
cd go
go test ./internal/runtime/ -count=1
(cd go/tools && go test ./internal/deploy/ -count=1)
```

Deployment shape:

```bash
(cd go && go test ./cmd/bootstrap-data-plane ./cmd/bootstrap-index ./cmd/collector-component-extension ./cmd/derived-planner ./cmd/eshu-admin ./cmd/ingester ./cmd/reducer -count=1)
helm template eshu "$ESHU_DEPLOY_CHECKOUT/helm/eshu"
kubectl kustomize "$ESHU_DEPLOY_CHECKOUT/gitops/manifests/minimal"
```

Docs:

```bash
eshu docs verify . --limit 1400 --fail-on contradicted,missing_evidence  # via standalone eshu-cli
uv run --with mkdocs --with mkdocs-material --with pymdown-extensions \
  mkdocs build --strict --clean --config-file docs/mkdocs.yml
git diff --check
```

### Local Service Stack And Coverage

Use [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
for the current service list, ports, profiles, overlays, and host-repository
mount rules (always use an absolute non-symlink path for
`ESHU_FILESYSTEM_HOST_ROOT`). Neo4j is the supported canonical graph backend
for deployments; NornicDB remains secondary and unvalidated.

Verification covers parser extraction and matrix parity, CLI behavior and
flags, MCP routing and tool exposure, HTTP API and OpenAPI stability, Helm and
minimal manifest rendering, Compose-backed ingester and reducer flows, and
Terraform provider-schema loading and relationship extraction.

Current gaps:

- Cloud validation depends on the target deployment environment being available.
- Compose-backed end-to-end proofs remain slower than focused package gates.
- Parser parity continues to harden against the full fixture matrix.
