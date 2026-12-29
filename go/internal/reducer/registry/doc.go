// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package registry owns the reducer domain registry, default domain catalog,
// additive domain definitions, and DefaultHandlers wiring composition.
//
// It composes handlers from the lower-layer reducer subpackages (cloud,
// codedep, workload, correlation, and domain leaves) into a Registry without
// importing the root reducer runtime or service package.
package registry
