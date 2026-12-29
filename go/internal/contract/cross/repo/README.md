# repo

Layer 0 cross-repo resolution contracts (`ProducerState`, `ProducerLookup`, own-gate consumer domain/class helpers, `CompletionWakeLockContentionFailureClass`, `CrossRepoBackwardEvidenceNotReadyFailureClass`, `ResolvedUpsertResult`, `CompletionWakeResult`, `ScopeRepositoryReader`, `RepoDependencyReplaceClaim`, `RepoDependencyGenerationReplace`, `RepoDependencyGenerationReplaceResult`, `RepoDependencyIntentWriter`). `go/internal/reducer/crossrepo` aliases them; storage imports them here.

## Dependencies

Layer 0 only: standard library and `go/internal/contract/relationship`.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`
