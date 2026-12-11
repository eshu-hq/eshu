// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	awsfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/aws"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	// contentionRows is the seeded backlog: every contentionFutureEvery-th row
	// is deferred to a future not_before, so 1,200 rows are claimable and 300
	// are not, interleaved in received_at order so the claim scan must step
	// over deferred rows rather than find them all at one end.
	contentionRows        = 1500
	contentionFutureEvery = 5
	contentionClaimants   = 8
	contentionClaimLimit  = 5
	// contentionLease is short so an abandoned claim comes back within the
	// proof's wall-clock window. A claimant that outlives it is reaped like an
	// abandoned one; every assertion reads the audit log, so that only turns
	// its completion writes into fenced no-ops.
	contentionLease       = 250 * time.Millisecond
	contentionReapEvery   = 20 * time.Millisecond
	contentionPhaseBudget = 30 * time.Second
	contentionDeferFor    = time.Hour
	// contentionReclaimHold is well inside contentionLease, so the re-claimer
	// completes its batch before the reaper could take it again.
	contentionReclaimHold = 80 * time.Millisecond
)

// openAWSFreshnessTriggerTableDB opens a fresh disposable database holding
// only the AWS freshness trigger table, built by the store's own production
// DDL (EnsureSchema: table, not_before column, and the claim, lease, and
// delivery indexes), with the audit observer installed. The full bootstrap
// is 513 migrations (about 14s per database); these proofs touch one table,
// so the store's DDL keeps the readiness group's budget. DSN and opt-in come
// from the same family variables as openAWSFreshnessLiveDB.
func openAWSFreshnessTriggerTableDB(t *testing.T, withAudit bool) (*sql.DB, *awsfreshnessstore.AWSFreshnessStore) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	admin := dsn
	if dsn != "" {
		admin = disposableAdminDSN(t, dsn)
	}
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, admin, reducerFairnessProofOptIn(t, dsn), 2*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			if err := awsfreshnessstore.NewAWSFreshnessStore(SQLDB{DB: database}).EnsureSchema(ctx); err != nil {
				return err
			}
			// Autovacuum would wake on this table mid-proof and its worker is a
			// backend the non-superuser admin role cannot terminate, so the
			// teardown's DROP DATABASE failed on a fraction of local runs
			// ("permission denied to terminate process"). The proofs vacuum
			// and analyze explicitly where they need to.
			if _, err := database.ExecContext(ctx, `ALTER TABLE aws_freshness_triggers SET (autovacuum_enabled = false)`); err != nil {
				return fmt.Errorf("disable autovacuum on the proof table: %w", err)
			}
			if withAudit {
				if _, err := database.ExecContext(ctx, contentionAuditDDL); err != nil {
					return fmt.Errorf("install audit observer: %w", err)
				}
			}
			return nil
		})
	return database, awsfreshnessstore.NewAWSFreshnessStore(SQLDB{DB: database})
}

// seedContentionBacklog inserts rows with INSERT ... SELECT generate_series.
// Row n has received_at start+n seconds; every futureEvery-th row carries a
// not_before between 90 and 120 minutes after start, every 7th other row a
// not_before that has already passed (claimable, but exercising the
// predicate's second arm).
func seedContentionBacklog(ctx context.Context, t *testing.T, database *sql.DB, start time.Time) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO aws_freshness_triggers (
    trigger_id, delivery_key, freshness_key, event_kind, event_id, account_id, region,
    service_kind, status, observed_at, received_at, updated_at, not_before
)
SELECT 'trg-' || lpad(n::text, 5, '0'), 'dlv-' || n, 'key-' || n, 'config_change', 'evt-' || n,
       '123456789012', 'us-east-1', 'guardduty', 'queued',
       $1::timestamptz + n * interval '1 second',
       $1::timestamptz + n * interval '1 second',
       $1::timestamptz + n * interval '1 second',
       CASE
           WHEN n % $2::int = 0 THEN $3::timestamptz + (n % 30) * interval '1 minute'
           WHEN n % 7 = 0 THEN $1::timestamptz
           ELSE NULL
       END
FROM generate_series(1, $4::int) AS n`,
		start.Add(-2*time.Hour), contentionFutureEvery, start.Add(90*time.Minute), contentionRows); err != nil {
		t.Fatalf("seed backlog: %v", err)
	}
}

func contentionTriggerID(n int) string { return fmt.Sprintf("trg-%05d", n) }

func contentionIsFuture(n int) bool { return n%contentionFutureEvery == 0 }

// contentionHarness shares the store and the observed counts between the
// claimant, reaper, and stale-holder goroutines.
type contentionHarness struct {
	t     *testing.T
	db    *sql.DB
	store *awsfreshnessstore.AWSFreshnessStore
	// probeCtx outlives the claimants: a stale holder must be able to finish
	// its fenced writes after the drain stops the claimant loops.
	probeCtx context.Context

	mu      sync.Mutex
	claimed map[string]string // "trigger_id#token" -> owner; a repeat is two owners on one fenced claim

	batches   [contentionClaimants]atomic.Int64
	abandoned atomic.Int64
	// staleFired counts, per write kind (staleKinds), the rows whose stale
	// write ran against a live re-claim; staleSkipped counts abandoned rows
	// whose re-claim window was never caught, so no stale write was issued.
	staleFired         [len(staleKinds)]atomic.Int64
	staleSkipped       atomic.Int64
	staleStop          chan struct{}
	staleOnce          sync.Once
	handedOff          atomic.Int64
	deferred           atomic.Int64
	reaped             atomic.Int64
	wg                 sync.WaitGroup
	staleProbes        sync.WaitGroup
	unexpectedFailures atomic.Int64
}

// shutdown stops the claimants and waits for them, then tells every stale
// holder to take a last look and exit, and waits for them too. It is safe to
// call more than once and runs on every exit path, including t.Fatalf: a
// claimant is the only thing that starts a stale holder, so the holders are
// counted before staleProbes.Wait can run.
func (h *contentionHarness) shutdown(stopWork context.CancelFunc) {
	stopWork()
	h.wg.Wait()
	h.staleOnce.Do(func() { close(h.staleStop) })
	h.staleProbes.Wait()
}

// record notes one observed claim and fails on a repeated (trigger, token).
func (h *contentionHarness) record(owner string, claims []freshness.StoredTrigger) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, claim := range claims {
		key := fmt.Sprintf("%s#%d", claim.TriggerID, claim.ClaimFencingToken)
		if other, dup := h.claimed[key]; dup {
			h.t.Errorf("claim %s handed to both %s and %s", key, other, owner)
		}
		h.claimed[key] = owner
	}
}

// fail reports a store error unless the proof is already shutting down.
func (h *contentionHarness) fail(ctx context.Context, what string, err error) {
	if err == nil || ctx.Err() != nil {
		return
	}
	h.unexpectedFailures.Add(1)
	h.t.Errorf("%s: %v", what, err)
}

// handlingTime is how long a claimant holds a batch before completing it. A
// batch carrying a re-claimed row (its fencing token already advanced past 1,
// so a reaped abandoner held it before) is held for contentionReclaimHold, a
// window the abandoner's stale holder can reliably hit: a re-claim that
// completes in a millisecond is over before any poll could see it, which
// would leave the stale-writer fence unexercised.
func handlingTime(claims []freshness.StoredTrigger, rng *rand.Rand) time.Duration {
	for _, claim := range claims {
		if claim.ClaimFencingToken > 1 {
			return contentionReclaimHold
		}
	}
	return time.Duration(rng.Intn(3)) * time.Millisecond
}

// claimant loops ClaimQueuedTriggers with its own owner id. Each claimed batch
// is handed off, deferred again, or abandoned, chosen at random; handoff and
// deferral are sometimes re-sent to model a retry after a lost response.
func (h *contentionHarness) claimant(ctx context.Context, index int, rng *rand.Rand) {
	defer h.wg.Done()
	owner := fmt.Sprintf("claimant-%d", index)
	for ctx.Err() == nil {
		claimedAt := time.Now()
		claims, err := h.store.ClaimQueuedTriggers(ctx, owner, claimedAt, contentionClaimLimit, contentionLease)
		h.fail(ctx, owner+" claim", err)
		if len(claims) == 0 {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		h.batches[index].Add(1)
		h.record(owner, claims)
		time.Sleep(handlingTime(claims, rng))
		switch roll := rng.Intn(100); {
		case roll < 8:
			h.abandoned.Add(int64(len(claims)))
			h.staleProbes.Add(1)
			go h.staleHolder(h.probeCtx, claims)
		case roll < 55:
			h.fail(ctx, owner+" handoff", h.store.MarkTriggersHandedOff(ctx, claims, time.Now()))
			if rng.Intn(4) == 0 {
				h.fail(ctx, owner+" handoff retry", h.store.MarkTriggersHandedOff(ctx, claims, time.Now()))
			}
			h.handedOff.Add(int64(len(claims)))
		default:
			notBefore := claimedAt.Add(contentionDeferFor)
			h.fail(ctx, owner+" defer", h.store.MarkTriggersDeferred(ctx, claims, time.Now(), notBefore))
			if rng.Intn(4) == 0 {
				h.fail(ctx, owner+" defer retry", h.store.MarkTriggersDeferred(ctx, claims, time.Now(), notBefore))
			}
			h.deferred.Add(int64(len(claims)))
		}
	}
}

// reaper keeps running ReapExpiredTriggerClaims against the live claimants.
func (h *contentionHarness) reaper(ctx context.Context) {
	defer h.wg.Done()
	for ctx.Err() == nil {
		reaped, err := h.store.ReapExpiredTriggerClaims(ctx, time.Now(), 50)
		h.fail(ctx, "reap", err)
		h.reaped.Add(int64(len(reaped)))
		time.Sleep(contentionReapEvery)
	}
}

// backlogRemaining counts rows still held or still claimable at asOf.
func backlogRemaining(ctx context.Context, database *sql.DB, asOf time.Time) (int, error) {
	var remaining int
	err := database.QueryRowContext(ctx, `
SELECT count(*) FROM aws_freshness_triggers
WHERE status = 'claimed'
   OR (status = 'queued' AND (not_before IS NULL OR not_before <= $1))`, asOf).Scan(&remaining)
	return remaining, err
}

func countByStatus(ctx context.Context, t *testing.T, database *sql.DB) map[string]int {
	t.Helper()
	rows, err := database.QueryContext(ctx, `SELECT status, count(*) FROM aws_freshness_triggers GROUP BY status`)
	if err != nil {
		t.Fatalf("count by status: %v", err)
	}
	defer func() { _ = rows.Close() }()
	counts := map[string]int{}
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			t.Fatalf("scan status count: %v", err)
		}
		counts[status] = count
	}
	return counts
}

// TestAWSFreshnessClaimContentionUnderBacklogLive is the #12470 contention
// proof for the not_before claim path against real PostgreSQL. Eight
// claimants with their own owner ids drain a 1,500-trigger backlog (300
// deferred to the future) through ClaimQueuedTriggers while a reaper runs
// concurrently and some claimants abandon their batches. Phase 1 must finish
// inside its wall-clock budget (a deadlock or starved claimant trips the
// deadline), leave nothing claimed, and never touch a deferred row. The audit
// replay then proves the lifecycle row by row: no row claimed while claimed,
// no claim of a future not_before, no fenced write from a stale holder took
// effect. Phase 2 advances the claim time past every not_before and drains
// the rest with the same claimants: each deferred row is claimed once.
func TestAWSFreshnessClaimContentionUnderBacklogLive(t *testing.T) {
	database, store := openAWSFreshnessTriggerTableDB(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	started := time.Now().UTC().Truncate(time.Second)
	seedContentionBacklog(ctx, t, database, started)

	phase1Ctx, stopPhase1 := context.WithTimeout(ctx, contentionPhaseBudget)
	defer stopPhase1()
	h := &contentionHarness{t: t, db: database, store: store, probeCtx: phase1Ctx, claimed: map[string]string{}, staleStop: make(chan struct{})}

	// Phase 1: live claimants, abandonment, and a concurrent reaper.
	work, stopWork := context.WithCancel(phase1Ctx)
	defer h.shutdown(stopWork)
	phase1Began := time.Now()
	h.wg.Add(1 + contentionClaimants)
	go h.reaper(work)
	for i := 0; i < contentionClaimants; i++ {
		go h.claimant(work, i, rand.New(rand.NewSource(12470+int64(i))))
	}
	for drained := false; !drained && phase1Ctx.Err() == nil; {
		time.Sleep(10 * time.Millisecond)
		remaining, err := backlogRemaining(phase1Ctx, database, time.Now())
		if err != nil && phase1Ctx.Err() == nil {
			t.Fatalf("poll backlog: %v", err)
		}
		drained = err == nil && remaining == 0
	}
	if phase1Ctx.Err() != nil {
		t.Fatalf("phase 1 did not drain within %s: deadlock or starvation under the backlog", contentionPhaseBudget)
	}
	h.shutdown(stopWork)
	phase1Wall := time.Since(phase1Began)
	if h.unexpectedFailures.Load() > 0 {
		t.Fatalf("%d store calls failed under contention", h.unexpectedFailures.Load())
	}

	var phase1MaxSeq int64
	if err := database.QueryRowContext(ctx, `SELECT COALESCE(max(seq), 0) FROM aws_freshness_trigger_audit`).Scan(&phase1MaxSeq); err != nil {
		t.Fatalf("read phase 1 audit boundary: %v", err)
	}
	// Replay phase 1 before anything else reads the table: a claim of a
	// deferred row or a double hold is named by the lifecycle replay, not
	// left to surface as a stuck row further down.
	replayAudit(ctx, t, database, phase1MaxSeq)

	// A final reap past every lease must find nothing: the drain condition
	// already required zero claimed rows.
	if reaped, err := store.ReapExpiredTriggerClaims(ctx, time.Now().Add(time.Minute), 100); err != nil || len(reaped) != 0 {
		t.Fatalf("final reap = %d rows, %v; want 0, nil (nothing stuck claimed)", len(reaped), err)
	}
	afterPhase1 := countByStatus(ctx, t, database)
	if afterPhase1["claimed"] != 0 {
		t.Fatalf("phase 1 left %d triggers claimed", afterPhase1["claimed"])
	}
	if afterPhase1["handed_off"]+afterPhase1["queued"] != contentionRows {
		t.Fatalf("phase 1 status counts = %v; want every trigger handed_off or queued", afterPhase1)
	}

	// Phase 2: claim time past every not_before; no abandonment, no reaper.
	phase2At := started.Add(4 * time.Hour)
	phase2Ctx, stopPhase2 := context.WithTimeout(ctx, contentionPhaseBudget)
	defer stopPhase2()
	var phase2 sync.WaitGroup
	for i := 0; i < contentionClaimants; i++ {
		phase2.Add(1)
		go func(owner string) {
			defer phase2.Done()
			for phase2Ctx.Err() == nil {
				claims, err := store.ClaimQueuedTriggers(phase2Ctx, owner, phase2At, 25, 5*time.Minute)
				h.fail(phase2Ctx, owner+" phase 2 claim", err)
				if len(claims) == 0 {
					remaining, err := backlogRemaining(phase2Ctx, database, phase2At)
					h.fail(phase2Ctx, owner+" phase 2 poll", err)
					if err == nil && remaining == 0 {
						return
					}
					time.Sleep(5 * time.Millisecond)
					continue
				}
				h.record(owner, claims)
				h.fail(phase2Ctx, owner+" phase 2 handoff", store.MarkTriggersHandedOff(phase2Ctx, claims, phase2At))
			}
		}(fmt.Sprintf("phase2-claimant-%d", i))
	}
	phase2.Wait()
	if phase2Ctx.Err() != nil {
		t.Fatalf("phase 2 did not drain within %s", contentionPhaseBudget)
	}
	if h.unexpectedFailures.Load() > 0 {
		t.Fatalf("%d store calls failed in phase 2", h.unexpectedFailures.Load())
	}

	final := countByStatus(ctx, t, database)
	if final["handed_off"] != contentionRows || len(final) != 1 {
		t.Fatalf("final status counts = %v; want all %d handed_off", final, contentionRows)
	}
	histories := replayAudit(ctx, t, database, phase1MaxSeq)
	assertContentionHistories(t, histories, afterPhase1["queued"])

	// Without these counts a quiet run (no abandonment, no deferral, no
	// stale holder) would pass vacuously.
	for i := range h.batches {
		if h.batches[i].Load() == 0 {
			t.Errorf("claimant-%d never claimed a batch: starved", i)
		}
	}
	if h.abandoned.Load() < 5 || h.deferred.Load() < 50 || h.handedOff.Load() < 50 || h.reaped.Load() < 5 {
		t.Errorf("proof under-exercised: abandoned=%d deferred=%d handed_off=%d reaped=%d",
			h.abandoned.Load(), h.deferred.Load(), h.handedOff.Load(), h.reaped.Load())
	}
	// The "no fenced write took effect" replay above is only meaningful if
	// each fenced statement was actually fired against a live re-claim. The
	// stale holder runs all three writes in one transaction per locked row,
	// so the three counts move together: this checks that at least
	// minStaleFired rows received every kind of stale write.
	for kind, name := range staleKinds {
		if fired := h.staleFired[kind].Load(); fired < minStaleFired {
			t.Errorf("stale %s fired against a live re-claim on %d rows, want >= %d (skipped rows: %d): the fence assertion would be vacuous",
				name, fired, minStaleFired, h.staleSkipped.Load())
		}
	}
	t.Logf("contention: %d rows, %d claimants, phase 1 wall %s; handed_off rows=%d deferred rows=%d abandoned rows=%d reaped=%d stale writes fired handoff/defer/fail=%d/%d/%d skipped rows=%d; batches per claimant=%v",
		contentionRows, contentionClaimants, phase1Wall.Round(time.Millisecond),
		h.handedOff.Load(), h.deferred.Load(), h.abandoned.Load(), h.reaped.Load(),
		h.staleFired[0].Load(), h.staleFired[1].Load(), h.staleFired[2].Load(), h.staleSkipped.Load(), batchCounts(h))
}

func batchCounts(h *contentionHarness) []int64 {
	counts := make([]int64, len(h.batches))
	for i := range h.batches {
		counts[i] = h.batches[i].Load()
	}
	return counts
}

// assertContentionHistories checks the per-trigger counts the lifecycle replay
// cannot see on its own: exactly one completion per phase-1 claim chain, no
// claim of a deferred row before phase 2, and exactly one phase-2 claim for
// every row left queued by phase 1.
func assertContentionHistories(t *testing.T, histories map[string]*triggerHistory, queuedAfterPhase1 int) {
	t.Helper()
	if len(histories) != contentionRows {
		t.Fatalf("audit covers %d triggers, want %d", len(histories), contentionRows)
	}
	phase2Claims := 0
	for n := 1; n <= contentionRows; n++ {
		id := contentionTriggerID(n)
		h := histories[id]
		if h == nil {
			t.Fatalf("trigger %s has no audit history", id)
		}
		completions := h.handoffs[0] + h.defers[0]
		switch {
		case contentionIsFuture(n):
			if h.claims[0] != 0 || h.reaps[0] != 0 || completions != 0 {
				t.Errorf("deferred trigger %s was touched in phase 1: %+v", id, *h)
			}
		case completions != 1 || h.claims[0] != h.reaps[0]+1:
			t.Errorf("claimable trigger %s: %d claims, %d reaps, %d completions in phase 1; want claims = reaps+1 and one completion", id, h.claims[0], h.reaps[0], completions)
		}
		wantPhase2 := 0
		if contentionIsFuture(n) || h.defers[0] == 1 {
			wantPhase2 = 1
		}
		if h.claims[1] != wantPhase2 || h.handoffs[1] != wantPhase2 || h.reaps[1] != 0 || h.defers[1] != 0 {
			t.Errorf("trigger %s phase 2: %d claims %d handoffs; want %d of each (deferred rows are claimed exactly once)", id, h.claims[1], h.handoffs[1], wantPhase2)
		}
		phase2Claims += h.claims[1]
	}
	if phase2Claims != queuedAfterPhase1 {
		t.Errorf("phase 2 claimed %d rows, want the %d left queued by phase 1", phase2Claims, queuedAfterPhase1)
	}
}
