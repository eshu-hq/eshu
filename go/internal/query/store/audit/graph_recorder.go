// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"context"
	"maps"
	"sync"
)

// GraphRead is one Cypher statement a store sent through the graph read port,
// with its parameters, as a GraphRecorder captured it.
type GraphRead struct {
	// Cypher is the statement text exactly as the store built it.
	Cypher string
	// Params is a copy of the parameter map the store passed.
	Params map[string]any
	// Single marks a RunSingle call, which reads at most one row.
	Single bool
}

// GraphRecorder captures every statement a store sends through the graph read
// port and answers each with no rows, so a probe can drive a production graph
// store through a branch and read back the exact Cypher and parameters it
// chose, with no graph backend.
//
// Its two methods have the signatures of querycontract.GraphQuery, the graph
// read port production graph stores take (Neo4jReader implements it in
// production), so a *GraphRecorder satisfies that interface, and any narrower
// Run-only port, structurally without this package importing querycontract.
// Every read through that port reaches the graph backend; ClassifyGraph
// attributes it to StoreGraph.
//
// Rows, when set, supplies rows for a statement instead of an empty answer, so
// a probe can walk a multi-step store past its first read. GraphRecorder is
// safe for concurrent use, as the port requires.
type GraphRecorder struct {
	// Rows optionally returns the rows for one statement; nil means no rows.
	Rows func(cypher string) []map[string]any

	mu    sync.Mutex
	reads []GraphRead
}

// Reads returns a copy of the reads captured so far, in order.
func (r *GraphRecorder) Reads() []GraphRead {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]GraphRead(nil), r.reads...)
}

// Reset drops the captured reads.
func (r *GraphRecorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads = nil
}

func (r *GraphRecorder) record(cypher string, params map[string]any, single bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads = append(r.reads, GraphRead{Cypher: cypher, Params: maps.Clone(params), Single: single})
}

func (r *GraphRecorder) rows(cypher string) []map[string]any {
	if r.Rows == nil {
		return nil
	}
	return r.Rows(cypher)
}

// Run records the statement and returns the rows Rows supplies, or none.
func (r *GraphRecorder) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	r.record(cypher, params, false)
	return r.rows(cypher), nil
}

// RunSingle records the statement as one read and returns the first row Rows
// supplies, or (nil, nil) for no rows, as Neo4jReader.RunSingle does.
func (r *GraphRecorder) RunSingle(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
	r.record(cypher, params, true)
	if rows := r.rows(cypher); len(rows) > 0 {
		return rows[0], nil
	}
	return nil, nil
}
