// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reconciliation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type nonTxDB struct{}

func (nonTxDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult{rows: 1}, nil
}

func (nonTxDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &fakeRows{}, nil
}

type fakeResult struct {
	rows int64
	err  error
}

func (r fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return r.rows, r.err }

type fakeRows struct {
	values   []sql.NullString
	idx      int
	scanErr  error
	iterErr  error
	emptyErr error
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.values) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	ptr := dest[0].(*sql.NullString)
	*ptr = r.values[r.idx-1]
	return nil
}

func (r *fakeRows) Err() error {
	if len(r.values) == 0 && r.emptyErr != nil {
		return r.emptyErr
	}
	return r.iterErr
}

func (r *fakeRows) Close() error { return nil }

type fakeTxDB struct {
	activeByScope map[string]sql.NullString
	beginErr      error
	commitErr     error
	queryErr      error
	scanErr       error
	iterErr       error
	emptyErr      error
	execErrMatch  string
	execErr       error
	rowsErrMatch  string
	rowsErr       error
	affectedMatch map[string]int64
	execs         []string
	execArgs      [][]any
	commits       int
	rollbacks     int
}

func (f *fakeTxDB) Begin(context.Context) (db.Transaction, error) {
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return f, nil
}

func (f *fakeTxDB) Commit() error {
	if f.commitErr != nil {
		return f.commitErr
	}
	f.commits++
	return nil
}

func (f *fakeTxDB) Rollback() error {
	f.rollbacks++
	return nil
}

func (f *fakeTxDB) QueryContext(_ context.Context, _ string, args ...any) (db.Rows, error) {
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	scopeID, _ := args[0].(string)
	if val, ok := f.activeByScope[scopeID]; ok {
		return &fakeRows{
			values:  []sql.NullString{val},
			scanErr: f.scanErr,
			iterErr: f.iterErr,
		}, nil
	}
	return &fakeRows{emptyErr: f.emptyErr}, nil
}

func (f *fakeTxDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.execs = append(f.execs, query)
	f.execArgs = append(f.execArgs, args)
	if f.execErr != nil && strings.Contains(query, f.execErrMatch) {
		return nil, f.execErr
	}
	var rowsErr error
	if f.rowsErr != nil && strings.Contains(query, f.rowsErrMatch) {
		rowsErr = f.rowsErr
	}
	affected := int64(1)
	for substr, count := range f.affectedMatch {
		if strings.Contains(query, substr) {
			affected = count
			break
		}
	}
	return fakeResult{rows: affected, err: rowsErr}, nil
}

func sampleRow(scopeID, genID, factID string) Row {
	now := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	return Row{
		ScopeID:                 scopeID,
		GenerationID:            genID,
		FactID:                  factID,
		Provider:                "github_dependabot",
		ProviderAlertID:         "alert-1",
		ProviderAlertNumber:     "42",
		ProviderRepositoryID:    "security-alert:github:acme/api",
		PayloadScopeID:          scopeID,
		RepositoryID:            "repository:r_123",
		PackageID:               "npm:lodash",
		ProviderState:           "open",
		ReconciliationStatus:    "matched",
		SourceFreshness:         "active",
		CollectionCoverageState: "complete",
		CVEIDs:                  []string{"CVE-2026-2", " CVE-2026-1 ", "", "CVE-2026-1"},
		GHSAIDs:                 []string{"GHSA-b", "GHSA-a", "GHSA-b"},
		ObservedAt:              now,
		IngestedAt:              now.Add(time.Second),
	}
}

func TestStoreValidationAndEmptyInputs(t *testing.T) {
	t.Parallel()

	var nilStore *Store
	if _, err := nilStore.UpsertGenerationRows(context.Background(), nil); err == nil {
		t.Fatal("nil store UpsertGenerationRows() = nil, want error")
	}
	if _, err := nilStore.PruneSupersededGenerations(context.Background(), "s1", "g1"); err == nil {
		t.Fatal("nil store PruneSupersededGenerations() = nil, want error")
	}
	if _, err := NewStore(nil).UpsertGenerationRows(context.Background(), nil); err == nil {
		t.Fatal("nil DB UpsertGenerationRows() = nil, want error")
	}
	if _, err := NewStore(nonTxDB{}).UpsertGenerationRows(context.Background(), nil); !errors.Is(err, ErrTransactionRequired) {
		t.Fatalf("non-tx DB UpsertGenerationRows() err = %v, want ErrTransactionRequired", err)
	}
	if _, err := NewStore(nonTxDB{}).PruneSupersededGenerations(context.Background(), "s1", "g1"); !errors.Is(err, ErrTransactionRequired) {
		t.Fatalf("non-tx DB PruneSupersededGenerations() err = %v, want ErrTransactionRequired", err)
	}

	txDB := &fakeTxDB{}
	res, err := NewStore(txDB).UpsertGenerationRows(context.Background(), nil)
	if err != nil || res != (WriteResult{}) || len(txDB.execs) != 0 {
		t.Fatalf("empty rows = (%+v, %v, execs=%d), want zero/nil/0", res, err, len(txDB.execs))
	}

	bad := sampleRow("s1", "g1", "f1")
	cases := []struct {
		name   string
		mutate func(*Row)
	}{
		{"missing scope", func(r *Row) { r.ScopeID = " " }},
		{"missing generation", func(r *Row) { r.GenerationID = "" }},
		{"missing fact_id", func(r *Row) { r.FactID = "" }},
		{"missing observed_at", func(r *Row) { r.ObservedAt = time.Time{} }},
		{"missing ingested_at", func(r *Row) { r.IngestedAt = time.Time{} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			row := bad
			tc.mutate(&row)
			if _, err := NewStore(&fakeTxDB{}).UpsertGenerationRows(context.Background(), []Row{row}); err == nil {
				t.Fatalf("%s: expected validation error, got nil", tc.name)
			}
		})
	}
	// Provider is optional in reducer_security_alert_reconciliation payloads
	// and stored as '' in security_alert_reconciliations_current so empty-
	// provider decisions never reject a batch after facts are written.
	blankProvider := sampleRow("s1", "g1", "f-empty-provider")
	blankProvider.Provider = "   "
	blankTxDB := &fakeTxDB{
		activeByScope: map[string]sql.NullString{
			"s1": {String: "g1", Valid: true},
		},
	}
	if _, err := NewStore(blankTxDB).UpsertGenerationRows(context.Background(), []Row{blankProvider}); err != nil {
		t.Fatalf("blank provider UpsertGenerationRows() err = %v, want nil", err)
	}
	if len(blankTxDB.execArgs) < 2 {
		t.Fatalf("blank provider execs = %d, want lock + insert", len(blankTxDB.execArgs))
	}
	if providers, ok := blankTxDB.execArgs[1][3].(array.StringArray); !ok || len(providers) != 1 || providers[0] != "" {
		t.Fatalf("blank provider arg = %#v, want array.StringArray{\"\"}", blankTxDB.execArgs[1][3])
	}
	if _, err := NewStore(&fakeTxDB{}).PruneSupersededGenerations(context.Background(), "", "g1"); err == nil {
		t.Fatal("empty scope PruneSupersededGenerations() = nil, want error")
	}
	if _, err := NewStore(&fakeTxDB{}).PruneSupersededGenerations(context.Background(), "s1", " "); err == nil {
		t.Fatal("empty generation PruneSupersededGenerations() = nil, want error")
	}
}

func TestStoreUpsertNormalizesDeduplicatesGroupsAndPrunes(t *testing.T) {
	t.Parallel()

	txDB := &fakeTxDB{
		activeByScope: map[string]sql.NullString{
			"scope-a": {String: "gen-a2", Valid: true},
			"scope-b": {String: "gen-b2", Valid: true},
			"scope-c": {Valid: false},
		},
		affectedMatch: map[string]int64{
			"INSERT INTO security_alert_reconciliations_current": 2,
			"DELETE FROM security_alert_reconciliations_current": 3,
		},
	}

	dupOld := sampleRow(" scope-a ", " gen-a2 ", " fact-1 ")
	dupOld.ReconciliationStatus = "unmatched"
	dupNew := sampleRow("scope-a", "gen-a2", "fact-1")
	dupNew.ReconciliationStatus = "matched"
	secondA := sampleRow("scope-a", "gen-a2", "fact-2")
	secondA.CVEIDs = nil
	secondA.GHSAIDs = nil
	supersededB := sampleRow("scope-b", "gen-b1", "fact-b")
	unsetC := sampleRow("scope-c", "gen-c1", "fact-c")

	res, err := NewStore(txDB).UpsertGenerationRows(context.Background(), []Row{unsetC, secondA, supersededB, dupOld, dupNew})
	if err != nil {
		t.Fatalf("UpsertGenerationRows() error = %v", err)
	}
	// scope-a (active -> upsert 2, prune 3), scope-b (superseded -> skipped), scope-c (unset -> upsert 2, no prune).
	if res.Upserted != 4 || res.PrunedSuperseded != 3 || res.SupersededScopes != 1 {
		t.Fatalf("WriteResult = %+v, want Upserted=4 PrunedSuperseded=3 SupersededScopes=1", res)
	}
	if txDB.commits != 2 || txDB.rollbacks != 1 {
		t.Fatalf("commits=%d rollbacks=%d, want 2/1", txDB.commits, txDB.rollbacks)
	}

	// Verify deterministic scope ordering: scope-a locked first, scope-b second, scope-c third.
	var lockedScopes []string
	for i, q := range txDB.execs {
		if strings.Contains(q, "pg_advisory_xact_lock") {
			lockedScopes = append(lockedScopes, txDB.execArgs[i][0].(string))
		}
	}
	if strings.Join(lockedScopes, ",") != "scope-a,scope-b,scope-c" {
		t.Fatalf("locked scopes = %v, want [scope-a scope-b scope-c]", lockedScopes)
	}

	// Verify scope-a upsert deduplicated fact-1 keeping matched and normalized CVE/GHSA arrays.
	upsertArgs := txDB.execArgs[1]
	factIDs := upsertArgs[2].(array.StringArray)
	statuses := upsertArgs[11].(array.StringArray)
	cves := upsertArgs[14].(array.StringArray)
	ghsas := upsertArgs[15].(array.StringArray)
	if len(factIDs) != 2 || factIDs[0] != "fact-1" || factIDs[1] != "fact-2" {
		t.Fatalf("scope-a factIDs = %v, want [fact-1 fact-2]", factIDs)
	}
	if statuses[0] != "matched" {
		t.Fatalf("deduplicated status = %q, want matched", statuses[0])
	}
	if cves[0] != `["CVE-2026-1","CVE-2026-2"]` || cves[1] != `[]` {
		t.Fatalf("normalized cve JSON = %v, want sorted unique / []", cves)
	}
	if ghsas[0] != `["GHSA-a","GHSA-b"]` || ghsas[1] != `[]` {
		t.Fatalf("normalized ghsa JSON = %v, want sorted unique / []", ghsas)
	}
}

func TestStoreUpsertChunksLargeBatchesAndSortsGenerations(t *testing.T) {
	t.Parallel()

	rows := make([]Row, 0, upsertBatchSize+25)
	for i := 0; i < upsertBatchSize+25; i++ {
		rows = append(rows, sampleRow("scope-big", "gen-2", fmt.Sprintf("fact-%04d", i)))
	}
	rows = append(rows, sampleRow("scope-big", "gen-1", "fact-old"))

	txDB := &fakeTxDB{
		activeByScope: map[string]sql.NullString{
			"scope-big": {String: "gen-2", Valid: true},
		},
		affectedMatch: map[string]int64{
			"INSERT INTO security_alert_reconciliations_current": 10,
			"DELETE FROM security_alert_reconciliations_current": 1,
		},
	}
	res, err := NewStore(txDB).UpsertGenerationRows(context.Background(), rows)
	if err != nil {
		t.Fatalf("UpsertGenerationRows() error = %v", err)
	}
	if res.SupersededScopes != 1 || res.Upserted != 20 || res.PrunedSuperseded != 1 {
		t.Fatalf("WriteResult = %+v, want SupersededScopes=1 Upserted=20 PrunedSuperseded=1", res)
	}
	upsertCount := 0
	for _, q := range txDB.execs {
		if strings.Contains(q, "INSERT INTO security_alert_reconciliations_current") {
			upsertCount++
		}
	}
	if upsertCount != 2 {
		t.Fatalf("upsert batch count = %d, want 2 chunks for %d rows", upsertCount, upsertBatchSize+25)
	}
}

func TestStorePruneSupersededGenerations(t *testing.T) {
	t.Parallel()

	t.Run("active generation prunes older generations", func(t *testing.T) {
		t.Parallel()
		txDB := &fakeTxDB{
			activeByScope: map[string]sql.NullString{"scope-a": {String: "gen-2", Valid: true}},
			affectedMatch: map[string]int64{"DELETE FROM security_alert_reconciliations_current": 7},
		}
		pruned, err := NewStore(txDB).PruneSupersededGenerations(context.Background(), "scope-a", "gen-2")
		if err != nil || pruned != 7 || txDB.commits != 1 {
			t.Fatalf("PruneSupersededGenerations() = (%d, %v, commits=%d), want (7, nil, 1)", pruned, err, txDB.commits)
		}
	})

	t.Run("superseded or missing active generation skips prune", func(t *testing.T) {
		t.Parallel()
		txDB := &fakeTxDB{
			activeByScope: map[string]sql.NullString{"scope-a": {String: "gen-2", Valid: true}},
		}
		pruned, err := NewStore(txDB).PruneSupersededGenerations(context.Background(), "scope-a", "gen-1")
		if err != nil || pruned != 0 || txDB.commits != 0 || txDB.rollbacks != 1 {
			t.Fatalf("PruneSupersededGenerations(superseded) = (%d, %v, commits=%d, rollbacks=%d)", pruned, err, txDB.commits, txDB.rollbacks)
		}
	})
}

func TestStoreErrorWrappingPaths(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("boom")
	row := sampleRow("scope-a", "gen-1", "fact-1")

	cases := []struct {
		name  string
		txDB  *fakeTxDB
		prune bool
	}{
		{"upsert begin", &fakeTxDB{beginErr: sentinel}, false},
		{"upsert lock", &fakeTxDB{execErrMatch: "pg_advisory_xact_lock", execErr: sentinel}, false},
		{"upsert active query", &fakeTxDB{queryErr: sentinel}, false},
		{"upsert active scan", &fakeTxDB{activeByScope: map[string]sql.NullString{"scope-a": {String: "gen-1", Valid: true}}, scanErr: sentinel}, false},
		{"upsert active iter", &fakeTxDB{activeByScope: map[string]sql.NullString{"scope-a": {String: "gen-1", Valid: true}}, iterErr: sentinel}, false},
		{"upsert active empty err", &fakeTxDB{emptyErr: sentinel}, false},
		{"upsert insert exec", &fakeTxDB{execErrMatch: "INSERT INTO", execErr: sentinel}, false},
		{"upsert insert rows affected", &fakeTxDB{rowsErrMatch: "INSERT INTO", rowsErr: sentinel}, false},
		{"upsert prune exec", &fakeTxDB{activeByScope: map[string]sql.NullString{"scope-a": {String: "gen-1", Valid: true}}, execErrMatch: "DELETE FROM", execErr: sentinel}, false},
		{"upsert prune rows affected", &fakeTxDB{activeByScope: map[string]sql.NullString{"scope-a": {String: "gen-1", Valid: true}}, rowsErrMatch: "DELETE FROM", rowsErr: sentinel}, false},
		{"upsert commit", &fakeTxDB{commitErr: sentinel}, false},
		{"prune begin", &fakeTxDB{beginErr: sentinel}, true},
		{"prune lock", &fakeTxDB{execErrMatch: "pg_advisory_xact_lock", execErr: sentinel}, true},
		{"prune active query", &fakeTxDB{queryErr: sentinel}, true},
		{"prune delete exec", &fakeTxDB{activeByScope: map[string]sql.NullString{"scope-a": {String: "gen-1", Valid: true}}, execErrMatch: "DELETE FROM", execErr: sentinel}, true},
		{"prune commit", &fakeTxDB{activeByScope: map[string]sql.NullString{"scope-a": {String: "gen-1", Valid: true}}, commitErr: sentinel}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var err error
			if tc.prune {
				_, err = NewStore(tc.txDB).PruneSupersededGenerations(context.Background(), "scope-a", "gen-1")
			} else {
				_, err = NewStore(tc.txDB).UpsertGenerationRows(context.Background(), []Row{row})
			}
			if !errors.Is(err, sentinel) {
				t.Fatalf("%s error = %v, want wrapped %v", tc.name, err, sentinel)
			}
		})
	}
}
