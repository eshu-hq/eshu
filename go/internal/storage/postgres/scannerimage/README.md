# `storage/postgres/scannerimage`

Core Postgres store for ADR-0001 split claim-plane `scanner_image` running-image discovery and authority proof (`eshu-hq/eshu#13294`).

## Ownership Boundary

- **Core Postgres owns**: `scanner_running_image_observations`, `scanner_running_image_generations`, `scanner_running_image_active_scopes`, `scanner_running_image_producer_grants`, `scanner_running_image_manifest_verifications`, `scanner_image_targets`, `scanner_image_target_sources`, `scanner_image_target_attempts`, `scanner_image_scan_results`, `scanner_image_discovery_cursors`, `scanner_authority_epochs`, `eshu_security.role_policy_state`, and hosted `tenants`/`workspaces`/`tenant_scope_grants`.
- **`eshu-workflow` (`workflow.v1`) owns**: `collector_instances`, `workflow_runs`, `workflow_work_items`, and `workflow_claims`.
- This package never queries or mutates `collector_instances`, `workflow_runs`, `workflow_work_items`, or `workflow_claims`.

## Two-Phase Crash-Safe Admission

1. **Discovery (`ListAuthorizedRunningImageObservationsPage`)**: reads the bounded page and matching skip counts (`tag_only`, `unresolved_config`) using `workflow.v1`-sourced `EnabledProducers` (`kind:instance_id`) and `ScannerRegistryDomainsJSON`.
2. **Phase A (`PreparePage`)**: inside one core Postgres transaction, verifies `eshu_security.authorize_scanner_discovery_v1`, proves every candidate via `eshu_security.validate_scanner_source_admission_v2` (per-binding skip on authority denial), upserts `scanner_image_targets` + `scanner_image_target_sources`, filters out bindings already completed/failed_terminal in core Postgres or open in `workflow.v1` (`OpenScopes`), and inserts pending `scanner_image_target_attempts` (`ON CONFLICT DO NOTHING`).
   - When `len(eligible) == 0`, `PreparePage` CAS-advances `scanner_image_discovery_cursors` immediately in the same transaction so empty/all-skipped/all-closed pages make finite-cycle progress.
   - When `len(eligible) > 0`, `PreparePage` commits without advancing `scanner_image_discovery_cursors`.
3. **Phase B (`workflow.v1`)**: `derivedplanner.Service` submits the deterministic `Run` + `WorkItem`s via `CreateRun` and `EnqueueWorkItemsAdmission`.
4. **Phase C (`AdvanceCursor`)**: invoked from `PlannedRun.OnAdmitted` only when every surviving scope is confirmed committed (`Inserted` or `AlreadyPresent` under the owning `RunID`) or suppressed by the open-run guard; CAS-advances `scanner_image_discovery_cursors` via `eshu_security.advance_scanner_discovery_cursor_v1`.

## Deletion Leaf

Once legacy in-tree `WorkflowControlStore` scanner tests are retired, the legacy core `workflow_*`-coupled path (`control_scanner_discovery.go`, `control_scanner_targets.go`, `240a` trigger `workflow_scanner_image_attempt_state`, and `validate_scanner_source_admission_v1`) can be deleted without changing this package's contract.

## Verification

```bash
go -C go test -race -count=1 ./internal/storage/postgres/scannerimage/...
```
