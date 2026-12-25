# Webhook Intake Package

Core's authenticated, versioned webhook intake API (`#9377`) and direct
`workflow.v1` freshness submitter (`#13293`). The extracted webhook listener
verifies provider signatures, normalizes payloads, and submits normalized
triggers here over HTTP. Repository triggers persist to core Postgres for
`collector-git`; AWS, GCP, incident (PagerDuty/Jira), and GitHub Actions
triggers submit directly to `eshu-workflow` over `workflow.v1` with zero
shared workflow tables and zero in-tree claim/lease/reap loops.

## Flow

```mermaid
flowchart LR
  Listener["Extracted listener: verify + normalize"] --> Intake["Intake API: auth, version, bounds"]
  Intake --> RepoStore["RepositoryStore: Postgres webhook_triggers"]
  Intake --> Submitter["WorkflowSubmitter: scope map + open-run guard"]
  Submitter --> ClaimPlane["eshu-workflow workflow.v1: CreateRun + EnqueueWorkItems"]
```

## Exported Surface

- `Server` serves five versioned routes plus unauthenticated `/healthz`:
  `POST /api/v1/webhook/intake/{repository,incident,aws,gcp,actions}`.
- `NewServerChecked` fails closed on an empty bearer token.
- `Stores` bundles the route backends (`Repository`, `Incident`, `AWS`,
  `GCP`, `Actions`).
- `WorkflowClaimPlane`, `WorkflowSubmitterConfig`, `WorkflowSubmitter`,
  `NewWorkflowSubmitter`, `ErrClaimPlaneUnavailable`, and
  `WebhookClaimPriority` submit AWS, GCP, incident (PagerDuty/Jira), and
  GitHub Actions triggers directly to `eshu-workflow` over `workflow.v1`.
  `WorkflowSubmitter.Stores(repo)` returns a wired `Stores` bundle.
- Wire request types (`RepositoryIntakeRequest`, `IncidentIntakeRequest`,
  `AWSIntakeRequest`, `GCPIntakeRequest`, `ActionsIntakeRequest`) carry
  `api_version` and convert to domain triggers with fail-closed validation.

## Invariants

- Absent `api_version` means the oldest v1 client; any other value is
  rejected with `unsupported_api_version` before storage.
- Unknown JSON fields are ignored so a newer client still submits.
- Bodies are capped (default 1 MiB): 413 only on cap exceed, else 400.
- Validation failures are 400, conflicting Actions identities are 409,
  missing stores and `ErrClaimPlaneUnavailable` failures are 503
  (`workflow_unavailable` on claim-plane failure), and generic store failures
  are 500 so satellites/providers redeliver.
- `WorkflowSubmitter` submits `workflow.TriggerKindWebhook` runs with
  `WebhookClaimPriority` (`-1`, strictly preempting scheduled work at `0` under
  `claim_priority ASC`) and deterministic windowed plan keys + work-item IDs:
  per-target `freshness-<bucket>-<targetHash>` for in-tree targets, and
  per-instance `AWSComponentMinInterval` buckets (default `1h`, configurable
  `1m..24h`, phase-staggered per instance) for AWS component activations so
  EventBridge bursts do not re-trigger full component scans every 30s.
- Same-`RunID` redeliveries never short-circuit before `CreateRun` +
  `EnqueueWorkItems`: only a *different* non-terminal open run skips admission.
  Re-driving `CreateRun` (upsert without resetting terminal status) and
  `EnqueueWorkItems` (`ON CONFLICT DO NOTHING`) recovers partial admissions
  where `CreateRun` succeeded and `EnqueueWorkItems` failed.
- Non-terminal open-run guards walk `collection_pending`,
  `collection_active`, `collection_complete`, and `reducer_converging` via
  `ListRuns` (default page limit `1000`) with bounded pagination and an
  aggregate load timeout (`OpenRunLoadTimeout`, default `15s`), failing closed
  with `ErrClaimPlaneUnavailable` on transport/server error, deadline
  exceeded, cursor loop, or page cap exhaustion. The parser indexes both core
  JSON object `RequestedScopeSet` shapes (any Postgres `jsonb::text` key
  ordering) and `eshu-workflow` coordinator JSON array shapes (`["scope-a", ...]`,
  resolving collector kind from loaded instances or `sched-<family>-...`),
  warning on unrecognized non-empty shapes without logging raw payloads.
- `SubmitActions` tracks recent GitHub Actions delivery identities in a
  race-safe, bounded FIFO ring (`ActionsDeliveryTrackerCapacity`, default
  `10000`), recording an identity only after admission succeeds (so 503
  failures never poison conflict state) and returning
  `webhook.ErrActionsDeliveryConflict` (HTTP 409 `delivery_conflict`) if a
  non-empty `DeliveryID` is replayed with a different normalized trigger
  identity inside the process-local bounded FIFO window (default 10,000
  entries; restarts, eviction past capacity, and cross-replica redeliveries
  admit through `workflow.v1` rather than returning 409).
- Malformed `ci_cd_run` collector configuration fails closed with
  `ErrClaimPlaneUnavailable` (HTTP 503) instead of dropping deliveries as 202
  `ignored`.
- Unauthorized/unmatched targets return `202` with `status="ignored"` without
  admitting runs or triggering `status="failed"` alerts.
- Bearer secrets never appear in logs; only route, provider family, status,
  and machine-readable reason are logged.

## Telemetry

`ServerConfig.Instruments` (nil disables metrics) makes every intake route
emit, in `metrics.go`: `eshu_dp_webhook_requests_total` and
`eshu_dp_webhook_request_duration_seconds` (`provider`, `outcome`, `reason`),
plus `eshu_dp_webhook_store_operations_total`,
`eshu_dp_webhook_store_duration_seconds` (`provider`, `outcome`, `status`) and
`eshu_dp_webhook_trigger_decisions_total` (`provider`, `event_kind`,
`decision`, `reason`, `status`) around the store or `workflow.v1` submission
call. Outcome is `stored`, `rejected`, or `failed`. `status` is the stored or
handed-off lifecycle state (`queued`, `handed_off`, `ignored`, `failed`). A
failed write, claim-plane error, or unconfigured route is counted as
`status="failed"`, the value the `EshuTriggerHandoffFailed` alert selects.
`/healthz` is not counted. The AWS and GCP routes also feed
`eshu_dp_aws_freshness_events_total{kind,action}` and
`eshu_dp_gcp_freshness_events_total{kind,action,auth_path}`, with action
`intake_stored` (admitted, `DuplicateCount == 0`), `intake_coalesced`
(coalesced onto an open run, `DuplicateCount > 0`), or `intake_failed`
(claim-plane error or unconfigured store). Unmatched targets (`ignored`) do
not emit freshness action counts, and the host never emits `intake_rejected`
or `intake_ignored`. `auth_path` is always `n/a`
(`telemetry.AuthPathNotApplicable`). Labels are fixed sets: a free-text wire
`reason` or incident `event_kind` outside the known values becomes `other`,
and no delivery id or repository name is a label.

## Operational Notes

The listener presents `Authorization: Bearer <token>` per request. Core
stamps `received_at` server-side; listener clocks are untrusted. Receipts
carry `trigger_id`, `status`, and duplicate signals the listener maps back
onto its handler contracts.
