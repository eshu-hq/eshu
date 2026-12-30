// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package githost owns the pure-Go core host half of Eshu's Git repository
// collection pipeline: repository sync configuration, filesystem repository ID
// discovery, GitHub/GitLab org/group listing and explicit selection, membership
// selection observation, webhook trigger and priority selectors with
// sweep-yield probes, selection backpressure, incremental delta baseline and
// 32-hop chain-depth resolution (DeltaBaselineResolver,
// DeltaChainDepthResolver), per-repo internal/collector/discovery/manifest-backed incremental
// filesystem sync with post-commit persistence, pre-parse skip/reprojection
// side effects, and two-lane streaming orchestration invoking the out-of-tree
// Git satellite via go/internal/collector/gitsatellite.
//
// Remote Git syncs diff chained activeCommit..newRef deltas bounded by a
// metadata-only fullCommit..newRef 50% cumulative growth valve
// (delta_exceeds_base_half) and a 32-hop chain cap via optional
// DeltaChainDepthResolver (delta_chain_depth_exceeded), forward
// delta_incremental and repos_dir to the satellite, and rely on
// gitsatellite.Client.StreamRepository to fail closed with
// gitsatellite.ErrMissingDeltaIncremental if a streamed delta repository fact
// omits delta_incremental == true. Satellite readiness is verified lazily only
// when a cycle actually has repositories to stream, keeping idle polls at zero
// satellite spawns.
//
// WebhookTriggerRepositorySelector leaves its scheduled reconcile interval at
// zero (Interval: 0) so periodic 24-hour reconciles and graph_dirty recovery
// stay deferred to NativeRepositorySelector while explicit fleet
// (ReindexWatermark) and per-repository (RepositoryReindexWatermark) reindex
// watermarks remain active. GitSource skips full-repository
// countRepositoryFiles walks on delta repositories, classifying and ordering
// deltas by len(repo.FileTargets).
//
// Stale git lock recovery parses lock contention errors from fetch, checkout,
// symbolic-ref, worktree add, and linked-worktree operations, removes
// validated regular .lock files aged at least 5 minutes with a WARN log, and
// clears .lock files created during a killed fetch attempt before retrying.
// Containment is enforced strictly inside the checkout's non-symlink gitdir
// (per-worktree locks such as index.lock and HEAD.lock) and, for linked
// worktrees, the validated commondir resolved relative to gitdir per
// gitrepository-layout(5) strictly for allowlisted shared locks
// (packed-refs.lock, config.lock, shallow.lock, and refs/**/*.lock), rejecting
// symlinked gitdir/commondir pointers, non-allowlisted commondir paths, and
// escaping paths fail-closed. Both stale-lock removal and killed-attempt sweeps rely on a
// single-writer-per-checkout precondition (no concurrent live git writer on the
// same checkout or shared commondir).
//
// This package is strictly pure-Go and never imports internal/parser,
// internal/collector/repo, internal/collector/git, tree-sitter, or runtime/cgo.
package githost
