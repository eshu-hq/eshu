# Kubernetes Freshness Watch Checkpoints

## Purpose

`internal/coordinator/kubernetes/freshness` defines the host-owned Kubernetes
watch checkpoint, bounded watch-delta coalescing contract, and bidirectional
`collector_scope_cursors` snapshot mapping for `kubernetes_live` incremental
watch resumption.

Watch checkpoints do not replace authoritative full relists. Periodic full
relists (`MaxDeltaAge`, default `1h`) and fail-safe relist triggers (`410 Gone`,
overflow, missing UID, empty `resourceVersion`, or anomalous post-delete
re-add/mutation) remain authoritative.

## Ownership boundary

This package owns:
- Bounded Kubernetes watch checkpoint value types and validation.
- Opaque stream-order watch-delta coalescing (`CoalesceWatchDeltas`).
- Bidirectional conversion between `WatchCheckpoint` and `ScopeCursorSnapshot`
  enforcing `collector_scope_cursors` byte and metadata bounds.

This package explicitly does not import Postgres storage packages, Kubernetes
client libraries, or satellite collector code.

## Exported surface

- `WatchCheckpoint` — durable watch resume state (`ClusterScopeID`, `Namespace`,
  `GroupVersionResource`, opaque `ResourceVersion`, `BookmarkAt`,
  `LastFullReconcileAt`, `MaxDeltaAge`).
- `WatchEventAction` — closed watch event actions (`added`, `modified`,
  `deleted`, `bookmark`).
- `WatchDeltaEvent` — one normalized Kubernetes watch stream event.
- `WatchDeltaBatch` — bounded coalesced watch delta plan or fail-safe full
  relist directive.
- `ReconciliationMode` — `watch_delta` vs `full_relist`.
- `ScopeCursorSnapshot` — storage-agnostic mirror of `collector_scope_cursors`
  fields with full byte and metadata bound validation.
- `CoalesceWatchDeltas` — coalesces watch events in arrival order with fail-safe
  relist fallback.
- `WatchCheckpoint.ToScopeCursorSnapshot` / `WatchCheckpointFromScopeCursor` —
  bidirectional cursor conversion.

See `doc.go` for the full godoc contract.

## Dependencies

- Go standard library only (`encoding/json`, `fmt`, `slices`, `strings`, `time`).

## Telemetry

None directly emitted by this pure contract package. Runtime cursor decisions
are recorded by the host via `eshu_dp_collector_cursor_decisions_total`.

## Gotchas / invariants

- `ResourceVersion` is strictly opaque (`<= 128B`, no CR/LF/NUL). Never compare
  `ResourceVersion` strings lexicographically or parse them as integers.
- Distinct object UIDs per batch are capped at `MaxCoalescedWatchDeltas = 256`;
  exceeding 256 fails safe to `RequiresFullRelist = true` with `Events = nil`
  (never a truncated partial list).
- `deleted` tombstones supersede prior `added`/`modified` events for the same
  UID; a post-delete `added` or `modified` for the same UID fails safe to full
  relist.
- `now.Sub(LastFullReconcileAt) >= MaxDeltaAge` (default `1h`) or a zero
  `LastFullReconcileAt` always forces `RequiresFullRelist = true`.
- `ScopeCursorSnapshot` enforces every `collector_scope_cursors` bound
  (`cursor_value <= 4096B`, `etag <= 512B`, `serial <= 256B`, `metadata <= 16`
  entries, key `<= 64B`, value `<= 256B`, compact JSON `<= 4096B`).

## Related docs

- Design rationale: `docs/internal/design/generic-collector-cursors-and-delta-infra.md`
