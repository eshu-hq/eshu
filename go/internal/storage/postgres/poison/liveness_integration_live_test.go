// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package poison_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #8302 disposable PostgreSQL 18 proof that CountDeadLetters detects exactly the dead_letter-with-no-newer-generation scopes the generation-liveness gauge misses, that the bounded arm increments poison_recovery_attempts to its ceiling then leaves the row for an operator, and that the gauge EXPLAIN uses fact_work_items_dead_letter_poison_idx; bootstrap-derived isolated schemas; enrolled in the live-postgres-readiness runner; local run passed in 3.2s of test time on postgres:18.6 on 2026-10-19; wall time is logged, not gated
//eshu:readiness:env ESHU_POISON_LIVENESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"

	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/poison"
)

// TestPoisonLivenessIntegration exercises CountDeadLetters and
// RecoverDeadLetters against a real Postgres instance. Set
// ESHU_POISON_LIVENESS_PROOF_DSN to a Postgres DSN to run the suite; it is
// skipped otherwise. The live-postgres-readiness runner always sets the DSN,
// so a skip there fails the run instead of passing silently.
//
// Scenario 1 (Detection) proves the gap this ticket closes: three poison
// scopes (dead_letter with no newer generation) are NOT detected by the
// existing generation-liveness gauge (CountActiveGenerationsByAge only counts
// ACTIVE generations; a poison scope's newest generation is 'failed', not
// 'active', so it never appears in fresh/aging/stuck at all) — this is the RED
// proof. The new CountDeadLetters GREEN-detects exactly the 3 poison
// scopes, while excluding:
//   - a healed decoy: dead_letter with a newer ACTIVE generation for the same
//     scope (the scope already recovered on its own).
//   - a terminal burst-drain: a scope whose dead_letter work succeeded on a
//     later attempt for the SAME generation is not modeled here (dead_letter is
//     a per-row terminal state; a distinct decoy scope with a newer generation
//     already covers the "moved on" case a burst-drain would also produce).
func TestPoisonLivenessIntegration(t *testing.T) {
	dsn := os.Getenv("ESHU_POISON_LIVENESS_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POISON_LIVENESS_PROOF_DSN to run the poison liveness integration proof")
	}

	now := time.Now().UTC()

	t.Run("DetectionGapAndGauge", func(t *testing.T) {
		db := openPoisonLivenessProofDB(t, dsn)
		provisionPoisonLivenessSchema(t, db, poisonLivenessDetectionSeedSQL)
		ctx := context.Background()

		// RED proof: the existing generation-liveness gauge does not count any
		// of the 3 poison scopes because they have no ACTIVE generation at all
		// (their newest generation status is 'failed', not 'active').
		//
		// The proof schema is the production bootstrap, which seeds two
		// perpetually-active background generations outside the fixture:
		// the eshu:global genesis singleton (migration 115) and the
		// synthetic:advisory-groups genesis (migration 295), both with
		// activated_at NULL, hence the fresh bucket. The expected buckets
		// are therefore the fixture's one healed active generation (aging:
		// activated an hour ago) plus those singletons (fresh), and zero
		// stuck. Any poison scope surfacing in the gauge would push one of
		// these buckets above its expected value, so the exact-bucket
		// assertion pins their absence.
		livenessStore := liveness.NewGenerationLivenessStore(postgres.SQLDB{DB: db})
		activeCounts, err := livenessStore.CountActiveGenerationsByAge(ctx, liveness.GenerationLivenessPolicy{
			ActivationDeadline: 30 * time.Minute,
		}, now)
		if err != nil {
			t.Fatalf("CountActiveGenerationsByAge() error = %v", err)
		}
		for bucket, want := range map[string]int64{"fresh": 2, "aging": 1, "stuck": 0, "draining": 0} {
			if got := activeCounts[bucket]; got != want {
				t.Fatalf(
					"existing gauge bucket %q = %d, want %d (fresh: the 115 global-genesis and 295 advisory-groups singletons; aging: "+
						"scope-healed-decoy's newer active generation; the 3 poison scopes and the superseded-decoy "+
						"generation must NOT surface in any bucket)",
					bucket, got, want,
				)
			}
		}

		// GREEN proof: the new poison gauge counts exactly the 3 poison scopes
		// and their 3 poison items (one dead_letter row per scope here), and
		// excludes the healed decoy.
		poisonStore := poison.NewStore(postgres.SQLDB{DB: db})
		counts, err := poisonStore.CountDeadLetters(ctx, now)
		if err != nil {
			t.Fatalf("CountDeadLetters() error = %v", err)
		}
		if got, want := counts.PoisonScopes, int64(3); got != want {
			t.Fatalf("PoisonScopes = %d, want %d", got, want)
		}
		if got, want := counts.PoisonItems, int64(3); got != want {
			t.Fatalf("PoisonItems = %d, want %d", got, want)
		}
		// scope-poison-oldest was dead-lettered 3 hours ago; that must be the
		// oldest age reported (within a generous tolerance for test wall time).
		if counts.OldestPoisonAgeSeconds < 3*time.Hour.Seconds()-60 {
			t.Fatalf("OldestPoisonAgeSeconds = %v, want >= ~3h", counts.OldestPoisonAgeSeconds)
		}
	})

	t.Run("BoundedArmIncrementsThenZero", func(t *testing.T) {
		db := openPoisonLivenessProofDB(t, dsn)
		provisionPoisonLivenessSchema(t, db, poisonLivenessBoundedArmSeedSQL)
		store := poison.NewStore(postgres.SQLDB{DB: db})
		ctx := context.Background()

		policy := poison.Policy{MaxRecoverAttempts: 2, BatchLimit: 100}

		// Sweep 1: poison_recovery_attempts 0 -> 1, row re-enqueued to pending.
		result1, err := store.RecoverDeadLetters(ctx, policy, now)
		if err != nil {
			t.Fatalf("sweep 1 RecoverDeadLetters() error = %v", err)
		}
		if got, want := result1.Recovered, 1; got != want {
			t.Fatalf("sweep 1 Recovered = %d, want %d", got, want)
		}
		var status string
		var attempts int
		if err := db.QueryRowContext(ctx, `
			SELECT status, (payload ->> 'poison_recovery_attempts')::int
			FROM fact_work_items WHERE work_item_id = 'wi-poison-bounded'
		`).Scan(&status, &attempts); err != nil {
			t.Fatalf("query after sweep 1: %v", err)
		}
		if status != "pending" {
			t.Fatalf("status after sweep 1 = %q, want pending", status)
		}
		if attempts != 1 {
			t.Fatalf("poison_recovery_attempts after sweep 1 = %d, want 1", attempts)
		}

		// Simulate the item dead-lettering again (as if the re-driven attempt
		// failed once more), so sweep 2 can select it a second time.
		if _, err := db.ExecContext(ctx, `
			UPDATE fact_work_items SET status = 'dead_letter' WHERE work_item_id = 'wi-poison-bounded'
		`); err != nil {
			t.Fatalf("simulate re-dead-letter: %v", err)
		}

		// Sweep 2: poison_recovery_attempts 1 -> 2 (equals ceiling), row
		// re-enqueued once more (still under the < $2 gate at read time).
		result2, err := store.RecoverDeadLetters(ctx, policy, now)
		if err != nil {
			t.Fatalf("sweep 2 RecoverDeadLetters() error = %v", err)
		}
		if got, want := result2.Recovered, 1; got != want {
			t.Fatalf("sweep 2 Recovered = %d, want %d", got, want)
		}
		if err := db.QueryRowContext(ctx, `
			SELECT status, (payload ->> 'poison_recovery_attempts')::int
			FROM fact_work_items WHERE work_item_id = 'wi-poison-bounded'
		`).Scan(&status, &attempts); err != nil {
			t.Fatalf("query after sweep 2: %v", err)
		}
		if attempts != 2 {
			t.Fatalf("poison_recovery_attempts after sweep 2 = %d, want 2", attempts)
		}

		// Simulate a third dead-letter. Sweep 3 must be a no-op: the budget
		// ceiling (2) is reached, so the candidate CTE's < $2 gate excludes it.
		if _, err := db.ExecContext(ctx, `
			UPDATE fact_work_items SET status = 'dead_letter' WHERE work_item_id = 'wi-poison-bounded'
		`); err != nil {
			t.Fatalf("simulate second re-dead-letter: %v", err)
		}
		result3, err := store.RecoverDeadLetters(ctx, policy, now)
		if err != nil {
			t.Fatalf("sweep 3 RecoverDeadLetters() error = %v", err)
		}
		if got, want := result3.Recovered, 0; got != want {
			t.Fatalf("sweep 3 (at ceiling) Recovered = %d, want %d (UPDATE 0 at budget ceiling)", got, want)
		}
		if err := db.QueryRowContext(ctx, `
			SELECT status, (payload ->> 'poison_recovery_attempts')::int
			FROM fact_work_items WHERE work_item_id = 'wi-poison-bounded'
		`).Scan(&status, &attempts); err != nil {
			t.Fatalf("query after sweep 3: %v", err)
		}
		if status != "dead_letter" {
			t.Fatalf("status after sweep 3 = %q, want dead_letter (left for operator)", status)
		}
		if attempts != 2 {
			t.Fatalf("poison_recovery_attempts after sweep 3 = %d, want 2 (unchanged, LEAST cap)", attempts)
		}
	})

	// GaugeUsesPartialIndex asserts the bounded query's EXPLAIN (ANALYZE,
	// BUFFERS) plan uses fact_work_items_dead_letter_poison_idx on a table where
	// dead_letter rows are a small minority of fact_work_items (mirroring
	// production). With only 4 dead_letter rows and zero non-dead_letter rows,
	// every index covers the same 4 rows so a generation-ordered Merge Join can
	// outscore the partial index once failure_class adds a heap Filter; seeding
	// non-dead_letter rows makes the partial index's selectivity realistic.
	t.Run("GaugeUsesPartialIndex", func(t *testing.T) {
		db := openPoisonLivenessProofDB(t, dsn)
		provisionPoisonLivenessSchema(t, db, poisonLivenessDetectionSeedSQL+poisonLivenessExplainBackgroundSQL)
		ctx := context.Background()

		if _, err := db.ExecContext(ctx, "ANALYZE fact_work_items"); err != nil {
			t.Fatalf("ANALYZE fact_work_items: %v", err)
		}
		if _, err := db.ExecContext(ctx, "ANALYZE scope_generations"); err != nil {
			t.Fatalf("ANALYZE scope_generations: %v", err)
		}
		if _, err := db.ExecContext(ctx, "SET enable_seqscan = off"); err != nil {
			t.Fatalf("SET enable_seqscan = off: %v", err)
		}
		defer func() { _, _ = db.ExecContext(ctx, "SET enable_seqscan = on") }()

		assertExplainUsesPartialIndex(t, ctx, db, "CountDeadLettersQuery", poison.CountDeadLettersQuery, now)
	})

	t.Run("RecoverUsesPartialIndex", func(t *testing.T) {
		db := openPoisonLivenessProofDB(t, dsn)
		provisionPoisonLivenessSchema(t, db, poisonLivenessDetectionSeedSQL+poisonLivenessExplainBackgroundSQL)
		ctx := context.Background()

		if _, err := db.ExecContext(ctx, "ANALYZE fact_work_items"); err != nil {
			t.Fatalf("ANALYZE fact_work_items: %v", err)
		}
		if _, err := db.ExecContext(ctx, "ANALYZE scope_generations"); err != nil {
			t.Fatalf("ANALYZE scope_generations: %v", err)
		}
		if _, err := db.ExecContext(ctx, "SET enable_seqscan = off"); err != nil {
			t.Fatalf("SET enable_seqscan = off: %v", err)
		}
		defer func() { _, _ = db.ExecContext(ctx, "SET enable_seqscan = on") }()

		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin tx for EXPLAIN ANALYZE: %v", err)
		}
		defer func() { _ = tx.Rollback() }()

		assertExplainUsesPartialIndex(t, ctx, tx, "RecoverDeadLettersQuery", poison.RecoverDeadLettersQuery,
			now, 1, 100, poison.ExcludedRecoveryFailureClasses())
	})

	t.Run("FailureClassFence", func(t *testing.T) {
		unsafeClasses := recovery.UnsafeReplayFailureClasses()
		if len(unsafeClasses) == 0 {
			t.Fatal("recovery.UnsafeReplayFailureClasses() is empty")
		}
		seedSQL, _ := failureClassFenceSeedSQL(unsafeClasses)
		db := openPoisonLivenessProofDB(t, dsn)
		provisionPoisonLivenessSchema(t, db, seedSQL)
		ctx := context.Background()
		store := poison.NewStore(postgres.SQLDB{DB: db})

		// Before sweep: CountDeadLetters excludes operator_skipped (including
		// its 5h age) while keeping every unsafe-replay class and all 3 safe
		// rows visible on the gauge.
		wantBefore := int64(len(unsafeClasses) + 3)
		before, err := store.CountDeadLetters(ctx, now)
		if err != nil {
			t.Fatalf("CountDeadLetters(before) error = %v", err)
		}
		if before.PoisonScopes != wantBefore || before.PoisonItems != wantBefore {
			t.Fatalf("before sweep counts = (%d scopes, %d items), want (%d, %d) (operator_skipped excluded, unsafe+safe counted)",
				before.PoisonScopes, before.PoisonItems, wantBefore, wantBefore)
		}
		if before.OldestPoisonAgeSeconds < 2*time.Hour.Seconds()-60 || before.OldestPoisonAgeSeconds >= 3*time.Hour.Seconds() {
			t.Fatalf("before sweep OldestPoisonAgeSeconds = %v, want ~2h (5h operator_skipped row must not dominate age)", before.OldestPoisonAgeSeconds)
		}

		// Sweep: recovers only the 3 safe rows (retry_exhausted, NULL, empty).
		res, err := store.RecoverDeadLetters(ctx, poison.Policy{MaxRecoverAttempts: 1, BatchLimit: 100}, now)
		if err != nil {
			t.Fatalf("RecoverDeadLetters() error = %v", err)
		}
		if res.Recovered != 3 || res.ReducerRecovered != 1 {
			t.Fatalf("RecoverDeadLetters() = %+v, want Recovered=3 ReducerRecovered=1", res)
		}

		// Verify operator_skipped and every unsafe class stayed dead_letter.
		checkStayedDead := func(id, wantClass string) {
			t.Helper()
			var status string
			var failureClass sql.NullString
			var recoveries int
			if err := db.QueryRowContext(ctx, `
				SELECT status, failure_class, COALESCE((payload ->> 'poison_recovery_attempts')::int, 0)
				FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&status, &failureClass, &recoveries); err != nil {
				t.Fatalf("query %s: %v", id, err)
			}
			if status != "dead_letter" || failureClass.String != wantClass || recoveries != 0 {
				t.Fatalf("%s = (status=%q, failure_class=%q, recoveries=%d), want (dead_letter, %q, 0)",
					id, status, failureClass.String, recoveries, wantClass)
			}
		}
		checkStayedDead("wi-fence-operator-skipped", "operator_skipped")
		for i, class := range unsafeClasses {
			checkStayedDead(fmt.Sprintf("wi-fence-unsafe-%02d", i), class)
		}

		// Verify safe rows recovered cleanly with replay allowance intact.
		type wantRecovered struct {
			id       string
			attempts int
			baseline int
		}
		for _, tc := range []wantRecovered{
			{id: "wi-fence-safe-projector", attempts: 3, baseline: 3},
			{id: "wi-fence-safe-null", attempts: 2, baseline: 2},
			{id: "wi-fence-safe-empty", attempts: 1, baseline: 1},
		} {
			var status string
			var failureClass sql.NullString
			var attempts, waits, baseline, recoveries int
			if err := db.QueryRowContext(ctx, `
				SELECT status, failure_class, attempt_count, admission_wait_attempts,
				       replay_attempt_baseline, COALESCE((payload ->> 'poison_recovery_attempts')::int, 0)
				FROM fact_work_items WHERE work_item_id = $1`, tc.id).Scan(
				&status, &failureClass, &attempts, &waits, &baseline, &recoveries); err != nil {
				t.Fatalf("query %s: %v", tc.id, err)
			}
			if status != "pending" || failureClass.Valid || attempts != tc.attempts || waits != 0 || baseline != tc.baseline || recoveries != 1 {
				t.Fatalf("%s = (status=%q, class=%v, attempts=%d, waits=%d, baseline=%d, recoveries=%d), want (pending, NULL, %d, 0, %d, 1)",
					tc.id, status, failureClass, attempts, waits, baseline, recoveries, tc.attempts, tc.baseline)
			}
		}

		// After sweep: unsafe classes remain visible on CountDeadLetters;
		// operator_skipped stays excluded from both count and oldest age.
		wantAfter := int64(len(unsafeClasses))
		after, err := store.CountDeadLetters(ctx, now)
		if err != nil {
			t.Fatalf("CountDeadLetters(after) error = %v", err)
		}
		if after.PoisonScopes != wantAfter || after.PoisonItems != wantAfter {
			t.Fatalf("after sweep counts = (%d scopes, %d items), want (%d, %d)",
				after.PoisonScopes, after.PoisonItems, wantAfter, wantAfter)
		}
		if after.OldestPoisonAgeSeconds < 2*time.Hour.Seconds()-60 || after.OldestPoisonAgeSeconds >= 3*time.Hour.Seconds() {
			t.Fatalf("after sweep OldestPoisonAgeSeconds = %v, want ~2h", after.OldestPoisonAgeSeconds)
		}
	})
}

// poisonLivenessDetectionSeedSQL seeds 3 poison scopes (dead_letter, no newer
// generation), 1 healed decoy (dead_letter with a newer ACTIVE generation for
// the same scope), matching the RED/GREEN detection proof.
const poisonLivenessDetectionSeedSQL = `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES
    ('scope-poison-1', 'repo', 'git', 'k1', 'git', 'p1', now(), now(), 'active', NULL),
    ('scope-poison-2', 'repo', 'git', 'k2', 'git', 'p2', now(), now(), 'active', NULL),
    ('scope-poison-oldest', 'repo', 'git', 'k3', 'git', 'p3', now(), now(), 'active', NULL),
    ('scope-healed-decoy', 'repo', 'git', 'k4', 'git', 'p4', now(), now(), 'active', 'gen-healed-new');

INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
) VALUES
    ('gen-poison-1', 'scope-poison-1', 'push', now() - interval '1 hour', now() - interval '1 hour', 'failed', NULL),
    ('gen-poison-2', 'scope-poison-2', 'push', now() - interval '2 hours', now() - interval '2 hours', 'failed', NULL),
    ('gen-poison-oldest', 'scope-poison-oldest', 'push', now() - interval '3 hours', now() - interval '3 hours', 'failed', NULL),
    ('gen-healed-old', 'scope-healed-decoy', 'push', now() - interval '4 hours', now() - interval '4 hours', 'failed', NULL),
    ('gen-healed-new', 'scope-healed-decoy', 'push', now() - interval '1 hour', now() - interval '1 hour', 'active', now() - interval '1 hour');

INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    payload, created_at, updated_at
) VALUES
    ('wi-poison-1', 'scope-poison-1', 'gen-poison-1', 'reducer', 'code_call', 'dead_letter',
     '{}'::jsonb, now() - interval '1 hour', now() - interval '1 hour'),
    ('wi-poison-2', 'scope-poison-2', 'gen-poison-2', 'reducer', 'code_call', 'dead_letter',
     '{}'::jsonb, now() - interval '2 hours', now() - interval '2 hours'),
    ('wi-poison-oldest', 'scope-poison-oldest', 'gen-poison-oldest', 'reducer', 'code_call', 'dead_letter',
     '{}'::jsonb, now() - interval '3 hours', now() - interval '3 hours'),
    -- Healed decoy: dead_letter on the OLD generation, but scope-healed-decoy
    -- now has a newer ACTIVE generation (gen-healed-new) — must be excluded.
    ('wi-healed-decoy', 'scope-healed-decoy', 'gen-healed-old', 'reducer', 'code_call', 'dead_letter',
     '{}'::jsonb, now() - interval '4 hours', now() - interval '4 hours');
`

// poisonLivenessBoundedArmSeedSQL seeds one isolated poison scope for the
// bounded-arm attempt-budget proof.
const poisonLivenessBoundedArmSeedSQL = `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES
    ('scope-poison-bounded', 'repo', 'git', 'kb', 'git', 'pb', now(), now(), 'active', NULL);

INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
) VALUES
    ('gen-poison-bounded', 'scope-poison-bounded', 'push', now() - interval '1 hour', now() - interval '1 hour', 'failed', NULL);

INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    payload, created_at, updated_at
) VALUES
    ('wi-poison-bounded', 'scope-poison-bounded', 'gen-poison-bounded', 'reducer', 'code_call', 'dead_letter',
     '{}'::jsonb, now() - interval '1 hour', now() - interval '1 hour');
`
