// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package codedivergence owns the core data types, thresholds, finding kinds,
// and deterministic member-suppression rules shared between the code-divergence
// reducer and Postgres finding storage.
//
// Suppression rules evaluate only member metadata (relative path, entity name,
// language, and token count) and never read source_cache.
package codedivergence
