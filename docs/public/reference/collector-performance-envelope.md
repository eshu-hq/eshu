# Collector Performance Envelope

This page defines Eshu's per-collector conditional polling, durable scope-cursor, and live-infrastructure delta-intake contracts. Together they reduce redundant upstream fetches and zero-change projection churn while keeping scheduled full reconciliation as the authoritative backstop.

Related references:

- [Local Performance Envelope](local-performance-envelope.md) covers laptop-scale query and startup profiles, scale-lab SLO targets, and Postgres/reducer scaling boundaries.
- [Incremental Freshness Model](incremental-freshness-model.md) describes freshness-hint deduplication, git projected-commit delta sync, generation lifecycle promotion, and changed-since queries.
- [Ingestion And Collector Metrics](telemetry/metrics-ingestion-collectors.md) catalogs collector metrics, including `eshu_dp_collector_cursor_decisions_total`.
- [Collector Performance Envelope Gate](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/collector-performance-envelope.md) records per-collector emit microbenchmarks and the 896-repository git full-corpus gold points.

## How incremental contracts fit by collector family

| Mechanism | Collector scope | Role | Authoritative backstop |
| --- | --- | --- | --- |
| Chained projected-commit deltas and cached pre-scan v2 | `git` | Diffs `activeCommit..newRef` incrementally (`delta_incremental: true`) with a 50% cumulative growth valve and 32-hop chain cap, keeps webhook syncs off scheduled 24h/`graph_dirty` reconciles, reuses per-scope cached pre-scan v2, and verifies `delta_incremental` fail-closed with the Git satellite. | Periodic [Reconciliation Sweep](reconciliation-sweep.md) full snapshots. |
| Monotonic rolling-window cursors | `vulnerability_intelligence` (NVD and GHSA) | Tracks feed time windows in `vulnerability_nvd_window_cursors` and `vulnerability_ghsa_window_cursors`. | Existing NVD/GHSA planners and full-feed reconciliation. |
| Generic CAS-fenced scope cursors | Non-Git satellite collectors (`collector_scope_cursors`) | Stores opaque ETags, state serials, digests, watermarks, or watch checkpoints per `(collector_instance_id, collector_kind, scope_id)`. | Periodic full scope reconciliation per collector family. |
| Bounded live-infrastructure deltas | `aws`, `gcp`, `kubernetes_live` | Coalesces per-resource or per-UID change hints into bounded batches before falling back to a full slice scan or relist. | Scheduled full slice reconciliation or full cluster relist. |

Existing `vulnerability_nvd_window_cursors` and `vulnerability_ghsa_window_cursors` tables stay untouched and owned by their existing planners; generic scope cursors chain alongside them without replacing them.

## Git chained deltas, webhook fast lane, and incremental pre-scan

Hosted Git collection keeps PR-merge sync work proportional to changed files while preserving full-snapshot equivalence and periodic reconciliation as the authoritative backstop.

### Chained `activeCommit..newRef` deltas and chain bounds

Remote Git delta sync diffs the scope's last projected commit (`DeltaSyncBaseline.ActiveCommitSHA`, never the local checkout `HEAD`) against the fetched remote ref (`git diff --name-status -z --find-renames activeCommit newRef`). Each delta repository fact records `delta_incremental: true`, the `#7319` fence commit (`delta_baseline_commit_sha`), and the newest activated full generation's commit (`delta_union_base_commit_sha`).

- **Delete-only commits:** when a delta only removes paths (`len(FileTargets) == 0`), the snapshot parses zero files (`FileCount = 0`), emits file and content tombstones for `DeletedRelativePaths`, preserves `.github/workflows` static image metadata and `CODEOWNERS`/`.gitmodules` candidates, and updates the warm pre-scan cache in place.
- **50% cumulative growth valve (`delta_exceeds_base_half`):** a metadata-only `git diff --name-only -z fullCommit newRef` compares cumulative touched paths since the union base against `fullCommit`'s `git ls-tree` file count; once touched paths reach 50% of the base, sync re-roots the chain with a full snapshot.
- **32-hop chain-depth cap (`delta_chain_depth_exceeded`):** once `DeltaChainDepth(scopeID)` reaches 32 hops since the newest activated full generation, sync takes a clean full snapshot to bound downstream overlay depth.
- **Baseline and branch fallbacks:** missing active or full baselines (`no_projected_baseline`, `no_projected_full`), unreachable commits (`baseline_unreachable`), baseline lookup errors (`baseline_lookup_error`), and default-branch changes (`default_branch_changed`) all fall back to full snapshots.

### Webhook fast-lane reconcile policy

Under the priority selector (`WebhookTriggerRepositorySelector` ahead of `NativeRepositorySelector`), `WebhookTriggerRepositorySelector` runs with its scheduled reconcile interval disabled (`Interval: 0`):

- **Scheduled 24-hour reconciles and `graph_dirty` recovery** stay owned by background `NativeRepositorySelector` sweeps so an arriving PR-merge webhook is not turned into a blocking inline full-repository re-parse.
- **Explicit operator reindex watermarks** (`POST /api/v0/admin/reindex`, both fleet `ReindexWatermark` and per-repository `RepositoryReindexWatermark`) remain honored on webhook-triggered scopes, and scopes with missing baselines or tripped chain bounds still take full snapshots.

### Cached incremental pre-scan v2 (`prescancache`)

Each repository scope maintains an atomic JSON cache under `<ReposDir>/.eshu-prescan-cache/<repo-key>.json` (`SchemaVersion = 2`) keyed by `ScopeID`, canonical `RepoRoot`, `GoModDigest` (with persisted nested `GoModRelPaths`), `ParserVersion` (`GenerationContentVersion()`), and `DiscoveryConfigDigest` (covering effective discovery rules and `shared.SourceReadCap()`). Fenced deltas require a strict non-empty `HeadCommitSHA` match, and cached entries track per-file `FileStat` (`Size`, `MtimeUnixNano`, and capped `SHA256`).

- **Warm fenced discovery skip:** when a fenced delta hits a valid v2 cache with `HasSymlinks == false`, no symlink targets, and no changed or deleted control files (`.gitignore`, `.eshuignore`, `go.mod`, `.eshu/*`, `CODEOWNERS`, `.gitmodules`), discovery skips the full-repository walk and `O(N)` `os.Stat` loops, resolves only `FileTargets`, reads only `<repoPath>/.github/workflows` for static workflow image evidence, and re-scans only changed files (plus same-directory `.kt`/`.kts` siblings on Kotlin changes or deletions and Go Pass 5 files in packages whose `InterfaceReturnsDigest` changed).
- **Automatic fallback and mtime healing:** any cache miss, key mismatch, control-file touch, or symlink falls back cleanly to full repository discovery and full pre-scan before rewriting the cache. Unfenced or fallback deltas check `(Size, MtimeUnixNano)` and heal mtime-only drift via capped SHA-256 without re-parsing.

### `githost`/`gitsatellite` incremental delta contract

The pure-Go core host (`go/internal/collector/githost`) drives the out-of-tree `eshu-collector-git-satellite` binary through `go/internal/collector/gitsatellite`:

- **Lazy readiness & capability observability:** `githost` verifies satellite readiness lazily only when a cycle has repositories to stream (keeping idle polls at zero satellite spawns), and `gitsatellite.Client.VerifyReadiness` parses and logs optional `capabilities` (`VersionInfo.HasCapability("incremental_delta")`, `incremental_delta_capable`).
- **Delta request and zero-walk scheduling:** `githost` diffs `activeCommit..newRef` under the 50% cumulative growth valve and 32-hop `DeltaChainDepthResolver` bound, forwards `delta_incremental` and `repos_dir` (used by the satellite for `.eshu-prescan-cache` reuse) over stdin JSON, and sizes delta repositories from `len(repo.FileTargets)` instead of walking the checkout with `countRepositoryFiles`.
- **Fail-closed stream verification:** when `req.DeltaIncremental` is true, `gitsatellite.Client.StreamRepository` aborts with `ErrMissingDeltaIncremental` if any streamed delta `repository` fact omits `delta_incremental: true`, preventing a mismatched satellite from committing a partial delta as cumulative.

## Generic scope cursor contract (`collector-sdk/v1alpha3`)

Durable per-scope cursor state lives in PostgreSQL table `collector_scope_cursors` (`go/internal/storage/postgres/collectorcursor`), keyed by `(collector_instance_id, collector_kind, scope_id)` with an explicit `cas_version` (`BIGINT >= 1`) fence. Explicit CAS fencing protects opaque tokens—such as HTTP ETags, Terraform state serials, registry digests, and Kubernetes `resourceVersion` values—that have no monotonic integer ordering.

Satellites opt in incrementally without waiting on an SDK protocol bump. Satellites that do not opt in see byte-identical requests on cursor miss and incur at most one indexed primary-key lookup per claim.

### Host-to-satellite request payload (`host_scope_cursor`)

When `extensionhost.Config.ScopeCursorStore` is wired:

- `extensionhost.NewSource` fails closed if static activation config defines `host_scope_cursor` (the error names only the key, never the configured value).
- Before launching a satellite, `extensionhost.Source` looks up the stored cursor for `(collector_instance_id, collector_kind, scope_id)`.
- On a miss, `host_scope_cursor` is omitted from `Request.Config`.
- On a store read error, the host wraps `ErrScopeCursorRead` (`HostFailureReasonScopeCursorRead = "scope_cursor_read_failed"`) and fails the claim retryable as `launch_failure` before launch.
- On a hit, the host injects the stored snapshot under `Request.Config["host_scope_cursor"]` (omitting empty optional fields):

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

### Satellite-to-host result object (`cursor`)

An opted-in satellite running under a `collector-sdk/v1alpha3` paged runner (`PagedRunner`) may attach an optional top-level `"cursor"` object alongside `sdkcollector.Result`:

```json
{
  "protocol_version": "collector-sdk/v1alpha3",
  "state": "unchanged",
  "claim": { "...": "..." },
  "generation": {
    "id": "gen-2",
    "observed_at": "2026-12-26T19:00:00Z",
    "freshness_hint": "W/\"abc123\""
  },
  "statuses": [{ "class": "progress", "fact_count": 0 }],
  "cursor": {
    "etag": "W/\"abc123\"",
    "hold": false
  }
}
```

Strict decode and placement rules:

- `decodePagedSDKResult` decodes `"cursor"` with `DisallowUnknownFields()` and `UseNumber()`.
- `"cursor"` is admitted only on the final page (`page == nil || !page.more`) of a `complete`, `partial`, or `unchanged` result.
- Emitting `"cursor"` on an intermediate page, on a `retryable` or `terminal` result, or over the legacy single-call `decodeSDKResult` path fails closed as terminal `invalid_result` (`FailureClassInvalidResult`) and records `outcome="invalid_cursor"`.
- Validation errors never echo raw satellite-supplied cursor bytes.

### Cursor field bounds and `hold` semantics

| Field | Wire rule and bound | Notes |
| --- | --- | --- |
| `cursor_value` | `<= 4096` bytes; no NUL (`\x00`) bytes | Opaque token (digest, revision, watch `resourceVersion`, pagination watermark). |
| `etag` | `<= 512` bytes; no CR, LF, or NUL bytes | HTTP `ETag` or object ETag for conditional `If-None-Match` fetches. |
| `serial` | `<= 256` bytes; no CR, LF, or NUL bytes | Monotonic or opaque state serial (Terraform state serial, registry serial, watch RV). |
| `watermark_at` | Optional RFC3339 timestamp; no CR, LF, or NUL bytes | Normalized to UTC on persistence and request injection. |
| `metadata` | Optional `map[string]string`; `<= 16` entries; key `1..64` bytes (no NUL); value `<= 256` bytes (no NUL); compact JSON `<= 4096` bytes | Bounded auxiliary fields (for example Terraform `lineage` or Kubernetes `gvr`/`namespace`). Postgres `collector_scope_cursors` CHECK allows `<= 4224` bytes of `metadata::text` to accommodate `jsonb_out` formatting spaces. |
| `hold` | Boolean (`true` or `false`) | When `true`, no advance fields (`cursor_value`, `etag`, `serial`, `watermark_at`, `metadata`) may be set; the host preserves the existing stored cursor without advancing. When `false`, at least one of `cursor_value`, `etag`, `serial`, or `watermark_at` must be non-empty. |

### Commit coupling and unchanged short-circuit

```mermaid
flowchart LR
    HOST["extensionhost.Source"] -->|"1. GetScopeCursor"| DB[("collector_scope_cursors")]
    HOST -->|"2. Request.Config[host_scope_cursor]"| SAT["Satellite (v1alpha3)"]
    SAT -->|"3a. complete/partial + cursor"| TX["CommitClaimedScopeGenerationWithState"]
    TX -->|"Single TX: claim fence + facts + CompareAndAdvance + projector enqueue"| DB
    SAT -->|"3b. unchanged (0 facts) + optional cursor"| UNCH["CommitClaimedUnchangedState"]
    UNCH -->|"Claim-fenced TX: TouchUnchanged or CompareAndAdvance (0 facts, 0 generations, 0 projector work)"| DB
    SAT -->|"3c. retryable / terminal / hold=true"| HOLD["Stored cursor untouched"]
```

- **`complete` or `partial` with `hold: false`:** `CompareAndAdvanceWriter` runs inside `IngestionStore.CommitClaimedScopeGenerationWithState` in the same transaction as the claim fence, `scope_generations` write, `fact_records` stream, and projector enqueue. If any step fails or `collectorcursor.ErrCASConflict` triggers (stale `cas_version`), the transaction rolls back, the cursor does not advance, and `ClaimedService` fails the claim retryable under `commit_failure`.
- **`unchanged` zero-fact short-circuit:** when a satellite confirms upstream state has not changed, it emits `state: "unchanged"` with zero facts. If cursor state needs recording (either touching `last_unchanged_at` via `TouchUnchanged`, which leaves `cas_version` unchanged, or seeding/rotating a token via `CompareAndAdvance`), `ClaimedService` runs `IngestionStore.CommitClaimedUnchangedState`. That short transaction verifies the active claim fence (`HeartbeatClaim` in-tree, or `beginClaimFence` + `checkDeadline` + `afterCommit`/`finish` on the split claim plane) and commits **zero** `fact_records`, **zero** `scope_generations`, and **zero** projector work items. On CAS conflict (`AllowCASConflictHold: true`), the newer stored cursor stays untouched and the unchanged claim completes cleanly. When no cursor exists and none is returned, `ClaimedService` keeps its zero-DB-write path.
- **Freshness-hint duplicate skip seeding:** `collector.CollectedGeneration.FreshnessSkipStateWriter` executes through `CommitClaimedUnchangedState` only when a normal commit is short-circuited by a freshness-hint match (`CommitDisposition.IsFreshnessSkip()`), never on finalized-generation replays (`IsFinalizedReplay()`) or refused commits (`CommitDispositionRefused`).
- **`hold: true` or failed claims:** `hold: true` leaves the stored cursor fields untouched (on `unchanged` with an existing cursor it still records `last_unchanged_at` under `TouchUnchanged`, and emits `outcome="held"`). Retryable, terminal, and host-rejected claims execute no cursor write.

## Live-infrastructure delta-intake contracts

AWS, GCP, and Kubernetes coordinator freshness packages add bounded delta contracts so high-churn cloud and cluster workloads avoid rescanning entire slices on single-resource changes while keeping full reconciliation authoritative.

| Family | Coordinator package | Delta identity and bounds | Fail-safe fallback (`RequiresFullSliceScan` / `RequiresFullRelist`) | Authoritative backstop |
| --- | --- | --- | --- | --- |
| `aws` | `go/internal/coordinator/aws/freshness` | `Trigger` carries `DeltaAction` (`upsert`, `delete`, `unknown`), `ResourceARN` (`<= 512` bytes), and `ChangeMarker` (`<= 256` bytes). `CoalesceResourceDeltas` caps `ResourceDeltaBatch.Hints` at `MaxCoalescedResourceDeltas = 64` distinct `(ResourceType, ResourceID)` pairs per `FreshnessKey`. Raw AWS Config bodies are excluded. | Sets `Mode = full_backstop`, `RequiresFullSliceScan = true`, `Hints = nil` on `missing_resource_id`, `unknown_delta_action`, `conflicting_action_same_timestamp`, or `delta_hint_limit_exceeded`. | Scheduled full slice scan. |
| `gcp` | `go/internal/coordinator/gcp/freshness` | `Trigger` carries `AssetName` (`<= 512` bytes), `DeltaAction` (`upsert`, `delete`, `unknown`), and `ChangeMarker` (`<= 256` bytes). `CoalesceResourceDeltas` caps `ResourceDeltaBatch.Hints` at `MaxCoalescedResourceDeltas = 64` distinct `(AssetType, AssetName)` pairs per `FreshnessKey`. Raw CAI `resource.data` and IAM policy blobs are excluded. | Sets `Mode = full_backstop`, `RequiresFullSliceScan = true`, `Hints = nil` on `missing_asset_name`, `unknown_delta_action`, `conflicting_action_same_timestamp`, or `delta_hint_limit_exceeded`. | Scheduled full slice scan. |
| `kubernetes_live` | `go/internal/coordinator/kubernetes/freshness` | `WatchCheckpoint` tracks opaque `ResourceVersion` (`<= 128` bytes, never lexicographically compared or parsed as an integer), `BookmarkAt`, `LastFullReconcileAt`, and `MaxDeltaAge` (default `1h`). `CoalesceWatchDeltas` coalesces `added`/`modified`/`deleted`/`bookmark` events in stream arrival order keyed by object UID up to `MaxCoalescedWatchDeltas = 256` distinct UIDs, with bidirectional conversion to `collector_scope_cursors` (`ToScopeCursorSnapshot` / `WatchCheckpointFromScopeCursor`). | Sets `Mode = full_relist`, `RequiresFullRelist = true`, `Events = nil`, and empty `LatestResourceVersion` on `watch_expired` (`410 Gone`), `empty_resource_version`, `missing_last_full_reconcile_at`, `max_delta_age_exceeded`, `empty_event_resource_version`, `missing_object_uid`, `watch_delta_limit_exceeded`, `post_delete_readd`, or `post_delete_modify`. | Full cluster relist at `MaxDeltaAge` (`1h` default) or on any relist trigger. |

## Operator signal (`eshu_dp_collector_cursor_decisions_total`)

Generic scope-cursor decisions emit one counter (`go/internal/telemetry/instruments_collector_cursor.go`):

- **Metric:** `eshu_dp_collector_cursor_decisions_total`
- **Labels (strictly closed and bounded):**
  - `collector_kind`: normalized via `scope.AllCollectorKinds()` with `other` fallback.
  - `outcome`: one of `injected`, `miss`, `advanced`, `unchanged_short_circuit`, `held`, `cas_conflict`, `invalid_cursor`, or `other`.
- **Cardinality rule:** `scope_id`, `collector_instance_id`, `etag`, `cursor_value`, and `generation_id` never become metric labels.

See [Ingestion And Collector Metrics](telemetry/metrics-ingestion-collectors.md#generic-collector-scope-cursors) for the catalog entry and sibling collector signals.

## Per-collector adoption matrix

Each non-Git collector family adopts conditional polling or bounded delta intake independently in its satellite repository against the core contracts above:

| Collector kind | Upstream conditional token | Recommended cursor or delta fields | Unchanged or delta condition | Full-reconcile backstop |
| --- | --- | --- | --- | --- |
| `terraform_state` | State `serial` + `lineage`, or object ETag | `serial`, `etag`, `metadata.lineage` | Same `(lineage, serial)` or HTTP 304 | Lineage change or periodic full reconcile |
| `security_alert` | HTTP `ETag`, `If-Modified-Since`, or `updated_after` | `etag`, `watermark_at` | HTTP 304 or zero alerts after `watermark_at` | Daily full sweep for alert dismissals |
| `oci_registry` | Repository/tag list `ETag` and index digest | `etag`, `cursor_value` (digest) | HTTP 304 or identical manifest digest | Periodic tag-reconciliation sweep |
| `package_registry` | Registry `ETag`, serial, or version index hash | `etag`, `serial` | HTTP 304 or unchanged package serial | Periodic full index refresh |
| `sbom_attestation` | Artifact digest or attestation bundle ETag | `etag`, `cursor_value` (digest) | Digest and ETag unchanged | Periodic full verification |
| `documentation` | Tree/page revision hash or HTTP ETag | `etag`, `cursor_value` | Revision or ETag unchanged | Scheduled full tree reconcile |
| `grafana` | Dashboard version, folder `ETag`, or `updated` watermark | `etag`, `watermark_at` | HTTP 304 or max dashboard version unchanged | Scheduled full dashboard sweep |
| `vault_live` | Mount table hash and secret metadata version | `cursor_value`, `serial` | Mount hash and metadata versions unchanged | Scheduled full mount audit |
| `jira` | `updated >= watermark_at` JQL watermark | `watermark_at`, `cursor_value` | Zero issues updated since `watermark_at` | Periodic full project reconcile for deletes |
| `pagerduty` | Incident `since` watermark or service ETag | `watermark_at`, `etag` | Zero incident updates since `watermark_at` | Periodic open-incident sweep |
| `kubernetes_live` | Watch `resourceVersion` and bookmark | `WatchCheckpoint` mapped via `cursor_value`, `serial`, `metadata` (`gvr`, `namespace`, `mode`, `last_full_reconcile_at`, `max_delta_age`) | Bookmark-only watch window (`0` delta events) or bounded `WatchDeltaBatch` (`<= 256` UIDs) | `410 Gone`, anomaly, overflow, or `MaxDeltaAge` (`1h` default) full relist |
| `aws` | AWS Config `configurationStateId` / `configurationItemMD5Hash` / `ARN` and CloudTrail event metadata | `aws/freshness.ResourceDeltaBatch` (`<= 64` hints) plus optional `collector_scope_cursors` token | Bounded per-resource upsert/delete batch (`RequiresFullSliceScan = false`) or conditional cursor unchanged | Scheduled full slice scan and fail-safe `full_backstop` |
| `gcp` | CAI `asset.name`, `deleted`, and `window.startTime` / `asset.updateTime` | `gcp/freshness.ResourceDeltaBatch` (`<= 64` hints) plus optional `collector_scope_cursors` token | Bounded per-asset upsert/delete batch (`RequiresFullSliceScan = false`) or conditional cursor unchanged | Scheduled full slice scan and fail-safe `full_backstop` |

## Out-of-tree satellite rollout checklist

External satellite collector repositories roll out conditional polling and delta intake independently without changing core Eshu protocol versions:

1. **Read optional cursor config:** inspect `request.Config["host_scope_cursor"]` when present (`cursor_value`, `etag`, `serial`, `watermark_at`, `metadata`, `cas_version`, `updated_at`). Treat absence as a cold full poll.
2. **Issue conditional upstream fetch:** send `If-None-Match`, `If-Modified-Since`, `serial`/`lineage` check, `updated >= watermark_at` query, or Kubernetes watch from `resourceVersion`.
3. **Short-circuit unchanged scopes:** when upstream confirms no change, emit `state: "unchanged"`, `facts: []`, `statuses: [{"class": "progress", "fact_count": 0}]`, and an optional final-page `"cursor"` object if the upstream token rotated (for example a refreshed ETag or watch bookmark).
4. **Advance, invalidate, or hold on changed scopes:** on `complete` or `partial` results, attach `"cursor"` only on the final page (`page == nil || !page.more`) within the documented byte and metadata bounds. For full-snapshot satellites whose `partial` or degraded `complete` result commits a replacement generation, emit an unconfirmed sentinel advance (`{"cursor_value": "<collector>-unconfirmed", "hold": false}` with `etag`, `serial`, `watermark_at`, and `metadata` cleared) so the next recovered clean claim heals the snapshot instead of short-circuiting to `unchanged` against a stale cursor. Reserve `"cursor": {"hold": true}` (with no advance fields) for non-superseding outcomes where no generation replaces the clean active snapshot. Never emit `"cursor"` on intermediate pages or on `retryable`/`terminal` results.
5. **Verify conformance before rollout:** add satellite tests covering first-claim advance, unchanged zero-fact short-circuit, cursor hold on `hold: true` and failure results, and fallback to the collector's full-reconcile backstop.

## Related references

- [Local Performance Envelope](local-performance-envelope.md)
- [Incremental Freshness Model](incremental-freshness-model.md)
- [Reconciliation Sweep](reconciliation-sweep.md)
- [Ingestion And Collector Metrics](telemetry/metrics-ingestion-collectors.md#generic-collector-scope-cursors)
- [Collector Authoring](../guides/collector-authoring.md)
- [Collector Performance Envelope Gate](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/collector-performance-envelope.md)
