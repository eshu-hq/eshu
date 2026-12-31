// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"
)

// TestSelectiveActiveWorkProbesUsePerRowFilter guards #6794 review finding
// F-03. The drain EXISTS (observer.ActiveReducerGraphWorkQuery, polled by the code-call
// quiescence loop) and the producer write-backpressure gate
// (observer.ReducerGraphWriteTimeoutDepthQuery) filter to a handful of rows. With the
// materialized scope-state CTE they had to build one row per ingestion scope
// before matching: on a 5k-scope fixture the drain EXISTS went from 0.1ms to
// 5ms with one qualifying row, and the gate from 0.6ms to 4.8ms with 50. These
// selective probes keep the per-row join form; the full-set aggregates keep
// the materialized form, which reads half the buffers there.
func TestSelectiveActiveWorkProbesUsePerRowFilter(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"observer.ActiveReducerGraphWorkQuery":        observer.ActiveReducerGraphWorkQuery,
		"observer.ReducerGraphWriteTimeoutDepthQuery": observer.ReducerGraphWriteTimeoutDepthQuery,
	} {
		if strings.Contains(query, "active_fact_work_items_scope_state") {
			t.Fatalf("%s must not materialize per-scope state before its selective filter:\n%s", name, query)
		}
		if !strings.Contains(query, "LEFT JOIN scope_generations AS active_generation") {
			t.Fatalf("%s must use the per-row active-work filter:\n%s", name, query)
		}
	}
}
