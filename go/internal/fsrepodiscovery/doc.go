// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package fsrepodiscovery discovers repository identifiers under a local
// filesystem workspace root using only the Go standard library.
//
// DiscoverRepositoryIDs resolves symlinks on the workspace root, validates
// that the root is a directory, and walks non-hidden subdirectories with .git
// marker priority:
//
//   - A directory containing a .git marker (directory, regular file such as a
//     git worktree pointer, or symlink resolving to either) terminates recursion
//     and is returned as a repository root.
//   - Hidden directories whose names start with "." are skipped during
//     traversal so tool state directories never register as repositories.
//   - When any descendant contains a .git marker, discovered descendants take
//     priority over visible files in the enclosing directory.
//   - When no descendant is git-backed and a directory contains at least one
//     visible non-directory file or no subdirectories at all, that directory
//     is treated as a repository root.
//   - When the workspace root itself is the sole discovered repository, the
//     result is []string{"."}; otherwise relative paths are cleaned,
//     slash-normalized, and sorted lexicographically.
//
// Failure modes: DiscoverRepositoryIDs returns a wrapped error if the root
// cannot be resolved, does not exist, cannot be read, or is not a directory.
//
// Caller invariants: this is a pure-stdlib leaf package with zero internal
// Eshu or third-party dependencies so both collector hosts and pure-Go CLI
// supervisors can share one discovery contract without coupling to collector
// implementations.
package fsrepodiscovery
