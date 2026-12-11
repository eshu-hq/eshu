// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package remediation implements scan-lapse-safe longitudinal vulnerability
// diffing and deterministic bidirectional Jira work-item correlation and
// verification over cloudposture read models.
//
// # Ownership boundary
//
// This package owns pure domain evaluation over bounded read-only ports:
//
//   - Longitudinal baseline-vs-current finding diffs keyed deterministically by
//     (provider, source_service, account_id, region, resource_type, resource_id,
//     cve_id, package_name, finding_key).
//   - Scan-lapse safety classification so missing findings caused by stopped,
//     inactive, unsupported, suspended, truncated, or stale scans are never
//     counted as verified remediations.
//   - Deterministic Jira WorkItem correlation to AWS accounts (12-digit account
//     IDs or unambiguous aliases/labels), EC2 instances, ECR repositories,
//     fleets/Auto Scaling Groups/Launch Templates, owning Git repositories
//     (LinkedRepositoryIDs), CVEs, and Trusted Advisor checks with explicit
//     positive, negative (unlinked), and ambiguous outcomes.
//   - Automated ticket verification verdicts (VERIFIED_DONE,
//     SCAN_LAPSED_UNVERIFIED, DONE_WITH_REMAINING_CRITICALS,
//     DONE_WITH_REMAINING_FINDINGS, REGRESSED_BY_IAC, STALLED_IN_PROGRESS,
//     UNASSIGNED, IN_PROGRESS_ACTIVE, AMBIGUOUS_TARGET) plus bidirectional
//     detection of high/critical posture lacking an assigned Jira ticket.
//
// Postgres persistence lives in internal/storage/postgres/cloudposture; HTTP
// and MCP transport wiring lives in internal/query and internal/mcp.
//
// # Core invariants
//
//  1. Every baseline finding is classified into exactly one mutually exclusive
//     outcome: unchanged, patched_on_active_resource,
//     closed_resource_replaced_or_retired, or closed_scan_stopped_unverified.
//  2. closed_scan_stopped_unverified findings are NEVER included in
//     RemediatedCount or VerifiedRemediationRate, and always emit a structured
//     ScanLapseWarning naming account_id, region, resource/scope, reason,
//     last_scanned_at, and affected_findings_count. ProgressService.Evaluate
//     caps returned ScanLapseWarnings to MaxScanLapseWarnings (default
//     DefaultMaxScanLapseWarnings), preserving TotalScanLapseWarnings,
//     ScanLapseWarningsTruncated, Truth.ScanLapseDetected, and the
//     "scan_lapse_warnings_limit_reached" truncation reason when capped.
//  3. VerifiedRemediationRate is computed as
//     (PatchedOnActiveCount + ClosedReplacedOrRetiredCount) / BaselineCount * 100
//     (0 when BaselineCount == 0), so scan lapses never inflate remediation rates.
//  4. A ticket marked Done/Closed/Resolved is NEVER awarded VERIFIED_DONE when
//     scan coverage in its matched target scope is lapsed, truncated, stale, or
//     absent; it receives SCAN_LAPSED_UNVERIFIED instead.
//  5. Ambiguous Jira aliases, labels, repositories, or fleets matching multiple
//     distinct targets without a disambiguating identifier are reported as
//     AMBIGUOUS_TARGET with candidate IDs and never fabricated as single links.
//  6. Standalone collector-redacted work_item.record facts redact Summary and
//     URLs to "" and carry no StatusCategory, so WorkItemFromFactRecord yields
//     WorkItems that correlate as MatchUnlinked until joined with
//     work_item.status_metadata and work_item.external_link via
//     WorkItemFromFactEvidence (or populated metadata from a WorkItemReader).
//
// # Failure modes
//
// All exported errors wrap typed sentinels (ErrInvalidConfig, ErrInvalidRequest,
// ErrStoreRead) with %w so callers can classify configuration, input, and
// storage failures deterministically.
package remediation
