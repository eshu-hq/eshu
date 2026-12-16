// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubQueryer struct {
	query string
	args  []any
	rows  db.Rows
	err   error
}

func (s *stubQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	s.query = query
	s.args = args
	return s.rows, s.err
}

type boolRows struct {
	val    bool
	called bool
	err    error
}

func (r *boolRows) Next() bool {
	if r.called {
		return false
	}
	r.called = true
	return true
}

func (r *boolRows) Scan(dest ...any) error {
	*dest[0].(*bool) = r.val
	return nil
}

func (r *boolRows) Err() error   { return r.err }
func (r *boolRows) Close() error { return nil }

func TestIsReadyHandlesStatesAndUndefinedTable(t *testing.T) {
	t.Parallel()

	t.Run("ready true", func(t *testing.T) {
		t.Parallel()
		q := &stubQueryer{rows: &boolRows{val: true}}
		ready, err := IsReady(context.Background(), q)
		if err != nil || !ready {
			t.Fatalf("IsReady() = (%v, %v), want (true, nil)", ready, err)
		}
		if len(q.args) != 1 || q.args[0] != ContractVersion {
			t.Fatalf("args = %v, want [%d]", q.args, ContractVersion)
		}
	})

	t.Run("undefined table 42P01 returns unready nil error", func(t *testing.T) {
		t.Parallel()
		q := &stubQueryer{err: &pgconn.PgError{Code: "42P01", Message: `relation "advisory_catalog_rollup_state" does not exist`}}
		ready, err := IsReady(context.Background(), q)
		if err != nil || ready {
			t.Fatalf("IsReady(42P01) = (%v, %v), want (false, nil)", ready, err)
		}
	})

	t.Run("other error propagates", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("connection reset")
		q := &stubQueryer{err: wantErr}
		ready, err := IsReady(context.Background(), q)
		if ready || !errors.Is(err, wantErr) {
			t.Fatalf("IsReady(err) = (%v, %v), want (false, %v)", ready, err, wantErr)
		}
	})
}

func TestShouldRunFullSweepDecisions(t *testing.T) {
	t.Parallel()

	store := &Store{FullSweepInterval: 6 * time.Hour}
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-1 * time.Hour)
	stale := now.Add(-7 * time.Hour)

	tests := []struct {
		name  string
		state State
		want  bool
	}{
		{name: "higher contract stands down", state: State{ContractVersion: ContractVersion + 1, BackfillComplete: false}, want: false},
		{name: "lower contract rebuilds", state: State{ContractVersion: ContractVersion - 1, BackfillComplete: true, LastFullSweepAt: &recent}, want: true},
		{name: "incomplete backfill", state: State{ContractVersion: ContractVersion, BackfillComplete: false}, want: true},
		{name: "interrupted cursor", state: State{ContractVersion: ContractVersion, BackfillComplete: true, LastFullSweepAt: &recent, SweepCursor: "CVE-2024-0001"}, want: true},
		{name: "missing last sweep timestamp", state: State{ContractVersion: ContractVersion, BackfillComplete: true}, want: true},
		{name: "stale periodic sweep", state: State{ContractVersion: ContractVersion, BackfillComplete: true, LastFullSweepAt: &stale}, want: true},
		{name: "fresh complete sweep", state: State{ContractVersion: ContractVersion, BackfillComplete: true, LastFullSweepAt: &recent}, want: false},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := store.ShouldRunFullSweep(tc.state, now); got != tc.want {
				t.Fatalf("ShouldRunFullSweep(%+v) = %v, want %v", tc.state, got, tc.want)
			}
		})
	}
}

func TestInt64ArrayLiteral(t *testing.T) {
	t.Parallel()

	if got := int64ArrayLiteral(nil); got != "{}" {
		t.Fatalf("int64ArrayLiteral(nil) = %q, want {}", got)
	}
	if got := int64ArrayLiteral([]int64{1, 42, 999}); got != "{1,42,999}" {
		t.Fatalf("int64ArrayLiteral = %q, want {1,42,999}", got)
	}
}

func TestRecomputeAndSweepSQLShapeGuards(t *testing.T) {
	t.Parallel()

	combinedSQL := RecomputeKeysQuery + UpsertRollupBatchSQL
	for _, marker := range []string{
		"WITH target_keys AS MATERIALIZED (",
		"target_key_facts AS MATERIALIZED (",
		"target_active_facts AS MATERIALIZED (",
		"target_ghsa_norms AS MATERIALIZED (",
		"target_ghsa_raw AS MATERIALIZED (",
		"target_ghsa_cves AS MATERIALIZED (",
		"CROSS JOIN LATERAL (",
		"OFFSET 0",
		"HAVING bool_or(fact_kind = 'vulnerability.cve')",
		"WHERE fact.fact_kind = 'vulnerability.cve'",
		"WHERE fact.fact_kind = 'vulnerability.affected_package'",
		"WHERE fact.fact_kind = 'vulnerability.known_exploited'",
		"IS DISTINCT FROM",
	} {
		if !strings.Contains(combinedSQL, marker) {
			t.Fatalf("rollup SQL missing required marker %q", marker)
		}
	}
	if got := strings.Count(RecomputeKeysQuery, "CROSS JOIN LATERAL ("); got != 2 {
		t.Fatalf("RecomputeKeysQuery CROSS JOIN LATERAL count = %d, want 2 (target_key_facts + target_ghsa_raw)", got)
	}
	if got := strings.Count(RecomputeKeysQuery, "OFFSET 0"); got != 2 {
		t.Fatalf("RecomputeKeysQuery OFFSET 0 count = %d, want 2 (target_key_facts + target_ghsa_raw)", got)
	}
	if strings.Contains(RecomputeKeysQuery, "JOIN ingestion_scopes AS pscope") {
		t.Fatal("RecomputeKeysQuery winner_has_package EXISTS must not redundantly join ingestion_scopes")
	}
	for _, marker := range []string{
		"WITH target_norms AS MATERIALIZED (",
		"matched AS MATERIALIZED (",
		"CROSS JOIN LATERAL (",
		"fact.fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package')",
		"OFFSET 0",
	} {
		if !strings.Contains(ExpandNormsFromActiveFactsSQL, marker) {
			t.Fatalf("ExpandNormsFromActiveFactsSQL missing required marker %q", marker)
		}
	}
	if got := strings.Count(ExpandNormsFromActiveFactsSQL, "CROSS JOIN LATERAL ("); got != 1 {
		t.Fatalf("ExpandNormsFromActiveFactsSQL CROSS JOIN LATERAL count = %d, want 1", got)
	}
	if got := strings.Count(ExpandNormsFromActiveFactsSQL, "OFFSET 0"); got != 1 {
		t.Fatalf("ExpandNormsFromActiveFactsSQL OFFSET 0 count = %d, want 1", got)
	}
	if !strings.Contains(StateReadyCheckSQL, "contract_version > $1") {
		t.Fatal("StateReadyCheckSQL must guard against higher contract_version")
	}
	if !strings.Contains(DirtyScopesDeleteSeqsSQL, "seq = ANY($1::bigint[])") {
		t.Fatal("DirtyScopesDeleteSeqsSQL must delete only observed seqs")
	}
	for name, sqlText := range map[string]string{
		"StateAdvanceSweepCursorSQL": StateAdvanceSweepCursorSQL,
		"StateClearSweepCursorSQL":   StateClearSweepCursorSQL,
		"StateVerifySweepEpochSQL":   StateVerifySweepEpochSQL,
		"StateCompleteFullSweepSQL":  StateCompleteFullSweepSQL,
	} {
		if !strings.Contains(sqlText, "AND sweep_id = $2") {
			t.Fatalf("%s must fence on sweep_id = $2", name)
		}
	}
	if !strings.Contains(StateStartSweepSQL, "sweep_id = sweep_id + 1") {
		t.Fatal("StateStartSweepSQL must monotonically increment sweep_id")
	}
	if !strings.Contains(StateBumpSweepEpochSQL, "sweep_id = sweep_id + 1") || !strings.Contains(StateBumpSweepEpochSQL, "WHERE singleton = 1") {
		t.Fatal("StateBumpSweepEpochSQL must monotonically increment sweep_id on the singleton row")
	}
	if !strings.Contains(DirtyScopesListUpToSQL, "WHERE seq <= $1") {
		t.Fatal("DirtyScopesListUpToSQL must bound catchup drain by seq <= $1")
	}
}

func TestRecomputeAndFullSweepDomainFamilyPruningAndCTEParity(t *testing.T) {
	t.Parallel()

	if got := strings.Count(RecomputeKeysQuery, "domain_family = 'supply_chain'"); got != 3 {
		t.Fatalf("RecomputeKeysQuery domain_family = 'supply_chain' count = %d, want 3 (target_key_facts, target_ghsa_raw, ghsa_newest_copy)", got)
	}
	if got := strings.Count(FullSweepStreamQuery, "domain_family = 'supply_chain'"); got != 7 {
		t.Fatalf("FullSweepStreamQuery domain_family = 'supply_chain' count = %d, want 7 (2 in ghsa_newest_copy + 3 in vuln_facts + 2 in keep predicates)", got)
	}

	stripCTE := strings.NewReplacer(
		"\n              AND pkg.domain_family = 'supply_chain'", "",
		"\n          AND fact.domain_family = 'supply_chain'", "",
	).Replace(fullSweepGHSANewestCopyCTE)
	if stripCTE != GHSANewestCopyCTE {
		t.Fatal("fullSweepGHSANewestCopyCTE drifted from GHSANewestCopyCTE beyond domain_family = 'supply_chain'")
	}

	stripKeep := strings.ReplaceAll(
		fullSweepGHSACopyKeepPredicate,
		"\n                  AND own_cve.domain_family = 'supply_chain'",
		"",
	)
	if stripKeep != GHSACopyKeepPredicate {
		t.Fatal("fullSweepGHSACopyKeepPredicate drifted from GHSACopyKeepPredicate beyond domain_family = 'supply_chain'")
	}
}
