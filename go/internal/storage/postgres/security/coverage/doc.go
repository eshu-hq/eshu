// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package coverage reads active-generation AWS cloud security findings coverage
// warnings from PostgreSQL so findings summary and list queries can disclose
// unread, cap-truncated, and not-subscribed scopes instead of reporting fresh
// complete truth.
//
// The store executes strictly index-backed, bounded read-only SQL over
// ingestion_scopes and fact_records (fact_kind = 'aws_warning', is_tombstone =
// FALSE) without touching superseded generations or non-warning facts:
//
//   - ActiveWarningsScopedSQL anchors scoped callers on ingestion_scopes_pkey
//     (s.scope_id = ANY($1::text[])) so warnings never leak across tenant grants.
//   - ActiveWarningsByAccountSQL anchors account-filtered unscoped callers on
//     ingestion_scopes_aws_account_region_idx.
//   - ActiveWarningsAllSQL anchors unfiltered unscoped callers on
//     ingestion_scopes_source_idx.
//
// Each candidate scope joins fact_records via LATERAL seeking
// fact_records_scope_generation_idx / fact_records_collector_status_active_idx
// for active aws_warning facts naming CloudSecurityFinding services
// (guardduty, securityhub, inspector2 / legacy inspector). Warnings are
// validated against the scope's dedicated service slice and account ID before
// classification into unread, capped, or not-subscribed gaps.
package coverage
