# `derivedplanner/scannerimage`

Core derived-target planner for `scanner_image` running-image discovery over `workflow.v1` (`eshu-hq/eshu#13294`).

## Contract

- Disabled by default (`Policy.Mode == ModeDisabled`).
- In `ModeLocal` or `ModeHosted`, processes `scanner_worker` instances whose configuration sets `"derive_from_running_images": true` and `"analyzer": "image_unpacking"` (skipping `eshu.component.instance.v1` activations so `reachability` and `componentextension` never collide).
- Builds `InstanceAuthority` exclusively from `input.AllInstances` (returned by `workflow.v1` `ListCollectorInstances`) — enabled, claims-enabled `kubernetes_live` and `aws` producers plus the scanner instance's `registry_domains` JSON array.
- Runs two-phase crash-safe admission:
  1. Reads one bounded cursor page (`<= 256` candidates) via `Store.ListAuthorizedRunningImageObservationsPage`.
  2. Plans deterministic `Run`, `[]WorkItem`, and `[]ScannerImageTarget` via `coordinator/scanner/worker.WorkPlanner`.
  3. Calls `Store.PreparePage` to prove every canonical source binding (`validate_scanner_source_admission_v2`), upsert core targets/bindings/pending attempts, and suppress already-closed or rival-open scopes. Empty/all-suppressed pages advance the cursor immediately inside `PreparePage`.
  4. Emits a `derivedplanner.PlannedRun` with `CommitTrackedScopes` covering every surviving scope; `OnAdmitted` calls `Store.AdvanceCursor` only when no scope has an ambiguous/missing admission outcome.

## Verification

```bash
go -C go test -race -count=1 ./internal/derivedplanner/scannerimage/...
```
