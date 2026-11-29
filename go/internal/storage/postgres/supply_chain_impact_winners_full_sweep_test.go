// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestWinnersFullSweepBatchStatementsNeverStampWatermarkOrContract pins the
// #11119 rule that no batch stamps or creates the watermark row or the
// contract: only the final transaction does.
func TestWinnersFullSweepBatchStatementsNeverStampWatermarkOrContract(t *testing.T) {
	for i, stmt := range winnersFullSweepBatchStatements() {
		for _, forbidden := range []string{
			// The watermark and the contract share this singleton row.
			"supply_chain_impact_winners_materialization",
			"contract_hash",
		} {
			if strings.Contains(stmt, forbidden) {
				t.Fatalf("batch statement %d writes or reads %s; only the final transaction may", i, forbidden)
			}
		}
	}
}

// TestWinnersFullSweepSetsOnlyLockAndStatementTimeout pins the ruling's ban on
// any SET beyond lock_timeout and statement_timeout on the sweep path.
func TestWinnersFullSweepSetsOnlyLockAndStatementTimeout(t *testing.T) {
	set := regexp.MustCompile(`(?i)\bSET\s+(LOCAL\s+)?([a-z_]+)`)
	stmts := append(winnersFullSweepBatchStatements(), winnersFullSweepControlStatements()...)
	stmts = append(stmts, winnersFullSweepMarkStatements()...)
	for i, stmt := range stmts {
		for _, m := range set.FindAllStringSubmatch(stmt, -1) {
			name := strings.ToLower(m[2])
			switch name {
			case "lock_timeout", "statement_timeout", "transaction":
			default:
				// UPDATE ... SET col = ... is a column list, not a GUC.
				// So is INSERT ... ON CONFLICT DO UPDATE SET (the NVD
				// trip tally the drains carry).
				if upper := strings.ToUpper(stmt); strings.Contains(upper, "UPDATE ") || strings.Contains(upper, "DO UPDATE\n") {
					continue
				}
				t.Fatalf("sweep statement %d sets %q; only lock_timeout and statement_timeout are allowed", i, name)
			}
		}
		if strings.Contains(strings.ToLower(stmt), "work_mem") {
			t.Fatalf("sweep statement %d touches work_mem", i)
		}
	}
}

// TestWinnersFullSweepCompareAndSetIsNullSafe pins the cursor compare-and-set:
// it matches full_id, a running sweep, and the five cursor columns with IS
// NOT DISTINCT FROM, so the NULL start cursor compares equal to NULL.
func TestWinnersFullSweepCompareAndSetIsNullSafe(t *testing.T) {
	for name, stmt := range map[string]string{
		"advance": advanceWinnersFullSweepSQL,
		"finish":  finishWinnersFullSweepSQL,
	} {
		for _, want := range []string{
			"full_id = $1::bigint",
			"s_start IS NOT NULL",
			"IS NOT DISTINCT FROM ROW($2::text, $3::text, $4::text, $5::text, $6::text)",
		} {
			if !strings.Contains(stmt, want) {
				t.Fatalf("%s compare-and-set lacks %q", name, want)
			}
		}
	}
	if !strings.Contains(startWinnersFullSweepSQL, "full_id = $1::bigint") {
		t.Fatalf("start compare-and-set must match the read full_id")
	}
}

// fullSweepCASTx answers one compare-and-set with zero rows: another pod
// advanced the cursor first.
type fullSweepCASTx struct {
	queries   []string
	committed bool
}

func (t *fullSweepCASTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	t.queries = append(t.queries, query)
	return &noRows{}, nil
}

// noRows is an empty result set.
type noRows struct{}

func (*noRows) Next() bool        { return false }
func (*noRows) Scan(...any) error { return fmt.Errorf("scan on empty rows") }
func (*noRows) Err() error        { return nil }
func (*noRows) Close() error      { return nil }

func (t *fullSweepCASTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("no exec expected")
}
func (t *fullSweepCASTx) Commit() error   { t.committed = true; return nil }
func (t *fullSweepCASTx) Rollback() error { return nil }

// TestAdvanceWinnersFullSweepLostRaceReturnsNil pins the two-pod race: a
// compare-and-set that updates zero rows reports the race (nil) instead of
// an advanced row, so the caller rolls its batch back.
func TestAdvanceWinnersFullSweepLostRaceReturnsNil(t *testing.T) {
	tx := &fullSweepCASTx{}
	got, err := advanceWinnersFullSweep(context.Background(), tx, winnersFullSweepAdvance{
		FullID: 4, Lo: nil, Hi: &WinnersAuditRangeIdent{"p", "r", "d", "c", "a"},
	})
	if err != nil {
		t.Fatalf("advance: %v", err)
	}
	if got != nil {
		t.Fatalf("lost race returned %+v, want nil", got)
	}
	if len(tx.queries) != 1 || tx.queries[0] != advanceWinnersFullSweepSQL {
		t.Fatalf("advance ran %d queries, want the one compare-and-set", len(tx.queries))
	}
}

// TestNextWinnersFullSweepBudget pins the adaptive copies budget from M1:
// halve after a batch over the 20 s target, never below the floor that keeps
// the largest measured identifier (2,373 copies) inside one batch, and grow
// back toward the maximum after a fast batch.
func TestNextWinnersFullSweepBudget(t *testing.T) {
	cases := []struct {
		name    string
		budget  int64
		elapsed time.Duration
		want    int64
	}{
		{"over target halves", 50000, 25 * time.Second, 25000},
		{"halving stops at the floor", 3000, 40 * time.Second, WinnersFullSweepMinCopies},
		{"fast batch grows", 10000, 2 * time.Second, 20000},
		{"growth stops at the maximum", 40000, 2 * time.Second, WinnersFullSweepMaxCopies},
		{"on target holds", 30000, 12 * time.Second, 30000},
		{"zero budget reads as the slow-start floor", 0, 0, WinnersFullSweepMinCopies},
	}
	for _, tc := range cases {
		if got := nextWinnersFullSweepBudget(tc.budget, tc.elapsed); got != tc.want {
			t.Fatalf("%s: nextWinnersFullSweepBudget(%d, %s) = %d, want %d", tc.name, tc.budget, tc.elapsed, got, tc.want)
		}
	}
}

// TestHalveWinnersFullSweepBudget pins the abort retry: half, clamped to the
// floor, and no retry once the budget is at or below the floor.
func TestHalveWinnersFullSweepBudget(t *testing.T) {
	cases := []struct {
		budget, want int64
		ok           bool
	}{
		{50000, 25000, true},
		{3125, WinnersFullSweepMinCopies, true},
		{WinnersFullSweepMinCopies, WinnersFullSweepMinCopies, false},
		{7, 7, false},
	}
	for _, tc := range cases {
		if got, ok := halveWinnersFullSweepBudget(tc.budget); got != tc.want || ok != tc.ok {
			t.Fatalf("halveWinnersFullSweepBudget(%d) = %d, %v; want %d, %v", tc.budget, got, ok, tc.want, tc.ok)
		}
	}
}

// TestWinnersFullSweepStartAndFinishLostRaceReturnNil pins the other two
// compare-and-sets: a start or a finish that updates zero rows reports the
// race (nil), so the caller rolls back instead of committing over another
// pod's sweep.
func TestWinnersFullSweepStartAndFinishLostRaceReturnNil(t *testing.T) {
	ctx := context.Background()
	tx := &fullSweepCASTx{}
	started, err := startWinnersFullSweep(ctx, tx, 3, SupplyChainImpactWinnersContractVersion,
		time.Unix(100, 0).UTC(), time.Time{}, true, "contract_version")
	if err != nil || started != nil {
		t.Fatalf("start lost race = %+v, %v; want nil, nil", started, err)
	}
	finished, err := finishWinnersFullSweep(ctx, tx, 3, &WinnersAuditRangeIdent{"p", "r", "d", "c", "a"})
	if err != nil || finished != nil {
		t.Fatalf("finish lost race = %+v, %v; want nil, nil", finished, err)
	}
	if len(tx.queries) != 2 || tx.queries[0] != startWinnersFullSweepSQL || tx.queries[1] != finishWinnersFullSweepSQL {
		t.Fatalf("ran %d queries, want start then finish", len(tx.queries))
	}
	if tx.committed {
		t.Fatalf("a lost compare-and-set must not commit")
	}
}

// TestReadWinnersFullSweepFailsClosedOnNoRow pins that the create-on-read
// statement must return the row: zero rows is an error, never a zero sweep.
func TestReadWinnersFullSweepFailsClosedOnNoRow(t *testing.T) {
	if _, err := readWinnersFullSweep(context.Background(), &fullSweepCASTx{}); err == nil {
		t.Fatalf("read with no row returned no error")
	}
}
