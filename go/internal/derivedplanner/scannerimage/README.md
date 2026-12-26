# `derivedplanner/scannerimage`

Core derived-target planner for `scanner_image` running-image discovery over `workflow.v1` (`eshu-hq/eshu#13294`).

## Contract

- Disabled by default (`Policy.Mode == ModeDisabled`) and must remain disabled in split claim-plane deployments until worker-side `GetScannerImageTarget` lookup and producer staging migrate in `#13319`.
- In `ModeLocal` or `ModeHosted`, processes enabled, claims-enabled `scanner_worker` instances whose configuration sets `"derive_from_running_images": true` and `"analyzer": "image_unpacking"` (skipping `eshu.component.instance.v1` activations so `reachability` and `componentextension` never collide).
- On each tick before discovery:
  1. Reconciles up to 256 pending `scanner_image_target_attempts` via `Store.ListPendingAttempts`, `scanner_image_scan_results`, `workflow.v1` `GetRunStatus`, and `Store.RecordAttemptStatus` (monotonic terminal guard, server-side `clock_timestamp()`).
  2. Syncs `scanner_authority_epochs` (`authority_kind='collector_instance'`) via `Store.SyncInstanceAuthorityEpochs` from `input.AllInstances` so `validate_scanner_source_admission_v2` fails closed on absent or inactive instance epochs.
  3. Builds `InstanceAuthority` exclusively from `input.AllInstances` (enabled, claims-enabled `kubernetes_live` and `aws` producers plus the scanner instance's `registry_domains` JSON array). If no enabled producer instances exist, logs a warning and returns without advancing the cursor.
- Runs two-phase crash-safe admission:
  1. Reads one bounded cursor page (`<= 256` candidates) via `Store.ListAuthorizedRunningImageObservationsPage`.
  2. Plans deterministic `Run`, `[]WorkItem`, and `[]ScannerImageTarget` via `coordinator/scanner/worker.WorkPlanner`.
  3. Calls `Store.PreparePage` to prove every canonical source binding (`validate_scanner_source_admission_v2`), upsert core targets/bindings/pending attempts, and suppress already-closed or rival-open scopes. Empty/all-suppressed pages advance the cursor immediately inside `PreparePage`.
  4. Emits a `derivedplanner.PlannedRun` with `CommitTrackedScopes` covering every surviving scope; `OnAdmitted` calls `Store.AdvanceCursor` only when every surviving scope is confirmed committed (`Inserted` or `AlreadyPresent` under the owning `RunID`), holding the cursor on `Ambiguous`, `ConflictDropped`, or `SkippedByOpenGuard`.

## Verification

```bash
go -C go test -race -count=1 ./internal/derivedplanner/scannerimage/...
```
