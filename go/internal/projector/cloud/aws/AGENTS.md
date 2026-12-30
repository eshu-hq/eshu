# cloud/aws projector intents — agent notes

- Scope: `go/internal/projector/cloud/aws` owns the AWS cloud-runtime-drift trigger (`BuildReducerIntent`) alongside the `iam/` family.
- Import `internal/projector/intent`, never the root `projector` package
  (root dispatches to this package; the reverse cycles).
- Builders stay pure: trigger selection plus the intent value. No queue
  writes, retries, graph writes, or telemetry here.
- Keep every exported function `Build`-prefixed with no exported types
  (`TestProjectorLeavesExportOneBuilder` enforces the surface).
- Verify with `go test ./internal/projector/cloud/aws/...` from `go/` and
  `bash scripts/verify-package-docs.sh` from the repo root.
