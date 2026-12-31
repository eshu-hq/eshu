// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package valueflow owns the Postgres persistence stores, fact-envelope
// loaders, and bounded file-fold reader supporting code value-flow analysis
// and projected-source retraction:
//
//   - [CodeCallIntentWriter] (with [NewCodeCallIntentWriter] and
//     [NewCodeCallIntentWriterWithInstruments]) wraps the shared intent
//     acceptance writer for code-call projection intents.
//   - [TaintEvidenceLoader] and [InterprocEvidenceLoader] scan raw
//     code_taint_evidence and code_interproc_evidence fact envelopes through
//     [FactKindLister] (satisfied in production by root
//     storage/postgres.FactStore), leaving typed decode and quarantine
//     classification in the reducer.
//   - [CodeValueFlowBackfillStateStore] persists per-source startup backfill
//     completion markers (code_value_flow_backfill_state).
//   - [CodeValueFlowCurrentGenerationStore] pages active repository-scope
//     generations from ingestion_scopes for stale value-flow cleanup.
//   - [ValueFlowFixpointComponentStore] caches solved weak-component fixpoint
//     results (value_flow_fixpoint_components) keyed by content hash.
//   - [ValueFlowProgramInputStore] loads bounded active code_calls edges plus
//     repository-scoped summaries (via code/functions) and function_sources
//     for reducer Program assembly.
//   - [ProjectedSourceEdgeStore] records the superset source-node uid ledger
//     (projected_source_edge) for generic evidence-source edge retraction.
//   - [FoldPythonReachabilityFiles] pages one scope generation's file facts
//     filtered by payload key/value allowlist under an LSN-fenced or
//     repeatable-read snapshot and folds each row on the fly without retaining
//     pages in memory (#9860).
//
// This package is a storage leaf: it imports only Postgres leaf helpers
// (array, backfill, code/functions, db, filters, intents, internal/pgshared),
// facts, contracts, sdk/go/parsercontract/analysis packages, and telemetry,
// and never imports the parent storage/postgres package.
package valueflow
