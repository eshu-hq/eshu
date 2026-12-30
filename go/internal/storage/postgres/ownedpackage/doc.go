// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package ownedpackage owns the Postgres owned-package dependency target reader
// and OSV name resolver:
//
//   - [Store.ListOwnedPackageDependencyTargets] loads active Git dependency
//     declarations bounded to a hash-slot or virtual-slot-progress window, with
//     repeatable-read delta-overlay support via `facts/overlay`.
//   - [Store.ResolveOwnedPackageNames] resolves OSV package names onto stored
//     owned `(entity_name, version)` targets, key hashes, and virtual slots using
//     slices of the reader's active-generation and folded-entity SQL statements.
//
// Callers construct handles with [NewStore]. This package never imports root
// `storage/postgres`.
package ownedpackage
