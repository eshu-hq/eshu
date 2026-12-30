// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7209 zombie-heal proof (refused Ack/Heartbeat re-opens the active row, sequential + 4-way concurrent convergence, four skip gates, closed outcome labels), untagged and gated by the ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN (+ DISPOSABLE) env Skip; Postgres only; about 0.5s locally; enrolled in the #7529 live-postgres-readiness runner
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_PROJECTOR_SUPERSESSION_PROOF_DISPOSABLE ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// zombieHealOutcome... pins the closed outcome label set of the heal
// counter. These literals are the wire contract: the implementation must
// emit exactly these values.
const (
	wantZombieHealHealed   = "healed"
	wantZombieHealInFlight = "skipped_in_flight"
	wantZombieHealOpen     = "skipped_already_open"
	wantZombieHealNoMarker = "skipped_no_write_marker"
	wantZombieHealNoActive = "skipped_no_active_generation"
)

// zombieHealProofDB returns a fresh proof schema with scope-zh published at
// gen-new: gen-new is active with a succeeded canonical projector row (the
// normal activation lifecycle state). seedSQL adds the zombie generation and
// its running projector row. The work structs these tests build deliberately
// carry no Generation.Status: the #7209 heal gate reads the durable write
// marker, never the client-supplied claim snapshot.
func zombieHealProofDB(t *testing.T, seedSQL string) *sql.DB {
	t.Helper()
	dsn := os.Getenv("ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN")
	if dsn == "" || os.Getenv("ESHU_PROJECTOR_SUPERSESSION_PROOF_DISPOSABLE") != "1" {
		t.Skip("set ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN to a disposable Postgres database and ESHU_PROJECTOR_SUPERSESSION_PROOF_DISPOSABLE=1")
	}
	database := openLivenessProofDB(t, dsn)
	provisionLivenessSchema(t, database, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES ('scope-zh', 'repository', 'github', 'proof/zh', 'git',
          'proof/zh', now(), now(), 'active', 'gen-new');
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at,
    status, activated_at
) VALUES ('gen-new', 'scope-zh', 'push', now(), now(), 'active', now());
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload,
    created_at, updated_at
) VALUES ('projector_scope-zh_gen-new', 'scope-zh', 'gen-new', 'projector',
          'source_local', 'succeeded', 1, NULL, NULL, NULL,
          '{}'::jsonb, now(), now());
`+seedSQL)
	return database
}

// zombieHealRowState is the active generation's canonical projector row after
// a refused zombie attempt: its status, lease, attempt, heal count, and how
// many canonical rows exist (a duplicate reopen would show here).
type zombieHealRowState struct {
	status        string
	leaseOwner    sql.NullString
	attemptCount  int
	healCount     sql.NullString
	canonicalRows int
	zombieStatus  string
	zombieClass   string
}

func readZombieHealRowState(t *testing.T, database *sql.DB, zombieWorkID string) zombieHealRowState {
	t.Helper()
	var state zombieHealRowState
	var failureClass sql.NullString
	if err := database.QueryRowContext(context.Background(), `
SELECT work.status, work.lease_owner, work.attempt_count,
       work.payload ->> 'zombie_heal_count',
       (SELECT COUNT(*) FROM fact_work_items
        WHERE work_item_id = 'projector_scope-zh_gen-new'),
       zombie.status, zombie.failure_class
FROM fact_work_items AS work
JOIN fact_work_items AS zombie ON zombie.work_item_id = $1
WHERE work.work_item_id = 'projector_scope-zh_gen-new'`, zombieWorkID).Scan(
		&state.status, &state.leaseOwner, &state.attemptCount,
		&state.healCount, &state.canonicalRows,
		&state.zombieStatus, &failureClass,
	); err != nil {
		t.Fatalf("read zombie-heal state: %v", err)
	}
	state.zombieClass = failureClass.String
	return state
}

// zombieHealWork is the claim on generationID's canonical projector row.
func zombieHealWork(generationID string, attempt int) projector.ScopeGenerationWork {
	return projector.ScopeGenerationWork{
		Scope:        scope.IngestionScope{ScopeID: "scope-zh"},
		Generation:   scope.ScopeGeneration{GenerationID: generationID},
		WorkItemID:   "projector_scope-zh_" + generationID,
		AttemptCount: attempt,
	}
}

// zombieOldSeed seeds gen-old as a superseded generation the zombie wrote:
// the write marker is set, so the zombie may have retracted gen-new's nodes
// after gen-new published. marked=false leaves the marker NULL for the
// provable-non-writer control.
func zombieOldSeed(marked bool) string {
	marker := "NULL"
	if marked {
		marker = "now() - interval '30 minutes'"
	}
	return `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at,
    status, activated_at, superseded_at, projection_write_started_at
) VALUES ('gen-old', 'scope-zh', 'push', now() - interval '2 hours',
          now() - interval '2 hours', 'superseded',
          now() - interval '2 hours', now() - interval '1 hour', ` + marker + `);
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload,
    created_at, updated_at
) VALUES ('projector_scope-zh_gen-old', 'scope-zh', 'gen-old', 'projector',
          'source_local', 'running', 1, 'zombie-worker',
          now() - interval '1 minute', now(), '{}'::jsonb, now(), now());
`
}

// TestProjectorRefusalHealsMarkedSupersededGeneration is the #7209
// regression. A zombie whose marked generation a newer Ack retired must stop
// at its next Heartbeat or Ack with ErrWorkSuperseded, and the refusal must
// re-open the scope's current active generation projector row (pending, one
// canonical row, heal counted) so the successor re-projects over any retract
// damage the zombie did after the successor published.
func TestProjectorRefusalHealsMarkedSupersededGeneration(t *testing.T) {
	for _, tc := range []struct {
		name   string
		refuse func(ProjectorQueue, projector.ScopeGenerationWork) error
		class  string
	}{
		{"ack", func(q ProjectorQueue, w projector.ScopeGenerationWork) error {
			return q.Ack(context.Background(), w, runtime.Result{})
		}, ProjectorAckGenerationSupersededClass},
		{"heartbeat", func(q ProjectorQueue, w projector.ScopeGenerationWork) error {
			return q.Heartbeat(context.Background(), w)
		}, ProjectorHeartbeatGenerationSupersededClass},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := zombieHealProofDB(t, zombieOldSeed(true))
			queue := NewProjectorQueue(pgshared.SQLDB{DB: database}, "zombie-worker", time.Minute)
			instruments, reader := newEnqueueInstruments(t)
			queue.Instruments = instruments

			work := zombieHealWork("gen-old", 1)
			if err := tc.refuse(queue, work); !errors.Is(err, failure.ErrWorkSuperseded) {
				t.Fatalf("%s of marked superseded-generation work = %v, want ErrWorkSuperseded", tc.name, err)
			}
			state := readZombieHealRowState(t, database, "projector_scope-zh_gen-old")
			if state.zombieStatus != "superseded" || state.zombieClass != tc.class {
				t.Fatalf("zombie row = %s/%s, want superseded/%s", state.zombieStatus, state.zombieClass, tc.class)
			}
			if state.status != "pending" || state.leaseOwner.Valid || state.canonicalRows != 1 {
				t.Fatalf("active row = %+v, want one pending canonical row with no lease", state)
			}
			if !state.healCount.Valid || state.healCount.String != "1" {
				t.Fatalf("zombie_heal_count = %+v, want 1", state.healCount)
			}
			assertZombieHealOutcome(t, reader, wantZombieHealHealed, 1)
		})
	}
}

// TestProjectorRepeatedRefusalsOpenOneActiveRow proves the heal is idempotent:
// two zombie attempts refused for the same marked generation re-open one
// active row, and the second refusal neither duplicates the row nor counts a
// second heal.
func TestProjectorRepeatedRefusalsOpenOneActiveRow(t *testing.T) {
	database := zombieHealProofDB(t, zombieOldSeed(true)+`
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload,
    created_at, updated_at
) VALUES ('refinalize_scope-zh_gen-old', 'scope-zh', 'gen-old', 'projector',
          'source_local', 'running', 2, 'zombie-worker-2',
          now() - interval '1 minute', now(), '{}'::jsonb, now(), now());
`)
	instruments, reader := newEnqueueInstruments(t)

	first := NewProjectorQueue(pgshared.SQLDB{DB: database}, "zombie-worker", time.Minute)
	first.Instruments = instruments
	if err := first.Heartbeat(context.Background(), zombieHealWork("gen-old", 1)); !errors.Is(err, failure.ErrWorkSuperseded) {
		t.Fatalf("first Heartbeat = %v, want ErrWorkSuperseded", err)
	}
	second := NewProjectorQueue(pgshared.SQLDB{DB: database}, "zombie-worker-2", time.Minute)
	second.Instruments = instruments
	secondWork := zombieHealWork("gen-old", 2)
	secondWork.WorkItemID = "refinalize_scope-zh_gen-old" // the row zombie-worker-2 holds
	if err := second.Heartbeat(context.Background(), secondWork); !errors.Is(err, failure.ErrWorkSuperseded) {
		t.Fatalf("second Heartbeat = %v, want ErrWorkSuperseded", err)
	}

	state := readZombieHealRowState(t, database, "projector_scope-zh_gen-old")
	if state.status != "pending" || state.canonicalRows != 1 {
		t.Fatalf("active row = %+v, want one pending canonical row", state)
	}
	if !state.healCount.Valid || state.healCount.String != "1" {
		t.Fatalf("zombie_heal_count = %+v, want 1", state.healCount)
	}
	assertZombieHealOutcome(t, reader, wantZombieHealHealed, 1)
	assertZombieHealOutcome(t, reader, wantZombieHealOpen, 1)
}

// TestProjectorConcurrentHealsOpenOneActiveRow proves the heal arbitration
// under true overlap: concurrent heal statements for one marked refusal
// converge on one open row with heal_count 1 — exactly one wins (healed)
// and the rest observe the open row (skipped_already_open) via the
// ON CONFLICT write-time guard. It calls the production heal helper
// directly because racing the full Heartbeat would contend on the
// supersede statement's SKIP LOCKED generation-row lock — an orthogonal,
// already-covered mechanism — instead of the heal upsert under test.
func TestProjectorConcurrentHealsOpenOneActiveRow(t *testing.T) {
	database := zombieHealProofDB(t, zombieOldSeed(true))
	var schema string
	if err := database.QueryRowContext(context.Background(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatalf("read proof schema: %v", err)
	}
	const healers = 4
	queues := make([]ProjectorQueue, 0, healers)
	for i := range healers {
		handle := database
		if i > 0 {
			extra := openLivenessProofDB(t, os.Getenv("ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN"))
			if _, err := extra.ExecContext(context.Background(), "SET search_path TO "+schema); err != nil {
				t.Fatalf("set proof search_path: %v", err)
			}
			handle = extra
		}
		queues = append(queues, NewProjectorQueue(pgshared.SQLDB{DB: handle}, "heal-racer", time.Minute))
	}

	start := make(chan struct{})
	results := make([]HealZombieActiveGenerationResult, healers)
	errs := make([]error, healers)
	var group sync.WaitGroup
	for i := range healers {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			results[i], errs[i] = queues[i].HealZombieActiveGeneration(context.Background(), "scope-zh", "gen-old", time.Now().UTC())
		}()
	}
	close(start)
	group.Wait()

	var healed, alreadyOpen int
	for i, result := range results {
		if errs[i] != nil {
			t.Fatalf("concurrent heal %d error = %v, want nil", i, errs[i])
		}
		switch result.Outcome {
		case ZombieHealOutcomeHealed:
			healed++
			if result.HealedGenerationID != "gen-new" {
				t.Fatalf("healed generation = %q, want gen-new", result.HealedGenerationID)
			}
		case zombieHealOutcomeSkippedAlreadyOpen:
			alreadyOpen++
		default:
			t.Fatalf("concurrent heal outcome = %q, want healed or skipped_already_open", result.Outcome)
		}
	}
	if healed != 1 || alreadyOpen != healers-1 {
		t.Fatalf("healed = %d, already_open = %d, want 1 and %d", healed, alreadyOpen, healers-1)
	}
	var status, healCount string
	var canonicalRows int
	if err := database.QueryRowContext(context.Background(), `
SELECT status, payload ->> 'zombie_heal_count',
       (SELECT COUNT(*) FROM fact_work_items
        WHERE work_item_id = 'projector_scope-zh_gen-new')
FROM fact_work_items WHERE work_item_id = 'projector_scope-zh_gen-new'`).Scan(&status, &healCount, &canonicalRows); err != nil {
		t.Fatalf("read healed row: %v", err)
	}
	if status != "pending" || healCount != "1" || canonicalRows != 1 {
		t.Fatalf("healed row = %s/%s/%d rows, want pending/1/1", status, healCount, canonicalRows)
	}
}

// TestProjectorRefusalSkipsHealWithoutWriteMarker pins the gate's negative
// half: a refused generation that never marked provably never wrote, so the
// refusal must leave the active generation's succeeded row alone.
func TestProjectorRefusalSkipsHealWithoutWriteMarker(t *testing.T) {
	database := zombieHealProofDB(t, zombieOldSeed(false))
	queue := NewProjectorQueue(pgshared.SQLDB{DB: database}, "zombie-worker", time.Minute)
	instruments, reader := newEnqueueInstruments(t)
	queue.Instruments = instruments

	if err := queue.Ack(context.Background(), zombieHealWork("gen-old", 1), runtime.Result{}); !errors.Is(err, failure.ErrWorkSuperseded) {
		t.Fatalf("Ack of unmarked superseded-generation work = %v, want ErrWorkSuperseded", err)
	}
	state := readZombieHealRowState(t, database, "projector_scope-zh_gen-old")
	if state.zombieStatus != "superseded" || state.zombieClass != ProjectorAckGenerationSupersededClass {
		t.Fatalf("zombie row = %s/%s, want superseded/%s", state.zombieStatus, state.zombieClass, ProjectorAckGenerationSupersededClass)
	}
	if state.status != "succeeded" || state.canonicalRows != 1 {
		t.Fatalf("active row = %+v, want the one succeeded row untouched", state)
	}
	if state.healCount.Valid {
		t.Fatalf("zombie_heal_count = %+v, want NULL", state.healCount)
	}
	assertZombieHealOutcome(t, reader, wantZombieHealNoMarker, 1)
}

// TestProjectorSupersededByNewerSkipsHeal pins the Heartbeat sub-case (ii)
// exclusion: work a newer pending generation replaces never started writing
// (the trigger requires a NULL marker), so stopping it must not heal.
func TestProjectorSupersededByNewerSkipsHeal(t *testing.T) {
	database := zombieHealProofDB(t, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status
) VALUES ('gen-old', 'scope-zh', 'push', now() - interval '2 hours',
          now() - interval '2 hours', 'pending'),
         ('gen-newer', 'scope-zh', 'push', now() - interval '1 hour',
          now() - interval '1 hour', 'pending');
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload,
    created_at, updated_at
) VALUES ('projector_scope-zh_gen-old', 'scope-zh', 'gen-old', 'projector',
          'source_local', 'running', 1, 'zombie-worker',
          now() + interval '1 minute', now(), '{}'::jsonb, now(), now());
`)
	queue := NewProjectorQueue(pgshared.SQLDB{DB: database}, "zombie-worker", time.Minute)
	instruments, reader := newEnqueueInstruments(t)
	queue.Instruments = instruments

	err := queue.Heartbeat(context.Background(), zombieHealWork("gen-old", 1))
	if !errors.Is(err, failure.ErrWorkSuperseded) {
		t.Fatalf("Heartbeat of replaced work = %v, want ErrWorkSuperseded", err)
	}
	if fc := supersededFailureClass(err); fc != "projector_superseded_by_newer_generation" {
		t.Fatalf("refusal class = %q, want projector_superseded_by_newer_generation", fc)
	}
	state := readZombieHealRowState(t, database, "projector_scope-zh_gen-old")
	if state.status != "succeeded" || state.canonicalRows != 1 {
		t.Fatalf("active row = %+v, want the one succeeded row untouched", state)
	}
	assertZombieHealTotal(t, reader, 0)
}

// TestProjectorRefusalSkipsHealWithoutActiveGeneration pins the no-target
// half: a marked refusal with no other active generation (a NULL scope
// pointer after the successor failed) must leave every row alone.
func TestProjectorRefusalSkipsHealWithoutActiveGeneration(t *testing.T) {
	database := zombieHealProofDB(t, zombieOldSeed(true))
	if _, err := database.ExecContext(context.Background(), `
UPDATE ingestion_scopes SET active_generation_id = NULL WHERE scope_id = 'scope-zh';
UPDATE scope_generations SET status = 'failed', activated_at = NULL WHERE generation_id = 'gen-new';
UPDATE fact_work_items SET status = 'dead_letter' WHERE work_item_id = 'projector_scope-zh_gen-new'`); err != nil {
		t.Fatalf("stage failed successor: %v", err)
	}
	queue := NewProjectorQueue(pgshared.SQLDB{DB: database}, "zombie-worker", time.Minute)
	instruments, reader := newEnqueueInstruments(t)
	queue.Instruments = instruments

	if err := queue.Ack(context.Background(), zombieHealWork("gen-old", 1), runtime.Result{}); !errors.Is(err, failure.ErrWorkSuperseded) {
		t.Fatalf("Ack of marked superseded-generation work = %v, want ErrWorkSuperseded", err)
	}
	state := readZombieHealRowState(t, database, "projector_scope-zh_gen-old")
	if state.status != "dead_letter" || state.canonicalRows != 1 {
		t.Fatalf("active row = %+v, want the dead_letter row untouched", state)
	}
	if state.healCount.Valid {
		t.Fatalf("zombie_heal_count = %+v, want NULL", state.healCount)
	}
	assertZombieHealOutcome(t, reader, wantZombieHealNoActive, 1)
}

// TestProjectorRefusalSkipsHealWhenActiveRowInFlight pins the write-time
// guard: when the active generation already has live projector work, the heal
// must neither clobber that claim nor count a heal.
func TestProjectorRefusalSkipsHealWhenActiveRowInFlight(t *testing.T) {
	database := zombieHealProofDB(t, zombieOldSeed(true))
	if _, err := database.ExecContext(context.Background(), `
UPDATE fact_work_items
SET status = 'running', attempt_count = 3, lease_owner = 'live-worker',
    claim_until = now() + interval '1 minute', updated_at = now()
WHERE work_item_id = 'projector_scope-zh_gen-new'`); err != nil {
		t.Fatalf("stage live active row: %v", err)
	}
	queue := NewProjectorQueue(pgshared.SQLDB{DB: database}, "zombie-worker", time.Minute)
	instruments, reader := newEnqueueInstruments(t)
	queue.Instruments = instruments

	if err := queue.Ack(context.Background(), zombieHealWork("gen-old", 1), runtime.Result{}); !errors.Is(err, failure.ErrWorkSuperseded) {
		t.Fatalf("Ack of marked superseded-generation work = %v, want ErrWorkSuperseded", err)
	}
	state := readZombieHealRowState(t, database, "projector_scope-zh_gen-old")
	if state.status != "running" || !state.leaseOwner.Valid || state.leaseOwner.String != "live-worker" || state.attemptCount != 3 {
		t.Fatalf("active row = %+v, want the live running claim untouched", state)
	}
	if state.healCount.Valid {
		t.Fatalf("zombie_heal_count = %+v, want NULL", state.healCount)
	}
	assertZombieHealOutcome(t, reader, wantZombieHealInFlight, 1)
}

// zombieHealOutcomeCounts collects the heal counter by outcome label.
func zombieHealOutcomeCounts(t *testing.T, reader interface {
	Collect(context.Context, *metricdata.ResourceMetrics) error
},
) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	counts := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_projector_zombie_heal_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("heal counter data = %T, want Sum[int64]", m.Data)
			}
			for _, dp := range sum.DataPoints {
				outcome := ""
				for _, attr := range dp.Attributes.ToSlice() {
					if string(attr.Key) == telemetry.MetricDimensionOutcome {
						outcome = attr.Value.AsString()
					}
				}
				counts[outcome] += dp.Value
			}
		}
	}
	return counts
}

// assertZombieHealOutcome fails unless the heal counter recorded want for
// the outcome label.
func assertZombieHealOutcome(t *testing.T, reader interface {
	Collect(context.Context, *metricdata.ResourceMetrics) error
}, outcome string, want int64,
) {
	t.Helper()
	if got := zombieHealOutcomeCounts(t, reader)[outcome]; got != want {
		t.Fatalf("heal counter outcome %q = %d, want %d", outcome, got, want)
	}
}

// assertZombieHealTotal fails unless the heal counter recorded want across
// all outcomes.
func assertZombieHealTotal(t *testing.T, reader interface {
	Collect(context.Context, *metricdata.ResourceMetrics) error
}, want int64,
) {
	t.Helper()
	var total int64
	for _, n := range zombieHealOutcomeCounts(t, reader) {
		total += n
	}
	if total != want {
		t.Fatalf("heal counter total = %d, want %d", total, want)
	}
}
