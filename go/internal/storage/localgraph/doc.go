// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package localgraph provides an embedded SQLite local code-graph store and
// O(changed files) incremental indexer keyed by git common-dir and worktree
// root under the eshulocal data root. Go files always use pure-Go go/ast;
// non-Go languages use direct go-tree-sitter AST extraction under CGO_ENABLED=1
// (with C3.8 per-language differential parity tracking via
// ParityProvenTreeSitterLanguages) and fall back to the pure-Go lexical
// extractor under CGO_ENABLED=0.
//
// Core owns the write/index/SCIP surface (ResolveWorktreeIdentity, Open,
// IndexWorktree, IngestSCIP, WorktreeRoot, Close) and the rebuildable SQLite
// schema (SchemaVersion 1); read-only coding-agent query handlers live in
// eshu-mcp.
package localgraph
