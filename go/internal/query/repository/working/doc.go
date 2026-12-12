// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package working serves GET /api/v0/repositories/{repo_id}/working-context:
// a compact, deterministic summary of one repository that always serializes
// under MaxResponseBytes (10,240 bytes) in either response form, including for
// hub repositories with hundreds of related repositories.
//
// The response groups related repositories into GitOps, platform (Crossplane),
// CI/CD, and package/Terraform sections, lists the repository's environments,
// reports an exact reverse-dependent count, and assigns a risk tier. Edges are
// classified by evidence before relationship type (classifyEdge), because
// DEPLOYS_FROM carries GitOps sources and CI reusable workflows alike.
//
// Every graph read anchors on the Repository id uniqueness constraint and
// either aggregates to one row or ends in a parameterized LIMIT set one past
// its bound, so overflow is reported (Section.TotalExact,
// Budget.RelationshipScanTruncated) rather than hidden. Scoped callers get the
// grant predicate pushed into every read that names another repository,
// before its LIMIT. Any read failure fails the request; the route never serves
// a silently partial context.
//
// The byte budget is enforced on the exact bytes the route writes: strings are
// cut to fixed byte bounds (boundStrings), then fitBudget drops trailing items
// from the longest list until the envelope form fits. Totals and counts are
// never trimmed. Requests emit the query.repository_working_context span and
// the package-local eshu_dp_query_repo_working_context_duration_seconds and
// eshu_dp_query_repo_working_context_errors_total metrics.
package working
