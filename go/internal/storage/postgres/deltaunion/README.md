# Postgres Delta Union (`go/internal/storage/postgres/deltaunion`)

## Purpose

`deltaunion` owns the PostgreSQL delta-union folding helpers, fast-path prior-link
existence checks, projector delta-union telemetry recording, and the independent
ACTIVE-side completeness read store (`CompletenessStore`).

## Contracts

See `doc.go` for exported Go contracts (`ListFactsUnionChain`,
`VerifyPriorChainFactsPresent`, `EnsureFastPathPriorFactsPresent`,
`RecordDecision`, `RecordRefused`, `CompletenessStore`, `ActiveSnapshot`,
`ActiveRow`, `DeltaPaths`, `ChainLink`, and `CapError`).

- Every prior generation `[F, D1, ..., D(k-1)]` in a delta chain must hold at
  least one row in `fact_records`; an empty or drained prior link fails closed
  with `projector.DeltaBaseMissingError`.
- `CompletenessStore.ReadActive` re-derives the ACTIVE side through independent
  SQL (never calling the projector union overlay) and enforces parameterized
  `LIMIT cap+1` bounds on both active scopes (`2000`) and fact rows (`500000`),
  returning `*CapError` with `AtLeast: true` instead of truncating.

## Dependencies

- Storage leaves: `go/internal/storage/postgres/db`,
  `go/internal/storage/postgres/deltachain`.
- Domain/contracts: `go/internal/contract/projector`, `go/internal/facts`,
  `go/internal/telemetry`, `go/pkg/log`.
- Never imports the parent `go/internal/storage/postgres` package.

## Telemetry

- `RecordDecision` and `RecordRefused` emit `eshu_dp_projector_delta_union_total`
  (by closed `outcome`), `eshu_dp_projector_delta_union_facts` (by `outcome` and
  `kind` = `base` | `delta` | `union`), one `projector.delta_union` span event,
  and one structured INFO `projector delta union fact load` log line.
- `ListFactsUnionChain` logs a structured WARN on `union_scope_mismatch`.
- `CompletenessStore` delegates incremental chain resolution to
  `deltachain.ResolveBatch` and adds no separate metric series.

## Testing

- Hermetic unit tests cover chain union folding, fast-path prior-link checks,
  scope/fact-row cap boundaries, SQL shape invariants, and error wrapping.
- Live PostgreSQL tests verify real SQL execution, cap enforcement, and
  end-to-end projector delta-union behavior against isolated schemas.
