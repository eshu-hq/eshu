// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloud holds the AWS cloud-collector family of the status report:
// per-tuple scan status and the aggregate EventBridge/AWS Config freshness
// trigger backlog. The root internal/status package aggregates this package
// into RawSnapshot and Report, so the root imports cloud; this package must
// not import the root or any sibling leaf. The collector leaf is the one
// declared exception to that rule elsewhere: it imports cloud to fold
// AWSScanStatus rows into its unified collector runtime view.
//
// AWSScanStatus captures one AWS collector tuple status row for
// (collector_instance_id, account_id, region, service_kind): API call,
// throttle, warning, resource, relationship, and tag-observation counts,
// optional ScopeID/GenerationID and aws_warning aggregates (DeniedServices,
// SkippedServices, FactWarningCount, WarningsTruncated), commit and failure state, and lifecycle timestamps
// (LastStartedAt/LastObservedAt/LastCompletedAt/LastSuccessfulAt/UpdatedAt).
// CloneAWSScanStatuses returns a defensive copy; RenderAWSScanLines renders
// one compact operator line per row for the plain-text status surface.
//
// AWSFreshnessSnapshot captures aggregate EventBridge/AWS Config freshness
// trigger backlog state (a shared.NamedCount per lifecycle status, the
// oldest claimable queued age, and the count of queued triggers deferred to a
// future not_before) for the admin status surface. CloneAWSFreshnessSnapshot
// clamps the age through shared.NonNegativeDuration and the deferred count at
// zero; RenderAWSFreshnessLines renders the queued/claimed/handed_off/failed
// counts, oldest age, and deferred count as one operator line, or nil when the
// snapshot carries no evidence.
//
// AWSScanJSON, AWSScansJSON, AWSFreshnessJSON, and AWSFreshnessJSONFrom carry
// the operator-facing wire contract. Their struct tags and formatting are
// part of the published status JSON consumed by the status HTTP surfaces and
// MCP status tools, and are locked by byte-for-byte goldens at
// internal/status/testdata/render_json_golden.json, render_text_golden.txt,
// and render_json_key_paths_golden.txt. A golden failure is an API break to
// justify, not a golden to regenerate reflexively.
//
// Symbols in this package alias github.com/eshu-hq/eshu-sdk/runtimecontract/status/cloud for core callers (eshu-sdk#143 AC3);
// behavior is owned by the SDK package with zero behavior change.
package cloud
