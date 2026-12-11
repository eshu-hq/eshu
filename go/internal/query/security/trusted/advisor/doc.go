// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package advisor serves bounded AWS Trusted Advisor check and flagged resource
// HTTP endpoints backed by cloud_trusted_advisor_checks_current and
// cloud_trusted_advisor_resources_current:
//
//   - GET /api/v0/security/trusted-advisor/checks/summary (capability "security.trusted_advisor.checks.summary")
//   - GET /api/v0/security/trusted-advisor/checks (capability "security.trusted_advisor.checks.list")
//   - GET /api/v0/security/trusted-advisor/resources (capability "security.trusted_advisor.resources.list")
//
// All routes enforce scoped tenant isolation with empty-grant short-circuit,
// deterministic ordering, bounded limits, pagination.Metadata, MCP
// ResourceOnly escaped wire-byte response budgeting, and OpenTelemetry metrics
// and spans.
package advisor
