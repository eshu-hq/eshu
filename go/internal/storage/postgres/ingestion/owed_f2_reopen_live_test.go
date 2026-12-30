// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11728 F2: on real Postgres a whole maintenance pass whose reopen transaction fails after the fan-in published every memo row still leaves each changed partition owed in both domains, and the next memo-hit passes replay every item; disposable database from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// f2LivePartitions is the corpus size of the F2 live proof: at or above the
// wave minimum, so each pass admits floor(25/2) = 12 per domain.
const f2LivePartitions = 25

// seedF2LiveCorpus writes f2LivePartitions git scopes, each with one active
// generation, a repository fact, a Terraform content fact naming the next
// repository (so every partition gets backward evidence), and one succeeded
// deployment_mapping and code_import_repo_edge item.
func seedF2LiveCorpus(t *testing.T, ctx context.Context, database *sql.DB, at time.Time) {
	t.Helper()
	for _, stmt := range []string{
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT format('git:f2-%s', lpad(i::text, 2, '0')), 'repository', 'git', format('git:f2-%s', lpad(i::text, 2, '0')), 'git', format('git:f2-%s', lpad(i::text, 2, '0')), $1, $1, 'active', format('gen-f2-%s', lpad(i::text, 2, '0')), '{}'::jsonb
FROM generate_series(0, $2 - 1) AS i`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
SELECT format('gen-f2-%s', lpad(i::text, 2, '0')), format('git:f2-%s', lpad(i::text, 2, '0')), 'poll', $1, $1, 'active', $1
FROM generate_series(0, $2 - 1) AS i`,
		`INSERT INTO argocd_manifest_scope_index (scope_id, generation_id, has_argocd_manifest, has_generator_config, generator_config_paths, updated_at)
SELECT format('git:f2-%s', lpad(i::text, 2, '0')), format('gen-f2-%s', lpad(i::text, 2, '0')), FALSE, FALSE, '{}'::text[], $1
FROM generate_series(0, $2 - 1) AS i`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT format('repo-f2-%s', lpad(i::text, 2, '0')), format('git:f2-%s', lpad(i::text, 2, '0')), format('gen-f2-%s', lpad(i::text, 2, '0')), 'repository', format('repo-f2-%s', lpad(i::text, 2, '0')), 'git', format('repo-f2-%s', lpad(i::text, 2, '0')), $1, $1,
  jsonb_build_object('repo_id', format('repo-%s', lpad(i::text, 2, '0')), 'name', format('svc-%s-repo', lpad(i::text, 2, '0'))), fact_domain_family('repository')
FROM generate_series(0, $2 - 1) AS i`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT format('tf-f2-%s', lpad(i::text, 2, '0')), format('git:f2-%s', lpad(i::text, 2, '0')), format('gen-f2-%s', lpad(i::text, 2, '0')), 'content', format('tf-f2-%s', lpad(i::text, 2, '0')), 'git', format('tf-f2-%s', lpad(i::text, 2, '0')), $1, $1,
  jsonb_build_object('repo_id', format('repo-%s', lpad(i::text, 2, '0')), 'artifact_type', 'terraform', 'relative_path', 'main.tf',
    'content', format('app_repo = "svc-%s-repo"', lpad(((i + 1) % $2)::text, 2, '0'))), fact_domain_family('content')
FROM generate_series(0, $2 - 1) AS i`,
		`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, payload, created_at, updated_at)
SELECT format('gen-f2-%s/%s', lpad(i::text, 2, '0'), d), format('git:f2-%s', lpad(i::text, 2, '0')), format('gen-f2-%s', lpad(i::text, 2, '0')), 'reducer', d, 'succeeded', 1, '{}'::jsonb, $1, $1
FROM generate_series(0, $2 - 1) AS i, unnest(ARRAY['deployment_mapping', 'code_import_repo_edge']) AS d`,
	} {
		if _, err := database.ExecContext(ctx, stmt, at, f2LivePartitions); err != nil {
			t.Fatalf("seed F2 corpus: %v\n%s", err, firstLineOf(stmt))
		}
	}
}

// f2FailingReopenDB is the real database with one injected failure: when
// armed, the first maintenance reopen UPDATE inside a transaction fails, so
// the reopen transaction rolls back after the fan-in already committed.
type f2FailingReopenDB struct {
	SQLDB
	armed *bool
}

func (d f2FailingReopenDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return f2FailingReopenTx{Transaction: SQLTx{Tx: tx}, armed: d.armed}, nil
}

type f2FailingReopenTx struct {
	db.Transaction
	armed *bool
}

func (tx f2FailingReopenTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if *tx.armed && strings.Contains(query, "UPDATE fact_work_items") &&
		strings.Contains(query, "maintenance_reopen") {
		*tx.armed = false
		return nil, errors.New("injected reopen failure (#11728 F2 live proof)")
	}
	return tx.Transaction.ExecContext(ctx, query, args...)
}

// f2LiveCount runs a count query.
func f2LiveCount(t *testing.T, ctx context.Context, database *sql.DB, query string) int {
	t.Helper()
	var n int
	if err := database.QueryRowContext(ctx, query).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", firstLineOf(query), err)
	}
	return n
}

// TestMaintenanceReopenF2FailedReopenTxLive is the live F2 proof on the real
// schema: pass 1 publishes every memo row, then its reopen transaction fails.
// The owed rows site A wrote before the fan-in survive, pass 2 (every
// partition a memo hit with no new evidence) replays 12 per domain, and every
// item replays within ceil(25/12)+1 passes.
func TestMaintenanceReopenF2FailedReopenTxLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11728 F2 live proof")
	}
	ctx := context.Background()
	database, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	at := time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC)
	seedF2LiveCorpus(t, ctx, database, at)
	armed := true
	store := NewIngestionStore(f2FailingReopenDB{SQLDB: SQLDB{DB: database}, armed: &armed})
	pass := func(n int, wantErr bool) {
		t.Helper()
		store.Now = func() time.Time { return at.Add(time.Duration(n) * time.Minute) }
		err := store.RunDeferredRelationshipMaintenance(ctx, nil, nil)
		if wantErr != (err != nil) {
			t.Fatalf("pass %d error = %v, want error %v", n, err, wantErr)
		}
	}

	pass(1, true)
	if got := f2LiveCount(t, ctx, database, `SELECT count(*) FROM deferred_backfill_partition_memo WHERE scope_id LIKE 'git:f2-%'`); got != f2LivePartitions {
		t.Fatalf("pass 1 memo rows = %d, want %d published before the reopen failed", got, f2LivePartitions)
	}
	if got := f2LiveCount(t, ctx, database, `SELECT count(*) FROM fact_work_items WHERE scope_id LIKE 'git:f2-%' AND status <> 'succeeded'`); got != 0 {
		t.Fatalf("failed pass 1 left %d reopened rows, want 0", got)
	}
	if got := f2LiveCount(t, ctx, database, `SELECT count(*) FROM deferred_maintenance_reopen_owed WHERE scope_id LIKE 'git:f2-%'`); got != 2*f2LivePartitions {
		t.Fatalf("owed rows after the failed pass 1 = %d, want %d", got, 2*f2LivePartitions)
	}

	pass(2, false)
	if got := f2LiveCount(t, ctx, database, `SELECT count(*) FROM fact_work_items WHERE scope_id LIKE 'git:f2-%' AND status = 'pending' AND last_requeue_reason = 'maintenance_reopen'`); got != 2*12 {
		t.Fatalf("pass 2 reopened %d rows, want 24 (12 owed partitions per domain)", got)
	}
	for n := 3; n <= 4; n++ {
		drainOwedLive(t, ctx, database, at.Add(time.Duration(n)*time.Minute))
		pass(n, false)
	}
	if got := f2LiveCount(t, ctx, database, `SELECT count(*) FROM fact_work_items WHERE scope_id LIKE 'git:f2-%' AND reopened_at IS NULL`); got != 0 {
		t.Fatalf("%d items never reopened within 4 passes: the replay was dropped", got)
	}
	if got := f2LiveCount(t, ctx, database, `SELECT count(*) FROM deferred_maintenance_reopen_owed`); got != 0 {
		t.Fatalf("owed rows after the drain = %d, want 0", got)
	}
}
