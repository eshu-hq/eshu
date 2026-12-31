// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	liveScopes       = 600
	liveRowsPerKind  = 25
	liveTombstoneMod = 7
)

var liveFamilies = []string{
	"code", "documentation", "cloud_infra", "identity_secrets",
	"kubernetes_runtime", "supply_chain", "operations", "reducer_derived",
}

// kindForFamily returns the alphabetically first registered fact_kind of
// family, so live proofs use real registry kinds instead of invented ones.
func kindForFamily(t testing.TB, family string) string {
	t.Helper()
	var kinds []string
	for kind, f := range facts.AllFactKindDomainFamilies() {
		if string(f) == family {
			kinds = append(kinds, kind)
		}
	}
	if len(kinds) == 0 {
		t.Fatalf("no registered fact kind in family %q", family)
	}
	slices.Sort(kinds)
	return kinds[0]
}

func liveDSN(t testing.TB) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #13745 fact reader live proof")
	}
	return dsn
}

// openLiveDB builds the partitioned fact_records shape in an isolated schema,
// applies the shipped migration 008 file (never a hand copy of its DDL), and
// returns the raw handle.
func openLiveDB(t testing.TB) *sql.DB {
	t.Helper()
	return postgresproof.OpenIsolatedSchema(t, liveDSN(t), "factreader", applyLiveSchema)
}

func applyLiveSchema(ctx context.Context, db *sql.DB) error {
	ddl := []string{
		`CREATE TABLE ingestion_scopes (
			scope_id TEXT PRIMARY KEY,
			active_generation_id TEXT NULL
		)`,
		`CREATE TABLE scope_generations (
			generation_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			status TEXT NOT NULL,
			is_delta BOOLEAN NOT NULL DEFAULT FALSE,
			source_commit_sha TEXT NULL,
			delta_baseline_commit_sha TEXT NULL,
			delta_union_base_commit_sha TEXT NULL,
			activated_at TIMESTAMPTZ NULL,
			ingested_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE fact_records (
			fact_id TEXT NOT NULL,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
			fact_kind TEXT NOT NULL,
			domain_family TEXT NOT NULL,
			stable_fact_key TEXT NOT NULL,
			schema_version TEXT NOT NULL DEFAULT '0.0.0',
			collector_kind TEXT NOT NULL DEFAULT 'unknown',
			fencing_token BIGINT NOT NULL DEFAULT 0,
			source_confidence TEXT NOT NULL DEFAULT 'unknown',
			source_system TEXT NOT NULL DEFAULT 'test',
			source_fact_key TEXT NOT NULL DEFAULT '',
			source_uri TEXT NULL,
			source_record_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL,
			ingested_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE,
			payload JSONB NOT NULL DEFAULT '{}'::jsonb,
			PRIMARY KEY (domain_family, fact_id)
		) PARTITION BY LIST (domain_family)`,
	}
	for _, family := range liveFamilies {
		ddl = append(ddl, fmt.Sprintf(`CREATE TABLE fact_records_%s PARTITION OF fact_records FOR VALUES IN ('%s')`, family, family))
	}
	// The competing read index every real database carries, so the plan
	// proof cannot pass merely because nothing else could serve the read.
	ddl = append(ddl, `CREATE INDEX fact_records_scope_generation_idx ON fact_records (scope_id, generation_id, fact_kind, observed_at DESC)`)
	for _, stmt := range ddl {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply live schema %q: %w", stmt, err)
		}
	}
	for _, def := range migrations.BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, "008_fact_records_active_fact_kind_idx.sql") {
			if _, err := db.ExecContext(ctx, def.SQL); err != nil {
				return fmt.Errorf("apply migration 008: %w", err)
			}
			return nil
		}
	}
	return fmt.Errorf("migration 008 is not embedded")
}

func mustExec(t testing.TB, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func mustCount(t testing.TB, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

// seedBulk loads liveScopes scopes, each with a superseded generation 1 and an
// active generation 2, and liveRowsPerKind rows per kind per generation. Every
// liveTombstoneMod-th row is a tombstone, and observed_at repeats within a
// scope so keyset pages must break ties on fact_id.
func seedBulk(t testing.TB, db *sql.DB, kinds []string) {
	t.Helper()
	mustExec(t, db, `INSERT INTO ingestion_scopes SELECT 'scope-' || lpad(s::text, 5, '0'), 'gen-' || lpad(s::text, 5, '0') || '-2' FROM generate_series(1, $1) s`, liveScopes)
	mustExec(t, db, `INSERT INTO scope_generations (generation_id, scope_id, status, activated_at)
		SELECT 'gen-' || lpad(s::text, 5, '0') || '-' || g, 'scope-' || lpad(s::text, 5, '0'),
		       CASE WHEN g = 2 THEN 'active' ELSE 'superseded' END, now()
		FROM generate_series(1, $1) s, generate_series(1, 2) g`, liveScopes)
	for _, kind := range kinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("family for %q: %v", kind, err)
		}
		mustExec(t, db, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, observed_at, is_tombstone)
			SELECT $1 || '/' || lpad(s::text, 5, '0') || '/' || g || '/' || lpad(i::text, 3, '0'),
			       'scope-' || lpad(s::text, 5, '0'), 'gen-' || lpad(s::text, 5, '0') || '-' || g,
			       $1, $2, $1 || '/' || i, timestamptz '2026-01-01 00:00:00+00' + ((i % 5) || ' minutes')::interval,
			       (i % $3 = 0)
			FROM generate_series(1, $4) s, generate_series(1, 2) g, generate_series(1, $5) i`,
			kind, family, liveTombstoneMod, liveScopes, liveRowsPerKind)
	}
	mustExec(t, db, `ANALYZE ingestion_scopes`)
	mustExec(t, db, `ANALYZE scope_generations`)
	mustExec(t, db, `ANALYZE fact_records`)
}

// expectedActiveLive counts live rows of kind in the active generation of
// every scope, from the seeding arithmetic and cross-checked against the
// table: it does not run the reader's SQL.
func expectedActiveLive(t testing.TB, db *sql.DB, kind string) int {
	t.Helper()
	perScope := liveRowsPerKind - liveRowsPerKind/liveTombstoneMod
	want := liveScopes * perScope
	got := mustCount(t, db, `SELECT count(*) FROM fact_records WHERE fact_kind = $1 AND is_tombstone = FALSE AND generation_id LIKE '%-2'`, kind)
	if got != want {
		t.Fatalf("seed arithmetic = %d live active rows for %s, table holds %d", want, kind, got)
	}
	return want
}

func newLiveReader(db *sql.DB, pageSize int) *Reader {
	return New(Env{DB: postgres.SQLDB{DB: db}, PageSize: pageSize})
}
