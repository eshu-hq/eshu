# Collector Repository Template

Starter template for building a standalone `eshu-collector-<source>`
repository. Copy this directory as the root of a new repository, rename its
identity once, and ship a working collector without changing anything inside
`eshu` core.

## Why new collectors need zero core changes

Eshu scales to new sources without growing the core repository. Each standalone
collector owns its own repository, release cadence, source API client, and test
fixtures:

- The collector imports only the published Go SDK modules over the public Go
  module proxy, with no `replace` directives and no imports of core internals.
- The collector declares its supported core range, emitted fact kinds, schema
  versions, and digest-pinned container image in [manifest.yaml](manifest.yaml).
- Core runs the collector as an isolated `process` component over
  `collector-sdk/v1alpha1` (`--sdk-stdio`) and verifies fact shapes, grants,
  and trust policy at runtime.
- Core and downstream verifiers check producer-emitted fixtures by SHA-256
  digest rather than copying static JSON snapshots into `eshu` core.

## Pinned SDK modules

This template pins the published SDK pair for core `>=0.1.1 <0.2.0`:

| Module | Pinned version | Role |
| --- | --- | --- |
| `github.com/eshu-hq/eshu-sdk/collector` | `v0.6.1` | Wire contract (`collector-sdk/v1alpha1`), redaction helpers, and `conformance` harness |
| `github.com/eshu-hq/eshu-sdk/factschema` | `v0.4.0` | Versioned fact schemas and `fixturepack` validation vectors |

## Quickstart for a new collector

1. Copy `templates/collector/` as the root of your new
   `eshu-collector-<source>` repository.
2. Rename the placeholder identity once and keep every file in sync:
   - Module path in [go.mod](go.mod) and import paths in [cmd/collector/main.go](cmd/collector/main.go) and [cmd/collector/main_test.go](cmd/collector/main_test.go).
   - `ComponentID`, `CollectorKind`, `SourceSystem`, and `MetricsPrefix` in [collector.go](collector.go).
   - `metadata.id`, `metadata.name`, `spec.collectorKinds`, `spec.emittedFacts`, and `spec.telemetry.metricsPrefix` in [manifest.yaml](manifest.yaml).
   - Metrics prefix and signal notes in [docs/reference/telemetry.md](docs/reference/telemetry.md).
3. Replace the sample `Report` and `Collect` logic in [collector.go](collector.go)
   with your source observer while keeping redaction, URI checks, idempotent
   keys, and claim budgets intact.
4. Run the local conformance gate from the repository root:

```bash
bash scripts/run-conformance.sh
go test -race ./... -count=1
go run ./cmd/collector --input ./testdata/complete.json
```

5. Push the container image, pin its immutable digest with
   [scripts/pin-digest.sh](scripts/pin-digest.sh), and add your repository's
   root `AGENTS.md` before turning on `require-agents-md: true` in
   [.github/workflows/ci.yml](.github/workflows/ci.yml).

## Naming

The repository name already identifies the source, so keep package, directory,
and symbol names concise. The root package is `collector` and the entrypoint is
`cmd/collector`; avoid repeating the collector name inside filenames or exported
symbols, and keep internal helpers private.

## Day-1 conformance and fixture verification

Every collector scaffolded from this template ships with four layers of local
and CI proof before its first release:

- **Contract and behavior tests ([conformance_test.go](conformance_test.go))**:
  runs `Collect()` through `conformance.Run` against [manifest.yaml](manifest.yaml)
  and verifies empty snapshots (retiring stale evidence), unchanged digest
  detection, duplicate record idempotency, secret redaction, credential-bearing
  URI refusal, partial/retryable shapes, and claim resource bounds.
- **Pinned schema and producer-fixture digests ([fixturepack_pin_test.go](fixturepack_pin_test.go) and [fixture_digest.go](fixture_digest.go))**:
  validates payloads against pinned `factschema/fixturepack` schemas (both
  valid payloads and fail-closed invalid payloads, including `payloadSchemaRef`
  enforcement) and verifies `Collect()` output with deterministic SHA-256
  digests (`ComputeProducerFixtureDigest` and `VerifyProducerFixtureDigest`).
  Because canonical bytes sort facts, redactions, and statuses deterministically,
  core and downstream consumers can verify producer fixtures by digest without
  copying unpinned JSON into core.
- **Standalone import boundary ([boundary_test.go](boundary_test.go))**:
  rejects cgo, `eshu` internal imports, and cross-collector imports so the
  repository stays buildable out of tree.
- **Single-command local gate ([scripts/run-conformance.sh](scripts/run-conformance.sh))**:
  runs `go mod tidy -diff`, `go build ./...`, `go vet ./...`, and
  `go test ./... -count=1`.

If you import the root `factschema` package for typed payload structs, run
`go mod tidy` and commit the updated `go.sum` so `go mod tidy -diff` stays
green.

## CI workflow and public hygiene

[.github/workflows/ci.yml](.github/workflows/ci.yml) is a thin caller of the
SHA-pinned reusable workflows in `eshu-hq/.github`:

- **`go-collector-ci.yml`** runs the path-filtered Go lint lane (including the
  500-line `.go` file cap and `gofumpt` check), unit tests, race detector,
  shellcheck, container image build, `govulncheck`, `gosec`, `actionlint`, and
  `docs-check`.
- **`check-no-tracker-leaks.yml`** runs in the `public-hygiene` job to keep
  internal tracker references out of public Markdown files and Go doc comments.
- **`ci-complete`** aggregates `changes`, `lanes`, and `public-hygiene` into
  one stable required status check.

Keep [.github/workflows/ci.yml](.github/workflows/ci.yml) thin: express
per-repository differences as workflow inputs rather than copying lane bodies
inline. On the first green run, ratchet `coverage-floor` from `0` to your
measured statement coverage, and once your repository has a root `AGENTS.md`,
set `require-agents-md: true`.

## Configuration and least-privilege credentials

Start from [config.example.yaml](config.example.yaml). The collector reads one
source input (`source.input`), emits against one credential-free `sourceURI`,
and tracks freshness via `freshness.previousDigest`.

The collector receives only a bounded claim and local configuration. It never
receives Postgres, graph, queue, lease, reducer, API, or MCP handles. Source
credentials stay in the collector runtime environment and never enter fact
payloads, source URIs, logs, metrics, or statuses:

- All payloads pass `ValidateShareSafeKeys`, and sensitive fields are redacted
  and recorded in `Fact.Redactions`.
- URIs embedding `user:secret@host`, opaque credential bodies, or
  `password=` / `secret=` / `token=` query parameters are refused before any
  fact is emitted.

## Limits and telemetry

Default per-claim limits live in [health.go](health.go) (`DefaultResourceUse`):
5000 records per claim, 64 KiB per payload, 300 s claim wall-time timeout, and
8 queued retries. Tune them per source; breaches fail terminal rather than
allocating or queuing without bound. Operator health fields and the metrics
prefix contract are documented in
[docs/reference/telemetry.md](docs/reference/telemetry.md).

## Upgrades

Pin exact SDK versions in [go.mod](go.mod) (currently `eshu-sdk/collector v0.6.1`
and `eshu-sdk/factschema v0.4.0`). Before bumping either module, re-run
conformance in the collector's own CI so any payload shape rejected by newer
schemas fails closed here before reaching a reducer. Keep `spec.compatibleCore`
in [manifest.yaml](manifest.yaml) at `>=0.1.1 <0.2.0` (the floor matching this
template's pinned SDK pair and [compatibility_test.go](compatibility_test.go));
see [Extend Eshu And SDK Compatibility](https://github.com/eshu-hq/eshu/blob/main/docs/public/extend/index.md)
for the overall core-compatibility policy.

## Producer grants, revocation, and rollback

Core-owned fact kinds require a live producer grant naming this producer,
version, fact kind, schema version, and scope; namespaced kinds under
`<ComponentID>.` need none. The template emits only namespaced kinds, so it
needs no grant out of the box.

A first-party collector emitting core-owned kinds must obtain a grant for each
core kind and declared schema version:

- [grant.example.json](grant.example.json) shows the issuance request shape.
- A grant's `scope` is the collector kind (`CollectorKind`, declared in
  `spec.collectorKinds`), not a runtime claim scope ID such as `host.scope.id`.
- [grant_test.go](grant_test.go) enforces namespace boundaries and the
  fail-closed grant matrix (wrong scope, ungranted schema version, foreign
  producer, revoked grant, expired or zero expiry).

To revoke and roll back a producer on core: stop new claims, let in-flight
leases expire, revoke the grant, restore the prior supported producer, replay
from the last committed generation, and verify fact, graph, and read truth. Two
producers never own the same scope and generation at once.

## Digest-pinned releases

Every artifact in [manifest.yaml](manifest.yaml) must be pinned by immutable
digest (`@sha256:...`, never `:latest`). [manifest_test.go](manifest_test.go)
rejects unpinned tags and rejects the all-zero placeholder digest as soon as
you rename `metadata.id` away from the template placeholder. After pushing a
release image, resolve and pin its real digest with:

```bash
bash scripts/pin-digest.sh ghcr.io/<org>/<collector>:<tag>
```

Base images in [Dockerfile](Dockerfile) are digest-pinned the same way; re-pin
both base stages whenever upgrading Go or distroless.

## Remote proof

A collector never connects to core directly. Under the `process` adapter, the
core extension host launches `./collector --sdk-stdio`, writes one claim on
`stdin`, reads one SDK result from `stdout`, and commits the facts itself.

To prove a deployment end to end against a component home (see
[Community Extension Authoring](https://github.com/eshu-hq/eshu/blob/main/docs/public/extend/community-extension-authoring.md)
and
[Component Producer Grants](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/plugin-trust-model.md#component-producer-grants)):

```bash
eshu component grant <component-id> --component-home "$HOME_DIR" \
  --version <version> --kind <kind> --schema-version <schema-version> \
  --scope <collector-kind> --expires-in 720h   # one grant per core-owned kind
eshu component install manifest.yaml --component-home "$HOME_DIR" \
  --trust-mode allowlist --allow-id <component-id> --allow-publisher <publisher>
eshu component enable <component-id> --component-home "$HOME_DIR" \
  --instance <instance> --mode scheduled --claims --config config.example.yaml
```

Let the coordinator claim a scope, then read the committed facts back through
the target core's API and MCP surfaces. Keep credential-free conformance and
producer-fixture digest checks in CI.
