// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recovery

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/accepted"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

type (
	SQLDB = pgshared.SQLDB
	SQLTx = pgshared.SQLTx
)

func applyLiveBootstrap(ctx context.Context, database *sql.DB) error {
	return applyLiveBootstrapWith(ctx, pgshared.SQLDB{DB: database})
}

func applyLiveBootstrapWith(ctx context.Context, exec db.ExecQueryer) error {
	currentSchema, err := queryLiveBootstrapSchema(ctx, exec)
	if err != nil {
		return err
	}
	for _, def := range migrations.BootstrapDefinitions() {
		if def.PublicOnly && currentSchema != "public" {
			continue
		}
		if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", def.Name, err)
		}
	}
	return nil
}

func queryLiveBootstrapSchema(ctx context.Context, queryer db.Queryer) (string, error) {
	rows, err := queryer.QueryContext(ctx, `SELECT current_schema()`)
	if err != nil {
		return "", fmt.Errorf("query current_schema(): %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("read current_schema(): %w", err)
		}
		return "", fmt.Errorf("query current_schema(): no row returned")
	}
	var currentSchema string
	if err := rows.Scan(&currentSchema); err != nil {
		return "", fmt.Errorf("scan current_schema(): %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("read current_schema(): %w", err)
	}
	return currentSchema, nil
}

func testSuffix(t *testing.T) string {
	return fmt.Sprintf("%s-%d", strings.NewReplacer("/", "-", " ", "-").Replace(t.Name()), time.Now().UnixNano())
}

type sharedIntentResult = fake.Result

func ApplyBootstrap(ctx context.Context, exec db.ExecQueryer) error {
	return applyLiveBootstrapWith(ctx, exec)
}

func ApplyBootstrapWithoutContentSearchIndexes(ctx context.Context, exec db.ExecQueryer) error {
	return applyLiveBootstrapWith(ctx, exec)
}

func openIsolatedLiveDB(t *testing.T, _ string, skipMessage string) (*sql.DB, context.Context) {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip(skipMessage)
	}
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive postgres administrative DSN: %v", err)
	}
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, adminDSN, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		return applyLiveBootstrap(ctx, database)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return database, ctx
}

func newEnqueueInstruments(t *testing.T) (*telemetry.Instruments, sdkmetric.Reader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("recovery-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return inst, reader
}

func isDeadlock(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40P01"
}

func NewAcceptedGenerationLookup(database db.ExecQueryer) accepted.Lookup {
	return liveness.NewAcceptedGenerationLookup(database)
}

func openReducerFairnessClaimerDB(t *testing.T, ctx context.Context, targetDSN string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", targetDSN)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

var lockOrderPattern = regexp.MustCompile(`(?s)ORDER BY ([^\n]+)\n\s*(?:LIMIT [^\n]+\n\s*)?FOR (?:NO KEY )?UPDATE`)

// openLivenessProofDB opens a Postgres connection for a generation liveness
// integration proof run and returns the open *sql.DB. The connection is closed
// via t.Cleanup when the test finishes. It is single-threaded (MaxOpenConns=1)
// to avoid cross-connection search_path confusion during proof runs.
//
// Run liveness proofs sets only ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN, so this
// opener must not require a disposable-database opt-in.
func openLivenessProofDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// provisionLivenessSchema creates a fresh proof schema, sets the search_path on
// the connection, bootstraps the shipped v1 baseline, and applies seedSQL when
// it is non-empty. The schema is dropped via t.Cleanup when the test finishes.
func provisionLivenessSchema(t *testing.T, db *sql.DB, seedSQL string) {
	t.Helper()
	ctx := context.Background()
	acquirePooledBaselineSchema(t, db)
	if seedSQL != "" {
		if _, err := db.ExecContext(ctx, seedSQL); err != nil {
			t.Fatalf("seed proof data: %v", err)
		}
	}
}

func execBaselineForTest(ctx context.Context, database *sql.DB) error {
	return execBaselineWith(ctx, pgshared.SQLDB{DB: database})
}

func execBaselineWith(ctx context.Context, exec db.ExecQueryer) error {
	// Install pg_trgm in public under the shared advisory lock and widen
	// the session search_path to reach it: schema-only search_paths cannot
	// resolve gin_trgm_ops, and a baseline CREATE EXTENSION would land in
	// the first isolated schema and vanish on DROP or become unreachable
	// from later pooled schemas.
	currentSchema, err := queryLiveBootstrapSchema(ctx, exec)
	if err != nil {
		return err
	}
	if currentSchema != "" && currentSchema != "public" {
		if _, err := exec.ExecContext(ctx, "SET search_path TO "+currentSchema+", public"); err != nil {
			return fmt.Errorf("widen search_path for pg_trgm: %w", err)
		}
	}
	if _, err := exec.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;"); err != nil {
		return fmt.Errorf("install pg_trgm in public: %w", err)
	}
	return applyLiveBootstrapWith(ctx, exec)
}

func baselineSeedSQLForTest() (string, error) {
	const marker = "-- Seed rows (reference/singleton census, C10 bucket 1)."
	for _, def := range migrations.BootstrapDefinitions() {
		if def.Path == migrations.BaselinePath {
			idx := strings.Index(def.SQL, marker)
			if idx < 0 {
				return "", fmt.Errorf("baseline %s missing seed marker %q", def.Path, marker)
			}
			return def.SQL[idx:], nil
		}
	}
	return "", fmt.Errorf("baseline definition %s not found", migrations.BaselinePath)
}

var (
	pooledBaselineMu      sync.Mutex
	pooledBaselineSchemas = map[string][]string{}
	pooledBaselineSeq     atomic.Int64
)

// acquirePooledBaselineSchema returns an exclusively held schema bootstrapped
// with the full shipped v1 baseline and migrations. Reused schemas are truncated
// and re-seeded from the baseline seed tail in ~50ms instead of re-executing
// the full 918KB baseline DDL on every sequential subtest (~4.8s each).
func acquirePooledBaselineSchema(t *testing.T, sqlDB *sql.DB) string {
	t.Helper()
	ctx := context.Background()
	var dbName string
	if err := sqlDB.QueryRowContext(ctx, "SELECT current_database()").Scan(&dbName); err != nil {
		t.Fatalf("query current_database: %v", err)
	}

	var schemaName string
	pooledBaselineMu.Lock()
	if free := pooledBaselineSchemas[dbName]; len(free) > 0 {
		schemaName = free[len(free)-1]
		pooledBaselineSchemas[dbName] = free[:len(free)-1]
	}
	pooledBaselineMu.Unlock()

	if schemaName == "" {
		schemaName = fmt.Sprintf("liveness_proof_pool_%d", pooledBaselineSeq.Add(1))
		if _, err := sqlDB.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
			t.Fatalf("create proof schema: %v", err)
		}
		if _, err := sqlDB.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
			t.Fatalf("set search_path: %v", err)
		}
		if err := execBaselineForTest(ctx, sqlDB); err != nil {
			t.Fatalf("apply baseline: %v", err)
		}
	} else {
		if _, err := sqlDB.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
			t.Fatalf("set search_path: %v", err)
		}
		var truncateSQL string
		if err := sqlDB.QueryRowContext(ctx, `
SELECT COALESCE(
	'TRUNCATE TABLE ' || string_agg(format('%I.%I', n.nspname, c.relname), ', ') || ' RESTART IDENTITY CASCADE',
	''
)
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND c.relkind IN ('r', 'p')
  AND NOT c.relispartition
  AND c.relname <> 'eshu_schema_migrations'`, schemaName).Scan(&truncateSQL); err != nil {
			t.Fatalf("build truncate statement: %v", err)
		}
		if truncateSQL != "" {
			if _, err := sqlDB.ExecContext(ctx, truncateSQL); err != nil {
				t.Fatalf("truncate pooled proof schema: %v", err)
			}
		}
		seedSQL, err := baselineSeedSQLForTest()
		if err != nil {
			t.Fatalf("load baseline seed sql: %v", err)
		}
		if _, err := sqlDB.ExecContext(ctx, seedSQL); err != nil {
			t.Fatalf("re-seed pooled proof schema: %v", err)
		}
	}

	t.Cleanup(func() {
		if t.Failed() {
			_, _ = sqlDB.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+schemaName+" CASCADE")
			return
		}
		pooledBaselineMu.Lock()
		pooledBaselineSchemas[dbName] = append(pooledBaselineSchemas[dbName], schemaName)
		pooledBaselineMu.Unlock()
	})
	return schemaName
}

func assertCounterPresentWithLabels(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[string]string) {
	t.Helper()
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				match := true
				for wantKey, wantVal := range want {
					gotVal, ok := dp.Attributes.Value(attribute.Key(wantKey))
					if !ok || gotVal.AsString() != wantVal {
						match = false
						break
					}
				}
				if match {
					return
				}
			}
		}
	}
	t.Fatalf("counter %q absent or missing labels %v in collected metrics", name, want)
}
