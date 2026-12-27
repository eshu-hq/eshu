// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package exactdeadcode implements a pure-Go, transport-free, per-scope exact
// dead-code evaluator and truth-level certifier for localgraph snapshots.
//
// The package depends only on the Go standard library and never imports SQLite,
// parent package localgraph, gotypecheck, tree-sitter, or runtime/cgo. Callers
// project normalized localgraph tables (files, file_exactness, nodes, edges,
// exactness_blockers, symbol_roots, and skipped source paths) into a Snapshot
// and invoke Evaluate or CertifyScope.
//
// Soundness and fail-closed invariants:
//   - Two-pass reachability separates production liveness (Pass 1) from test
//     liveness (Pass 2). Production symbols reachable only from tests are
//     reported in TestOnlyConsumers (TestOnlyConsumers: true) and never in Dead.
//   - Only CALLS and REFERENCES edges participate in reachability. IMPLEMENTS
//     edges alone (such as blank `var _ I = (*T)(nil)` assertions) never
//     suppress dead candidates.
//   - Package-level var initializer REFERENCES anchored to `file:<path>` are
//     treated as live roots (production for non-test files, test for *_test.go).
//   - CertifyScope is the single authoritative predicate for TruthExact vs
//     TruthDerived and fails closed on all six exactness clauses: non-empty
//     scope, fresh compiler_go/scip file_exactness coverage, zero blockers
//     across all files in scope (including generated and test files) plus
//     skipped files, Go-only exact language certification, module-wide
//     go_linkname and partial-module sibling checks, and untruncated output
//     (covering candidate-scan cap, limit, offset > 0, and max_bytes).
package exactdeadcode
