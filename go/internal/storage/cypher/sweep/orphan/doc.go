// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package orphan owns the graph orphan sweep: OrphanSweepStore counts,
// marks, and deletes disconnected graph nodes through backend-neutral Cypher
// seams, computing orphan status as a Go-side anti-join between two bounded
// reads (candidates and connected keys) and applying only key-anchored
// writes for the exact key sets the anti-join produced.
//
// The store computes orphan status via a Go-side anti-join over explicit
// candidate and connected-key reads rather than an inline relationship-
// existence predicate. See store.go.
//
// This is a Pattern-B leaf: it imports the parent cypher package for the
// Executor and Statement types (edge/writer precedent). The parent and
// white-box parent tests must never import this package.
package orphan
