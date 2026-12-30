# suppress

Vulnerability suppression fact decoding, quarantine validation, scope matching,
and suppression state evaluation for supply-chain impact findings.

## Ownership

- `decode.go`: `BuildVulnerabilitySuppressions` typed fact decoding and per-fact
  input-invalid quarantine rules.
- `scope.go`: conjunctive identity, repository, workload, environment, and
  advisory-group member matching (`VulnerabilitySuppressionScope`).
- `evaluation.go`, `reasons.go`: `EvaluateSupplyChainSuppression`,
  `SupplyChainSuppressionDecision`, hidden-state predicates, and human-readable
  reason formatting.

## Dependencies

Tier 2 subpackage under `go/internal/reducer/supplychain`: depends on `finding`
and shared `facts`/`facts/decode`/`facts/payload` packages only.
