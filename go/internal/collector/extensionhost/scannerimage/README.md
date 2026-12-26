# Extension host: scanner image

Host-side behavior for ADR-0001 split claim-plane `image://derived/` scopes on
`scanner_worker` component extensions (`eshu-hq/eshu#13319`).

## Ownership & Trust Boundary

- Core Postgres owns scanner targets, bindings, attempts, scan-result receipts,
  producer grants, active running-image generations, manifest verifications, and
  `scanner_authority_epochs`.
- The worker holds no `collector_instances` or `workflow_*` SQL. It forwards the
  claimed `workflow.WorkItem` fencing identity (`work_item_id`, `scope_id`,
  `generation_id`, `collector_instance_id`, `tenant_id`, `workspace_id`,
  `subject_class`, `policy_revision_hash`, `current_claim_id`,
  `current_fencing_token`, `current_owner_id`) and live `registry_domains`
  configuration to `storage/postgres/scannerimage.Store`.
- Every scope outside `image://derived/` (including `go-reachability://`) returns
  `nil, nil` with zero database calls so unrelated `scanner_worker` activations
  stay byte-identical.

## Target Resolution (`DerivedImageTargetResolver`)

Before launching the extension, `DerivedImageTargetResolver` calls
`Store.LookupAuthorizedTarget` (`eshu_security.authorize_scanner_attempt_v2`)
and delivers the verified canonical target, pinned binding, registry domain
config, and core authority vector under `extensionhost.HostDerivedTargetKey`.

| Case | Result | Claim plane |
| --- | --- | --- |
| Non-`image://derived/` scope | `nil, nil` (no DB call) | unchanged |
| Nil store, missing `registry_domains`, or invalid claim identity | wraps `collector.ErrSlotScopeTransport` | terminal |
| `pgscanner.ErrTargetNotAuthorized` (SQLSTATE `28000` / revocation / drift) | wraps `collector.ErrSlotScopeTransport` | terminal |
| Transient PostgreSQL error | returned unwrapped of sentinel | retryable |

## Scan Result Receipt (`OutcomeRecorder`)

`OutcomeRecorder` implements `extensionhost.ClaimOutcomeRecorder`:

- `RecordClaimOutcome`: no-op (receipts are written only after durable commit).
- `RecordClaimCommitted`: for completed `image://derived/` claims, calls
  `Store.RecordScanResult` (`eshu_security.record_scanner_scan_result_v1`) with
  a deterministic receipt id (`scanner-receipt:<work_item_id>:<claim_id>:<fencing_token>`),
  writing `scanner_image_scan_results` and marking the attempt `completed`
  atomically under live authority re-proof.
- `RecordClaimRefused`: logs a structured warning and writes no receipt so the
  target remains open for rescan.

## Verification

```bash
go -C go test -race -count=1 ./internal/collector/extensionhost/scannerimage/...
```
