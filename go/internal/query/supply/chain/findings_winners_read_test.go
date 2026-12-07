// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

// recordingImpactQueryer captures the SQL the store issues so the read-gate
// selection can be asserted without a live database. It returns a sentinel error
// after recording, which is enough to verify which query was chosen.
type recordingImpactQueryer struct {
	lastQuery string
}

func (q *recordingImpactQueryer) QueryContext(_ context.Context, query string, _ ...any) (*sql.Rows, error) {
	q.lastQuery = query
	return nil, errors.New("recorded")
}

func TestSupplyChainImpactReadGateSelectsQuery(t *testing.T) {
	t.Parallel()

	filter := impact.FindingFilter{Status: "affected_exact", Limit: 51}
	wantWinnersQuery, _ := impact.BuildListFindingsFromWinnersQuery(filter, time.Time{})

	for _, tc := range []struct {
		name        string
		fromWinners bool
		wantQuery   string
	}{
		{"legacy", false, impact.ListFindingsQuery},
		{"winners", true, wantWinnersQuery},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := &recordingImpactQueryer{}
			store := impact.NewPostgresFindingStoreWithReadModel(rec, tc.fromWinners)
			_, _ = store.ListSupplyChainImpactFindings(context.Background(), filter)
			if rec.lastQuery != tc.wantQuery {
				t.Fatalf("%s gate issued the wrong query", tc.name)
			}
		})
	}
}

func TestSupplyChainImpactWinnersReadEnabled(t *testing.T) {
	t.Parallel()

	// Empty/whitespace-only defaults on (#12095). Non-empty values mirror
	// strconv.ParseBool (the env registry's VarBool semantics): 1/t/T/TRUE/true/
	// True enable; 0/f/F/FALSE/false/False and unparseable non-empty tokens
	// disable. This keeps the gate consistent with `eshu config validate`.
	for value, want := range map[string]bool{
		"": true, "   ": true,
		"true": true, "TRUE": true, " true ": true, "True": true,
		"1": true, "t": true, "T": true,
		"false": false, "FALSE": false, "False": false, "0": false, "f": false, "F": false,
		"yes": false, "on": false, "bogus": false,
	} {
		if got := impact.WinnersReadEnabled(value); got != want {
			t.Fatalf("impact.WinnersReadEnabled(%q) = %v, want %v", value, got, want)
		}
	}
}

// TestSupplyChainImpactWinnersReadQueryShape pins the Phase 2 read shape: it
// reads from the maintained winners table alone (#10880 slice 2: payload and
// source_confidence come from the winners row, no fact_records payload join
// and no operator-candidate rescan), and does NOT deduplicate at read time
// (no ROW_NUMBER/PARTITION BY) nor re-join the active-generation tables
// (winner currency is materialization-enforced).
func TestSupplyChainImpactWinnersReadQueryShape(t *testing.T) {
	t.Parallel()

	q := impact.ListFindingsFromWinnersQuery
	for _, want := range []string{
		"FROM supply_chain_impact_canonical_winners AS w",
		"win.payload",
		"win.source_confidence",
		"w.severity_bucket = $12",
		"w.match_reason IN (", // the precise-detection branch parity
		"w.winner_scope_id = ANY($23::text[])",
		// The cursor priority lookup MUST read from the same filtered+grant-scoped
		// set as the page (not the whole winners table), so an out-of-grant
		// after_finding_id cannot influence pagination. Pinned to match legacy
		// canonical_facts cursor semantics.
		"filtered AS NOT MATERIALIZED (",
		"SELECT c.priority_score FROM filtered c WHERE c.finding_id = $17",
		"paged AS MATERIALIZED (",
		"ORDER BY",
		"LIMIT $19",
	} {
		if !strings.Contains(q, want) {
			t.Fatalf("winners read query missing %q", want)
		}
	}
	filteredStart := strings.Index(q, "filtered AS NOT MATERIALIZED (")
	if filteredStart < 0 {
		t.Fatal("winners read query missing filtered CTE")
	}
	winnersRead := q[filteredStart:]
	for _, banned := range []string{
		"ROW_NUMBER()",
		"PARTITION BY canonical_key",
		"JOIN ingestion_scopes",
		"JOIN scope_generations",
		"JOIN fact_records AS refetch",
		"operator_candidates",
		"operator_overrides",
	} {
		if strings.Contains(winnersRead, banned) {
			t.Fatalf("winners read query must not contain %q (defeats O(page) / re-dedups)", banned)
		}
	}
}
