# reducer

Layer 0 reducer root contracts: work-source/sink interfaces (`WorkSource`, `BatchWorkSource`, `BatchWorkSink`), `BatchAckSupersededError`, ECS binding declaration census (`ECSBindingCensusCap`, `ECSBindingDeclaration`, `ECSBindingCensusResult`, `ECSBindingDeclarationCensus`), workload replay outcome & dead-letter checker (`WorkloadMaterializationReplayOutcome`, `WorkloadMaterializationDeadLetterChecker`), repo-dependency projection gate & intent reader (`RepoDependencyAcceptanceUnitGateKey`, `RepoDependencyProjectionIntentReader`, `RepoDependencyReadinessFencePayloadKey`, `RepoDependencyReadinessRepoIDPayloadKey`), repository scope resolver (`RepoScopeIdentity`, `DeploymentRepoScopeResolver`), `AWSResourceRetractedNodesSignal`, and readiness/shutdown failure-class constants. `go/internal/reducer` aliases those reducer root contracts; storage imports them here.

This package also holds the pure reducer-plugin grant contract (`ReducerGrant`, `ReducerSurface`, `ReducerSurfaceQuery`, `GrantReason`, `NormalizeGrantVersion`, `AuthorizesReducerSurface`, `ClassifyReducerSurface`; no registry, no I/O). `go/internal/workflow/component` aliases the grant contract and owns durable persistence in the registry, while `go/internal/reducer/extensionhost` imports it directly so nothing under `go/internal/reducer/` reads workflow state.

## Dependencies

Layer 0 only: standard library only.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`
