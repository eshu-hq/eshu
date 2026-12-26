# `derivedplanner/scannerimage`

Core derived-target planner for `scanner_image` running-image discovery over `workflow.v1` (`eshu-hq/eshu#13294`).

## Contract

- Disabled by default (`Policy.Mode == ModeDisabled`) and enabled explicitly via `--scanner-image-discovery-mode=local|hosted`. Pairs with split claim-plane producer staging (`RunningImageSourceStore{SplitClaimPlane: true}`) and `collector-component-extension` worker lookup/receipt recording (`extensionhost/scannerimage`, `#13319`).
- In `ModeLocal` or `ModeHosted`, processes enabled, claims-enabled `scanner_worker` instances whose configuration sets `"derive_from_running_images": true` and `"analyzer": "image_unpacking"` (skipping `eshu.component.instance.v1` activations so `reachability` and `componentextension` never collide).
- Implements `derivedplanner.TickReconciler` (`ReconcileTick`), running once per tick even when every scanner or producer instance is disabled or opted out:
  1. Syncs `scanner_authority_epochs` (`authority_kind='collector_instance'`) via `Store.SyncInstanceAuthorityEpochs` from `allInstances` so disables flip `active=false` immediately and `validate_scanner_source_admission_v2` fails closed on absent or inactive instance epochs.
  2. Reconciles up to 256 pending `scanner_image_target_attempts` across all scanner instances via `Store.ListPendingAttempts` (reading persisted `run_id` and `scanner_image_scan_results`), `workflow.v1` `GetRunStatus`, and `Store.RecordAttemptStatus` (monotonic terminal guard, server-side `clock_timestamp()`, expiring `ErrRunNotFound` attempts after a 15-minute grace window).
- On each enabled, claims-enabled opt-in instance in `Plan`:
  1. Builds `InstanceAuthority` exclusively from `input.AllInstances` (enabled, claims-enabled `kubernetes_live` and `aws` producers plus the scanner instance's `registry_domains` JSON array). If no enabled producer instances exist, logs a warning and returns without advancing the cursor.
- Runs two-phase crash-safe admission:
  1. Reads one bounded cursor page (`<= 256` candidates) via `Store.ListAuthorizedRunningImageObservationsPage`.
  2. Plans deterministic `Run`, `[]WorkItem`, and `[]ScannerImageTarget` via `WorkPlanner`.
  3. Calls `Store.PreparePage` to prove every canonical source binding (`validate_scanner_source_admission_v2`), upsert core targets/bindings/pending attempts, and suppress already-closed or rival-open scopes. Empty/all-suppressed pages advance the cursor immediately inside `PreparePage`.
  4. Emits a `derivedplanner.PlannedRun` with `CommitTrackedScopes` covering every surviving scope; `OnAdmitted` calls `Store.AdvanceCursor` only when every surviving scope is confirmed committed (`Inserted` or `AlreadyPresent` under the owning `RunID`), holding the cursor on `Ambiguous`, `ConflictDropped`, or `SkippedByOpenGuard`.

## Verification

```bash
go -C go test -race -count=1 ./internal/derivedplanner/scannerimage/...
```
