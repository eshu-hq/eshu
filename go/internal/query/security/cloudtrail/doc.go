// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloudtrail serves the grant-enforced, read-only
// GET /api/v0/security/cloudtrail/activity endpoint over active-generation
// aws_cloudtrail_activity_summary facts in PostgreSQL (Arbiter Ruling 4,
// eshu-hq/eshu#12858).
//
// It never calls AWS APIs on the query path, enforces scoped-token isolation
// via RepositoryAccessFilter, decodes every stored payload through
// factschema.DecodeAWSCloudTrailActivitySummary, and distinguishes
// NOT_OBSERVED (reason: permission_denied when an active aws_warning records
// warning_kind=permission_denied with operation=LookupEvents, or uncollected
// when absent) from observed activity summaries.
package cloudtrail
