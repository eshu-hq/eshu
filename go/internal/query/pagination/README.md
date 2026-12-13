# Query Pagination Package (`go/internal/query/pagination`)

## Purpose

Provides the canonical `pagination` metadata block (`Metadata`) and its offset
and cursor constructors shared across Eshu's security and inventory list HTTP
APIs.

## Ownership boundary

Owns the wire schema struct, mode/accuracy enum constants, page-math
invariants, and continuation-argument normalization for canonical pagination
metadata. Does not parse HTTP requests, execute database or graph queries, or
mutate legacy top-level pagination fields on individual endpoints.

## Exported surface

- `Mode` (`ModeOffset`, `ModeCursor`) — pagination strategy discriminator.
- `TotalCountAccuracy` (`AccuracyExact`, `AccuracyLowerBound`,
  `AccuracyEstimate`) — accuracy guarantee for `total_count`.
- `Metadata` — canonical JSON pagination metadata payload.
- `Metadata.WithMinTotalCount` — raises `TotalCount` to a known lower-bound
  floor and recomputes `TotalPages` (downgrading `AccuracyExact` to
  `AccuracyLowerBound` if raised).
- `OffsetExact` — constructs offset-mode metadata when the matching total count
  was queried.
- `OffsetLowerBound` — constructs offset-mode metadata when only bounded page
  probing (`limit + 1`) was performed.
- `OffsetPageLowerBound` — constructs offset-mode metadata when `offset` counts
  a different unit than the returned items (fingerprint groups, raw edge
  rows), so `total_count` is `returned` and never adds the offset; the caller
  sets `next_args` in its own offset unit.
- `CursorExact` — constructs cursor-mode metadata when the matching total count
  was queried.
- `CursorLowerBound` — constructs cursor-mode metadata when only bounded
  keyset probing (`limit + 1`) was performed and `hasMore` implies an extra row
  was observed.
- `CursorLowerBoundScan` — constructs cursor-mode metadata for bounded scans
  where `hasMore` may be true from a scan cap without observing a `(limit+1)`-th
  matching row (`observedMore == false`).
- `RelationshipEdgeCursor`, `EncodeRelationshipEdgeCursor`,
  `DecodeRelationshipEdgeCursor`, and `ErrInvalidRelationshipEdgeCursor` —
  opaque base64url JSON keyset token codec for
  `POST /api/v0/relationships/edges`.

See `doc.go` for the full godoc contract.

## Dependencies

None (standard library only).

## Telemetry

None.

## Gotchas / invariants

- Never claim `total_count_accuracy: "exact"` when `has_more` is true and no
  authoritative total count was executed; `OffsetLowerBound` and
  `CursorLowerBound` report `lower_bound` with `total_count` at least
  `offset + returned + 1` (offset mode when `returned > 0`) or `returned + 1`
  (cursor mode when an extra row was observed). When a bounded cursor scan
  stops early without observing a `(limit+1)`-th match, use
  `CursorLowerBoundScan(..., observedMore)` so `total_count` is not fabricated
  as `returned + 1`.
- Never fabricate `total_count = offset` on past-end offsets or empty grants
  when `returned == 0`; `OffsetExact` only applies the `offset + returned`
  window floor when `returned > 0`, and both offset constructors omit
  `next_args` when `returned == 0` so callers never receive a non-advancing
  offset.
- On a non-truncated offset page with `offset == 0` or `returned > 0`, the
  exact total is known to be `offset + returned` (`exact`); when `offset > 0`
  and `returned == 0` without a count query, the true total is unknown and
  remains `lower_bound`.
- On a cursor page with no cursor supplied (`hasCursor == false`),
  `current_page` is `1` and a non-truncated page yields an exact total equal to
  `returned`. When a cursor was supplied (`hasCursor == true`), `current_page`
  is `0` because the page position is not tracked.
- `next_args` is always omitted when `has_more` is false.

## Related docs

- OpenAPI component definition:
  `go/internal/query/openapi/schema/pagination.go`
