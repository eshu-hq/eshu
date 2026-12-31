// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package functions owns the Postgres durable function-metadata stores and raw
// fact-envelope loaders supporting interprocedural value-flow analysis (#2931,
// #4754):
//
//   - [FunctionSummaryStore] persists per-function summary snapshots
//     (function_summaries) with idempotent upserts, repository-scoped
//     transactional replacement, and deterministic snapshot reloads.
//   - [FunctionSourceStore] persists param-level taint source ports
//     (function_sources) with idempotent upserts, repository-scoped
//     transactional replacement, and deterministic source reloads.
//   - [FunctionGraphIDStore] persists the generation-independent
//     FunctionID->graph-uid mapping (function_graph_ids) so cross-repo
//     fixpoint findings project onto canonical Function nodes by uid.
//   - [SourceFactLoader] and [SummaryFactLoader] load raw code_function_source
//     and code_function_summary envelopes through the narrow [FactKindLister]
//     seam (satisfied in production by root storage/postgres.FactStore),
//     leaving typed decode and quarantine classification in the reducer.
//
// This package is a storage leaf: it imports only storage/postgres/db, facts,
// facts/code, and sdk/go/parsercontract/analysis packages, and never imports
// the parent storage/postgres package.
package functions
