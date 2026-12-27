// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package fsmanifest persists per-repository filesystem manifests and performs
// stat-first delta detection for filesystem-mode collection.
//
// Each repository owns an atomic JSON manifest under
// <ReposDir>/.eshu-fs-manifest.v2/<repo-key>.json recording per-file size,
// mtime, and SHA-256 content digests along with ignore-control digests and
// optional clean-git commit state. Shard 0 separately tracks the pre-shard
// discovered repository set in <ReposDir>/.eshu-fs-discovered-repos.v2.json
// so corpus-level membership changes remain observable across shards.
//
// This package uses the Go standard library only and never imports parent
// collector packages.
package fsmanifest
