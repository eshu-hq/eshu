// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package progress serves the longitudinal security remediation progress and
// Jira ticket verification HTTP endpoint:
//
//   - GET /api/v0/security/remediation/progress (capability "security.remediation.progress")
//
// It composes internal/security/remediation.ProgressService over Postgres
// cloudposture read-only stores, an active-generation Jira work-item fact
// reader (work_item.record + work_item.status_metadata +
// work_item.external_link via remediation.WorkItemFromFactEvidence), and an
// active-generation Launch Template AMI regression reader over
// reducer_aws_cloud_runtime_drift_finding facts.
//
// Responses are budgeted against the JSON-string-escaped MCP ResourceOnly
// wire size (within MaxResponseBytes minus framing reserve) and trim
// scan_lapse_warnings before primary sections (deltas, ticket_verdicts,
// unticketed_exposures, by_account) while preserving TotalScanLapseWarnings,
// ScanLapseWarningsTruncated, and explicit truth.omissions metadata.
package progress
