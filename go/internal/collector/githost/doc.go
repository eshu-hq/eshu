// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package githost owns the pure-Go core host half of Eshu's Git repository
// collection pipeline (Arbiter Fork 3): repository sync configuration,
// filesystem repository ID discovery, GitHub/GitLab org/group listing and
// explicit selection, membership selection observation, webhook trigger and
// priority selectors with sweep-yield probes, selection backpressure,
// incremental delta baseline and 32-hop chain-depth resolution
// (DeltaBaselineResolver, DeltaChainDepthResolver), per-repo internal/fsmanifest-backed
// incremental filesystem sync with post-commit persistence, pre-parse
// skip/reprojection side effects, and two-lane streaming orchestration
// invoking the out-of-tree Git satellite via go/internal/collector/gitsatellite.
//
// This package is strictly pure-Go and never imports internal/parser,
// internal/collector/repo, internal/collector/git, tree-sitter, or runtime/cgo.
package githost
