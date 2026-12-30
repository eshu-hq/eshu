// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package tags provides canonical stack/service tag key normalization and
// per-cloud-intent-scope 1:1 bipartite matching (`NormalizeTagKey`,
// `NormalizeCanonicalTags`, `MatchStateToCloudByTags`), refusing collisions
// across state stacks lacking standalone `account_id` within a batch.
package tags
