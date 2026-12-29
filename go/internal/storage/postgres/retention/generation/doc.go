// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package generation implements the superseded-generation retention pass
// over Postgres: candidate selection, chunked predrain, event recording,
// and pruned-generation deletion for scope generations that a newer
// generation has superseded.
//
//   - [GenerationRetentionStore] runs PruneSupersededGenerations, the only
//     writer that deletes superseded generation rows and their facts.
//   - [GenerationRetentionPolicy] bounds each pass (batch limits, age
//     cutoffs, hard ceilings); DefaultGenerationRetentionPolicy is the
//     shipped default.
//   - Chunked predrain deletes over-limit fact chunks before the main pass
//     so a single huge generation cannot stall the batch.
//
// All statements are byte-pinned by guard tests in the parent postgres
// package; the shared query strings and identity helpers this package
// exports (RowCountsQuery, KeyIndexesQuery, RetentionHashID,
// ExecRowsAffected) are the exact values those guards pin.
package generation
