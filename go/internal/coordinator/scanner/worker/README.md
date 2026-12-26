# `coordinator/scanner/worker`

Pure derived running-image target planner for `scanner_worker` collector instances (`eshu-hq/eshu#13294`).

## Contract

- `WorkPlanner.PlanDerivedImageWork` accepts one bounded (`<= 256` candidates) `DerivedImagePlanRequest` and returns a deterministic `workflow.Run`, `[]workflow.WorkItem`, `[]workflow.ScannerImageTarget`, and per-reason `[]schedule.DerivedTargetSkipEvidence`.
- Groups multiple canonical source observations referencing the same immutable `(authorization_boundary, authorization_domain, manifest_digest)` into one `ScannerImageTarget` preserving all distinct canonical source bindings.
- Skips digestless or invalid candidates with structured skip evidence instead of failing the page so durable discovery cursors keep advancing.
- Keeps source locators (`registry`, `repository`) out of `Run.RequestedScopeSet`.
- Performs zero database, filesystem, or network I/O; durable source/grant authority re-verification stays in `storage/postgres/scannerimage`.

## Verification

```bash
go -C go test -race -count=1 ./internal/coordinator/scanner/worker/...
```
