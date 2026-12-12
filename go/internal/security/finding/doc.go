// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package finding owns the shared normalized row types and deterministic
// cross-source contribution coalescing rules for CloudSecurityFinding,
// ResourceVulnerabilityPosture, TrustedAdvisorCheck, and GuardDuty detector
// archived summary records. Both the reducer domain (reducer/security/finding)
// and the Cypher writer (storage/cypher/cloud/security/finding) depend on this
// leaf package without forming an import cycle with storage/cypher or reducer.
//
// It also owns the aws_warning and aws_service_attempt coverage rules,
// KnownFindingSourceServices, WarningCoverageService,
// FindingAttemptCoverageService, DedicatedServiceSlice, WarningCoversSlice,
// WarningAccountMatches, and IsTransientTrustedAdvisorErrorClass, shared by
// the projector's materialization trigger, the Cypher writer, and the finding
// reducer so all three read warnings, service attempts, and the closed feed
// set the same way. DedicatedServiceSlice says which service
// the 4th part of an AWS scope ID dedicates a scope to; any label it does not
// recognize marks a multi-service shard that reads like an unsliced scope. A
// shard named after a dedicated service that also collects others still reads
// as that one service.
package finding
