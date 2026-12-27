// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package prescancache persists per-repository pre-scan state so delta
// snapshots only re-scan changed files rather than re-reading and parsing the
// full repository on every edit.
//
// Each repository scope owns an atomic JSON cache file under
// <ReposDir>/.eshu-prescan-cache/<repo-key>.json keyed by schema version (v2),
// scope ID, canonical repository root, go.mod digest (derived from persisted
// GoModRelPaths), parser/schema version, and discovery config digest. Fenced
// deltas additionally enforce a strict non-empty HeadCommitSHA match
// (LoadForDelta / LoadForFencedFastPath), and the warm fenced fast path
// requires HasSymlinks == false so callers can skip full-tree discovery walks
// and O(N) os.Stat loops over unchanged files.
//
// RepoCache stores discovered pre-scan paths, go.mod paths, symlink presence,
// per-file capped SHA-256 stats (healing mtime-only drift on unfenced deltas
// without re-parsing), import-map symbol names (including parse-derived names
// for php/js/ts/tsx populated on full snapshots, with same-directory .kt/.kts
// sibling invalidation on Kotlin changes or deletions), Go Pass 1
// PrescanFileEvidence, Go Pass 5 ChainedDirectMethodCallRoots, and per-package
// InterfaceReturnsDigest values. Any cache miss, decode error, or key mismatch
// falls back cleanly to a full pre-scan and rewrites the cache.
package prescancache
