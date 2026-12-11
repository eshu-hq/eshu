// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloudposture persists and queries Postgres read models for cloud
// vulnerability posture, immutable daily vulnerability snapshots, current
// vulnerability findings, Trusted Advisor checks and flagged resources, and
// AWS Organizations account metadata (migration 482).
//
// Each current-state store ([PostureStore], [FindingStore],
// [TrustedAdvisorStore], [AccountMetadataStore]) applies one committed scope
// generation inside a single transaction serialized by a per-scope advisory
// lock keyed via hashtextextended. Writes are idempotent and guarded
// monotonically by (fencing_token, observed_at), superseded generations are
// skipped cleanly, and absent rows are pruned only for complete generations.
//
// [SnapshotStore] writes immutable date-bucketed rows into
// cloud_vulnerability_snapshots via ON CONFLICT DO NOTHING so longitudinal
// baseline-vs-current diffs remain scan-lapse-safe.
//
// [ClassifyAccountEnvironment] deterministically classifies AWS account
// metadata into [AccountEnvProd], [AccountEnvNonProd], or [AccountEnvUnknown]
// with non-production precedence over ambiguous substrings such as "non-prod".
//
// All read methods enforce bounded LIMIT clauses and deterministic ORDER BY
// tiebreakers. Read-only query callers construct stores through the
// [NewPostureReader], [NewSnapshotReader], [NewFindingReader],
// [NewTrustedAdvisorReader], and [NewAccountMetadataReader] helpers over a
// db.Queryer (failing writes closed with [ErrTransactionRequired]), and use
// [PostureStore.Count], [PostureStore.Rollup], [TrustedAdvisorStore.CountChecks],
// and [TrustedAdvisorStore.CountResources] for bounded fleet aggregations.
package cloudposture
