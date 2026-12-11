// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package finding owns the shared normalized row types and deterministic
// cross-source contribution coalescing rules for CloudSecurityFinding,
// ResourceVulnerabilityPosture, TrustedAdvisorCheck, and GuardDuty detector
// archived summary records. Both the reducer domain (reducer/security/finding)
// and the Cypher writer (storage/cypher/cloud/security/finding) depend on this
// leaf package without forming an import cycle with storage/cypher or reducer.
//
// It also owns the aws_warning coverage rules, WarningCoverageService,
// WarningCoversSlice, and WarningAccountMatches, shared by the projector's
// materialization trigger and the finding reducer so that both read a warning
// the same way.
package finding
