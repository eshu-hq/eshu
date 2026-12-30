// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// flaggedFailProofDSN resolves the administrative DSN the #11159/#11173 live
// proofs create their disposable databases through. It lives in this helpers
// file (not the proof files) because the proof discovery scan forbids direct
// env reads in proof files.
func flaggedFailProofDSN(t *testing.T) (dsn, optIn string) {
	t.Helper()
	dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11159/#11173 flagged-fail live proofs")
	}
	return dsn, os.Getenv("ESHU_POSTGRES_DISPOSABLE")
}

// openFlaggedFailProofDB opens a disposable database with the full production
// bootstrap (all migrations, including the 093 cross-scope trigger converged
// by 365/541/543). The database is dropped when the test ends.
func openFlaggedFailProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn, optIn := flaggedFailProofDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	db := openDisposablePublicBootstrapDB(t, dsn, optIn,
		"set ESHU_POSTGRES_DSN to run the #11159/#11173 flagged-fail live proofs",
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	t.Cleanup(func() { _ = db.Close() })
	return ctx, db
}

// flaggedFailSeedScope creates a scope whose active generation is unique to
// the scope (generation ids are globally unique: active_generation_id has a
// unique index, so fairness-style shared ids cannot seed twice).
func flaggedFailSeedScope(t *testing.T, ctx context.Context, db *sql.DB, scope string, now time.Time) string {
	t.Helper()
	gen := scope + "/gen-fair"
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
) VALUES ($1, 'cloud', 'aws', $1, NULL, 'aws', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
		scope, now, gen); err != nil {
		t.Fatalf("insert proof scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ($1, $2, 'snapshot', 'fair', $3, $3, 'active', $3, NULL, '{}'::jsonb)`,
		gen, scope, now); err != nil {
		t.Fatalf("insert proof generation: %v", err)
	}
	return gen
}

// flaggedFailSeedItem inserts a pending reducer item on the scope's active
// generation and returns its id.
func flaggedFailSeedItem(t *testing.T, ctx context.Context, db *sql.DB, scope, gen, domain string, now time.Time) string {
	t.Helper()
	id := scope + "-item"
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: id, scopeID: scope, generationID: gen,
		domain: domain, conflictDomain: "scope", conflictKey: scope,
		sourceSystem: "vulnerability_intelligence", updatedAt: now,
	})
	return id
}

// claimProofItem claims exactly id, failing terminally (unflagged, safe) any
// older pending row an earlier arm left behind. Earlier arms assert their
// rows before later arms seed, so consuming their leftovers cannot move an
// unasserted row.
func claimProofItem(t *testing.T, ctx context.Context, queue reducerqueue.ReducerQueue, id string) reducercontract.Intent {
	t.Helper()
	for {
		intent, claimed, err := queue.Claim(ctx)
		if err != nil {
			t.Fatalf("Claim() error = %v", err)
		}
		if !claimed {
			t.Fatalf("Claim() claimed = false, want %s", id)
		}
		if intent.IntentID == id {
			return intent
		}
		if err := queue.Fail(ctx, intent, flaggedFailClassError{class: "retry_exhausted"}); err != nil {
			t.Fatalf("consume stray %s: %v", intent.IntentID, err)
		}
	}
}

// flaggedFailProofQueue builds a reducer queue on the proof database with
// metered instruments and a captured logger, claiming only domain.
func flaggedFailProofQueue(
	db *sql.DB,
	domain reducercontract.Domain,
	inst *telemetry.Instruments,
	logs *bytes.Buffer,
) reducerqueue.ReducerQueue {
	queue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, "flagged-fail-proof", time.Minute)
	queue.RetryDelay = time.Second
	queue.MaxAttempts = 3
	queue.ClaimDomains = []reducercontract.Domain{domain}
	queue.Instruments = inst
	queue.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	return queue
}

// flaggedFailClassError is a terminal (non-retryable) cause that
// self-classifies with class, so Fail takes the dead-letter path and stores
// exactly class.
type flaggedFailClassError struct{ class string }

func (e flaggedFailClassError) Error() string        { return "flagged fail proof: " + e.class }
func (e flaggedFailClassError) FailureClass() string { return e.class }

// flaggedFailRetryError is a retryable cause that self-classifies with
// class, so Fail takes the retry path and stores exactly class.
type flaggedFailRetryError struct{ class string }

func (e flaggedFailRetryError) Error() string        { return "flagged fail proof retry: " + e.class }
func (e flaggedFailRetryError) Retryable() bool      { return true }
func (e flaggedFailRetryError) FailureClass() string { return e.class }

// flagProofItem flags one claimed item for replay and merges stamp into its
// payload, the way the supply-chain holder fan-out flags an in-flight row.
func flagProofItem(t *testing.T, ctx context.Context, db *sql.DB, id, stamp string) {
	t.Helper()
	var stampArg any
	if stamp != "" {
		stampArg = stamp
	} else {
		stampArg = nil
	}
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET cross_scope_replay_required = TRUE,
    payload = CASE WHEN $2::jsonb IS NULL THEN payload
        ELSE payload || jsonb_build_object('fanout_origin', $2::jsonb) END,
    updated_at = now()
WHERE work_item_id = $1`, id, stampArg); err != nil {
		t.Fatalf("flag item %s: %v", id, err)
	}
}

// flaggedFailRow is the post-update truth of one proof work item.
type flaggedFailRow struct {
	status, reason, failureClass, v2, v3 string
	attempts, baseline                   int
	flag                                 bool
	leaseOwner                           sql.NullString
	claimUntil, visibleAt, nextAttempt   sql.NullTime
	reopenedAt, updatedAt                sql.NullTime
	payload                              []byte
	hasStamp                             bool
	owed                                 bool
	remaining                            sql.NullString
}

// readFlaggedFailRow reads one proof work item's full post-update truth.
func readFlaggedFailRow(t *testing.T, ctx context.Context, db *sql.DB, id string) flaggedFailRow {
	t.Helper()
	var (
		row           flaggedFailRow
		reason, class sql.NullString
		payload       []byte
		owed          sql.NullBool
	)
	if err := db.QueryRowContext(ctx, `
SELECT status, attempt_count, replay_attempt_baseline, cross_scope_replay_required,
       last_requeue_reason, failure_class,
       container_image_identity_v2_authorized_status, container_image_identity_v3_authorized_status,
       lease_owner, claim_until, visible_at, next_attempt_at, reopened_at, updated_at,
       payload, payload ? 'fanout_origin',
       (payload->>'fanout_owed')::boolean, payload->'fanout_remaining'
FROM fact_work_items WHERE work_item_id = $1`, id).Scan(
		&row.status, &row.attempts, &row.baseline, &row.flag,
		&reason, &class, &row.v2, &row.v3,
		&row.leaseOwner, &row.claimUntil, &row.visibleAt, &row.nextAttempt, &row.reopenedAt, &row.updatedAt,
		&payload, &row.hasStamp, &owed, &row.remaining); err != nil {
		t.Fatalf("read item %s: %v", id, err)
	}
	row.reason, row.failureClass = reason.String, class.String
	row.payload = payload
	// A missing fanout_owed key scans NULL, which reads as not owed.
	row.owed = owed.Valid && owed.Bool
	return row
}

// holdFlaggedFailRow locks one work item row in an open transaction, so the
// racers queue behind one lock; release commits it.
func holdFlaggedFailRow(t *testing.T, ctx context.Context, db *sql.DB, id string) (release func()) {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM fact_work_items WHERE work_item_id = $1 FOR UPDATE`, id); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	return func() {
		if err := tx.Commit(); err != nil {
			t.Errorf("release row lock: %v", err)
		}
	}
}

// awaitFlaggedFailLockWaiters waits until want backends of this database are
// blocked on a lock, so the release starts every racer from the same point.
func awaitFlaggedFailLockWaiters(t *testing.T, ctx context.Context, db *sql.DB, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database() AND wait_event_type = 'Lock' AND pid <> pg_backend_pid()`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Logf("only %d of %d racers blocked on the row lock after 10s; checking the outcome anyway", waiting, want)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// openFlaggedFailClaimerDB opens an independent single-connection handle on
// the proof database, so concurrent racers truly interleave at Postgres
// instead of serializing on one pooled connection.
func openFlaggedFailClaimerDB(t *testing.T, ctx context.Context, db *sql.DB) *sql.DB {
	t.Helper()
	var name string
	if err := db.QueryRowContext(ctx, `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatalf("read proof database name: %v", err)
	}
	dsn, _ := flaggedFailProofDSN(t)
	target, err := postgresproof.WithDatabase(dsn, name)
	if err != nil {
		t.Fatalf("retarget proof DSN: %v", err)
	}
	// The disposable helper connects through the admin DSN's driver; reuse
	// it so the handle matches the proof database's connection shape.
	claimer, err := sql.Open("pgx", target)
	if err != nil {
		t.Fatalf("open claimer handle: %v", err)
	}
	claimer.SetMaxOpenConns(1)
	claimer.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = claimer.Close() })
	return claimer
}
