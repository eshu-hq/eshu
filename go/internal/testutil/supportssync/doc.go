// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package supportssync fills the supply-chain impact supports table from
// finding facts a live proof seeded with raw SQL, through the production
// writer transaction surface. It exists for tests only: production supports
// are written by the impact writer's maintainer in the pass transaction, and
// no readiness marker gates them since #12921 retired the Gen-1 backfill.
//
// It is its own package, not part of postgresproof, because it imports the
// storage/postgres root and postgresproof is imported by that package's own
// tests.
package supportssync
