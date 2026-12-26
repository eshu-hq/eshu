// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package textutil provides small, dependency-free string normalization helpers
// shared across Eshu internal packages and command entrypoints.
//
// Helpers in this package depend only on the Go standard library so every layer
// (parser, relationships, collector, reducer, storage, coordinator, and cmd)
// can import them without introducing package-graph cycles or crossing
// depguard boundaries.
//
// FirstNonEmpty trims leading and trailing Unicode whitespace before testing
// emptiness and returns the trimmed result. Callers that must preserve
// surrounding whitespace on the returned string should not use FirstNonEmpty.
package textutil
