// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package coverage reads active-generation AWS cloud security findings coverage
// warnings and service-attempt evidence from PostgreSQL so findings summary and
// list queries can disclose unread, cap-truncated, and not-subscribed scopes
// instead of reporting fresh complete truth, and the per-account, per-region
// coverage matrix endpoint can distinguish scanned-and-empty regions from
// capped, not-subscribed, unread, and failed regions.
//
// The store executes strictly index-backed, bounded read-only SQL over
// ingestion_scopes (scope_id, active_generation_id, source_system, status) and
// fact_records (fact_id, fact_kind, generation_id, is_tombstone, observed_at,
// payload, scope_id) without touching superseded generations, non-coverage
// facts, or aws_scan_status:
//
//   - ActiveWarningsScopedSQL / ActiveMatrixScopedSQL anchor scoped callers on
//     ingestion_scopes_pkey (s.scope_id = ANY($1::text[])) so tenant grants
//     never leak across boundaries.
//   - ActiveWarningsByAccountSQL / ActiveMatrixByAccountSQL anchor
//     account-filtered unscoped callers on
//     ingestion_scopes_aws_account_region_idx.
//   - ActiveWarningsAllSQL / ActiveMatrixAllSQL anchor unfiltered unscoped
//     callers on ingestion_scopes_source_idx.
//
// Warning-gap reads (SummarizeGaps) exclude dedicated non-finding slices
// (config, health, trustedadvisor/trusted_advisor, organizations/org) and
// classify active aws_warning facts for guardduty, securityhub, and inspector2.
// Coverage-matrix reads (ReadMatrix) also include config scopes and join both
// active aws_service_attempt (bounded by MaxAttemptsPerScope+1) and aws_warning
// (bounded by MaxWarningsPerScope+1) via separate LATERAL index seeks over
// fact_records_scope_generation_idx / fact_records_collector_status_active_idx
// so warnings cannot crowd out attempts, classifying each (account_id, region,
// source_service) cell deterministically into covered, capped, not_subscribed,
// unread, or failed.
package coverage
