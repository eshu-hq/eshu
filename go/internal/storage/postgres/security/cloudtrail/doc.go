// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloudtrail reads active-generation aws_cloudtrail_activity_summary
// facts and LookupEvents permission_denied aws_warning signals from PostgreSQL
// for the grant-enforced GET /api/v0/security/cloudtrail/activity read surface
// (Arbiter Ruling 4, eshu-hq/eshu#12858).
//
// Reads join fact_records to ingestion_scopes strictly on
// (scope_id, active_generation_id) with is_tombstone = FALSE so historical
// generations are never returned, honoring the active-generation-only personal
// data retention contract. Every SQL statement uses only columns already
// granted to eshu_api_impact_read and SecurityFindingsCoverageReadGrants.
package cloudtrail
