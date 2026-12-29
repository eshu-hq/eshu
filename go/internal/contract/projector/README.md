# projector

Layer 0 projector work contracts (`ScopeGenerationWork`, `ProjectorWorkSource`, `ProjectionWriteMarker`, `ErrGenerationFetchTimeout`), delta-baseline fence contracts (`DeltaBaseMissingError`, `DeltaUnionOutcome`, `DeltaBaselineOutcome`, `DeltaBaselineState`, `DecideDeltaBaseline`, `DeltaBaselineRefusal`, `DeltaBaselineFence`, `ProjectionFacts`, `DeltaProjectionContext`), catch-up sweeper ports (`PendingConfigStateDriftScope`, `ActiveStateSnapshotScopeLister`, `PendingRepoReopenDrainCounts`, `PendingRepoReopenDrainer`, `PendingSearchDocumentScope`, `PendingSearchDocumentLister`), and projection result / reducer-intent writer contracts (`IntentResult`, `Result`, `ReducerIntent`, `ReducerIntentWriter`). `go/internal/projector` and `go/internal/projector/runtime` alias them; storage imports them here.

## Dependencies

Layer 0 only: standard library, `go/internal/scope`, and `go/internal/contract/content`.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`
