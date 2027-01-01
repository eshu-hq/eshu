# contract

## Purpose
Reusable fact-shape contract test helpers that any collector package can import
to assert its emitted facts match the declared contract in
`specs/collector_fact_contract.v1.yaml`, generated from `specs/fact-kind-registry.v1.yaml`.

## Ownership boundary
This package owns the shared `AssertFactShape`, `AssertFactKinds`,
`AssertRequiredPayloadKeys`, `ValidateCollectorKind`, and `EnvelopeCounts`
helpers. Each collector owns its own contract profile and service-specific
payload assertions.

## Exported surface
- `CollectorContract`, `FactKindShape` — contract model. See `doc.go`.
- `AssertFactShape` — primary entry point: runs fact-kind and payload-key checks.
- `AssertFactKinds` — subset check: every emitted kind must be declared.
- `AssertRequiredPayloadKeys` — key-presence check per declared kind.
- `ValidateCollectorKind` — collector_kind match check.
- `EnvelopeCounts` — diagnostic fact-kind count map.

## Dependencies
- `go/internal/facts` — envelope and fact kind constants.

## Telemetry
No runtime telemetry. This package is test-only.

## Gotchas / invariants
- `AssertFactKinds` strictly checks subset membership. Any emitted fact kind
  not in the contract triggers a test failure.
- These are opt-in contract checks. A service that does not adopt them still
  has its existing tests.

## Related docs
- `specs/fact-kind-registry.v1.yaml` — source of truth for fact kinds.
- `specs/collector_fact_contract.v1.yaml` — generated per-collector contract.
