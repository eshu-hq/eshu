# finding

Canonical `SupplyChainImpactFinding` domain value types, priority and
exploited-tier scoring, detection-profile classification, missing-evidence
derivation, and shared fan-out error/chunk helpers.

## Ownership

- `finding.go`, `impact_status.go`: `SupplyChainImpactFinding`, remediation,
  suppression attachment fields, and closed impact status constants.
- `priority.go`: deterministic CVSS, EPSS, KEV, reachability, and missing-evidence
  priority scoring (`WithSupplyChainImpactPriority`, `ExploitedTier`).
- `profile.go`: `DetectionProfile` (`precise` vs `comprehensive`) classification
  (`ValidDetectionProfile`).
- `missing_evidence.go`, `deployment_context.go`, `environment_evidence.go`,
  `reachability_payload.go`: missing-evidence aggregation and workload context
  serialization helpers.
- `fanout_error.go`, `fanout_lists.go`: retryable `FanOutError` classification
  and deterministic string-set chunking/intersection helpers.

## Dependencies

Tier 1 leaf model package under `go/internal/reducer/supplychain`; imports no
higher-tier `supplychain` subpackages.
