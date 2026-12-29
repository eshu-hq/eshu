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
// lock keyed via hashtextextended. Writes are idempotent and guarded by
// the generation-aware fence (within one generation: fencing_token, then
// observed_at; across generations: observed_at, then fencing_token, then
// generation_id bytewise), superseded generations are skipped cleanly, and
// absent rows are pruned only for complete generations.
// A finding write can limit that prune to some source services
// ([FindingGenerationWrite].PruneSourceServices).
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
//
// The exposure_tier and open_internet_ports columns of
// cloud_vulnerability_posture_current belong to the exposure projection, not
// to the posture writer (#12549). [PostureStore.ReplaceScopeGeneration] seeds
// them on INSERT only and never rewrites them on conflict, so a newer posture
// generation cannot clobber a projected tier. [PostureStore.ReconcileExposure]
// updates them for every row in one (account_id, region), across scopes and
// source services, under an advisory lock keyed by that pair; it calls its
// [ExposureResolver] inside the lock so concurrent reconciles land in read
// order, writes only changed rows in primary-key lock order, never inserts or
// deletes rows, and never touches posture or fencing columns. A posture write
// takes the same exposure lock for each (account_id, region) it can touch,
// sorted, after its scope lock, so the two writers never interleave row locks.
// Keys the resolver leaves unresolved project as unclassified (exposure_tier
// "").
package cloudposture
