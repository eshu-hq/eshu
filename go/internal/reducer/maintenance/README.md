# maintenance

## Purpose

Parent index of the reducer's periodic side-runner leaves. Each family
that used to live flat in this package now lives in its own leaf with
destuttered names; this directory holds the index only, no
runner logic.

## Ownership boundary

The leaves own their runners, policies, results, contracts, run loops,
and telemetry recording. This parent owns the leaf map and the shared
import rule below. No leaf owns intent claiming, graph projection, or
the `Service.Run` side-runner startup loop itself
(`Service.startSideRunners` stays in the reducer root, since it wires
every family's side-runner, not just this tree's).

## Leaves

| leaf | family | runner entrypoint |
|---|---|---|
| `accepted/` | repo-dependency activation-gate decorators | `GateOnActive`, `GatePrefetchOnActive` |
| `obligation/` | activation obligation consumer | `Runner` |
| `evidence/` | collector-readiness evidence summary resweep | `Maintainer` |
| `liveness/` | generation liveness recovery | `Runner` |
| `retention/` | generation retention pruning | `Runner` |
| `orphan/` | graph orphan sweep | `Runner` |
| `infra/` | infra read model reconcile | `Runner` |
| `cloudowner/` | CloudResource origin-inputs materializer | `OriginBackfillRunner` |
| `poison/` | poison dead-letter liveness | `Runner` |
| `producer/` | producer activation consumer | `Runner` |
| `census/` | Neo4j id-anchor census gauges | `Runner` |
| `config/artifacts/` | config-artifact read model walker skeleton; not wired until PR3b-2 | `Assign` |
| `testutil/` | shared metric-reading test helpers | `CounterValue`, `GaugeValue`, `HasAttrs` |

See each leaf's `doc.go` for its godoc-rendered contract.

## Dependencies

Every leaf may import `reducer/intents/shared/model`, `internal/telemetry`,
and `pkg/log`. No leaf may import `internal/reducer`, directly or
transitively.

Root-owned contracts are mirrored locally in the leaf that needs them:
`accepted.Lookup`/`accepted.Prefetch` are aliases over the same
unnamed signatures the root's `AcceptedGenerationLookup`/
`AcceptedGenerationPrefetch` define as named types, and
`orphan.PartitionLeaseManager` is a plain interface satisfied
structurally. `Prefetch`'s nested return type means the two packages'
prefetch spellings are not directly interchangeable the way the lookup
alone is; the one call site that crosses the boundary
(`cmd/reducer/main_helpers.go`) adapts with two thin wrapper closures
instead.

## Telemetry

Per-leaf signals live in the leaf READMEs. The tree registers no
parent-level instrument.

## Gotchas / invariants

- Test helpers are shared through `testutil`, never by exporting one
  leaf's (or the root's) test helper for another package to reach.
  Family-local helpers stay in the leaf's own test files.
- The `Service.startSideRunners` wiring proof for each runner stays in
  the reducer root (`TestServiceStarts*`), since `Service` and its
  unexported `startSideRunners` method are root-owned.
- `Prefetch`'s nested `Lookup` return type breaks the otherwise-free
  alias interop between the `accepted` leaf and the reducer root --
  do not assume every alias is a drop-in replacement for its root
  counterpart; the boundary adapter in `cmd/reducer/main_helpers.go`
  is load-bearing, not incidental.

## Related docs

- `go/internal/reducer/README.md`
- `go/internal/reducer/maintenance/recovery-runners.md`
- `go/internal/reducer/intents/shared/model/README.md`
- `docs/internal/observability/telemetry-coverage.md`
