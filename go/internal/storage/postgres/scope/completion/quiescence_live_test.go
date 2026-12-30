// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package completionstore

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	cicdrun "github.com/eshu-hq/eshu/go/internal/reducer/cicd/run"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// producerScopeQuiescenceLiveDB opens the live database for this proof, skipping
// with a message that names this proof.
//
// The shared connect-and-bootstrap helper it delegates to skips under the
// aws_cloud_runtime_drift #5848 issue number, because that is where it was
// written. Every CI run skips these live tests, so borrowing that helper
// directly would print the wrong issue number for a #5709 readiness probe on
// every one of them, and send anyone reading the log to an unrelated issue.
func producerScopeQuiescenceLiveDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()

	if os.Getenv("ESHU_POSTGRES_DSN") == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the real-Postgres #5709 producer-scope quiescence proof")
	}
	return awsCloudRuntimeDriftAdmissionLiveDB(t)
}

// Twin of aws_cloud_runtime_drift_admission_live_helpers_test.go (root): Go
// test-only symbols do not cross package boundaries, so the moved quiescence
// test keeps its own copy. Keep the two copies behavior-identical (only the
// postgres. qualifier differs).
func awsCloudRuntimeDriftAdmissionLiveDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()

	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the real-Postgres aws_cloud_runtime_drift #5848 proofs")
	}

	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	schemaCtx, cancelSchema := context.WithTimeout(context.Background(), 5*time.Minute)
	err = postgres.ApplyBootstrap(schemaCtx, postgres.SQLDB{DB: sqlDB})
	cancelSchema()
	if err != nil {
		t.Fatalf("apply bootstrap schema: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return sqlDB, ctx
}

// TestProducerScopeQuiescenceLive runs the probe against a real Postgres, which
// nothing did before: the query had only text-shape, empty-kinds, and
// nil-querier coverage, so a wrong column, a broken array binding, or a join
// that silently dropped rows would have shipped green. The #5709 cross-scope
// readiness floor now decides whether a consumer commits or defers on this
// query's answer, so it needs to be executed, not just spelled correctly.
//
// The three states it has to keep apart:
//
//   - no scope of the collector kind at all -> registered empty. The floor reads
//     this as "nothing to wait for" and commits.
//   - a scope with live projector work -> registered, not quiescent. The floor
//     defers.
//   - the same scope once its projector work has drained -> quiescent. The floor
//     commits.
//
// Run with:
//
//	ESHU_POSTGRES_DSN=postgresql://eshu:change-me@localhost:<port>/eshu \
//	  go test ./internal/storage/postgres -run ProducerScopeQuiescenceLive -count=1 -v
func TestProducerScopeQuiescenceLive(t *testing.T) {
	sqlDB, ctx := producerScopeQuiescenceLiveDB(t)
	db := postgres.SQLDB{DB: sqlDB}
	now := time.Now().UTC()

	// The collector kind is unique per run so a shared database (this suite's
	// other live proofs seed scopes too) cannot leak rows into the answer.
	suffix := fmt.Sprintf("5709-quiescence-%d", time.Now().UnixNano())
	collectorKind := "oci_registry_" + suffix
	scopeID := "oci_registry:ghcr.io/acme/" + suffix
	generationID := "gen-" + suffix

	t.Run("a collector kind with no scope at all reports nothing registered", func(t *testing.T) {
		report, err := ProducerScopeQuiescence(ctx, db, []string{collectorKind})
		if err != nil {
			t.Fatalf("ProducerScopeQuiescence() error = %v", err)
		}
		if len(report.Registered) != 0 {
			t.Fatalf("registered = %v, want none before any scope of the kind exists", report.Registered)
		}
		if len(report.Quiescent) != 0 {
			t.Fatalf("quiescent = %v, want none", report.Quiescent)
		}
	})

	t.Run("an active scope with live projector work is registered but not quiescent", func(t *testing.T) {
		seedProducerScopeQuiescenceScope(t, ctx, sqlDB, scopeID, collectorKind, generationID, now)
		seedAWSCloudRuntimeDriftGeneration(t, ctx, sqlDB, generationID, scopeID, "active", now)
		seedProducerScopeQuiescenceWorkItem(
			t, ctx, sqlDB, "wi-pending-"+suffix, scopeID, generationID, "projector", "pending", now,
		)

		report, err := ProducerScopeQuiescence(ctx, db, []string{collectorKind})
		if err != nil {
			t.Fatalf("ProducerScopeQuiescence() error = %v", err)
		}
		if _, ok := report.Registered[scopeID]; !ok {
			t.Fatalf("registered = %v, want it to contain %s", report.Registered, scopeID)
		}
		if _, ok := report.Quiescent[scopeID]; ok {
			t.Fatalf("quiescent = %v, want %s excluded while its projector work is still pending", report.Quiescent, scopeID)
		}
	})

	t.Run("a reducer-stage work item does not hold the scope back", func(t *testing.T) {
		// The fence is projector-stage only. A reducer row left pending must
		// not read as live projector work, or every scope with any queued
		// reducer intent would look permanently busy.
		seedProducerScopeQuiescenceWorkItem(
			t, ctx, sqlDB, "wi-reducer-"+suffix, scopeID, generationID, "reducer", "pending", now,
		)
		if _, err := sqlDB.ExecContext(
			ctx, `UPDATE fact_work_items SET status = 'succeeded' WHERE work_item_id = $1`, "wi-pending-"+suffix,
		); err != nil {
			t.Fatalf("drain projector work item: %v", err)
		}

		report, err := ProducerScopeQuiescence(ctx, db, []string{collectorKind})
		if err != nil {
			t.Fatalf("ProducerScopeQuiescence() error = %v", err)
		}
		if _, ok := report.Quiescent[scopeID]; !ok {
			t.Fatalf("quiescent = %v, want %s once only a reducer-stage item remains", report.Quiescent, scopeID)
		}
	})

	t.Run("a scope with no active generation is registered but not quiescent", func(t *testing.T) {
		if _, err := sqlDB.ExecContext(
			ctx, `UPDATE ingestion_scopes SET active_generation_id = NULL WHERE scope_id = $1`, scopeID,
		); err != nil {
			t.Fatalf("clear active_generation_id: %v", err)
		}

		report, err := ProducerScopeQuiescence(ctx, db, []string{collectorKind})
		if err != nil {
			t.Fatalf("ProducerScopeQuiescence() error = %v", err)
		}
		if _, ok := report.Registered[scopeID]; !ok {
			t.Fatalf("registered = %v, want it to still contain %s", report.Registered, scopeID)
		}
		if _, ok := report.Quiescent[scopeID]; ok {
			t.Fatalf("quiescent = %v, want %s excluded with no active generation", report.Quiescent, scopeID)
		}
	})
}

// seedProducerScopeQuiescenceScope inserts one ingestion_scopes row under a
// caller-chosen collector_kind, which is what the probe filters on.
func seedProducerScopeQuiescenceScope(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
	collectorKind string,
	activeGenerationID string,
	now time.Time,
) {
	t.Helper()

	if _, err := db.ExecContext(
		ctx, `
		INSERT INTO ingestion_scopes
		  (scope_id, scope_kind, source_system, source_key, collector_kind,
		   partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ($1, 'container_registry', 'oci', $1, $2, $1, $3, $3, 'active', $4, '{}'::jsonb)
		ON CONFLICT (scope_id) DO UPDATE SET
		  collector_kind = EXCLUDED.collector_kind,
		  active_generation_id = EXCLUDED.active_generation_id`,
		scopeID, collectorKind, now, activeGenerationID,
	); err != nil {
		t.Fatalf("seed ingestion_scopes %s: %v", scopeID, err)
	}
}

// seedProducerScopeQuiescenceWorkItem inserts one fact_work_items row at the
// given stage and status.
func seedProducerScopeQuiescenceWorkItem(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID string,
	scopeID string,
	generationID string,
	stage string,
	status string,
	now time.Time,
) {
	t.Helper()

	if _, err := db.ExecContext(
		ctx, `
		INSERT INTO fact_work_items
		  (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, 'container_image_identity', $5, $6, $6)
		ON CONFLICT (work_item_id) DO UPDATE SET status = EXCLUDED.status`,
		workItemID, scopeID, generationID, stage, status, now,
	); err != nil {
		t.Fatalf("seed fact_work_items %s: %v", workItemID, err)
	}
}

// Twin of aws_cloud_runtime_drift_admission_live_helpers_test.go (root): Go
// test-only symbols do not cross package boundaries, so the moved quiescence
// test keeps its own copy. Keep the two copies byte-identical.
func seedAWSCloudRuntimeDriftGeneration(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	generationID string,
	scopeID string,
	status string,
	now time.Time,
) {
	t.Helper()

	var activatedAt any
	if status == "active" {
		activatedAt = now
	}
	if _, err := db.ExecContext(
		ctx, `
		INSERT INTO scope_generations
		  (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		VALUES ($1, $2, 'manual', $3, $3, $4, $5)
		ON CONFLICT (generation_id) DO UPDATE SET status = EXCLUDED.status, activated_at = EXCLUDED.activated_at`,
		generationID, scopeID, now, status, activatedAt,
	); err != nil {
		t.Fatalf("seed scope_generations %s: %v", generationID, err)
	}
}

type cicdLiveSQLBeginner struct{ db *sql.DB }

func (b cicdLiveSQLBeginner) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return cicdLiveSQLTx{tx}, nil
}

type cicdLiveSQLTx struct{ tx *sql.Tx }

func (t cicdLiveSQLTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.tx.ExecContext(ctx, query, args...)
}

func (t cicdLiveSQLTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.tx.QueryContext(ctx, query, args...)
}

func (t cicdLiveSQLTx) Commit() error   { return t.tx.Commit() }
func (t cicdLiveSQLTx) Rollback() error { return t.tx.Rollback() }

// TestWriteWithVerdictEmptyPassPriorGenerationLive proves the real PostgreSQL
// listPriorGenerationCICDRunCorrelationRowsQuery against the full bootstrapped
// schema across first-empty, deletion, retry, empty->empty with retained older
// rows, late retry of a superseded generation, and skipped unactivated gens (#12876).
func TestWriteWithVerdictEmptyPassPriorGenerationLive(t *testing.T) {
	sqlDB, ctx := producerScopeQuiescenceLiveDB(t)

	const scopeID = "ci_cd_run:12876-empty-prior-live"
	cleanup := func() {
		_, _ = sqlDB.ExecContext(ctx, `DELETE FROM fact_records WHERE scope_id = $1`, scopeID)
		_, _ = sqlDB.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = NULL WHERE scope_id = $1`, scopeID)
		_, _ = sqlDB.ExecContext(ctx, `DELETE FROM scope_generations WHERE scope_id = $1`, scopeID)
		_, _ = sqlDB.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = $1`, scopeID)
	}
	cleanup()
	t.Cleanup(cleanup)

	t0 := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status)
		VALUES ($1, 'ci_cd_run', 'ci_cd_run', '12876-live', 'github_actions', '12876-live', $2, $2, 'active')`, scopeID, t0)
	insertGen := func(genID, status string, at time.Time, activatedAt, supersededAt *time.Time) {
		mustExec(`INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, is_delta, observed_at, ingested_at, status, activated_at, superseded_at)
			VALUES ($1, $2, 'poll', false, $3, $3, $4, $5, $6)`,
			genID, scopeID, at, status, activatedAt, supersededAt)
	}
	writer := cicdrun.PostgresCICDRunCorrelationWriter{DB: sqlDB, Beginner: cicdLiveSQLBeginner{sqlDB}}
	emptyWrite := func(genID string) cicdrun.CICDRunCorrelationWrite {
		return cicdrun.CICDRunCorrelationWrite{
			IntentID: "intent-" + genID, ScopeID: scopeID, GenerationID: genID,
			SourceSystem: "ci_cd_run", ClaimedAt: t0,
		}
	}
	populatedWrite := func(genID string) cicdrun.CICDRunCorrelationWrite {
		w := emptyWrite(genID)
		w.Decisions = []cicdrun.CICDRunCorrelationDecision{{
			Provider: "github_actions", RunID: "run-1", RunAttempt: "1", RepositoryID: "repository:r",
			ArtifactDigest: "sha256:a", ImageRef: "img:1", Environment: "prod", Outcome: cicdrun.CICDRunCorrelationExact,
		}}
		return w
	}

	// 1. First-ever empty generation -> (false, nil).
	t1 := t0.Add(time.Minute)
	insertGen("gen-12876-0", "active", t1, &t1, nil)
	res, err := writer.WriteCICDRunCorrelations(ctx, emptyWrite("gen-12876-0"))
	if err != nil || res.CompletionChanged == nil || *res.CompletionChanged || res.ChangedKeys != nil {
		t.Fatalf("first empty gen-0 = changed=%v keys=%+v err=%v, want false/nil/nil", res.CompletionChanged, res.ChangedKeys, err)
	}

	// 2. gen-1 activates with 1 correlation row.
	t2 := t0.Add(2 * time.Minute)
	mustExec(`UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`, "gen-12876-0", t2)
	insertGen("gen-12876-1", "active", t2, &t2, nil)
	if _, err := writer.WriteCICDRunCorrelations(ctx, populatedWrite("gen-12876-1")); err != nil {
		t.Fatalf("seed gen-1 rows: %v", err)
	}

	// 3. gen-2 activates empty -> detects deletion of gen-1 rows; retry yields identical result.
	t3 := t0.Add(3 * time.Minute)
	mustExec(`UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`, "gen-12876-1", t3)
	insertGen("gen-12876-2", "active", t3, &t3, nil)
	resG2, err := writer.WriteCICDRunCorrelations(ctx, emptyWrite("gen-12876-2"))
	if err != nil || resG2.CompletionChanged == nil || !*resG2.CompletionChanged || resG2.ChangedKeys == nil || resG2.ChangedKeys.Unbounded {
		t.Fatalf("empty gen-2 after gen-1 = changed=%v keys=%+v err=%v, want bounded changed=true", resG2.CompletionChanged, resG2.ChangedKeys, err)
	}
	resG2Retry, err := writer.WriteCICDRunCorrelations(ctx, emptyWrite("gen-12876-2"))
	if err != nil || resG2Retry.CompletionChanged == nil || !*resG2Retry.CompletionChanged || !reflect.DeepEqual(resG2Retry.ChangedKeys, resG2.ChangedKeys) {
		t.Fatalf("retry empty gen-2 = changed=%v keys=%+v err=%v, want identical %+v", resG2Retry.CompletionChanged, resG2Retry.ChangedKeys, err, resG2.ChangedKeys)
	}

	// 4. gen-3 activates empty while gen-1 rows remain retained -> compares against empty gen-2 -> (false, nil).
	t4 := t0.Add(4 * time.Minute)
	mustExec(`UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`, "gen-12876-2", t4)
	insertGen("gen-12876-3", "active", t4, &t4, nil)
	resG3, err := writer.WriteCICDRunCorrelations(ctx, emptyWrite("gen-12876-3"))
	if err != nil || resG3.CompletionChanged == nil || *resG3.CompletionChanged || resG3.ChangedKeys != nil {
		t.Fatalf("empty gen-3 after empty gen-2 (gen-1 retained) = changed=%v keys=%+v err=%v, want false/nil/nil", resG3.CompletionChanged, resG3.ChangedKeys, err)
	}

	// 5. Late retry of superseded gen-2 still compares against gen-1 (not active gen-3).
	resG2Late, err := writer.WriteCICDRunCorrelations(ctx, emptyWrite("gen-12876-2"))
	if err != nil || resG2Late.CompletionChanged == nil || !*resG2Late.CompletionChanged || !reflect.DeepEqual(resG2Late.ChangedKeys, resG2.ChangedKeys) {
		t.Fatalf("late retry gen-2 = changed=%v keys=%+v err=%v, want identical %+v", resG2Late.CompletionChanged, resG2Late.ChangedKeys, err, resG2.ChangedKeys)
	}

	// 6. Never-activated superseded gen between populated gen-4 and empty gen-6 is skipped.
	t5 := t0.Add(5 * time.Minute)
	mustExec(`UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`, "gen-12876-3", t5)
	insertGen("gen-12876-4", "active", t5, &t5, nil)
	if _, err := writer.WriteCICDRunCorrelations(ctx, populatedWrite("gen-12876-4")); err != nil {
		t.Fatalf("seed gen-4 rows: %v", err)
	}
	t6 := t0.Add(6 * time.Minute)
	t7 := t0.Add(7 * time.Minute)
	mustExec(`UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`, "gen-12876-4", t7)
	insertGen("gen-12876-5-unactivated", "superseded", t6, nil, &t7)
	insertGen("gen-12876-6", "active", t7, &t7, nil)
	resG6, err := writer.WriteCICDRunCorrelations(ctx, emptyWrite("gen-12876-6"))
	if err != nil || resG6.CompletionChanged == nil || !*resG6.CompletionChanged || resG6.ChangedKeys == nil || resG6.ChangedKeys.Unbounded {
		t.Fatalf("empty gen-6 skipping unactivated gen-5 = changed=%v keys=%+v err=%v, want bounded changed=true", resG6.CompletionChanged, resG6.ChangedKeys, err)
	}
}
