# `go/internal/reducer/code/dependency`

## Ownership

Owns repository-level code-import edge materialization, documentation and
rationale edge materialization, submodule pin edge materialization, and the
repo-dependency shared-projection runner (acceptance gate, cycle/replay
handling, `RepoDependencyProjectionEpoch` completion stamping and idle
stale-epoch backfill on partition 0, lease quarantine, and telemetry).

See `doc.go` for the package contract.

## Dependencies

- Depends only on leaf reducer contracts (`contract`, `facts/payload`, `intents/readiness`,
  `intents/shared/model`, `facts/load`, `facts/decode`, `workload/cross/repo`, `packages/manifest`,
  `packages/correlation`, `workload/handle`) and shared graph/telemetry
  contracts.
- Never imports `go/internal/reducer`, `cloud`, `workload`, `workload/correlation`, or
  `registry`.
- Update `fact_bindings.go` and regenerate `specs/fact-kind-registry.v1.yaml`
  when fact-kind consumption changes.

## Telemetry & Operations

- Emits repo-dependency runner poll/backoff, acceptance, replay, quarantine,
  and handler telemetry through `internal/telemetry` and `pkg/log`.
- Preserves bounded 10s lease claim/release contexts and generation-local
  refresh fences.
