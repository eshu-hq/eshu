# `storage/postgres/scannerimage`

Core Postgres store for ADR-0001 split claim-plane `scanner_image` running-image discovery and authority proof (`eshu-hq/eshu#13294`).

## Ownership & Trust Boundary (ADR-0001)

- **Core Postgres owns**: `scanner_running_image_observations`, `scanner_running_image_generations`, `scanner_running_image_active_scopes`, `scanner_running_image_producer_grants`, `scanner_running_image_manifest_verifications`, `scanner_image_targets`, `scanner_image_target_sources`, `scanner_image_target_attempts`, `scanner_image_scan_results`, `scanner_image_discovery_cursors`, `scanner_authority_epochs`, `eshu_security.role_policy_state`, and hosted `tenants`/`workspaces`/`tenant_scope_grants`.
- **`eshu-workflow` (`workflow.v1`) owns**: `collector_instances`, `workflow_runs`, `workflow_work_items`, and `workflow_claims`.
- This package never queries or mutates `collector_instances`, `workflow_runs`, `workflow_work_items`, or `workflow_claims`.
- **Trust & TOCTOU boundary**: `eshu-derived-planner` refreshes `ListCollectorInstances` on every reconcile tick, mirrors active state into core `scanner_authority_epochs` via `SyncInstanceAuthorityEpochs` (`sync_scanner_instance_authority_epoch_v1`, bumping epochs on enable/disable), and passes the tick's enabled producer set and scanner `registry_domains` JSONB into `validate_scanner_source_admission_v2`. Absent or inactive `scanner_authority_epochs` fail closed (returning zero rows, matching v1).
- **Split-plane producer & worker authority (`#13319`, migration `555`)**: Producers stage running-image observations with `RunningImageSourceStore{SplitClaimPlane: true}` (`start_running_image_collection_v2`, `stage_running_image_page_v1`, `publish_running_image_generation_v2`), checking `scanner_authority_epochs` with zero `collector_instances` reads. Scanner workers resolve targets via `Store.LookupAuthorizedTarget` (`eshu_security.authorize_scanner_attempt_v2`) and record scan receipts via `Store.RecordScanResult` (`eshu_security.record_scanner_scan_result_v1`) with zero `collector_instances` or `workflow_*` SQL.

## Two-Phase Crash-Safe Admission & Attempt Reconciliation

1. **Attempt Reconciliation (`ListPendingAttempts` + `RecordAttemptStatus`)**: lists bounded non-terminal `scanner_image_target_attempts` (with `LEFT JOIN scanner_image_scan_results`) and transitions completed/failed attempts via `record_scanner_attempt_status_v1` (monotonic terminal guard, server-side `clock_timestamp()`).
2. **Epoch Sync (`SyncInstanceAuthorityEpochs`)**: upserts `scanner_authority_epochs` (`authority_kind='collector_instance'`) monotonically from the live `workflow.v1` snapshot.
3. **Discovery (`ListAuthorizedRunningImageObservationsPage`)**: reads the bounded page and matching skip counts (`tag_only`, `unresolved_config`) using `workflow.v1`-sourced `EnabledProducers` (`kind:instance_id`) and `ScannerRegistryDomainsJSON`.
4. **Phase A (`PreparePage`)**: inside one core Postgres transaction, verifies `eshu_security.authorize_scanner_discovery_v1`, proves every candidate via `eshu_security.validate_scanner_source_admission_v2` (per-binding skip on authority denial), upserts `scanner_image_targets` + `scanner_image_target_sources`, filters out bindings already completed/failed_terminal in core Postgres or open in `workflow.v1` (`OpenScopes`), and inserts pending `scanner_image_target_attempts` (`ON CONFLICT DO NOTHING`).
   - When `len(eligible) == 0`, `PreparePage` CAS-advances `scanner_image_discovery_cursors` immediately in the same transaction so empty/all-skipped/all-closed pages make finite-cycle progress.
   - When `len(eligible) > 0`, `PreparePage` commits without advancing `scanner_image_discovery_cursors`.
5. **Phase B (`workflow.v1`)**: `derivedplanner.Service` submits the deterministic `Run` + `WorkItem`s via `CreateRun` and `EnqueueWorkItemsAdmission`.
6. **Phase C (`AdvanceCursor`)**: invoked from `PlannedRun.OnAdmitted` only when every surviving scope is confirmed committed (`Inserted` or `AlreadyPresent` under the owning `RunID`); holds the cursor on `Ambiguous`, `ConflictDropped`, or `SkippedByOpenGuard`. CAS-advances `scanner_image_discovery_cursors` via `eshu_security.advance_scanner_discovery_cursor_v1`.

## Deletion Leaf

Once legacy in-tree `WorkflowControlStore` scanner tests are retired, the legacy core `workflow_*`-coupled path (`control_scanner_discovery.go`, `control_scanner_targets.go`, `240a` trigger `workflow_scanner_image_attempt_state`, and `validate_scanner_source_admission_v1`) can be deleted without changing this package's contract.

## Verification

```bash
go -C go test -race -count=1 ./internal/storage/postgres/scannerimage/...
```
