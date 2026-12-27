// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package prescancache persists per-repository pre-scan state so delta
// snapshots only re-scan changed files rather than re-reading and parsing the
// full repository on every edit.
//
// Each repository scope owns an atomic JSON cache file under
// <ReposDir>/.eshu-prescan-cache/<repo-key>.json keyed by schema version (v2),
// scope ID, canonical repository root, go.mod digest, parser/schema version,
// and discovery config digest. It caches discovered pre-scan paths, go.mod
// paths, symlink presence, per-file capped SHA-256 stats, import-map symbol
// names (including parse-derived names for php/js/ts/tsx populated on full
// snapshots), Go Pass 1 PrescanFileEvidence, Go Pass 5
// ChainedDirectMethodCallRoots, and per-package InterfaceReturnsDigest values.
// Any cache miss, decode error, or key mismatch falls back cleanly to a full
// pre-scan and rewrites the cache.
package prescancache
