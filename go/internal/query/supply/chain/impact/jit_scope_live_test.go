// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10880 PR-B2a disposable PostgreSQL 18 proof of the transaction-local jit switch of the supplement and image routes: inside the scope current_setting('jit') is off, and after commit, after rollback, and after a statement that errors midway the pinned pooled connection reads the server default, through the plain connection and through the guarded read port (BeginReadOnlySnapshot) the production adapter hands the stores; a precise list read through the guarded port opens the scope and leaves the default behind; reads ESHU_GROUPED_INVENTORY_PROOF_DSN with its disposable opt-in
//eshu:readiness:env ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE ESHU_GROUPED_INVENTORY_PROOF_DSN

import (
	"context"
	"database/sql"
	"testing"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// jitSetting reads the jit setting the connection behind queryer sees.
func jitSetting(ctx context.Context, t *testing.T, queryer db.RowQueryer) string {
	t.Helper()
	var setting string
	if err := queryer.QueryRowContext(ctx, `SELECT current_setting('jit')`).Scan(&setting); err != nil {
		t.Fatalf("read the jit setting: %v", err)
	}
	return setting
}

// sqlRowQueryer adapts a *sql.DB to the row queryer the scope helper returns.
type sqlRowQueryer struct{ database *sql.DB }

func (q sqlRowQueryer) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	return q.database.QueryRowContext(ctx, query, args...)
}

// TestJITOffScopeIsTransactionLocalLive is ruling decisions 11 and the JIT proof
// of the index ruling: inside the scope the read sees jit = off; after the scope
// ends by commit, by rollback, or after a statement that errors midway, the one
// pooled connection (pinned so the check lands on it) reads the server default.
// It runs through the plain connection and through the guarded read port.
func TestJITOffScopeIsTransactionLocalLive(t *testing.T) {
	ctx, database := openRouteVDatabase(t)
	database.SetMaxOpenConns(1)
	pool := sqlRowQueryer{database: database}
	def := jitSetting(ctx, t, pool)
	if def != "on" {
		t.Skipf("server jit = %q: the proof needs the default (on) to show the switch", def)
	}
	guarded := storagepostgres.NewSQLReadStore(database)

	for name, open := range map[string]func() (db.Queryer, db.RowQueryer, func(), error){
		"plain connection": func() (db.Queryer, db.RowQueryer, func(), error) {
			return withJITOff(ctx, nil, database, nil, nil)
		},
		"guarded read port": func() (db.Queryer, db.RowQueryer, func(), error) {
			return withJITOff(ctx, guarded, nil, nil, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Run("commit", func(t *testing.T) {
				queryer, rows, end, err := open()
				if err != nil {
					t.Fatalf("open the scope: %v", err)
				}
				if got := jitSetting(ctx, t, rows); got != "off" {
					t.Fatalf("jit inside the scope = %q, want off", got)
				}
				cursor, err := queryer.QueryContext(ctx, `SELECT 1`)
				if err != nil {
					t.Fatalf("a read inside the scope: %v", err)
				}
				_ = cursor.Close()
				end()
				if got := jitSetting(ctx, t, pool); got != def {
					t.Fatalf("jit after commit = %q, want the server default %q", got, def)
				}
			})
			t.Run("statement errors midway", func(t *testing.T) {
				queryer, _, end, err := open()
				if err != nil {
					t.Fatalf("open the scope: %v", err)
				}
				if cursor, err := queryer.QueryContext(ctx, `SELECT 1/0`); err == nil {
					for cursor.Next() {
					}
					if cursor.Err() == nil {
						t.Fatal("the statement did not error: the rollback path is not exercised")
					}
					_ = cursor.Close()
				}
				end() // commit of an aborted transaction fails and rolls back
				if got := jitSetting(ctx, t, pool); got != def {
					t.Fatalf("jit after an errored read = %q, want the server default %q", got, def)
				}
			})
		})
	}

	t.Run("rollback through the guarded port", func(t *testing.T) {
		tx, err := guarded.BeginReadOnlySnapshot(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		if err := setJITOff(ctx, tx); err != nil {
			_ = tx.Rollback()
			t.Fatalf("set jit off: %v", err)
		}
		if got := jitSetting(ctx, t, tx); got != "off" {
			_ = tx.Rollback()
			t.Fatalf("jit inside the transaction = %q, want off", got)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatalf("rollback: %v", err)
		}
		if got := jitSetting(ctx, t, pool); got != def {
			t.Fatalf("jit after rollback = %q, want the server default %q", got, def)
		}
	})

	t.Run("a precise list through the guarded port opens the scope and leaves the default", func(t *testing.T) {
		store := NewPostgresFindingStoreWithReadStore(guarded, true)
		rows, err := store.ListSupplyChainImpactFindings(ctx, FindingFilter{Limit: 50, Status: "affected_exact", DetectionProfile: ProfilePrecise})
		if err != nil || len(rows) == 0 {
			t.Fatalf("precise list through the guarded port = %d rows, %v", len(rows), err)
		}
		if got := jitSetting(ctx, t, pool); got != def {
			t.Fatalf("jit after the list = %q, want the server default %q", got, def)
		}
	})
}

type readinessJITObservingReadStore struct {
	inner     db.ReadStore
	onQuery   func(tx db.ReadTransaction, query string)
	sawQuery  bool
	jitInside string
}

func (s *readinessJITObservingReadStore) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return s.inner.QueryContext(ctx, query, args...)
}

func (s *readinessJITObservingReadStore) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	return s.inner.QueryRowContext(ctx, query, args...)
}

func (s *readinessJITObservingReadStore) BeginReadOnlySnapshot(ctx context.Context) (db.ReadTransaction, error) {
	tx, err := s.inner.BeginReadOnlySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return &readinessJITObservingTx{ReadTransaction: tx, store: s}, nil
}

type readinessJITObservingTx struct {
	db.ReadTransaction
	store *readinessJITObservingReadStore
}

func (tx *readinessJITObservingTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if !tx.store.sawQuery {
		tx.store.sawQuery = true
		var setting string
		if err := tx.ReadTransaction.QueryRowContext(ctx, `SELECT current_setting('jit')`).Scan(&setting); err == nil {
			tx.store.jitInside = setting
		}
		if tx.store.onQuery != nil {
			tx.store.onQuery(tx.ReadTransaction, query)
		}
	}
	return tx.ReadTransaction.QueryContext(ctx, query, args...)
}

type readinessBeginTxSpy struct {
	db        *sql.DB
	lastTx    *sql.Tx
	jitInside string
	sawBegin  bool
}

func (s *readinessBeginTxSpy) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return s.db.QueryContext(ctx, query, args...)
}

func (s *readinessBeginTxSpy) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	s.sawBegin = true
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	s.lastTx = tx
	return tx, nil
}

// TestReadinessStoreJITOffIsTransactionLocalLive proves #13146 Option A1 on
// live PostgreSQL 18: PostgresReadinessStore.ReadSupplyChainImpactReadiness
// disables JIT transaction-locally inside both the guarded-reader snapshot path
// and the plain *sql.DB BeginTx path, restores the session default after commit
// and after rollback, and never runs set_config on the no-transaction fallback.
func TestReadinessStoreJITOffIsTransactionLocalLive(t *testing.T) {
	ctx, database := openRouteVDatabase(t)
	database.SetMaxOpenConns(1)
	pool := sqlRowQueryer{database: database}
	def := jitSetting(ctx, t, pool)
	if def != "on" {
		t.Skipf("server jit = %q: the proof needs the default (on) to show the switch", def)
	}
	guarded := storagepostgres.NewSQLReadStore(database)

	t.Run("guarded read port sets jit=off inside snapshot and restores after commit", func(t *testing.T) {
		observer := &readinessJITObservingReadStore{inner: guarded}
		store := NewPostgresReadinessStoreWithReadStore(observer)
		if _, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{RepositoryID: "repository:jit-proof"}); err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(guarded): %v", err)
		}
		if !observer.sawQuery {
			t.Fatal("guarded readiness store never executed a query inside the snapshot")
		}
		if observer.jitInside != "off" {
			t.Fatalf("jit inside guarded readiness snapshot = %q, want off", observer.jitInside)
		}
		if got := jitSetting(ctx, t, pool); got != def {
			t.Fatalf("jit after guarded readiness commit = %q, want server default %q", got, def)
		}
	})

	t.Run("guarded read port restores jit after rollback on query error", func(t *testing.T) {
		observer := &readinessJITObservingReadStore{inner: guarded}
		canceledCtx, cancel := context.WithCancel(ctx)
		observer.onQuery = func(db.ReadTransaction, string) { cancel() }
		store := NewPostgresReadinessStoreWithReadStore(observer)
		_, _ = store.ReadSupplyChainImpactReadiness(canceledCtx, ReadinessQuery{RepositoryID: "repository:jit-rollback"})
		if observer.jitInside != "off" {
			t.Fatalf("jit inside rolled-back guarded readiness snapshot = %q, want off", observer.jitInside)
		}
		if got := jitSetting(ctx, t, pool); got != def {
			t.Fatalf("jit after guarded readiness rollback = %q, want server default %q", got, def)
		}
	})

	t.Run("BeginTx path sets jit=off inside snapshot and restores after commit and rollback", func(t *testing.T) {
		// pg_temp precedes public in search_path on this pinned single-connection
		// pool, so a temp view over collector_instances directly observes
		// current_setting('jit') inside the *sql.Tx opened by BeginTx without
		// adding any test hook to production code.
		if _, err := database.ExecContext(ctx, `
CREATE TEMP VIEW collector_instances AS
SELECT * FROM public.collector_instances
WHERE EXISTS (SELECT 1 WHERE (1 / CASE WHEN current_setting('jit') = 'off' THEN 1 ELSE 0 END) = 1)`); err != nil {
			t.Fatalf("create jit-asserting temp view: %v", err)
		}
		t.Cleanup(func() {
			_, _ = database.ExecContext(ctx, `DROP VIEW IF EXISTS pg_temp.collector_instances`)
		})

		spy := &readinessBeginTxSpy{db: database}
		store := NewPostgresReadinessStore(spy)
		if _, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{RepositoryID: "repository:jit-begintx"}); err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(BeginTx) did not run with jit=off inside tx: %v", err)
		}
		if !spy.sawBegin {
			t.Fatal("expected BeginTx path to open a repeatable-read transaction")
		}
		if got := jitSetting(ctx, t, pool); got != def {
			t.Fatalf("jit after BeginTx readiness commit = %q, want server default %q", got, def)
		}

		// Force a mid-transaction failure after jit=off is applied and verify
		// rollback restores the session default on the pooled connection.
		if _, err := database.ExecContext(ctx, `
CREATE OR REPLACE TEMP VIEW collector_instances AS
SELECT * FROM public.collector_instances
WHERE EXISTS (SELECT 1 WHERE (1 / CASE WHEN current_setting('jit') = 'off' THEN 0 ELSE 1 END) = 1)`); err != nil {
			t.Fatalf("create rollback temp view: %v", err)
		}
		if _, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{RepositoryID: "repository:jit-begintx-rollback"}); err == nil {
			t.Fatal("expected BeginTx rollback subtest query to fail")
		}
		if got := jitSetting(ctx, t, pool); got != def {
			t.Fatalf("jit after BeginTx readiness rollback = %q, want server default %q", got, def)
		}
	})

	t.Run("no-transaction fallback never calls set_config", func(t *testing.T) {
		type plainOnly struct{ ReadinessQueryer }
		var seen []string
		wrapped := &recordingPlainReadinessQueryer{inner: database, seen: &seen}
		store := NewPostgresReadinessStore(plainOnly{ReadinessQueryer: wrapped})
		if _, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{RepositoryID: "repository:jit-notx"}); err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness(no-tx): %v", err)
		}
		for _, q := range seen {
			if q == jitOffSQL {
				t.Fatalf("no-transaction fallback issued %q", jitOffSQL)
			}
		}
		if got := jitSetting(ctx, t, pool); got != def {
			t.Fatalf("jit after no-tx fallback = %q, want server default %q", got, def)
		}
	})
}

type recordingPlainReadinessQueryer struct {
	inner ReadinessQueryer
	seen  *[]string
}

func (r *recordingPlainReadinessQueryer) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	*r.seen = append(*r.seen, query)
	return r.inner.QueryContext(ctx, query, args...)
}
