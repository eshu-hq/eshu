# AWS Freshness Triggers

## Purpose

`internal/coordinator/aws/freshness` defines the normalized AWS freshness
trigger contract for EventBridge and AWS Config wake-up signals. It maps an
event to an existing AWS collector claim target: account, region, and
service-kind.

The package is host-owned scheduling state (coordinator area, Refs #9296):
the trigger store, the freshness and scheduled planners, and webhook intake
import it, and it resolves to no collector or satellite code, so the
coordinator keeps scheduling AWS work after the in-tree collector tree is
deleted. The schedulable service-kind vocabulary lives here too
(`servicekinds.go`, pinned to the scanner registry); the satellite meets the
host through the versioned intake contract and the factschema schemas, never
through a Go import.

Freshness triggers do not make graph truth fresh. They only ask the normal AWS
collector to rescan a bounded slice. Scheduled scans remain authoritative.

## Flow

```mermaid
flowchart LR
  EVT["AWS Config or EventBridge event"] --> NORM["normalized Trigger"]
  NORM --> STORE["aws_freshness_triggers"]
  STORE --> PLAN["AWS freshness planner"]
  PLAN --> CLAIM["workflow_work_items"]
  CLAIM --> COL["aws collector claim"]
```

## Exported Surface

- `Trigger` - normalized AWS event input with account, region, service kind,
  and additive bounded delta metadata (`DeltaAction`, `ResourceARN`,
  `ChangeMarker`).
- `DeltaAction` (`DeltaActionUpsert`, `DeltaActionDelete`,
  `DeltaActionUnknown`) - conservative resource mutation direction derived from
  AWS Config `configurationItemStatus` (`OK`/`ResourceDiscovered` -> `upsert`;
  `ResourceDeleted`/`ResourceDeletedNotRecorded` -> `delete`; other values ->
  `unknown`) or CloudTrail `eventName` verb prefixes (`Delete`/`Terminate`/
  `Deregister` -> `delete`; `Create`/`Update`/`Put`/`Modify` -> `upsert`;
  unclassified verbs -> `unknown`).
- `MaxResourceARNBytes` (`512`) and `MaxChangeMarkerBytes` (`256`) - byte caps
  for `Trigger.ResourceARN` and `Trigger.ChangeMarker` (CR, LF, and NUL bytes
  rejected).
- `CoalesceResourceDeltas`, `ResourceDeltaBatch`, `ResourceDeltaHint`,
  `ReconciliationMode` (`ReconciliationModeResourceDelta`,
  `ReconciliationModeFullBackstop`), and `MaxCoalescedResourceDeltas` (`64`) -
  bounded per-slice resource-delta coalescing with fail-safe fallback to a full
  slice scan.
- `StoredTrigger` - durable trigger row with delivery and coalescing keys.
- `Target` - AWS collector claim target derived from a trigger.
- `NewStoredTrigger` - validates and builds stable durable keys.
- `NormalizeEventBridge` - normalizes AWS Config and EventBridge CloudTrail
  events into bounded triggers without AWS SDK calls.
- `EventKindConfigChange` and `EventKindCloudTrailAPI` - bounded trigger kinds.
- `TriggerStatusQueued`, `TriggerStatusClaimed`, `TriggerStatusHandedOff`, and
  `TriggerStatusFailed` - durable handoff states.
- `SupportedServiceKinds` / `SupportsServiceKind` - the host-owned
  schedulable service-kind vocabulary, pinned to the scanner registry.
- `IsGlobalServiceKind` and `GlobalRegion` - the aws-global scheduling
  boundary for global service families.

## Bounded Resource-Delta Coalescing

`CoalesceResourceDeltas` folds triggers sharing one `FreshnessKey`
(`account_id:region:service_kind`) into a deterministic `ResourceDeltaBatch`:

- Returns an error if `triggers` is empty, any trigger fails `Validate()`, or
  triggers span multiple `FreshnessKey` values.
- Deduplicates hints by `(ResourceType, ResourceID)` (latest `ObservedAt` wins;
  equal timestamps retain a non-empty `ResourceARN` and the lexicographically
  larger `ChangeMarker`) and sorts output by `(ResourceType, ResourceID)`.
- Fails safe to `RequiresFullSliceScan = true`,
  `Mode = ReconciliationModeFullBackstop`, and `Hints = nil` whenever partial
  hints could miss or misorder changes, setting `FullScanReason` to one of:
  - `missing_resource_id` - any trigger has an empty `ResourceID`
  - `unknown_delta_action` - any trigger has `DeltaActionUnknown` or empty
    `DeltaAction`
  - `conflicting_action_same_timestamp` - conflicting `upsert` and `delete`
    actions for the same `(ResourceType, ResourceID)` at an identical
    `ObservedAt`
  - `delta_hint_limit_exceeded` - distinct resources exceed
    `MaxCoalescedResourceDeltas` (`64`)
- Raw AWS Config configuration bodies are never retained on `Trigger` or
  `ResourceDeltaHint`. Scheduled full slice reconciliation remains the
  authoritative backstop.

## Invariants

- A trigger must name one concrete account, region, and supported service kind.
- Wildcard regions or services are rejected before workflow work can be planned.
- `FreshnessKey` coalesces by `(account_id, region, service_kind)` because AWS
  collectors scan service tuples, not individual resource IDs.
- Resource IDs and ARNs are bounded provenance or delta-hint identity only;
  they are never metric labels and raw AWS Config resource bodies are never
  retained.
- Coalesced delta batches never emit truncated or ambiguous partial hint lists:
  overflow past `MaxCoalescedResourceDeltas` (`64`), missing resource IDs,
  unknown actions, or same-timestamp conflicts clear `Hints` (`nil`) and force
  `RequiresFullSliceScan = true`. Scheduled full slice reconciliation remains
  authoritative.
- IAM, Route 53, and CloudFront events normalize to `aws-global` so the trigger
  target matches the collector claim shape for global scanner families.
- Workflow handoff must preserve that same target boundary. If a non-terminal
  scheduled or webhook workflow item already owns the freshness key, the
  coordinator marks the trigger handed off without enqueueing duplicate AWS
  work.

## Telemetry

The runtime that receives or hands off triggers records
`eshu_dp_aws_freshness_events_total{kind,action}`. The trigger contract keeps
the label set bounded: kind is one of `config_change` or `cloudtrail_api`, and
action is a closed intake or handoff action.
