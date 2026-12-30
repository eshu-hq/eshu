# observability projector intents — agent notes

- Scope: `go/internal/projector/observability` owns the observability correlation + materialization triggers sharing one `observabilityResourceTypes` set.
- Import `internal/projector/intent`, never the root `projector` package
  (root dispatches to this package; the reverse cycles).
- Builders stay pure: trigger selection plus the intent value. No queue
  writes, retries, graph writes, or telemetry here.
- Keep every exported function `Build`-prefixed with no exported types
  (`TestProjectorLeavesExportOneBuilder` enforces the surface).
- Verify with `go test ./internal/projector/observability/...` from `go/` and
  `bash scripts/verify-package-docs.sh` from the repo root.
