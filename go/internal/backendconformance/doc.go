// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package backendconformance defines the graph-backend conformance matrix
// and the reusable Neo4j read/write test corpora.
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
package backendconformance
