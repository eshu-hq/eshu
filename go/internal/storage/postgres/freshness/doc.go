// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package freshness owns the Postgres read stores and repository-scoped
// coordination primitives for repository freshness, batched selection
// annotation, active scope resolution, and repo-dependency acceptance-unit
// fencing:
//
//   - [RepositoryFreshnessStore] (via [NewRepositoryFreshnessStore] and
//     [NewInstrumentedRepositoryFreshnessStore]) executes the single-repository
//     composite freshness read (retirement tombstone, scope/generation
//     resolution via [RepositoryResolveQuery], lifecycle row, outstanding work
//     stage counts, pending shared enrichment domains, bounded unobserved
//     webhook pushes, and live selection observations) and records query
//     duration and error telemetry when instrumented.
//   - [PageSelectionStore] (via [NewPageSelectionStore]) annotates pages of
//     scope IDs or repository slugs with live selection summaries and lazy
//     latest-generation / successor lookups.
//   - [RepoScopeResolver] resolves batches of canonical repository graph IDs
//     to active (scope_id, generation_id) pairs via
//     [ResolveRepoActiveGenerationsQuery].
//   - [RepoDependencyAcceptanceUnitGate] (via
//     [NewRepoDependencyAcceptanceUnitGate]) serializes per-repository
//     repo-dependency graph replacements under a deferred-maintenance exclusive
//     advisory lock after verifying wall-clock partition lease ownership.
//
// This package is a storage leaf: it imports only Postgres leaf helpers (db,
// intents, lock, membership), contracts, scope/selection, status, and
// telemetry, and never imports the parent storage/postgres package.
package freshness
