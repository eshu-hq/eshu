// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package tags defines the reducer-owned tag normalization seam, concrete
// canonical stack/service key normalizer and per-cloud-intent-scope 1:1
// bipartite join matcher (`NormalizeTagKey`, `MatchStateToCloudByTags`, which
// refuses collisions across state stacks lacking standalone account_id within
// a batch), and readiness publication helpers shared with
// `gpphase.PhasePublisher`.
package tags
