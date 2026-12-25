// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main runs the eshu-webhook-intake binary, core's dedicated
// authenticated versioned webhook intake host (#8876, #13293).
//
// The extracted webhook satellite verifies provider signatures, normalizes
// payloads, and submits normalized triggers here over HTTP; this host
// authenticates the satellite (Bearer), validates the v1 wire form, bounds
// the body, and dispatches each family to its active backend:
//
//   - repository: persisted in core Postgres (webhook_triggers) for
//     collector-git and ingester; this host owns EnsureSchema for that table.
//   - aws, gcp, incident (PagerDuty/Jira), actions (GitHub Actions): submitted
//     directly to eshu-workflow over workflow.v1 (ESHU_WORKFLOW_CLAIM_PLANE_URL)
//     as high-priority webhook runs with deterministic plan keys and
//     non-terminal open-run guards. When ESHU_WORKFLOW_CLAIM_PLANE_URL is unset
//     or eshu-workflow is unreachable, these four routes fail closed with HTTP
//     503 so the satellite retains deliveries for redelivery.
//
// This host never runs EnsureSchema or writes new rows to the four retired
// Postgres trigger tables (aws_freshness_triggers, gcp_freshness_triggers,
// incident_freshness_triggers, cicd_actions_deliveries). When
// ESHU_WORKFLOW_CLAIM_PLANE_URL is configured, startup runs a bounded drain
// pass over those four tables before serving HTTP, forwarding any remaining
// queued rows to eshu-workflow over workflow.v1 and skipping missing tables
// (SQLSTATE 42P01) cleanly; claim-plane failures abort startup so queued work
// is never silently abandoned. Dropping those tables is staged for a follow-up
// SQL migration after staging and production confirm zero remaining queued or
// claimed rows. It serves no provider-facing routes, emits no facts, and
// performs no graph writes.
package main
