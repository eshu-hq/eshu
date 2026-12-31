# model/fenced

## Purpose

Layer 0 contract package for the generation-aware write fence (`Fence`) shared
by Postgres read-model writers (`internal/storage/postgres/fenced`) and Layer 0
graph-projection contracts (`internal/contract/model/supply`,
`internal/contract/model/workitem`).

## Ownership boundary

Owns the `Fence` value type, its strict total ordering (`After`), instant-safe
equality (`Equal`), generation fallback (`OrGeneration`), and canonical text
tuple encoding (`Cells`). Does not own SQL predicates, database transactions,
or table metadata (those live in `internal/storage/postgres/fenced`).

## Exported surface

- `Fence` — generation-aware write fence (`GenerationID`, `Token`, `ObservedAt`)
- `Fence.After`, `Fence.Equal`, `Fence.OrGeneration`, `Fence.Cells`

See `doc.go` for the full godoc contract.

## Dependencies

Standard library only (`strconv`, `time`). Dependency-neutral Layer 0 leaf
enforced by `TestContractPackagesStayDependencyNeutral`.

## Telemetry

None. Pure value-type contract package.

## Gotchas / invariants

- Never compare `Fence` values with Go `==`; `time.Time` carries location and
  monotonic clock readings that make identical instants compare unequal. Use
  `Fence.Equal` and `Fence.After`.
- The cross-generation tie-breaker compares `GenerationID` bytewise, which
  must stay aligned with `COLLATE "C"` in `storage/postgres/fenced.WinsSQL`.
