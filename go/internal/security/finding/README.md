# Package `finding` (`go/internal/security/finding`)

Owns the shared normalized `CloudSecurityFinding` projection structs (`Row`, `Contribution`, `ResourceEdge`, `ActionSummary`, `ActorSummary`) and deterministic cross-source contribution coalescing (`MergeContributions`, `SeverityRank`, `ContributionKey`).

Placed as a stdlib-only leaf package so `reducer/security/finding`, `storage/cypher/cloud/security/finding`, and `query/security` share the same canonical types and priority rules without import cycles.
