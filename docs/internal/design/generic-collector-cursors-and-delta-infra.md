# Generic Collector Cursors and Live Infrastructure Delta Contracts

Status: Approved with binding arbiter-eshu amendments (recorded below)
Owner: Ingestion & Collector Runtime
Related: NVD rolling window cursor (#9877, #9971), GHSA rolling window cursor (#10037), AWS/GCP freshness triggers (#4576, #12470), collector-sdk/v1alpha3 pagination

## Problem

Non-Git satellite collectors (`terraform_state`, `security_alert`, `oci_registry`, `package_registry`, `sbom_attestation`, `documentation`, `grafana`, `vault_live`, `jira`, `pagerduty`, `kubernetes_live`, `aws`, `gcp`) currently re-poll full snapshots on every scheduled cycle. Although `extensionhost` already supports `sdkcollector.ResultUnchanged` and `IngestionStore` already skips duplicate snapshots when `freshness_hint` matches, satellites cannot perform conditional upstream fetches (`If-None-Match` / ETag, Terraform state serial check, Jira/PagerDuty updated-since watermark, Kubernetes `resourceVersion` watch resume) because the host has no generic durable cursor store.

Only two bespoke cursor tables exist today:
- `vulnerability_nvd_window_cursors` (`go/internal/storage/postgres/vulnerability/nvd_window_cursor.go`)
- `vulnerability_ghsa_window_cursors` (`go/internal/storage/postgres/vulnerability/ghsa_window_cursor.go`)

Both are hard-coded to monotonic `BIGINT` Unix microsecond timestamps for vulnerability feeds. Opaque HTTP ETags, Terraform state serials, registry digests, and Kubernetes `resourceVersion` tokens cannot use `GREATEST(cursor_unix_micro)` ordering because they are not totally ordered integers.

In parallel, AWS EventBridge/Config (`go/internal/runtime/freshness/aws`) and GCP Cloud Asset Inventory Pub/Sub (`go/internal/runtime/freshness/gcp/freshness`) normalize incoming change notifications into coarse slice wake-ups (`(account, region, service)` and `(parent_scope, asset_type, location)`), discarding the change action (`upsert` vs `delete`), AWS Config `configurationItemStatus`/`configurationStateId`, and GCP CAI `asset.name`. High-churn live infrastructure therefore rescans entire service or asset-type slices for every single-resource change, and `kubernetes_live` has no coordinator/checkpoint contract for `resourceVersion` watch deltas.

## Goals and Non-Goals

Goals:
1. Introduce a generic Postgres table `collector_scope_cursors` keyed by `(collector_instance_id, collector_kind, scope_id)` with explicit `cas_version` fencing and bounded opaque cursor metadata.
2. Generalize `extensionhost` to inject stored cursor/ETag state into per-claim `Request.Config`, validate bounded cursor updates returned by satellites over an additive `collector-sdk/v1alpha3`-compatible wire seam, commit cursor updates atomically with facts on `complete`/`partial` and under the claim fence (with zero facts and zero reducer work) on `unchanged`, and emit bounded OTEL telemetry (`eshu_dp_collector_cursor_decisions_total`).
3. Add bounded resource-delta contracts to AWS freshness, GCP freshness, and a new Kubernetes watch-checkpoint package so opted-in collectors can apply single-asset upserts/deletes while keeping scheduled full reconciliation as the authoritative backstop.
4. Provide a concrete adoption checklist for out-of-tree satellite collector repositories (routed to an explicit arbiter DEFER ruling rather than modifying external repos in this change).

Non-Goals:
- Modifying external `github.com/eshu-hq/eshu-sdk` or retired in-tree `sdk/go/`.
- Retiring `vulnerability_nvd_window_cursors` or `vulnerability_ghsa_window_cursors` in this PR (they continue running unchanged; see Sunset / Retirement below).
- Editing Git collector delta sync (`go/internal/collector/githost/`) or projector delta baselines.
- Storing unbounded raw cloud resource bodies or IAM policies in freshness trigger rows.

## Candidate Designs Considered

### Storage & Fencing Model

| Criterion | Candidate A: Timestamp `GREATEST` upsert (NVD/GHSA pattern) | Candidate B: Explicit `cas_version` fencing on `collector_scope_cursors` (Chosen) |
| --- | --- | --- |
| Opaque ETags / digests / K8s RVs | Fails: opaque tokens have no total order; late stale claim can overwrite newer ETag | Safe: `WHERE cas_version = $expected` rejects stale writes regardless of token format |
| Single owner per state | One table per collector family (sprawl) | Single table keyed by `(collector_instance_id, collector_kind, scope_id)` |
| Concurrent claim race | Last writer wins for non-monotonic fields | First committer increments `cas_version`; late committer observes `ErrCASConflict` and cannot regress cursor |
| Index / write footprint | 1 PK per bespoke table | 1 PK index total, zero secondary indexes, zero triggers |

Candidate B wins because ETags, registry digests, and Kubernetes resource versions are opaque strings, not monotonic integers.

### Wire Boundary (`collector-sdk/v1alpha1` & `v1alpha3` Compatibility)

| Criterion | Candidate A: Bump SDK major/minor protocol in `eshu-sdk` first | Candidate B: Additive `Request.Config["host_scope_cursor"]` + host-decoded `"cursor"` JSON field (Chosen) |
| --- | --- | --- |
| Backward compatibility with existing `v1alpha1`/`v1alpha3` satellites | Blocked on external SDK release & all satellite rebuilds | Zero break: omitted on cursor miss; `PagedRunner` (`ProcessRunner`/`OCIRunner`) decodes `"cursor"` on both single-shot `v1alpha1` and final-page `v1alpha3` results |
| Precedent in `extensionhost` | None | Exact mirror of `HostDerivedTargetKey`, `HostMintedGitHubTokenKey`, and `pagedWireResult.Page` (`pagination.go`) |
| Strict validation (`DisallowUnknownFields`) | Requires SDK struct edit | Host wire wrapper decodes `"cursor"` strictly and rejects unknown fields |

Candidate B wins because it matches `extensionhost`'s proven additive rollout pattern without requiring a breaking `eshu-sdk` wire protocol bump (core `go/go.mod` pins `eshu-sdk/collector v0.4.1`, while external satellites remain on published `v0.3.0`). Note: `checkPageEnvelope` enforces `collector-sdk/v1alpha3` only when a `page` envelope is present; single-shot `v1alpha1` satellites may emit `"cursor"` without bumping `sdkProtocol` (pinned by `TestScopeCursorV1Alpha1WireAndLifecycle`).

## Detailed Design

### 1. Postgres Schema (`go/internal/storage/postgres/migrations/001_baseline.sql`)

New migration `go/internal/storage/postgres/migrations/001_baseline.sql` (DDL-only, no backfill, non-public-only so isolated schema tests apply it):

```sql
CREATE TABLE IF NOT EXISTS collector_scope_cursors (
    collector_instance_id TEXT NOT NULL,
    collector_kind TEXT NOT NULL,
    scope_id TEXT NOT NULL,
    cursor_value TEXT NOT NULL DEFAULT '',
    etag TEXT NOT NULL DEFAULT '',
    serial TEXT NOT NULL DEFAULT '',
    watermark_at TIMESTAMPTZ NULL,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    cas_version BIGINT NOT NULL DEFAULT 1,
    last_generation_id TEXT NOT NULL DEFAULT '',
    last_outcome TEXT NOT NULL DEFAULT 'complete',
    updated_at TIMESTAMPTZ NOT NULL,
    last_unchanged_at TIMESTAMPTZ NULL,
    PRIMARY KEY (collector_instance_id, collector_kind, scope_id),
    CONSTRAINT collector_scope_cursors_instance_nonempty CHECK (btrim(collector_instance_id) <> ''),
    CONSTRAINT collector_scope_cursors_kind_nonempty CHECK (btrim(collector_kind) <> ''),
    CONSTRAINT collector_scope_cursors_scope_nonempty CHECK (btrim(scope_id) <> ''),
    CONSTRAINT collector_scope_cursors_cas_version_positive CHECK (cas_version >= 1),
    CONSTRAINT collector_scope_cursors_cursor_value_bound CHECK (octet_length(cursor_value) <= 4096),
    CONSTRAINT collector_scope_cursors_etag_bound CHECK (octet_length(etag) <= 512),
    CONSTRAINT collector_scope_cursors_serial_bound CHECK (octet_length(serial) <= 256),
    CONSTRAINT collector_scope_cursors_generation_bound CHECK (octet_length(last_generation_id) <= 512),
    CONSTRAINT collector_scope_cursors_metadata_object CHECK (
        jsonb_typeof(metadata) = 'object' AND octet_length(metadata::text) <= 4224
    ),
    CONSTRAINT collector_scope_cursors_outcome_valid CHECK (
        last_outcome IN ('complete', 'partial', 'unchanged')
    )
);
```

Index doctrine:
- Primary key `(collector_instance_id, collector_kind, scope_id)` serves both `GetCursor` (`Index Scan` / `Index Only Scan`) and `CompareAndAdvance` / `RecordUnchangedCheck` point updates.
- Zero secondary indexes, zero row triggers, zero background maintenance loops.

### 2. Store Package (`go/internal/storage/postgres/collectorcursor/`)

Types and operations:
- `Key{CollectorInstanceID, CollectorKind, ScopeID}`
- `Cursor`: stored snapshot (`Key`, `CursorValue`, `ETag`, `Serial`, `WatermarkAt *time.Time`, `Metadata map[string]string`, `CASVersion int64`, `LastGenerationID`, `LastOutcome`, `UpdatedAt`, `LastUnchangedAt *time.Time`).
- `Update`: bounded candidate cursor update (`CursorValue`, `ETag`, `Serial`, `WatermarkAt *time.Time`, `Metadata map[string]string`, `GenerationID`, `Outcome`, `ObservedAt`).
- `ErrCASConflict`: sentinel error returned when `expectedVersion` does not match the current row (or an insert races with a concurrent insert).
- `Store.GetCursor(ctx, key) (Cursor, bool, error)`: returns `(Cursor{}, false, nil)` when absent; returns wrapped DB errors without fabricating an empty cursor.
- `CompareAndAdvance(ctx, exec, key, expectedVersion int64, update Update) (int64, error)`:
  - Uses `ExecContext` + `RowsAffected()` (matching `collector.CommitExecutor` without widening the interface):
  - When `expectedVersion == 0`: executes `INSERT ... VALUES (..., 1, ...) ON CONFLICT (collector_instance_id, collector_kind, scope_id) DO NOTHING`. `RowsAffected() == 0` returns `ErrCASConflict`; `1` returns version `1`.
  - When `expectedVersion > 0`: executes `UPDATE ... SET ..., cas_version = cas_version + 1, updated_at = GREATEST(updated_at, $updated_at) WHERE collector_instance_id = $1 AND collector_kind = $2 AND scope_id = $3 AND cas_version = $expected`. `RowsAffected() == 0` returns `ErrCASConflict`; `1` returns `expectedVersion + 1`.
- `TouchUnchanged(ctx, exec, key, expectedVersion int64, generationID string, observedAt time.Time) (int64, error)`:
  - Requires `expectedVersion >= 1`. Executes `UPDATE ... SET last_unchanged_at = GREATEST(COALESCE(last_unchanged_at, $observed_at), $observed_at), last_generation_id = $gen, last_outcome = 'unchanged' WHERE collector_instance_id = $1 AND collector_kind = $2 AND scope_id = $3 AND cas_version = $expected`. Leaves `cas_version` unchanged so benign unchanged checks never conflict with concurrent data-advancing claims; `RowsAffected() == 0` returns `ErrCASConflict`.
- `CompareAndAdvanceWriter(...) collector.GenerationStateWriter`: wraps `CompareAndAdvance` so it runs inside `IngestionStore`'s open commit transaction.

### 3. Transactional Commit Coupling & Unchanged Fast Path

```mermaid
flowchart LR
    CS["ClaimedService.runOnce"] --> NH["extensionhost.Source.NextClaimed"]
    NH -->|"1. GetCursor"| PG[("collector_scope_cursors")]
    NH -->|"2. Inject host_scope_cursor"| SAT["Satellite Process / OCI"]
    SAT -->|"3a. complete/partial + cursor"| COMMIT["IngestionStore.CommitClaimedScopeGenerationWithState"]
    COMMIT -->|"Single TX: claim fence + facts + StateWriter(CompareAndAdvance) + projector enqueue"| PG
    SAT -->|"3b. unchanged (0 facts) + optional cursor"| UNCH["IngestionStore.CommitClaimedUnchangedState"]
    UNCH -->|"Lightweight TX: claim fence + StateWriter (0 facts, 0 scope_generations, 0 projector work)"| PG
    SAT -->|"3c. retryable/terminal/error"| FAIL["No StateWriter; cursor untouched"]
```

Key invariants:
1. **Atomic fact + cursor commit (`complete` / `partial`):** `StateWriter` runs inside `CommitClaimedScopeGenerationWithState`, after `HeartbeatClaim`/`ClaimPlaneFence`, `upsertScopeGeneration`, `upsertStreamingFacts`, and `refuseDestructiveSuccessor`, and before `tx.Commit()`. If any step fails or rolls back, the cursor never advances.
2. **Claim-fenced unchanged short-circuit (`unchanged`):** `collector.UnchangedStateClaimedCommitter` (`CommitClaimedUnchangedState(ctx, mutation, scopeValue, generation, stateWriter)`) runs in `ClaimedService` when `collected.Unchanged && collected.StateWriter != nil`. It verifies the active claim fence (`HeartbeatClaim` or `ClaimPlaneFence`) in a short transaction, executes `stateWriter`, and commits — writing **zero** `fact_records`, **zero** `scope_generations`, and enqueuing **zero** projector work items. If `collected.Unchanged && collected.StateWriter == nil`, `ClaimedService` keeps its exact existing zero-DB-write path.
3. **NVD & GHSA preservation:** `nvd_window_cursor.go` and `ghsa_window_cursor.go` remain untouched; `chainStateWriters` composes generic cursor updates after existing policy/carry writers without replacing them.
4. **Static config guard:** `extensionhost.NewSource` fails closed if static `Config.Config` defines `host_scope_cursor` while `ScopeCursorStore` is wired.

### 4. Wire Contract & Bounds (`extensionhost`)

Host -> Satellite (`Request.Config["host_scope_cursor"]`, omitted when no cursor exists):
```json
{
  "cursor_value": "opaque-token",
  "etag": "W/\"abc123\"",
  "serial": "42",
  "watermark_at": "2026-12-26T18:00:00Z",
  "metadata": {
    "checkpoint_mode": "conditional_etag"
  },
  "cas_version": 3,
  "updated_at": "2026-12-26T18:00:00Z"
}
```

Satellite -> Host (optional additive top-level `"cursor"` field alongside `sdkcollector.Result`):
```json
{
  "protocol_version": "collector-sdk/v1alpha3",
  "state": "unchanged",
  "claim": { "...": "..." },
  "generation": { "id": "gen-2", "observed_at": "2026-12-26T19:00:00Z", "freshness_hint": "W/\"abc123\"" },
  "statuses": [{ "class": "progress", "fact_count": 0 }],
  "cursor": {
    "etag": "W/\"abc123\"",
    "hold": false
  }
}
```

Host validation bounds (breach fails claim terminal `FailureClassInvalidResult` before commit):
- `cursor_value`: <= 4096 bytes, no NUL bytes (`\x00`)
- `etag`: <= 512 bytes, no CR/LF/NUL bytes
- `serial`: <= 256 bytes, no CR/LF/NUL bytes
- `watermark_at`: optional RFC3339 timestamp
- `metadata`: optional `map[string]string`, <= 16 entries, key <= 64 bytes, value <= 256 bytes, serialized JSON <= 4096 bytes, no NUL bytes
- When `hold` is false: at least one of `cursor_value`, `etag`, `serial`, or `watermark_at` must be non-empty.
- On paged responses (`collectPages`): `"cursor"` may appear only on the final page (`Page == nil || !Page.More`); emitting `"cursor"` on an intermediate page fails terminal `FailureClassInvalidResult`.

### 5. Telemetry (`eshu_dp_collector_cursor_decisions_total`)

Registered in `go/internal/telemetry/instruments_collector_cursor.go` and wired in `instruments.go`:
- Metric: `eshu_dp_collector_cursor_decisions_total` (`Int64Counter`)
- Labels (strictly closed and bounded — zero scope IDs, ETags, cursors, or instance IDs):
  - `collector_kind`: normalized via closed `scope.AllCollectorKinds()` (`other` fallback)
  - `outcome`: closed set:
    - `injected`: stored cursor loaded and injected into `Request.Config["host_scope_cursor"]`
    - `miss`: no stored cursor found for scope on this claim
    - `advanced`: cursor `CompareAndAdvance` writer armed/committed with facts or rotated metadata
    - `unchanged_short_circuit`: satellite returned `unchanged` with zero facts and cursor validated/touched
    - `held`: satellite set `cursor.hold=true` or cursor held without advance
    - `cas_conflict`: `CompareAndAdvance` detected stale `cas_version`
    - `invalid_cursor`: satellite returned malformed/oversized cursor payload (terminal rejection)
    - `other`: fallback

### 6. Delta-Aware Live Infrastructure Freshness Contracts

#### AWS Config / CloudTrail (`go/internal/runtime/freshness/aws/`)
- Additive fields on `Trigger`:
  - `DeltaAction DeltaAction` (`""`, `"upsert"`, `"delete"`, `"unknown"`): derived from AWS Config `configurationItem.configurationItemStatus` (`OK` / `ResourceDiscovered` -> `upsert`; `ResourceDeleted` / `ResourceDeletedNotRecorded` -> `delete`) and CloudTrail delete/create/update verbs (conservative: unknown CloudTrail verbs default to `DeltaActionUnknown` so full slice scan backstop applies).
  - `ResourceARN string` (bounded <= 512 bytes, from `configurationItem.ARN` when present).
  - `ChangeMarker string` (bounded <= 256 bytes, from `configurationItem.configurationStateId` or `configurationItemMD5Hash`, falling back to `EventID`).
- Bounded delta coalescing (`ResourceDeltaBatch`):
  - Coalesces multiple triggers sharing one `FreshnessKey` (`account:region:service`) into a deduplicated list of `ResourceDeltaHint` entries capped at `MaxCoalescedResourceDeltas = 64`.
  - If any event lacks a `ResourceID`, has `DeltaActionUnknown`, or distinct resources exceed 64, sets `RequiresFullSliceScan = true` and clears partial hints so collectors never silently miss a change.
  - Scheduled full slice reconciliation remains the authoritative backstop (`ReconciliationModeFullBackstop` vs `ReconciliationModeResourceDelta`).

#### GCP Cloud Asset Inventory (`go/internal/runtime/freshness/gcp/freshness/`)
- Additive fields on `Trigger`:
  - `AssetName string` (bounded <= 512 bytes, from `caiAsset.Name`, e.g. `//compute.googleapis.com/projects/p/zones/z/instances/i`).
  - `DeltaAction DeltaAction` (`"upsert"` when `!feed.Deleted`, `"delete"` when `feed.Deleted`).
  - `ChangeMarker string` (bounded <= 256 bytes, from `window.startTime` / `asset.updateTime` RFC3339 or `messageId`).
  - Raw `resource.data` and IAM policy blobs remain strictly excluded.
- Bounded delta coalescing (`ResourceDeltaBatch`, `MaxCoalescedResourceDeltas = 64`) with identical overflow / missing-identity fallback to `RequiresFullSliceScan = true`.

#### Kubernetes Watch Checkpoints (retired in-tree package; design record only)
- New package defining:
  - `WatchCheckpoint`: `ClusterScopeID`, `Namespace`, `GroupVersionResource`, `ResourceVersion` (bounded <= 128 bytes), `BookmarkAt`, `LastFullReconcileAt`, `MaxDeltaAge` (default `1h`).
  - `WatchDeltaEvent`: `Action` (`added`, `modified`, `deleted`, `bookmark`), `GVR`, `Namespace`, `Name`, `UID`, `ResourceVersion`, `ObservedAt`.
  - `WatchDeltaBatch`: bounded coalescing (`MaxCoalescedWatchDeltas = 256`) keyed by object UID (latest `resourceVersion` wins; `deleted` tombstone wins over prior `added`/`modified`; `410 Gone` / empty RV / overflow / elapsed time past `MaxDeltaAge` sets `RequiresFullRelist = true`).
  - Bidirectional conversion between `WatchCheckpoint` and `collector_scope_cursors` (`cursor_value = ResourceVersion`, `serial = ResourceVersion`, `metadata` carries `gvr`, `namespace`, `mode`, `last_full_reconcile_at`).

## Sunset / Retirement Contract

- No dual-write or shadow table is introduced for NVD/GHSA. `vulnerability_nvd_window_cursors` and `vulnerability_ghsa_window_cursors` stay owned by their existing vulnerability planners/policies until a future dedicated migration issue consolidates monotonic window cursors onto `collector_scope_cursors` (sunset trigger: both NVD and GHSA planners read `collector_scope_cursors` directly and zero production references remain to the two legacy tables).
- No feature flag or env var is required to enable `collector_scope_cursors`: satellites opt in incrementally by reading `config["host_scope_cursor"]` and emitting `"cursor"` / `state: "unchanged"`. Satellites that do not opt in incur at most one indexed PK miss per claim and see byte-identical requests and commit behavior.

## Out-of-Tree Satellite Adoption Checklist (Deferred to External Satellite Repos)

Each external satellite collector repository can adopt conditional polling independently without waiting on a core Eshu protocol bump:

| Collector kind | Upstream conditional token | Recommended `collector_scope_cursors` fields | Unchanged condition | Full-reconcile backstop |
| --- | --- | --- | --- | --- |
| `terraform_state` | State `serial` + `lineage` / object ETag | `serial`, `etag`, `metadata.lineage` | Same `(lineage, serial)` or HTTP 304 | Lineage change or periodic full reconcile |
| `security_alert` | HTTP `ETag` / `If-Modified-Since` / `updated_after` | `etag`, `watermark_at` | HTTP 304 or zero alerts after `watermark_at` | Daily full sweep for alert dismissals |
| `oci_registry` | Repository/tag list `ETag` + index digest | `etag`, `cursor_value` (digest) | HTTP 304 or identical manifest digest | Periodic tag-reconciliation sweep |
| `package_registry` | Registry `ETag` / serial / version index hash | `etag`, `serial` | HTTP 304 or unchanged package serial | Periodic full index refresh |
| `sbom_attestation` | Artifact digest / attestation bundle ETag | `etag`, `cursor_value` (digest) | Digest/ETag unchanged | Periodic full verification |
| `documentation` | Tree/page revision hash or HTTP ETag | `etag`, `cursor_value` | Revision/ETag unchanged | Scheduled full tree reconcile |
| `grafana` | Dashboard version / folder `ETag` / `updated` | `etag`, `watermark_at` | HTTP 304 or max dashboard version unchanged | Scheduled full dashboard sweep |
| `vault_live` | Mount table hash / secret metadata version | `cursor_value`, `serial` | Mount hash + metadata versions unchanged | Scheduled full mount audit |
| `jira` | `updated >= watermark_at` JQL watermark | `watermark_at`, `cursor_value` | Zero issues updated since `watermark_at` | Periodic full project reconcile for deletes |
| `pagerduty` | Incident `since` watermark / service ETag | `watermark_at`, `etag` | Zero incident updates since `watermark_at` | Periodic open-incident sweep |
| `kubernetes_live` | Informer/Watch `resourceVersion` + bookmark | `cursor_value` (`rv`), `serial` (`rv`), `metadata` | Bookmark-only watch window (`0` delta events) | `410 Gone` or `MaxDeltaAge` full relist |
| `aws` / `gcp` | Config `configurationStateId` / CAI `asset.name` | Freshness `ResourceDeltaBatch` + optional scope cursor | Zero changed assets in delta window | Scheduled full slice reconciliation |

Adoption steps per external satellite repository:
1. Read optional `request.Config["host_scope_cursor"]` if present (`etag`, `cursor_value`, `serial`, `watermark_at`, `metadata`, `cas_version`).
2. Issue conditional upstream fetch (`If-None-Match`, `If-Modified-Since`, `serial` comparison, `updated >= watermark`, or watch from `resourceVersion`).
3. If upstream confirms no changes: emit `state: "unchanged"`, `facts: []`, `statuses: [{"class":"progress","fact_count":0}]`, and optional `"cursor"` (if token rotated, e.g., refreshed weak ETag or watch bookmark).
4. If upstream has changes: emit `state: "complete"` (or `"partial"`), emit facts, and attach `"cursor"` on the final page with the new bounded cursor fields. For full-snapshot replacement satellites (where `partial` or degraded `complete` commits a replacement generation), emit an unconfirmed sentinel advance (`{"cursor_value": "<collector>-unconfirmed", "hold": false}` clearing `etag`, `serial`, `watermark_at`, and `metadata`) rather than `"hold": true`, so a subsequent recovered clean claim cannot falsely short-circuit to `unchanged` against a degraded generation. Reserve `"hold": true` strictly for non-superseding outcomes where no generation replaces the clean active snapshot.
5. Run satellite conformance tests verifying first-claim advance, unchanged zero-fact short-circuit, and failure cursor hold.

## Arbiter-Eshu Binding Rulings (Recorded)

`arbiter-eshu` approved this design with the following binding amendments, all incorporated above and enforced in Wave 1–2:

1. **Postgres DDL (`postgres-rigor`):** `go/internal/storage/postgres/migrations/001_baseline.sql` is DDL-only (`CREATE TABLE IF NOT EXISTS`), non-`PublicOnly`, zero secondary indexes, zero triggers, with non-blank PK checks, `octet_length(last_generation_id) <= 512`, and `octet_length(metadata::text) <= 4224` (headroom over the 4096-byte Go compact JSON wire cap for PostgreSQL `jsonb_out` spacing). `CompareAndAdvance` and `TouchUnchanged` use `ExecContext` + `RowsAffected()` without widening `collector.CommitExecutor`.
2. **Concurrency & CAS Lease Semantics (`concurrency-deadlock-rigor`):**
   - `ResultComplete`/`ResultPartial` `ErrCASConflict` rolls back the ingestion transaction and fails the claim retryable via `collectorcursor.CASConflictError` (wrapping `ErrCASConflict` with `TerminalFailure() == false` and no custom `FailureClass()`, so `ClaimedService` records the common `commit_failure` class without introducing an unregistered `FailureClass*` constant against external `eshu-sdk`, while `eshu_dp_collector_cursor_decisions_total{outcome="cas_conflict"}` explicitly counts the CAS conflict).
   - `ResultUnchanged` with armed cursor state runs through `collector.UnchangedStateClaimedCommitter` (`CommitClaimedUnchangedState`): verifies `HeartbeatClaim` (in-tree) or `beginClaimFence` + `checkDeadline` + `afterCommit`/`finish` (split claim plane, intentionally omitting `generation_commit_fences` because zero `scope_generations` row is written), writes zero facts/generations/projector items. `TouchUnchanged` leaves `cas_version` unchanged; rotated tokens or `expectedVersion == 0` use `CompareAndAdvance`; CAS conflict on `ResultUnchanged` holds `v+1` untouched, emits `cas_conflict` telemetry, and completes cleanly.
   - Freshness-hint skip seeding: `CommitDisposition` distinguishes freshness-hint skip from `finalized_generation_replay`; `CollectedGeneration.FreshnessSkipStateWriter` runs through `CommitClaimedUnchangedState` on freshness-hint skip only (never on `finalized_generation_replay` or `CommitDispositionRefused`), preserving existing `StateWriter` invariants for NVD/GHSA/awscarry.
3. **Wire Contract (`contract-rigor`):** `Request.Config["host_scope_cursor"]` fails closed at `NewSource` if statically configured, omits on cursor miss, and fails retryable on `GetCursor` store errors. Top-level additive `"cursor"` decodes strictly in `decodePagedSDKResult` (final page only, rejected on `retryable`/`terminal` and intermediate pages); legacy single-call `decodeSDKResult` fails closed on `"cursor"`; no auto-writes from `Generation.FreshnessHint`. Zero edits to external `eshu-sdk` or retired `sdk/go/`.
4. **Out-of-Tree Satellite Rollout `DEFER` & Delta Contracts:** Per-satellite updates for all 13 external collector families are explicitly **DEFERRED** to tracked per-satellite follow-up issues using the adoption checklist above. AWS/GCP `ResourceDeltaBatch` (`MaxCoalescedResourceDeltas = 64`) rejects mixed `FreshnessKey` inputs and sets `RequiresFullSliceScan = true` with `Hints = nil` on overflow, missing resource ID, unknown action/verb, or same-timestamp action conflict. Kubernetes `WatchDeltaBatch` (`MaxCoalescedWatchDeltas = 256`, `MaxDeltaAge = 1h`) coalesces by watch stream arrival order (never lexicographical `resourceVersion` comparison) and sets `RequiresFullRelist = true` with `Events = nil` on `410 Gone`, empty RV, missing UID, overflow, post-delete re-add of the same UID, or backstop age expiry.
