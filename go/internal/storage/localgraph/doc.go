// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package localgraph provides a pure-Go (CGO_ENABLED=0) embedded SQLite local
// code-graph store and O(changed files) incremental indexer keyed by git
// common-dir and worktree root under the eshulocal data root.
package localgraph
