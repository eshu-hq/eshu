# schedule

Layer 0 scheduling constants (`DefaultReconcileInterval`, `ScanIntervalConfigKey`, derived-target skip reasons), `ParseScanInterval` / `ParseScanIntervalValue`, and `ExactOwnedDependencyVersionForEcosystem`. `go/internal/coordinator/schedule` aliases them; storage imports them here.

## Dependencies

Layer 0 only: standard library and `golang.org/x/mod/semver`.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`
