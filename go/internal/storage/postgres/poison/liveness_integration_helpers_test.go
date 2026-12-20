// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package poison_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// The proof schema derives from the production bootstrap
// (postgres.ApplyBootstrapWithoutContentSearchIndexes, #8302): the previous
// hand-built table set silently fell behind the production schema on every
// migration the recovery statement depends on
// (container_image_identity_v2_required, ...), so the bounded-arm and
// write-time race proofs failed with a missing column far from the real
// cause. A full isolated bootstrap costs about two seconds; deriving from it
// keeps the proof schema pinned to production by construction, so no
// drift-guard test is needed — there is no hand-picked list left to drift.

// openPoisonLivenessProofDB opens a Postgres connection for a poison-liveness
// integration proof run. Single-threaded (MaxOpenConns=1) to avoid
// cross-connection search_path confusion, mirroring openLivenessProofDB.
func openPoisonLivenessProofDB(t *testing.T, dsn string) *sql.DB {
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

// provisionPoisonLivenessSchema creates a fresh isolated proof schema, applies
// the production bootstrap schema, and seeds it. The schema is dropped via
// t.Cleanup. public stays on the search_path so the pg_trgm operator classes
// the bootstrap names still resolve once any other bootstrap has installed
// the extension there (#7489).
func provisionPoisonLivenessSchema(t *testing.T, db *sql.DB, seedSQL string) {
	t.Helper()
	ctx := context.Background()
	// Pin pg_trgm to public before creating the schema (#9572): the
	// bootstrap's unqualified CREATE EXTENSION would otherwise install the
	// opclass into this private schema, hiding it from sibling schemas on
	// the same shared proof database. The advisory-locked shared install
	// serializes concurrent bootstraps on one database.
	postgresproof.InstallTrigramExtension(ctx, t, db)
	schemaName := fmt.Sprintf("poison_liveness_proof_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schemaName+",public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply proof schema: %v", err)
	}
	if seedSQL != "" {
		if _, err := db.ExecContext(ctx, seedSQL); err != nil {
			t.Fatalf("seed proof data: %v", err)
		}
	}
}

// fenceSeedRow describes one dead-letter row seeded for the #11218 failure-class
// fence proof.
type fenceSeedRow struct {
	id                    string
	scopeID               string
	generationID          string
	stage                 string
	domain                string
	failureClassSQL       string
	attemptCount          int
	admissionWaitAttempts int
	ageExpr               string
}

// failureClassFenceSeedSQL builds an isolated poison seed covering
// operator_skipped (oldest, so age exclusion is proven too), every class in
// unsafeClasses (alternating projector/reducer stages), and safe rows covering
// a normal retryable class, NULL, and empty string.
func failureClassFenceSeedSQL(unsafeClasses []string) (string, []fenceSeedRow) {
	rows := []fenceSeedRow{
		{
			id:              "wi-fence-operator-skipped",
			scopeID:         "scope-fence-operator-skipped",
			generationID:    "gen-fence-operator-skipped",
			stage:           "projector",
			domain:          "source_local",
			failureClassSQL: "'operator_skipped'",
			attemptCount:    0,
			ageExpr:         "interval '5 hours'",
		},
		{
			id:                    "wi-fence-safe-projector",
			scopeID:               "scope-fence-safe-projector",
			generationID:          "gen-fence-safe-projector",
			stage:                 "projector",
			domain:                "source_local",
			failureClassSQL:       "'retry_exhausted'",
			attemptCount:          3,
			admissionWaitAttempts: 2,
			ageExpr:               "interval '1 hour'",
		},
		{
			id:              "wi-fence-safe-null",
			scopeID:         "scope-fence-safe-null",
			generationID:    "gen-fence-safe-null",
			stage:           "reducer",
			domain:          "code_call",
			failureClassSQL: "NULL",
			attemptCount:    2,
			ageExpr:         "interval '1 hour'",
		},
		{
			id:                    "wi-fence-safe-empty",
			scopeID:               "scope-fence-safe-empty",
			generationID:          "gen-fence-safe-empty",
			stage:                 "projector",
			domain:                "source_local",
			failureClassSQL:       "''",
			attemptCount:          0,
			admissionWaitAttempts: 1,
			ageExpr:               "interval '1 hour'",
		},
	}
	for i, class := range unsafeClasses {
		stage, domain := "projector", "source_local"
		if i%2 == 1 {
			stage, domain = "reducer", "code_call"
		}
		rows = append(rows, fenceSeedRow{
			id:              fmt.Sprintf("wi-fence-unsafe-%02d", i),
			scopeID:         fmt.Sprintf("scope-fence-unsafe-%02d", i),
			generationID:    fmt.Sprintf("gen-fence-unsafe-%02d", i),
			stage:           stage,
			domain:          domain,
			failureClassSQL: "'" + strings.ReplaceAll(class, "'", "''") + "'",
			attemptCount:    3,
			ageExpr:         "interval '2 hours'",
		})
	}

	var b strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&b, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES (
    '%[1]s', 'repo', 'git', 'key-%[1]s', 'git', 'p', now(), now(), 'active', NULL
);
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
) VALUES (
    '%[2]s', '%[1]s', 'push', now() - %[8]s, now() - %[8]s, 'failed', NULL
);
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, admission_wait_attempts, failure_class, payload,
    created_at, updated_at
) VALUES (
    '%[3]s', '%[1]s', '%[2]s', '%[4]s', '%[5]s', 'dead_letter',
    %[6]d, %[7]d, %[9]s, '{}'::jsonb,
    now() - %[8]s, now() - %[8]s
);
`, r.scopeID, r.generationID, r.id, r.stage, r.domain, r.attemptCount, r.admissionWaitAttempts, r.ageExpr, r.failureClassSQL)
	}
	return b.String(), rows
}

// poisonLivenessExplainBackgroundSQL seeds realistic mixed-status non-dead-letter
// work rows across multiple scopes/generations so EXPLAIN (ANALYZE, BUFFERS)
// reflects production dead_letter selectivity when verifying
// fact_work_items_dead_letter_poison_idx.
const poisonLivenessExplainBackgroundSQL = `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
)
SELECT
    'scope-bg-' || lpad(g::text, 3, '0'),
    'repo', 'git', 'kbg-' || g, 'git', 'pbg', now(), now(), 'active', NULL
FROM generate_series(1, 20) AS g;

INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
)
SELECT
    'gen-bg-' || lpad(g::text, 3, '0'),
    'scope-bg-' || lpad(((g - 1) % 20 + 1)::text, 3, '0'),
    'push',
    now() - (g || ' minutes')::interval,
    now() - (g || ' minutes')::interval,
    CASE WHEN g <= 20 THEN 'active' ELSE 'superseded' END,
    CASE WHEN g <= 20 THEN now() - (g || ' minutes')::interval ELSE NULL END
FROM generate_series(1, 40) AS g;

INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    payload, created_at, updated_at
)
SELECT
    'wi-bg-mixed-' || g,
    'scope-bg-' || lpad(((g - 1) / 100 + 1)::text, 3, '0'),
    'gen-bg-' || lpad(((g - 1) / 50 + 1)::text, 3, '0'),
    'reducer',
    'code_call',
    (ARRAY['succeeded', 'pending', 'failed', 'superseded', 'retrying'])[(g % 5) + 1],
    '{}'::jsonb,
    now() - interval '30 minutes',
    now() - interval '30 minutes'
FROM generate_series(1, 2000) AS g;
`

type explainQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func assertExplainUsesPartialIndex(t *testing.T, ctx context.Context, q explainQueryer, label, query string, args ...any) {
	t.Helper()
	rows, err := q.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN (ANALYZE, BUFFERS) %s: %v", label, err)
	}
	defer func() { _ = rows.Close() }()

	var planLines []string
	for rows.Next() {
		var line string
		if scanErr := rows.Scan(&line); scanErr != nil {
			t.Fatalf("scan EXPLAIN line: %v", scanErr)
		}
		planLines = append(planLines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN lines: %v", err)
	}
	t.Logf("%s plan:\n%s", label, strings.Join(planLines, "\n"))

	for _, line := range planLines {
		if strings.Contains(line, "fact_work_items_dead_letter_poison_idx") {
			return
		}
	}
	t.Fatalf("EXPLAIN (ANALYZE, BUFFERS) %s plan (seqscan disabled) does not reference fact_work_items_dead_letter_poison_idx: %v", label, planLines)
}
