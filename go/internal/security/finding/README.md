# Package `finding` (`go/internal/security/finding`)

Owns the shared normalized cloud security posture projection structs (`Row`, `Contribution`, `ResourceEdge`, `ImageEdge`, `PostureRow`, `TrustedAdvisorCheckRow`, `DetectorArchivedSummary`, `DetectorArchivedCount`, `ActionSummary`, `ActorSummary`) and deterministic cross-source coalescing helpers (`MergeContributions`, `MergeTrustedAdvisorChecks`, `DeduplicateDetectorArchivedSummaries`, `DetectorArchivedSummarySupersedes`, `DetectorArchivedSummaryObservedAtUnix`, `NormalizeSHA256Digest`, `SeverityRank`, `TrustedAdvisorStatusRank`, `ContributionKey`).

`WarningCoverageService` names the finding services an `aws_warning` counts as retraction coverage for: guardduty, securityhub, and inspector2 (the legacy `inspector` token maps to inspector2). On a service-sliced AWS scope, `WarningCoversSlice` limits that to the slice's own service, and `WarningAccountMatches` rejects a warning whose `account_id` is not the scope's account. The projector's materialization trigger and the finding reducer both use these rules.

Placed as a stdlib-only leaf package so `reducer/security/finding`, `storage/cypher/cloud/security/finding`, and `query/security` share the same canonical types and priority rules without import cycles.
