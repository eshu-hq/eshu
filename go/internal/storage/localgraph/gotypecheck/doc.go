// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package gotypecheck provides pure-Go (CGO_ENABLED=0) compiler-exact Go
// static analysis over a local worktree using golang.org/x/tools/go/packages,
// go/types, combined SSA + RTA (for main binaries), and workspace-only
// go/types dynamic interface dispatch.
//
// Analyze discovers Go modules under Options.WorktreeRoot, extracts direct
// static CALLS and REFERENCES edges (including generics, promoted embedded
// methods, function/method values, and package-level var initializers anchored
// to file:<path>), computes concrete-to-interface IMPLEMENTS edges for
// non-empty workspace interfaces, records entrypoint/test/framework/stdlib
// interface and error-type exported-method RootHint entries, and detects closed
// soundness Blockers via both AST/comment scanning (ScanFileAST) and package
// load results.
//
// Guarantees and failure modes:
//   - Compiles strictly under CGO_ENABLED=0 with zero CgoFiles and no
//     dependency on parent package localgraph, internal/parser, or tree-sitter.
//   - Broken, missing, or timed-out Go modules degrade gracefully into
//     ModuleErrors, Timeouts, BlockerTypecheckError, and
//     BlockerMissingCompilerCoverage without failing Analyze or claiming
//     partial exact coverage.
//   - When Options.NodesByPath is supplied, symbol matching binds strictly to
//     provided NodeSpan entries and never fabricates orphan UIDs.
//   - IMPLEMENTS edges and blank compile-time interface assertions
//     (`var _ I = (*T)(nil)`) never emit CALLS edges.
package gotypecheck
