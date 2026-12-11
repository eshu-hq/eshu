# Package `finding` (`go/internal/security/finding`)

Owns the shared normalized cloud security posture projection structs (`Row`, `Contribution`, `ResourceEdge`, `ImageEdge`, `PostureRow`, `TrustedAdvisorCheckRow`, `DetectorArchivedSummary`, `DetectorArchivedCount`, `ActionSummary`, `ActorSummary`) and deterministic cross-source coalescing helpers (`MergeContributions`, `MergeTrustedAdvisorChecks`, `DeduplicateDetectorArchivedSummaries`, `DetectorArchivedSummarySupersedes`, `DetectorArchivedSummaryObservedAtUnix`, `NormalizeSHA256Digest`, `SeverityRank`, `TrustedAdvisorStatusRank`, `ContributionKey`).

Placed as a stdlib-only leaf package so `reducer/security/finding`, `storage/cypher/cloud/security/finding`, and `query/security` share the same canonical types and priority rules without import cycles.
