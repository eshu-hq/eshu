// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package securitytools defines MCP tool definitions and pure HTTP route
// selection for the security posture, fleet compute posture, remediation
// progress, and Trusted Advisor read surfaces.
//
// Route maps each security tool's arguments verbatim to its corresponding
// GET /api/v0/security/* route without executing HTTP calls.
package securitytools
