// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package evidence holds the supply-chain impact evidence reads and fills
// of the Postgres storage layer: the authorized-evidence loader, the
// advisory-group projection enqueuer, the package/repository/SBOM holder
// reads, the scoped and out-of-stamp finding-package lists, the manifest
// dependency generation reads, the owner-scope and key-presence backfills,
// the stable-key fill pause probe, the dead-letter observer, and the
// finding-fact write stop watch and classification.
//
// Holder reads are free functions over [pgshared.FanOutHandles] or
// [pgshared.ScopeIDReader]; the fanout store delegates to them so the
// fan-out port keeps one concrete implementation and the two leaves never
// import each other. The authorized loader builds its fact store and
// snapshot through seams the postgres root wiring injects, so this leaf
// never constructs the root fact store.
//
// This package must not import the postgres root package, the fanout
// package, or any upward layer (reducer, projector, collector, query).
package evidence
