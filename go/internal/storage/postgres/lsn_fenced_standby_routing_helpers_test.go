// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	pgaccess "github.com/eshu-hq/eshu/go/internal/runtime/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	dbpkg "github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type lsnStandbyFixture struct {
	ctx        context.Context
	primaryDB  *sql.DB
	standbyDB  *sql.DB
	hasStandby bool
	access     *pgaccess.Access
	reader     *sdkmetric.ManualReader
}

func openLSNStandbyLiveFixture(t *testing.T, waitTimeout time.Duration) *lsnStandbyFixture {
	t.Helper()
	primaryDSN := strings.TrimSpace(os.Getenv("PG_LSN_TEST_PRIMARY_DSN"))
	standbyDSN := strings.TrimSpace(os.Getenv("PG_LSN_TEST_STANDBY_DSN"))
	if primaryDSN == "" {
		primaryDSN = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if primaryDSN == "" {
		t.Skip("set PG_LSN_TEST_PRIMARY_DSN (and optional PG_LSN_TEST_STANDBY_DSN) or ESHU_POSTGRES_TEST_DSN to run live LSN-fenced proof")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)

	hasStandby := standbyDSN != ""
	var primaryDB *sql.DB
	var standbyDB *sql.DB
	if hasStandby {
		var err error
		primaryDB, err = sql.Open("pgx", primaryDSN)
		if err != nil {
			t.Fatalf("open primary: %v", err)
		}
		t.Cleanup(func() { _ = primaryDB.Close() })
		standbyDB, err = sql.Open("pgx", standbyDSN)
		if err != nil {
			t.Fatalf("open standby: %v", err)
		}
		t.Cleanup(func() {
			_, _ = standbyDB.ExecContext(context.Background(), "SELECT pg_wal_replay_resume()")
			_ = standbyDB.Close()
		})
		if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: primaryDB}); err != nil {
			t.Fatalf("bootstrap primary: %v", err)
		}
		_, _ = standbyDB.ExecContext(ctx, "SELECT pg_wal_replay_resume()")
		waitStandbyCatchup(t, ctx, primaryDB, standbyDB)
	} else {
		var err error
		primaryDB, err = sql.Open("pgx", primaryDSN)
		if err != nil {
			t.Fatalf("open primary: %v", err)
		}
		t.Cleanup(func() { _ = primaryDB.Close() })
		if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: primaryDB}); err != nil {
			t.Fatalf("bootstrap primary: %v", err)
		}
	}

	for _, stmt := range []string{
		`DELETE FROM supply_chain_impact_finding_supports WHERE scope_id LIKE 'lsn11938:%'`,
		`DELETE FROM fact_work_items WHERE scope_id LIKE 'lsn11938:%'`,
		`DELETE FROM changed_since_activations WHERE scope_id LIKE 'lsn11938:%'`,
		`DELETE FROM fact_records WHERE scope_id LIKE 'lsn11938:%'`,
		`DELETE FROM scope_generations WHERE scope_id LIKE 'lsn11938:%'`,
		`DELETE FROM ingestion_scopes WHERE scope_id LIKE 'lsn11938:%'`,
	} {
		if _, err := primaryDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("reset fixture (%s): %v", stmt[:min(48, len(stmt))], err)
		}
	}
	if err := settleSupportsWithBackfill(ctx, primaryDB); err != nil {
		t.Fatalf("settle supports: %v", err)
	}
	if hasStandby {
		waitStandbyCatchup(t, ctx, primaryDB, standbyDB)
	}

	metricReader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(metricReader))
	traceProvider := sdktrace.NewTracerProvider()
	observer, err := pgaccess.NewObserver(meterProvider.Meter("lsn-fenced-live"), traceProvider.Tracer("lsn-fenced-live"))
	if err != nil {
		t.Fatalf("NewObserver: %v", err)
	}
	readDSN := standbyDSN
	if !hasStandby {
		readDSN = primaryDSN
	}
	cfg := pgaccess.Config{
		WriterDSN:               primaryDSN,
		ReadDSN:                 readDSN,
		SamePrimary:             !hasStandby,
		ExplicitReaderTopology:  hasStandby,
		WriterMaxOpenConns:      12,
		ReadMaxOpenConns:        12,
		WriterMaxIdleConns:      4,
		ReadMaxIdleConns:        4,
		ConnMaxLifetime:         5 * time.Minute,
		ConnMaxIdleTime:         time.Minute,
		PingTimeout:             10 * time.Second,
		ReplayTimeout:           2 * time.Second,
		ReadRouting:             pgaccess.ReadRoutingLSNFenced,
		StandbyStatementTimeout: 12 * time.Second,
		LSNWaitTimeout:          waitTimeout,
	}
	access, err := pgaccess.Open(ctx, cfg, observer)
	if err != nil {
		t.Fatalf("pgaccess.Open: %v", err)
	}
	t.Cleanup(func() { _ = access.Close() })
	return &lsnStandbyFixture{ctx: ctx, primaryDB: primaryDB, standbyDB: standbyDB, hasStandby: hasStandby, access: access, reader: metricReader}
}

func waitStandbyCatchup(t *testing.T, ctx context.Context, primaryDB, standbyDB *sql.DB) {
	t.Helper()
	var primaryLSN string
	if err := primaryDB.QueryRowContext(ctx, `SELECT pg_current_wal_lsn()::text`).Scan(&primaryLSN); err != nil {
		t.Fatalf("read primary LSN: %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var caughtUp bool
		if err := standbyDB.QueryRowContext(ctx, `SELECT COALESCE(pg_last_wal_replay_lsn() >= $1::pg_lsn, false)`, primaryLSN).Scan(&caughtUp); err == nil && caughtUp {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("standby did not catch up to %s within 15s", primaryLSN)
}

func (f *lsnStandbyFixture) collectDecisions(t *testing.T) (map[string]int64, uint64) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := f.reader.Collect(f.ctx, &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	decisions := map[string]int64{}
	var waitCount uint64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case pgaccess.MetricReaderLSNFencedDecisions:
				sum := m.Data.(metricdata.Sum[int64])
				for _, pt := range sum.DataPoints {
					for _, attr := range pt.Attributes.ToSlice() {
						if string(attr.Key) == "decision" {
							decisions[attr.Value.AsString()] = pt.Value
						}
					}
				}
			case pgaccess.MetricReaderLSNFencedWaitTime:
				hist := m.Data.(metricdata.Histogram[float64])
				for _, pt := range hist.DataPoints {
					waitCount += pt.Count
				}
			}
		}
	}
	return decisions, waitCount
}

func seedActiveScopeEvidence(t *testing.T, ctx context.Context, primaryDB *sql.DB, scopeID, genID, repoID, cveID, advisoryID, pkgID string) {
	t.Helper()
	if err := seedActiveScopeEvidenceErr(ctx, primaryDB, scopeID, genID, repoID, cveID, advisoryID, pkgID); err != nil {
		t.Fatalf("%v", err)
	}
}

func seedActiveScopeEvidenceErr(ctx context.Context, primaryDB *sql.DB, scopeID, genID, repoID, cveID, advisoryID, pkgID string) error {
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{
			`INSERT INTO ingestion_scopes (scope_id, source_system, scope_kind, source_key, collector_kind, partition_key, observed_at, status, active_generation_id, ingested_at, payload)
			 VALUES ($1, 'git', 'repository', $2, 'git', $1, $4, 'active', $3, $4, jsonb_build_object('repo_id', $2::text))
			 ON CONFLICT (scope_id) DO UPDATE SET status = 'active', active_generation_id = EXCLUDED.active_generation_id, ingested_at = EXCLUDED.ingested_at`,
			[]any{scopeID, repoID, genID, now},
		},
		{
			`INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, status, observed_at, ingested_at, activated_at, committed_lsn, payload)
			 VALUES ($1, $2, 'snapshot', 'active', $3, $3, $3, NULL, '{}'::jsonb)
			 ON CONFLICT (generation_id) DO UPDATE SET status = 'active', activated_at = EXCLUDED.activated_at`,
			[]any{scopeID, genID, now},
		},
	} {
		if _, err := primaryDB.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
			return fmt.Errorf("seed scope %s/%s: %w", scopeID, genID, err)
		}
	}

	filePayload, err := json.Marshal(map[string]any{
		"repo_id":       repoID,
		"relative_path": "src/index.ts",
		"language":      "typescript",
		"parsed_file_data": map[string]any{
			"imports": []map[string]any{{"source": pkgID, "specifiers": []string{"default"}}},
		},
	})
	if err != nil {
		return fmt.Errorf("marshal file payload %s: %w", genID, err)
	}
	cvePayload, err := json.Marshal(map[string]any{
		"cve_id":      cveID,
		"advisory_id": advisoryID,
		"severity":    "high",
	})
	if err != nil {
		return fmt.Errorf("marshal cve payload %s: %w", genID, err)
	}
	suppPayload, err := json.Marshal(map[string]any{
		"suppression_id": "supp:" + genID,
		"cve_id":         cveID,
		"repository_id":  repoID,
		"status":         "accepted",
	})
	if err != nil {
		return fmt.Errorf("marshal suppression payload %s: %w", genID, err)
	}
	rows := []struct {
		id, kind, stableKey string
		payload             []byte
	}{
		{"lsn11938:file:" + genID, factload.FactKindFile, "file:" + genID, filePayload},
		{"lsn11938:cve:" + genID, chain.VulnerabilityCVEFactKind, "cve:" + genID, cvePayload},
		{"lsn11938:supp:" + genID, chain.VulnerabilitySuppressionFactKind, "supp:" + genID, suppPayload},
	}
	for _, r := range rows {
		if _, err := primaryDB.ExecContext(ctx, `
			INSERT INTO fact_records (
				fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
				collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
				source_uri, source_record_id, observed_at, ingested_at, is_tombstone, payload, domain_family
			) VALUES ($1, $2, $3, $4, $5, '1.0.0', 'git', 1, 1.0, 'git', $5, '', '', $6, $6, FALSE, $7::jsonb, fact_domain_family($4))
			ON CONFLICT (domain_family, fact_id) DO NOTHING`,
			r.id, scopeID, genID, r.kind, r.stableKey, now, string(r.payload),
		); err != nil {
			return fmt.Errorf("insert fact %s: %w", r.id, err)
		}
	}

	supportPayload, err := json.Marshal(map[string]any{
		"finding_id":  "finding:" + genID,
		"cve_id":      cveID,
		"advisory_id": advisoryID,
		"provenance":  map[string]any{"advisory_group_members": []string{cveID, advisoryID, "MEMBER-" + genID}},
	})
	if err != nil {
		return fmt.Errorf("marshal support payload %s: %w", genID, err)
	}
	if _, err := primaryDB.ExecContext(ctx, `
		INSERT INTO supply_chain_impact_finding_supports (
			fact_id, canonical_key, scope_id, generation_id, finding_id,
			has_payload_finding_id, priority_score, source_confidence, suppression_state,
			repository_id, cve_id, advisory_id, package_id, stable_fact_key, payload
		) VALUES ($1, $2, $3, $4, $5, 1, 100, 'high', 'active', $6, $7, $8, $9, $10, $11::jsonb)
		ON CONFLICT (fact_id) DO NOTHING`,
		"lsn11938:sup:"+genID, "key:"+genID, scopeID, genID, "finding:"+genID,
		repoID, cveID, advisoryID, pkgID, "sup:"+genID, string(supportPayload),
	); err != nil {
		return fmt.Errorf("insert support %s: %w", genID, err)
	}
	// Stamp committed_lsn after facts are written, matching production activation order.
	if _, err := primaryDB.ExecContext(ctx, `UPDATE scope_generations SET committed_lsn = pg_current_wal_lsn() WHERE generation_id = $1`, genID); err != nil {
		return fmt.Errorf("stamp committed_lsn %s: %w", genID, err)
	}
	return nil
}

func seedPythonFileFact(t *testing.T, ctx context.Context, primaryDB *sql.DB, scopeID, genID, repoID, moduleName string) string {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	factID := "lsn11938:pyfile:" + genID
	pyPayload, err := json.Marshal(map[string]any{
		"repo_id":       repoID,
		"relative_path": "app/main.py",
		"language":      "python",
		"parsed_file_data": map[string]any{
			"language": "python",
			"imports": []map[string]any{
				{"source": moduleName, "name": moduleName, "alias": moduleName, "import_type": "import", "lang": "python"},
			},
			"function_calls": []map[string]any{
				{"full_name": moduleName + ".get", "name": "get"},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal python file payload: %v", err)
	}
	if _, err := primaryDB.ExecContext(ctx, `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
			collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
			source_uri, source_record_id, observed_at, ingested_at, is_tombstone, payload, domain_family
		) VALUES ($1, $2, $3, $4, $5, '1.0.0', 'git', 1, 1.0, 'git', $5, '', '', $6, $6, FALSE, $7::jsonb, fact_domain_family($4))
		ON CONFLICT (domain_family, fact_id) DO NOTHING`,
		factID, scopeID, genID, factload.FactKindFile, "pyfile:"+genID, now, string(pyPayload),
	); err != nil {
		t.Fatalf("insert python file fact %s: %v", factID, err)
	}
	if _, err := primaryDB.ExecContext(ctx, `UPDATE scope_generations SET committed_lsn = pg_current_wal_lsn() WHERE generation_id = $1`, genID); err != nil {
		t.Fatalf("refresh committed_lsn %s: %v", genID, err)
	}
	return factID
}

func explainCommittedLSNPKLookup(t *testing.T, ctx context.Context, primaryDB *sql.DB, scopeID, genID string) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := primaryDB.ExecContext(ctx, `
		INSERT INTO ingestion_scopes (scope_id, source_system, scope_kind, source_key, collector_kind, partition_key, observed_at, status, ingested_at, payload)
		SELECT 'lsn11938:filler:' || g, 'git', 'repository', 'lsn11938:filler:' || g, 'git', 'lsn11938:filler:' || g, $1, 'active', $1, '{}'::jsonb
		FROM generate_series(1, 1000) AS g ON CONFLICT (scope_id) DO NOTHING`, now); err != nil {
		t.Fatalf("seed filler scopes: %v", err)
	}
	if _, err := primaryDB.ExecContext(ctx, `
		INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, status, observed_at, ingested_at, activated_at, committed_lsn, payload)
		SELECT 'lsn11938:filler:' || g, 'lsn11938:fgen:' || g, 'snapshot', 'active', $1, $1, $1, pg_current_wal_lsn(), '{}'::jsonb
		FROM generate_series(1, 1000) AS g ON CONFLICT (generation_id) DO NOTHING`, now); err != nil {
		t.Fatalf("seed filler generations: %v", err)
	}
	if _, err := primaryDB.ExecContext(ctx, `ANALYZE scope_generations`); err != nil {
		t.Fatalf("ANALYZE scope_generations: %v", err)
	}
	const q = `EXPLAIN (ANALYZE, BUFFERS) SELECT COALESCE(committed_lsn, pg_current_wal_lsn())::text FROM scope_generations WHERE generation_id = $1 AND ($2 = '' OR scope_id = $2)`
	runPlan := func(label, sID string) string {
		rows, err := primaryDB.QueryContext(ctx, q, genID, sID)
		if err != nil {
			t.Fatalf("EXPLAIN %s: %v", label, err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan plan %s: %v", label, err)
			}
			lines = append(lines, line)
		}
		return strings.Join(lines, "\n")
	}
	pkPlan := runPlan("pk_empty_scope", "")
	if !strings.Contains(pkPlan, "Index Scan using scope_generations_pkey") || strings.Contains(pkPlan, "Seq Scan") {
		t.Fatalf("expected Index Scan using scope_generations_pkey (no Seq Scan), got:\n%s", pkPlan)
	}
	scopedPlan := runPlan("scoped_lookup", scopeID)
	if !strings.Contains(scopedPlan, "Index Scan using scope_generations_") || strings.Contains(scopedPlan, "Seq Scan") {
		t.Fatalf("expected Index Scan on scope_generations (no Seq Scan), got:\n%s", scopedPlan)
	}
	t.Logf("EXPLAIN scopeGenerationCommittedLSNQuery (empty scope_id -> PK):\n%s", pkPlan)
	t.Logf("EXPLAIN scopeGenerationCommittedLSNQuery (with scope_id):\n%s", scopedPlan)
}

func assertExceptAllZero(t *testing.T, ctx context.Context, primaryDB, standbyDB *sql.DB, query string) {
	t.Helper()
	readAll := func(db *sql.DB) []string {
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			t.Fatalf("query parity (%s): %v", query, err)
		}
		defer func() { _ = rows.Close() }()
		cols, _ := rows.Columns()
		var out []string
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatalf("scan parity: %v", err)
			}
			out = append(out, fmt.Sprint(vals))
		}
		return out
	}
	pRows, sRows := readAll(primaryDB), readAll(standbyDB)
	if !slices.Equal(pRows, sRows) {
		t.Fatalf("EXCEPT ALL != 0/0: primary=%d standby=%d", len(pRows), len(sRows))
	}
}

// injectStandby40001Reader lets the standby attempt execute queries through the
// file-fold page (so the attempt's FileReachabilityFold is mutated on standby),
// then injects SQLSTATE 40001 on the next query inside the same callback to
// prove Clone()/ReplaceFrom() discards partial standby fold state on fallback.
type injectStandby40001Reader struct {
	inner             *pgaccess.Access
	standbyFileFolded atomic.Bool
	injected          atomic.Bool
}

type midCallback40001Queryer struct {
	parent      *injectStandby40001Reader
	inner       dbpkg.Queryer
	sawFileFold bool
}

func (q *midCallback40001Queryer) QueryContext(ctx context.Context, query string, args ...any) (dbpkg.Rows, error) {
	if q.sawFileFold && !q.parent.injected.Swap(true) {
		return nil, &pgconn.PgError{Code: "40001", Message: "canceling statement due to conflict with recovery"}
	}
	rows, err := q.inner.QueryContext(ctx, query, args...)
	if err == nil && strings.Contains(query, "ORDER BY convert_to(fact.fact_id, 'UTF8')") {
		q.sawFileFold = true
		q.parent.standbyFileFolded.Store(true)
	}
	return rows, err
}

func (r *injectStandby40001Reader) ReadAtOrAfterLSN(ctx context.Context, minLSN string, fn func(context.Context, dbpkg.Queryer) error) error {
	return r.inner.ReadAtOrAfterLSN(ctx, minLSN, func(attemptCtx context.Context, q dbpkg.Queryer) error {
		if !r.injected.Load() {
			rows, err := q.QueryContext(attemptCtx, "SELECT pg_is_in_recovery()")
			if err != nil {
				return err
			}
			var inRecovery bool
			if rows.Next() {
				_ = rows.Scan(&inRecovery)
			}
			_ = rows.Close()
			if inRecovery {
				return fn(attemptCtx, &midCallback40001Queryer{parent: r, inner: q})
			}
		}
		return fn(attemptCtx, q)
	})
}
