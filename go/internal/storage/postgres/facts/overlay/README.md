# storage/postgres/facts/overlay

Stateless Postgres delta-overlay snapshot, base-query derivation, base
resolution, refusal classification, and manifest-dependency read-plan helpers
shared by active-fact and drift readers.

## Purpose

Centralizes the delta-overlay read machinery outside the `storage/postgres`
root package so both `storage/postgres/facts/active` loaders and root-level
readers (Terraform drift overlay, owned-package targets, repository manifest
dependencies, and Crossplane composition overlays) execute the exact same
repeatable-read snapshot, base-query rewrite, legacy/incremental chain
resolution, and refusal rules without import cycles or duplicated SQL.

## Ownership boundary

This package owns:

- `Env`, `Target`, `Snapshot`, `WithSnapshot`, and `ResolveLegacyBases`
  (`env.go`): read-only repeatable-read snapshot wrapping, cached delta-target
  lookups, and batched two-statement legacy delta-base resolution with
  superseded retention probing.
- Delta-overlay candidate collection, legacy and incremental chain folding,
  target/input reads, and bounded telemetry emission (`overlay.go`).
- Active-to-base SQL rewrite (`DeriveBaseQuery`, `CountFactBranches`,
  `PlaceholderUsed`) and the shared delta-overlay target and input SQL
  statements (`query.go`).
- Non-retryable refusal errors and retryable retention-probe errors for
  retracting Crossplane and manifest-dependency readers (`refusal.go`).
- Manifest-dependency read execution mode, read-label classification, read
  duration/page recording, and the plain, repository-scoped, and Maven/sbt
  manifest-dependency SQL statements (`manifest_plan.go`, `manifest_sql.go`).

It does not own `FactStore` methods, reducer ports, process-local caches, or
domain-specific active loaders. Those live in `storage/postgres` root or
`storage/postgres/facts/active`.

## Dependencies

- `go/internal/storage/postgres/db` — queryer, transaction, and row interfaces
- `go/internal/storage/postgres/internal/pgshared` — repeatable-read snapshot helper and keyset page size
- `go/internal/storage/postgres/backfill` — `facts.Envelope` row scanning
- `go/internal/storage/postgres/deltachain` — incremental delta-chain resolution, base lookup, retention hashing, and chain folding
- `go/internal/contract/projector`, `go/internal/facts`, `go/internal/telemetry`, `go/pkg/log` — Layer 0/1 contracts, overlay merge primitives, metrics, and structured logging

This package never imports `go/internal/storage/postgres` root or upward
packages (`reducer`, `projector`, `query`, `app`).

## Telemetry

- `Record` and `RecordFailure` emit per-scope overlay outcomes on the caller's
  `Telemetry.Counter` labeled by `read` and the closed `outcome` set
  (`union_base_found`, `union_base_unmatched`, `union_base_missing`,
  `union_scope_mismatch`, `union_no_baseline`, `union_resolve_failed`), and
  attach one span event per call with sorted outcome counts.
- `RecordManifestDependencyRead` records
  `eshu_dp_package_manifest_dependency_read_seconds` and
  `eshu_dp_package_manifest_dependency_read_pages` under the closed `read`
  label (`plain`, `maven_family`, `repository`, or `unclassified`).

## Gotchas / invariants

- `WithSnapshot` enforces a read-only transaction wrapper whose `ExecContext`
  fails closed and whose nested `BeginReadOnlyRepeatableRead` calls reuse the
  enclosing snapshot without opening a second transaction.
- `DeriveBaseQuery` fails closed unless every `fact_records AS fact` branch
  carries one active scope join and one active generation predicate, the base
  generation placeholder is unused, and the `active_delta` alias is absent.
- `InputsQuery` and manifest-dependency queries run with
  `pgx.QueryExecModeCacheDescribe` so PostgreSQL keeps custom hashed plans
  instead of switching to linear-filter generic plans after five executions.
- Keep `doc.go` and this `README.md` aligned with the exported contract.
