// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"strings"
	"testing"
)

// TestWinnersSupportsGateIsUnconditionallyReadyAndComparesDurableStamps pins
// the gate statement after #12921: ready is unconditionally true (the
// supports readiness gate retired), and FullNeeded still comes from the two
// durable rows only, the retired backfill marker's completion stamp and the
// winners watermark.
func TestWinnersSupportsGateIsUnconditionallyReadyAndComparesDurableStamps(t *testing.T) {
	t.Parallel()

	q := selectSupplyChainImpactWinnersSupportsGateSQL
	for name, want := range map[string]string{
		"unconditional readiness": "TRUE AS ready",
		"marker completion stamp": "SELECT completed_at FROM supply_chain_impact_finding_supports_backfill WHERE marker_name = $1",
		"winners watermark":       "SELECT MIN(m.materialized_at)",
		"winners materialization": "FROM supply_chain_impact_winners_materialization AS m",
		"never-built watermark":   "'-infinity'::timestamptz",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("the gate statement lacks %s: %q", name, want)
		}
	}
	if strings.Contains(q, "fact_records") {
		t.Error("the gate statement reads fact_records")
	}
}

func TestWinnersSupportsGateReadsBothAnswersAndBindsTheMarker(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		row               []any
		wantReady, wantFn bool
	}{
		"not ready":               {[]any{false, false}, false, false},
		"ready, marker older":     {[]any{true, false}, true, false},
		"ready, marker newer":     {[]any{true, true}, true, true},
		"not ready with a stamp":  {[]any{false, true}, false, true},
		"ready false full needed": {[]any{true, false}, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := &fakeQueryer{responses: []fakeRows{{rows: [][]any{tc.row}}}}
			gate, err := readWinnersSupportsGate(context.Background(), q)
			if err != nil {
				t.Fatalf("readWinnersSupportsGate() error = %v", err)
			}
			if gate.Ready != tc.wantReady || gate.FullNeeded != tc.wantFn {
				t.Fatalf("gate = %+v, want ready %v full needed %v", gate, tc.wantReady, tc.wantFn)
			}
			if len(q.args) != 1 || len(q.args[0]) != 1 ||
				q.args[0][0] != SupplyChainImpactSupportsBackfillMarker {
				t.Fatalf("bind arguments = %v, want only the marker name", q.args)
			}
		})
	}

	// No row at all is an error, never a ready table.
	empty := &fakeQueryer{responses: []fakeRows{{}}}
	if _, err := readWinnersSupportsGate(context.Background(), empty); err == nil {
		t.Fatal("an empty gate read was accepted as an answer")
	}
}
