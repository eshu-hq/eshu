// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package fscopy implements pure-Go per-repository incremental filesystem sync
// via internal/collector/discovery/manifest, FD-pinned managed workspace copying with dirty-marker
// crash recovery, clean-git fast-path deltas, safe source file opening,
// gitignore/eshuignore evaluation, and clean-commit binding for Eshu's Git
// collector host without importing internal/parser or tree-sitter.
package fscopy
