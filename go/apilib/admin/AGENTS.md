# apilib/admin — Agent Instructions

Scope: `go/apilib/admin/` (package `admin`). Definition site for the
proof-read port and handlers (Refs eshu-hq/eshu-api#456).

## Ownership

Core aliases every row/filter type here (`type X =
apilibadmin.X` in `go/internal/query/admin/`); a core store satisfies
`ReadStore` only while these signatures stay identical. Changing a
method signature, row field, filter field, JSON tag, or error text here
is a wire change on both sides: update core's delegation and the
byte-parity tests in the same change.

- Do not add store methods, handlers, or routes beyond the proof reads
  and the two collector terminal-failure reads (eshu-hq/eshu#11664).
  The terminal-failure port is read-only: never add `ResolveTarget`,
  `Acknowledge`, or any raw `collector_instances.configuration`
  accessor to it. The column is free-form operator JSON that can hold
  secret material (validation does not exclude it, even for a disabled
  instance), so no reader grant may expose it: no table-level SELECT on
  `collector_instances` and no column SELECT on `configuration` for the
  reader role. A satellite reader store needs a core-owned,
  Go-derived instance projection instead; this port carries pages only.
- Do not import anything beyond stdlib (see parent AGENTS.md).

## Failure Answers

Same contract as the parent: nil store 503, bad JSON 400, fixed 500,
client-cancel 499, fence hook first. `WriteTuningReport` replicates the
shared JSON encoding (charset utf-8, `EscapeHTML` off) used by the core
tuning path — pinned by `TestTuningReportMatchesSatelliteBytes`.
