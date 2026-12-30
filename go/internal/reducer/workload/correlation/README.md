# `go/internal/reducer/workload/correlation`

## Ownership

Owns deployable-unit correlation and admission decisions, corpus-fenced
workload projection input loading and pre-gating, Kubernetes live namespace and
workload materialization, and `WorkloadMaterializationHandler`.

See `doc.go` for the package contract.

## Dependencies

- Depends on leaf reducer contracts (`contract`, `facts/payload`, `intents/readiness`,
  `intents/shared/model`, `facts/load`, `facts/decode`, `facts/schema`, `workload/retract`,
  `workload/cross/repo`, `engine/admission/decision`, `code/value/affected`) and lower-layer
  reducer subpackages (`cloud`, `code/dependency`, `workload`).
- Never imports `go/internal/reducer` or `go/internal/reducer/registry`.
- Update `fact_bindings.go` and regenerate `specs/fact-kind-registry.v1.yaml`
  when Kubernetes live fact-kind consumption changes.

## Telemetry & Operations

- Emits candidate selection reports, corpus-fence deferral/reopen metrics,
  workload materialization phase sub-durations, and structured completion logs.
- Preserves narrowed read-set corpus fencing and reopen-fingerprint recording.
