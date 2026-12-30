// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Hermetic proofs of the budgeted keyed scope expansion (#11836, T6): the
// budget's default resolution, the contract bump that pins the new
// statements, and the build_idents phase the tick and the explain exports
// both run.

// scopeExpandFakeTx records every statement the build_idents phase runs and
// scripts the per-pair insert's RowsAffected by the pair's scope id.
type scopeExpandFakeTx struct {
	pairs    [][2]string
	rows     map[string]int64
	queries  []string
	deferred []any
}

func (tx *scopeExpandFakeTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	tx.queries = append(tx.queries, query)
	switch query {
	case insertWinnersKeyedScopePairIdentsSQL:
		return phaseFakeResult{rows: tx.rows[args[0].(string)]}, nil
	case deleteWinnersKeyedDeferredScopeRowsSQL:
		tx.deferred = args
		return phaseFakeResult{rows: int64(len(args[0].([]string)))}, nil
	}
	return phaseFakeResult{}, nil
}

func (tx *scopeExpandFakeTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if len(tx.queries) >= 2000 {
		return nil, errors.New("scopeExpandFakeTx: query call limit exceeded")
	}
	tx.queries = append(tx.queries, query)
	if query != selectWinnersKeyedScopePairsSQL {
		return nil, errors.New("unscripted query")
	}
	return &scopePairRows{pairs: tx.pairs, at: -1}, nil
}

func (*scopeExpandFakeTx) Commit() error   { return nil }
func (*scopeExpandFakeTx) Rollback() error { return nil }

// scopePairRows serves the scripted scope pairs as rows.
type scopePairRows struct {
	pairs [][2]string
	at    int
}

func (r *scopePairRows) Next() bool { r.at++; return r.at < len(r.pairs) }
func (r *scopePairRows) Scan(dest ...any) error {
	*dest[0].(*string), *dest[1].(*string) = r.pairs[r.at][0], r.pairs[r.at][1]
	return nil
}
func (*scopePairRows) Err() error   { return nil }
func (*scopePairRows) Close() error { return nil }

// distinctInOrder drops repeats of a statement, keeping first positions.
func distinctInOrder(stmts []string) []string {
	var out []string
	for _, stmt := range stmts {
		if !slices.Contains(out, stmt) {
			out = append(out, stmt)
		}
	}
	return out
}

// TestWinnersKeyedScopeBudgetResolvesTheDefault pins B3: the budget is the
// store field, and a non-positive value means the 50,000-row default.
func TestWinnersKeyedScopeBudgetResolvesTheDefault(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		field int
		want  int64
	}{{0, 50000}, {-3, 50000}, {7, 7}, {1, 1}} {
		got := SupplyChainImpactWinnersStore{ChunkMaxScopeRows: tc.field}.chunkBounds().ScopeRows
		if got != tc.want {
			t.Errorf("ChunkMaxScopeRows=%d resolves to %d, want %d", tc.field, got, tc.want)
		}
	}
	if defaultWinnersChunkMaxScopeRows != 50000 {
		t.Fatalf("default scope budget = %d, want 50000 (ruling B3)", defaultWinnersChunkMaxScopeRows)
	}
}

// TestSupplyChainImpactWinnersContractV9PinsTheScopeExpansion pins D: the
// budgeted expansion changes which keys a tick visits, so the contract is
// bumped to 9 and the pinned set carries the new statements instead of the
// single expansion CTAS.
func TestSupplyChainImpactWinnersContractV9PinsTheScopeExpansion(t *testing.T) {
	t.Parallel()

	if SupplyChainImpactWinnersContractVersion < 9 {
		t.Fatalf("winners contract version = %d, want >= 9 (#11836)", SupplyChainImpactWinnersContractVersion)
	}
	if _, ok := supplyChainImpactWinnersContractPins[9]; !ok {
		t.Fatal("winners contract version 9 has no pinned hash")
	}
	stmts := supplyChainImpactWinnersContractStatements()
	for name, stmt := range map[string]string{
		"pair list":      selectWinnersKeyedScopePairsSQL,
		"pair insert":    insertWinnersKeyedScopePairIdentsSQL,
		"deferred split": deleteWinnersKeyedDeferredScopeRowsSQL,
	} {
		if !slices.Contains(stmts, stmt) {
			t.Errorf("contract statements omit the scope expansion %s", name)
		}
	}
	if slices.Contains(stmts, buildWinnersKeyedScopeIdentsSQL) {
		t.Error("contract statements still pin the single expansion CTAS the tick no longer runs")
	}
}

// TestWinnersKeyedBuildIdentsPhaseRunsTheTickList pins B1 and B2 on the
// statements the phase sends: oldest pair always admitted, admission stops
// once the running sum reaches the budget, a pair is never split, the
// deferred pairs leave the admitted window before the identifier table
// reads it, and the distinct statements in order are exactly
// winnersKeyedBuildIdentsStmts, the list the contract pins.
func TestWinnersKeyedBuildIdentsPhaseRunsTheTickList(t *testing.T) {
	t.Parallel()

	tx := &scopeExpandFakeTx{
		pairs: [][2]string{{"a", "ga"}, {"b", "gb"}, {"c", "gc"}, {"d", "gd"}},
		rows:  map[string]int64{"a": 4, "b": 0, "c": 6, "d": 3},
	}
	got, err := buildWinnersKeyedIdentsPhase(context.Background(), tx, 5)
	if err != nil {
		t.Fatalf("build_idents phase: %v", err)
	}
	want := winnersScopeExpansion{pairsExpanded: 3, pairsEmpty: 1, pairsDeferred: 1, rowsExpanded: 10}
	if got != want {
		t.Fatalf("expansion = %+v, want %+v (a:4 and the empty b stay under 5, c is admitted whole, d defers)", got, want)
	}
	if len(tx.deferred) != 2 || !slices.Equal(tx.deferred[0].([]string), []string{"d"}) ||
		!slices.Equal(tx.deferred[1].([]string), []string{"gd"}) {
		t.Fatalf("deferred split args = %v, want [[d] [gd]]", tx.deferred)
	}
	if ran := distinctInOrder(tx.queries); !slices.Equal(ran, winnersKeyedBuildIdentsStmts) {
		t.Fatalf("build_idents ran %d distinct statements, want the %d of winnersKeyedBuildIdentsStmts in order", len(ran), len(winnersKeyedBuildIdentsStmts))
	}
	split := slices.Index(tx.queries, deleteWinnersKeyedDeferredScopeRowsSQL)
	idents := slices.Index(tx.queries, buildWinnersKeyedIdentsSQL)
	if split < 0 || idents < 0 || split > idents {
		t.Fatalf("deferred split at %d, identifier build at %d: the split must run first", split, idents)
	}

	first := &scopeExpandFakeTx{pairs: [][2]string{{"x", "gx"}, {"y", "gy"}}, rows: map[string]int64{"x": 90, "y": 1}}
	if got, err := buildWinnersKeyedIdentsPhase(context.Background(), first, 5); err != nil ||
		got != (winnersScopeExpansion{pairsExpanded: 1, pairsDeferred: 1, rowsExpanded: 90}) {
		t.Fatalf("over-budget first pair = %+v, %v; the first pair is always admitted whole", got, err)
	}
	all := &scopeExpandFakeTx{pairs: [][2]string{{"x", "gx"}}, rows: map[string]int64{"x": 2}}
	if _, err := buildWinnersKeyedIdentsPhase(context.Background(), all, 5); err != nil {
		t.Fatalf("drained window: %v", err)
	}
	if slices.Contains(all.queries, deleteWinnersKeyedDeferredScopeRowsSQL) {
		t.Fatal("a window with no deferred pair still ran the deferred split")
	}

	exact := &scopeExpandFakeTx{pairs: [][2]string{{"a", "ga"}, {"b", "gb"}}, rows: map[string]int64{"a": 5, "b": 1}}
	if got, err := buildWinnersKeyedIdentsPhase(context.Background(), exact, 5); err != nil ||
		got != (winnersScopeExpansion{pairsExpanded: 1, pairsDeferred: 1, rowsExpanded: 5}) {
		t.Fatalf("a pair that lands exactly on the budget = %+v, %v; admission stops once the sum reaches the budget", got, err)
	}
}

// TestWinnersKeyedScopePairIdentsReadNoPayload pins the I/O half of B1: the
// per-pair read names only the plain identifier columns of one pair, so it
// never detoasts a payload.
func TestWinnersKeyedScopePairIdentsReadNoPayload(t *testing.T) {
	t.Parallel()

	if strings.Contains(insertWinnersKeyedScopePairIdentsSQL, "payload") {
		t.Fatal("the per-pair scope expansion reads the payload")
	}
	if !strings.Contains(insertWinnersKeyedScopePairIdentsSQL, "WHERE fact.scope_id = $1 AND fact.generation_id = $2") {
		t.Fatal("the per-pair scope expansion is not bounded to one (scope, generation) pair")
	}
	if !strings.Contains(createWinnersKeyedScopeIdentsSQL, "CREATE TEMP TABLE "+winnersKeyedScopeIdentsTable+" (") {
		t.Fatal("the scope expansion table is not created empty before the per-pair inserts")
	}
	for _, filter := range []string{"status", "active_generation_id", "superseded"} {
		if strings.Contains(insertWinnersKeyedScopePairIdentsSQL, filter) {
			t.Fatalf("the per-pair scope expansion filters by generation state (%s): superseded pairs must expand (B5)", filter)
		}
	}
}

// TestWinnersKeyedExplainExportsRunTheTickPhase pins that every keyed explain
// export builds identifiers through the tick's own phase function, so the
// explained plans are drawn over the tick's expansion.
func TestWinnersKeyedExplainExportsRunTheTickPhase(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "supply_chain_impact_winners_keyed_explain_export_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	funcs := regexp.MustCompile(`(?m)^func (ExplainWinnersKeyed[A-Za-z]*ForTest)\(`).FindAllStringSubmatchIndex(string(raw), -1)
	if len(funcs) == 0 {
		t.Fatal("no keyed explain export found")
	}
	for i, m := range funcs {
		end := len(raw)
		if i+1 < len(funcs) {
			end = funcs[i+1][0]
		}
		body := string(raw[m[0]:end])
		name := string(raw[m[2]:m[3]])
		if !strings.Contains(body, "buildWinnersKeyedIdentsPhase(") {
			t.Errorf("%s does not build identifiers through buildWinnersKeyedIdentsPhase", name)
		}
		if strings.Contains(body, "range winnersKeyedBuildIdentsStmts") {
			t.Errorf("%s replays the statement list instead of the tick phase", name)
		}
	}
}
