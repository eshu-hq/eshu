# GCP Freshness Triggers

## Purpose

`internal/runtime/freshness/gcp/freshness` defines the normalized GCP freshness
trigger contract for Cloud Asset Inventory (CAI) feed wake-up signals
delivered over a Pub/Sub push subscription. It maps a CAI TemporalAsset
notification to a bounded GCP collector claim target: parent scope kind,
parent scope id, asset type, and location.

The package is host-owned scheduling state: webhook intake in `cmd/ingester`
imports it to normalize GCP CAI events and submit bounded freshness work
directly to `eshu-workflow` over `workflow.v1` (replacing the retired
`gcp_freshness_triggers` table dropped in migration 559). It resolves to no
collector or satellite code.

Freshness triggers do not make graph truth fresh. They only ask the normal GCP
collector to rescan a bounded slice. Scheduled scans remain authoritative.

## Flow

```mermaid
flowchart LR
  EVT["CAI feed notification (Pub/Sub push)"] --> NORM["normalized Trigger"]
  NORM --> INTAKE["ingester webhook intake\n(workflow.v1 submit)"]
  INTAKE --> CLAIM["eshu-workflow claim plane"]
  CLAIM --> COL["gcp collector claim"]
```

## Exported Surface

- `Trigger` - normalized GCP event input with parent scope, asset type,
  location, and additive bounded delta metadata (`AssetName`, `DeltaAction`,
  `ChangeMarker`).
- `DeltaAction` (`DeltaActionUpsert`, `DeltaActionDelete`,
  `DeltaActionUnknown`) - conservative asset mutation direction derived from
  CAI `TemporalAsset.deleted` (`false` -> `upsert`, `true` -> `delete`).
- `MaxAssetNameBytes` (`512`) and `MaxChangeMarkerBytes` (`256`) - byte caps
  for `Trigger.AssetName` (from `asset.name` / `priorAsset.name`) and
  `Trigger.ChangeMarker` (from `window.startTime` or `asset.updateTime` in
  RFC3339Nano UTC, falling back to `messageId`); CR, LF, and NUL bytes are
  rejected.
- `CoalesceResourceDeltas`, `ResourceDeltaBatch`, `ResourceDeltaHint`,
  `ReconciliationMode` (`ReconciliationModeResourceDelta`,
  `ReconciliationModeFullBackstop`), and `MaxCoalescedResourceDeltas` (`64`) -
  bounded per-slice asset-delta coalescing with fail-safe fallback to a full
  slice scan.
- `StoredTrigger` - durable trigger row with delivery and coalescing keys.
- `Target` - GCP collector claim target derived from a trigger.
- `NewStoredTrigger` - validates and builds stable durable keys.
- `NormalizePubSubPush` - normalizes a Cloud Asset Inventory feed
  notification delivered as a Pub/Sub push request body into a bounded
  trigger without GCP API calls.
- `ErrWelcomeMessage` - returned when the push body is the bare-string
  welcome message CAI sends on first feed subscription, not a TemporalAsset;
  callers must treat this as a benign no-op.
- `EventKindAssetChange` and `EventKindAssetDeleted` - bounded trigger kinds.
- `TriggerStatusQueued`, `TriggerStatusClaimed`, `TriggerStatusHandedOff`, and
  `TriggerStatusFailed` - durable handoff states.

## Bounded Resource-Delta Coalescing

`CoalesceResourceDeltas` folds triggers sharing one `FreshnessKey`
(`parent_scope_kind:parent_scope_id:asset_type:location`) into a deterministic
`ResourceDeltaBatch`:

- Returns an error if `triggers` is empty, any trigger fails `Validate()`, or
  triggers span multiple `FreshnessKey` values.
- Deduplicates hints by `(AssetType, AssetName)` (latest `ObservedAt` wins;
  equal timestamps retain the lexicographically larger `ChangeMarker`) and
  sorts output by `(AssetType, AssetName)`.
- Fails safe to `RequiresFullSliceScan = true`,
  `Mode = ReconciliationModeFullBackstop`, and `Hints = nil` whenever partial
  hints could miss or misorder changes, setting `FullScanReason` to one of:
  - `missing_asset_name` - any trigger has an empty `AssetName`
  - `unknown_delta_action` - any trigger has `DeltaActionUnknown` or empty
    `DeltaAction`
  - `conflicting_action_same_timestamp` - conflicting `upsert` and `delete`
    actions for the same `(AssetType, AssetName)` at an identical `ObservedAt`
  - `delta_hint_limit_exceeded` - distinct assets exceed
    `MaxCoalescedResourceDeltas` (`64`)
- Raw CAI `resource.data` and IAM policy blobs remain strictly excluded from
  `Trigger` and `ResourceDeltaHint`. Scheduled full slice reconciliation
  remains the authoritative backstop.

## Invariants

- A trigger must name one concrete parent scope kind
  (`organization`/`folder`/`project`), parent scope id, and asset type.
  Wildcards in any of these are rejected before workflow work can be planned.
- `FreshnessKey` coalesces by
  `(parent_scope_kind, parent_scope_id, asset_type, location)` because GCP
  collectors scan scope/asset-type tuples, not individual resource names.
- The parent scope kind and id are derived from the CAI `ancestors` list on
  the asset; the most specific ancestor (index 0) wins. Missing or
  unparseable ancestors are a malformed event and are rejected.
- The raw CAI asset blob, IAM policy, and `resource.data` body are never
  retained on `Trigger` or `ResourceDeltaHint`; only bounded scope identity
  and delta-hint fields (`AssetName`, `DeltaAction`, `ChangeMarker`) survive.
- Coalesced delta batches never emit truncated or ambiguous partial hint lists:
  overflow past `MaxCoalescedResourceDeltas` (`64`), missing `AssetName`,
  unknown actions, or same-timestamp conflicts clear `Hints` (`nil`) and force
  `RequiresFullSliceScan = true`. Scheduled full slice reconciliation remains
  authoritative.
- Metadata-only: this package never persists raw asset data, IPs, members, or
  the push body.

## Telemetry

The runtime that receives or hands off triggers records
`eshu_dp_gcp_freshness_events_total{kind,action}`. The trigger contract keeps
the label set bounded: kind is one of `asset_change` or `asset_deleted`, and
action is a closed intake or handoff action.
