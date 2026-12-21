// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type purgeRows struct {
	values [][]any
	idx    int
	err    error
}

func (r *purgeRows) Next() bool { r.idx++; return r.idx <= len(r.values) }
func (r *purgeRows) Scan(dest ...any) error {
	row := r.values[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *sql.NullString:
			if row[i] == nil {
				*d = sql.NullString{}
			} else {
				*d = sql.NullString{String: row[i].(string), Valid: true}
			}
		case *int:
			*d = row[i].(int)
		}
	}
	return nil
}
func (r *purgeRows) Err() error   { return r.err }
func (r *purgeRows) Close() error { return nil }

type purgeResult struct {
	affected int64
	err      error
}

func (r purgeResult) LastInsertId() (int64, error) { return 0, nil }
func (r purgeResult) RowsAffected() (int64, error) { return r.affected, r.err }

type fakePurgeTx struct {
	activeGen       string
	retirementFound bool
	retirementErr   error
	alertDeletes    int64
	alertRowsErr    error
	covDeletes      int64
	covRowsErr      error
	failOn          string
	failErr         error
	execQueries     []string
	committed       bool
	rolledBack      bool
}

func (tx *fakePurgeTx) Begin(context.Context) (db.Transaction, error) { return tx, nil }
func (tx *fakePurgeTx) Commit() error                                 { tx.committed = true; return nil }

func (tx *fakePurgeTx) Rollback() error { tx.rolledBack = true; return nil }

func (tx *fakePurgeTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if tx.failOn != "" && strings.Contains(query, tx.failOn) {
		return nil, tx.failErr
	}
	if strings.Contains(query, "FROM ingestion_scopes\nWHERE scope_id = $1") {
		if tx.activeGen == "" {
			return &purgeRows{}, nil
		}
		return &purgeRows{values: [][]any{{tx.activeGen}}}, nil
	}
	if strings.Contains(query, "g.freshness_hint = $3") {
		if tx.retirementFound {
			return &purgeRows{values: [][]any{{1}}, err: tx.retirementErr}, nil
		}
		return &purgeRows{err: tx.retirementErr}, nil
	}
	return &purgeRows{}, nil
}

func (tx *fakePurgeTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	tx.execQueries = append(tx.execQueries, query)
	if tx.failOn != "" && strings.Contains(query, tx.failOn) {
		return nil, tx.failErr
	}
	if strings.Contains(query, "DELETE FROM security_scanning_alerts_current") {
		return purgeResult{affected: tx.alertDeletes, err: tx.alertRowsErr}, nil
	}
	if strings.Contains(query, "DELETE FROM security_scanning_alert_coverage_current") {
		return purgeResult{affected: tx.covDeletes, err: tx.covRowsErr}, nil
	}
	return purgeResult{}, nil
}

func TestPurgeRetiredScopeScanningAlertsUnitContracts(t *testing.T) {
	t.Parallel()

	t.Run("validation rejects blank scope, generation, or retirement hint", func(t *testing.T) {
		t.Parallel()
		s := NewStore(&fakePurgeTx{})
		if _, err := s.PurgeRetiredScopeScanningAlerts(context.Background(), "", "g", shard.RetirementFreshnessHint); err == nil {
			t.Fatal("blank scope accepted")
		}
		if _, err := s.PurgeRetiredScopeScanningAlerts(context.Background(), "s", "", shard.RetirementFreshnessHint); err == nil {
			t.Fatal("blank generation accepted")
		}
		if _, err := s.PurgeRetiredScopeScanningAlerts(context.Background(), "s", "g", "  "); err == nil {
			t.Fatal("blank hint accepted")
		}
	})

	t.Run("confirmed active retirement generation deletes alerts and coverage", func(t *testing.T) {
		t.Parallel()
		tx := &fakePurgeTx{activeGen: "gen-ret", retirementFound: true, alertDeletes: 4, covDeletes: 2}
		res, err := NewStore(tx).PurgeRetiredScopeScanningAlerts(context.Background(), "scope-1", "gen-ret", shard.RetirementFreshnessHint)
		if err != nil {
			t.Fatalf("PurgeRetiredScopeScanningAlerts() error = %v", err)
		}
		if res.Superseded || !tx.committed {
			t.Fatalf("Superseded=%t committed=%t, want false/true", res.Superseded, tx.committed)
		}
		if res.Tables[TableSecurityScanningAlerts].Deleted != 4 || res.Tables[TableSecurityScanningAlertCoverage].Deleted != 2 {
			t.Fatalf("tables = %+v, want alerts=4 coverage=2", res.Tables)
		}
	})

	t.Run("non-retirement active generation fails closed with zero deletes", func(t *testing.T) {
		t.Parallel()
		tx := &fakePurgeTx{activeGen: "gen-normal", retirementFound: false, alertDeletes: 99, covDeletes: 99}
		res, err := NewStore(tx).PurgeRetiredScopeScanningAlerts(context.Background(), "scope-1", "gen-normal", shard.RetirementFreshnessHint)
		if err != nil {
			t.Fatalf("PurgeRetiredScopeScanningAlerts() error = %v", err)
		}
		if !res.Superseded {
			t.Fatal("Superseded = false, want true when active generation lacks retirement hint")
		}
		for _, q := range tx.execQueries {
			if strings.Contains(q, "DELETE FROM") {
				t.Fatalf("unexpected DELETE executed under rejected fence: %s", q)
			}
		}
	})

	t.Run("superseded generation fails closed before retirement probe or delete", func(t *testing.T) {
		t.Parallel()
		tx := &fakePurgeTx{activeGen: "gen-newer", retirementFound: true}
		res, err := NewStore(tx).PurgeRetiredScopeScanningAlerts(context.Background(), "scope-1", "gen-ret-old", shard.RetirementFreshnessHint)
		if err != nil || !res.Superseded {
			t.Fatalf("result = (%+v, %v), want Superseded=true, nil", res, err)
		}
		for _, q := range tx.execQueries {
			if strings.Contains(q, "DELETE FROM") {
				t.Fatalf("unexpected DELETE executed on superseded generation: %s", q)
			}
		}
	})

	t.Run("query and delete failures roll back and wrap error", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("boom")
		for _, failOn := range []string{
			"g.freshness_hint = $3",
			"DELETE FROM security_scanning_alerts_current",
			"DELETE FROM security_scanning_alert_coverage_current",
		} {
			tx := &fakePurgeTx{activeGen: "gen-ret", retirementFound: true, failOn: failOn, failErr: boom}
			if _, err := NewStore(tx).PurgeRetiredScopeScanningAlerts(context.Background(), "scope-1", "gen-ret", shard.RetirementFreshnessHint); !errors.Is(err, boom) || !tx.rolledBack {
				t.Fatalf("failOn=%q: err=%v rolledBack=%t, want %v/true", failOn, err, tx.rolledBack, boom)
			}
		}
		for _, tc := range []struct {
			name string
			tx   *fakePurgeTx
		}{
			{
				name: "alerts RowsAffected error",
				tx:   &fakePurgeTx{activeGen: "gen-ret", retirementFound: true, alertRowsErr: boom},
			},
			{
				name: "coverage RowsAffected error",
				tx:   &fakePurgeTx{activeGen: "gen-ret", retirementFound: true, covRowsErr: boom},
			},
			{
				name: "retirement probe rows.Err",
				tx:   &fakePurgeTx{activeGen: "gen-ret", retirementErr: boom},
			},
		} {
			if _, err := NewStore(tc.tx).PurgeRetiredScopeScanningAlerts(context.Background(), "scope-1", "gen-ret", shard.RetirementFreshnessHint); !errors.Is(err, boom) || !tc.tx.rolledBack {
				t.Fatalf("%s: err=%v rolledBack=%t, want %v/true", tc.name, err, tc.tx.rolledBack, boom)
			}
		}
	})

	t.Run("isActiveRetirementGeneration returns false with wrapped error on query or rows failure", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("probe boom")
		found, err := isActiveRetirementGeneration(context.Background(), &fakePurgeTx{failOn: "g.freshness_hint = $3", failErr: boom}, "scope-1", "gen-ret", shard.RetirementFreshnessHint)
		if found || !errors.Is(err, boom) {
			t.Fatalf("query err: found=%t err=%v, want false/%v", found, err, boom)
		}
		found, err = isActiveRetirementGeneration(context.Background(), &fakePurgeTx{retirementErr: boom}, "scope-1", "gen-ret", shard.RetirementFreshnessHint)
		if found || !errors.Is(err, boom) {
			t.Fatalf("rows err: found=%t err=%v, want false/%v", found, err, boom)
		}
	})
}
