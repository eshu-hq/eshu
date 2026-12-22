// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13165 disposable PostgreSQL 18 proof that transaction-local set_config('join_collapse_limit', '5', true) applies inside guarded-reader and BeginTx readiness snapshots for protected scanner-bearing anchors, reverts to server default after commit, rollback, and mid-tx error, and never runs on non-scanner anchors or the no-transaction fallback; reads ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type readinessJCLObserverStore struct {
	inner     db.ReadStore
	onGroup   func(tx db.ReadTransaction, sqlText string)
	sawConfig int
}

func (s *readinessJCLObserverStore) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return s.inner.QueryContext(ctx, query, args...)
}

func (s *readinessJCLObserverStore) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	return s.inner.QueryRowContext(ctx, query, args...)
}

func (s *readinessJCLObserverStore) BeginReadOnlySnapshot(ctx context.Context) (db.ReadTransaction, error) {
	tx, err := s.inner.BeginReadOnlySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return &readinessJCLObserverTx{ReadTransaction: tx, store: s}, nil
}

type readinessJCLObserverTx struct {
	db.ReadTransaction
	store *readinessJCLObserverStore
}

func (tx *readinessJCLObserverTx) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	if query == readinessJoinCollapseLimitSQL {
		tx.store.sawConfig++
	}
	return tx.ReadTransaction.QueryRowContext(ctx, query, args...)
}

func (tx *readinessJCLObserverTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if strings.Contains(query, "invalid_vulnerability_source_targets") && tx.store.onGroup != nil {
		tx.store.onGroup(tx.ReadTransaction, query)
	}
	return tx.ReadTransaction.QueryContext(ctx, query, args...)
}

func TestReadinessJoinCollapseLimitIsTransactionLocalLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set; skipping #13165 join_collapse_limit transaction-local proof")
	}
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive administrative DSN: %v", err)
	}
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t, admin, os.Getenv("ESHU_POSTGRES_DISPOSABLE"), 4*time.Minute,
		func(ctx context.Context, d *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: d})
		},
	)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	if _, err := database.ExecContext(ctx,
		`INSERT INTO package_manifest_consumption_key_backfill_markers (marker_name, completed_at) VALUES ($1, $2)`,
		storagepostgres.PackageManifestConsumptionKeyBackfillMarker, now); err != nil {
		t.Fatalf("seed backfill marker: %v", err)
	}

	database.SetMaxOpenConns(1)
	readSetting := func() string {
		var val string
		if err := database.QueryRowContext(ctx, `SELECT current_setting('join_collapse_limit')`).Scan(&val); err != nil {
			t.Fatalf("read join_collapse_limit: %v", err)
		}
		return val
	}
	def := readSetting()
	if def == "5" {
		t.Skipf("server default join_collapse_limit is already %q", def)
	}
	guarded := storagepostgres.NewSQLReadStore(database)

	observe := func(q ReadinessQuery, cancelOnGroup bool) (string, int, error) {
		var observed string
		var canceled bool
		cctx, cancel := context.WithCancel(ctx)
		defer cancel()
		obs := &readinessJCLObserverStore{
			inner: guarded,
			onGroup: func(tx db.ReadTransaction, _ string) {
				_ = tx.QueryRowContext(ctx, `SELECT current_setting('join_collapse_limit')`).Scan(&observed)
				if cancelOnGroup && !canceled {
					canceled = true
					cancel()
				}
			},
		}
		_, err := NewPostgresReadinessStoreWithReadStore(obs).ReadSupplyChainImpactReadiness(cctx, q)
		return observed, obs.sawConfig, err
	}

	t.Run("guarded scanner-bearing anchor applies 5 once and reverts after commit", func(t *testing.T) {
		got, saw, err := observe(ReadinessQuery{RepositoryID: "repository:jcl-commit"}, false)
		if err != nil || got != "5" || saw != 1 {
			t.Fatalf("guarded repo commit: jcl=%q saw=%d err=%v, want 5 / 1 / nil", got, saw, err)
		}
		if after := readSetting(); after != def {
			t.Fatalf("after guarded commit: jcl=%q, want server default %q", after, def)
		}
	})

	t.Run("guarded scanner-bearing anchor reverts after mid-tx error and rollback", func(t *testing.T) {
		got, saw, err := observe(ReadinessQuery{RepositoryID: "repository:jcl-rollback"}, true)
		if err == nil || got != "5" || saw != 1 {
			t.Fatalf("guarded rollback: jcl=%q saw=%d err=%v, want 5 / 1 / non-nil err", got, saw, err)
		}
		if after := readSetting(); after != def {
			t.Fatalf("after guarded rollback: jcl=%q, want server default %q", after, def)
		}
	})

	t.Run("guarded non-scanner anchors never set join_collapse_limit", func(t *testing.T) {
		for _, q := range []ReadinessQuery{
			{CVEID: "CVE-2026-13165"},
			{PackageID: "npm://registry.npmjs.org/lodash"},
		} {
			got, saw, err := observe(q, false)
			if err != nil || got != def || saw != 0 {
				t.Fatalf("non-scanner %+v: jcl=%q saw=%d err=%v, want %q / 0 / nil", q, got, saw, err, def)
			}
		}
	})

	t.Run("BeginTx path applies 5 inside tx and reverts after commit and mid-tx error", func(t *testing.T) {
		if _, err := database.ExecContext(ctx, `
CREATE TEMP VIEW collector_instances AS
SELECT * FROM public.collector_instances
WHERE EXISTS (SELECT 1 WHERE (1 / CASE WHEN current_setting('join_collapse_limit') = '5' THEN 1 ELSE 0 END) = 1)`); err != nil {
			t.Fatalf("create jcl temp view: %v", err)
		}
		t.Cleanup(func() { _, _ = database.ExecContext(ctx, `DROP VIEW IF EXISTS pg_temp.collector_instances`) })

		store := NewPostgresReadinessStore(database)
		if _, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{RepositoryID: "repository:jcl-begintx"}); err != nil {
			t.Fatalf("BeginTx commit did not observe join_collapse_limit=5: %v", err)
		}
		if after := readSetting(); after != def {
			t.Fatalf("after BeginTx commit: jcl=%q, want server default %q", after, def)
		}

		if _, err := database.ExecContext(ctx, `
CREATE OR REPLACE TEMP VIEW collector_instances AS
SELECT * FROM public.collector_instances
WHERE EXISTS (SELECT 1 WHERE (1 / CASE WHEN current_setting('join_collapse_limit') = '5' THEN 0 ELSE 1 END) = 1)`); err != nil {
			t.Fatalf("create jcl rollback temp view: %v", err)
		}
		if _, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{RepositoryID: "repository:jcl-begintx-err"}); err == nil {
			t.Fatal("expected BeginTx mid-tx failure")
		}
		if after := readSetting(); after != def {
			t.Fatalf("after BeginTx error/rollback: jcl=%q, want server default %q", after, def)
		}
	})

	t.Run("no-transaction fallback never runs set_config for join_collapse_limit", func(t *testing.T) {
		type plainOnly struct{ ReadinessQueryer }
		var seen []string
		wrapped := &recordingPlainReadinessQueryer{inner: database, seen: &seen}
		if _, err := NewPostgresReadinessStore(plainOnly{ReadinessQueryer: wrapped}).
			ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{RepositoryID: "repository:jcl-notx"}); err != nil {
			t.Fatalf("no-tx fallback: %v", err)
		}
		for _, s := range seen {
			if strings.Contains(s, "join_collapse_limit") {
				t.Fatalf("no-tx fallback ran %q", s)
			}
		}
		if after := readSetting(); after != def {
			t.Fatalf("after no-tx fallback: jcl=%q, want server default %q", after, def)
		}
	})
}
