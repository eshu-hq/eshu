# supply projector intents — agent notes

- Scope: `go/internal/projector/supply` owns the supply-chain-impact trigger (`BuildSupplyChainImpactReducerIntent`) plus its manifest marker.
- Import `internal/projector/intent`, never the root `projector` package
  (root dispatches to this package; the reverse cycles).
- Builders stay pure: trigger selection plus the intent value. No queue
  writes, retries, graph writes, or telemetry here.
- Keep every exported function `Build`-prefixed with no exported types
  (`TestProjectorLeavesExportOneBuilder` enforces the surface).
- Verify with `go test ./internal/projector/supply/...` from `go/` and
  `bash scripts/verify-package-docs.sh` from the repo root.
