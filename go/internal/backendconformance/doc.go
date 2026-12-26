// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package backendconformance defines the graph-backend conformance matrix,
// reusable read/write corpora, and statement coverage analysis for Neo4j.
//
// The package deliberately keeps the default test path free of live database
// requirements. Integration tests can import the same read and write corpora,
// run them against Neo4j in Compose or remote proof environments, and report
// case results without changing the matrix contract.
//
// Read cases assert either a minimum row count or, through
// [ReadCase.WantRows], the exact rows. The exact-row cases cover the value-flow
// cloud sink statements the reducer runs, answer-truth aggregation and
// optional-match shapes, and semantic :Module write outcomes.
//
// [WriteCorpusFor] appends the semantic :Module write cases built from the
// production semantic-entity writer that the reducer wires for Neo4j.
//
// Statement recording ([DifferentialRecorder] with [WrapGraphQuery] and
// [WrapExecutor]) captures statement fingerprints, callsite attribution, and
// write counters when ESHU_DIFFERENTIAL_CAPTURE=1 for Neo4j statement-coverage
// and writer-coverage gates (#6783, #7212). [ComputeStatementCoverage] joins
// recorded executions against the checked-in statementmanifest builder
// inventory.
package backendconformance
