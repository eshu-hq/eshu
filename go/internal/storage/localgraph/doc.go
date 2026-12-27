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
// Core owns the write/index/SCIP/compiler-exact surface
// (ResolveWorktreeIdentity, Open, IndexWorktree, IngestSCIP, AnalyzeGo,
// EvaluateDeadCode, WorktreeRoot, Close) and the rebuildable SQLite schema
// (SchemaVersion 2, including the cascade-owned file_exactness,
// exactness_blockers, and symbol_roots tables); read-only coding-agent query
// handlers live in eshu-mcp.
//
// Store.AnalyzeGo commits go/types + combined SSA/RTA + workspace-only
// go/types interface-dispatch edges with resolution_method compiler_go
// (ResolutionCompilerGo) and concrete-to-interface EdgeKindImplements edges
// under strict scip > compiler_go > heuristic write precedence.
// Store.EvaluateDeadCode projects the normalized tables inside a single
// read-only SQLite WAL transaction into the shared
// github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode certifier, which
// promotes a scope to exact truth only when every in-scope file carries fresh
// compiler_go/scip coverage with zero blockers. The pure Go type-checking
// engine lives in the gotypecheck subpackage.
// External eshu-mcp readers must tolerate schema version 2.
package localgraph
