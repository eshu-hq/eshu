// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7978 disposable PostgreSQL 18 proof of the projector dead-letter guard (rulings a9-130, a9-130.1): only an unacknowledged reconcile re-open on the canonical projector row keeps an active generation and its scope pointer; a stamp-free, acknowledged, never-activated, or refinalize dead letter fails the generation and clears the pointer; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// deadLetterOutcome is what a dead letter left behind for one generation.
type deadLetterOutcome struct {
	status       string
	pointer      sql.NullString
	scopeStatus  string
	deadLettered bool
}

// failNextProjectorWork claims the next visible projector row, which must be
// generation's, and dead-letters it with a non-retryable failure through the
// production Fail path.
func (p *reprojectProof) failNextProjectorWork(generation string) {
	p.t.Helper()
	ctx := context.Background()
	queue := NewProjectorQueue(SQLDB{DB: p.db}, "dead-letter-proof", time.Minute)
	work, ok, err := queue.Claim(ctx)
	if err != nil || !ok || work.Generation.GenerationID != generation {
		p.t.Fatalf("claim = %q ok=%v err=%v, want %s", work.Generation.GenerationID, ok, err, generation)
	}
	if err := queue.Fail(ctx, work, errors.New("proof: non-retryable projection failure")); err != nil {
		p.t.Fatalf("fail %s: %v", generation, err)
	}
}

// deadLetterOutcomeFor reads the generation, its scope pointer and status, and
// whether the dead letter stamped reconcile_dead_lettered_at.
func (p *reprojectProof) deadLetterOutcomeFor(generation string) deadLetterOutcome {
	p.t.Helper()
	var outcome deadLetterOutcome
	if err := p.db.QueryRowContext(context.Background(), `
SELECT generation.status, scope.active_generation_id, scope.status,
       generation.payload ? 'reconcile_dead_lettered_at'
FROM scope_generations AS generation
JOIN ingestion_scopes AS scope ON scope.scope_id = generation.scope_id
WHERE generation.generation_id = $1`, generation).Scan(
		&outcome.status, &outcome.pointer, &outcome.scopeStatus, &outcome.deadLettered); err != nil {
		p.t.Fatalf("read %s outcome: %v", generation, err)
	}
	return outcome
}

// requeueCanonicalRow puts the canonical projector row of generation back to
// pending without any reconcile stamp, the way the #7209 zombie heal or the
// liveness re-drive does.
func (p *reprojectProof) requeueCanonicalRow(generation string) {
	p.t.Helper()
	if _, err := p.db.ExecContext(context.Background(), `UPDATE fact_work_items
SET status = 'pending', lease_owner = NULL, claim_until = NULL, visible_at = now() - interval '1 second'
WHERE work_item_id = 'projector_' || scope_id || '_' || generation_id AND generation_id = $1`, generation); err != nil {
		p.t.Fatalf("requeue %s: %v", generation, err)
	}
}

// TestProjectorDeadLetterGuardCellsLive pins ruling a9-130 and its addendum
// a9-130.1. A dead letter spares a generation (keeps it active, keeps the
// scope pointer, stamps reconcile_dead_lettered_at) only when the dead-lettered
// row is the canonical projector_<scope>_<generation> row AND the generation
// carries an unacknowledged #7978 re-open stamp (reconcile_requested_at later
// than reconcile_projected_at). Every other dead letter keeps the pre-#7978
// contract: the generation fails and the scope pointer is cleared.
func TestProjectorDeadLetterGuardCellsLive(t *testing.T) {
	t.Run("a: unacknowledged re-open is spared", func(t *testing.T) {
		p := openReprojectProof(t)
		p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
		p.project()
		p.commit(p.generation("gen-r", "hint-a", "sha-a", "interval_elapsed"))
		p.failNextProjectorWork("gen-a")
		got := p.deadLetterOutcomeFor("gen-a")
		if got.status != "active" || got.pointer.String != "gen-a" || got.scopeStatus != "active" || !got.deadLettered {
			t.Fatalf("outcome = %+v, want active, pointer gen-a, scope active, dead-letter stamp", got)
		}
	})
	t.Run("b: unacknowledged re-open with a pending successor is spared", func(t *testing.T) {
		p := openReprojectProof(t)
		p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
		p.project()
		p.commit(p.generation("gen-r", "hint-a", "sha-a", "interval_elapsed"))
		ctx := context.Background()
		queue := NewProjectorQueue(SQLDB{DB: p.db}, "dead-letter-proof", time.Minute)
		work, ok, err := queue.Claim(ctx)
		if err != nil || !ok || work.Generation.GenerationID != "gen-a" {
			t.Fatalf("claim = %q ok=%v err=%v, want gen-a", work.Generation.GenerationID, ok, err)
		}
		if _, err := p.db.ExecContext(ctx, `INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('gen-next', $1, 'snapshot', now(), now(), 'pending')`, p.scope.ScopeID); err != nil {
			t.Fatalf("insert pending successor: %v", err)
		}
		if err := queue.Fail(ctx, work, errors.New("proof: non-retryable projection failure")); err != nil {
			t.Fatalf("fail gen-a: %v", err)
		}
		got := p.deadLetterOutcomeFor("gen-a")
		if got.status != "active" || got.pointer.String != "gen-a" || got.scopeStatus != "active" || !got.deadLettered {
			t.Fatalf("outcome = %+v, want active, pointer gen-a, scope active, dead-letter stamp", got)
		}
	})
	t.Run("c: no re-open stamp fails the generation", func(t *testing.T) {
		p := openReprojectProof(t)
		p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
		p.project()
		p.requeueCanonicalRow("gen-a")
		p.failNextProjectorWork("gen-a")
		got := p.deadLetterOutcomeFor("gen-a")
		if got.status != "failed" || got.pointer.Valid || got.deadLettered {
			t.Fatalf("outcome = %+v, want failed, pointer cleared, no dead-letter stamp", got)
		}
	})
	t.Run("d: acknowledged re-open stamp fails the generation", func(t *testing.T) {
		p := openReprojectProof(t)
		p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
		p.project()
		p.commit(p.generation("gen-r", "hint-a", "sha-a", "interval_elapsed"))
		p.project()
		p.requeueCanonicalRow("gen-a")
		p.failNextProjectorWork("gen-a")
		got := p.deadLetterOutcomeFor("gen-a")
		if got.status != "failed" || got.pointer.Valid || got.deadLettered {
			t.Fatalf("outcome = %+v, want failed, pointer cleared, no dead-letter stamp", got)
		}
	})
	t.Run("e: never-activated generation fails with or without a stamp", func(t *testing.T) {
		for _, stamped := range []bool{false, true} {
			p := openReprojectProof(t)
			p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
			if stamped {
				if _, err := p.db.ExecContext(context.Background(), `UPDATE scope_generations
SET payload = payload || jsonb_build_object('reconcile_requested_at', now())
WHERE generation_id = 'gen-a'`); err != nil {
					t.Fatalf("stamp gen-a: %v", err)
				}
			}
			p.failNextProjectorWork("gen-a")
			if got := p.deadLetterOutcomeFor("gen-a"); got.status != "failed" || got.pointer.Valid || got.deadLettered {
				t.Fatalf("stamped=%v outcome = %+v, want failed, no pointer, no dead-letter stamp", stamped, got)
			}
		}
	})
	t.Run("f: refinalize row of an unacknowledged re-open fails the generation", func(t *testing.T) {
		p := openReprojectProof(t)
		ctx := context.Background()
		p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
		p.project()
		p.commit(p.generation("gen-r", "hint-a", "sha-a", "interval_elapsed"))
		// Hide the canonical re-open row so the claim takes the rebuild row.
		if _, err := p.db.ExecContext(ctx, `UPDATE fact_work_items
SET status = 'retrying', visible_at = now() + interval '1 day', next_attempt_at = now() + interval '1 day'
WHERE work_item_id = 'projector_' || scope_id || '_' || generation_id AND generation_id = 'gen-a'`); err != nil {
			t.Fatalf("hide the canonical row: %v", err)
		}
		if _, err := NewRecoveryStore(SQLDB{DB: p.db}).RefinalizeScopeProjections(ctx,
			recovery.RefinalizeFilter{ScopeIDs: []string{p.scope.ScopeID}}, time.Now().UTC()); err != nil {
			t.Fatalf("refinalize: %v", err)
		}
		var rebuildRows int
		if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items
WHERE work_item_id LIKE 'refinalize\_%' AND generation_id = 'gen-a' AND status = 'pending'`).Scan(&rebuildRows); err != nil || rebuildRows != 1 {
			t.Fatalf("pending refinalize rows for gen-a = %d (%v), want 1", rebuildRows, err)
		}
		p.failNextProjectorWork("gen-a")
		got := p.deadLetterOutcomeFor("gen-a")
		if got.status != "failed" || got.pointer.Valid || got.deadLettered {
			t.Fatalf("outcome = %+v, want failed, pointer cleared, no dead-letter stamp (a9-130.1)", got)
		}
	})
	// g: one lease owner holds the canonical re-open row and a refinalize_
	// row of the same generation at the same attempt (production processes
	// share the lease owner "projector"). Before #11185 the fence did not name
	// the row, so one Fail dead-lettered both rows (PR #7997 review), which is
	// why ruling a9-130.1 said a sibling is never spared. Now each holder's
	// Fail ends only its own row, in either order: the canonical dead letter
	// of an unacknowledged re-open is spared, and the refinalize_ dead letter
	// fails the generation (cell f's rule).
	t.Run("g1: canonical holder fails first, then the refinalize_ holder", func(t *testing.T) {
		g := openSiblingHolders(t)
		g.fail(g.canonical)
		g.wantRows("dead_letter", "running")
		if got := g.p.deadLetterOutcomeFor("gen-a"); got.status != "active" || got.pointer.String != "gen-a" || !got.deadLettered {
			t.Fatalf("outcome after the canonical Fail = %+v, want spared: active, pointer gen-a, dead-letter stamp", got)
		}
		g.fail(g.sibling)
		g.wantRows("dead_letter", "dead_letter")
		if got := g.p.deadLetterOutcomeFor("gen-a"); got.status != "failed" || got.pointer.Valid {
			t.Fatalf("outcome after the refinalize_ Fail = %+v, want failed, pointer cleared", got)
		}
	})
	t.Run("g2: refinalize_ holder fails first, then the canonical holder", func(t *testing.T) {
		g := openSiblingHolders(t)
		g.fail(g.sibling)
		g.wantRows("running", "dead_letter")
		if got := g.p.deadLetterOutcomeFor("gen-a"); got.status != "failed" || got.pointer.Valid || got.deadLettered {
			t.Fatalf("outcome after the refinalize_ Fail = %+v, want failed, pointer cleared, no dead-letter stamp", got)
		}
		g.fail(g.canonical)
		g.wantRows("dead_letter", "dead_letter")
		if got := g.p.deadLetterOutcomeFor("gen-a"); got.status != "failed" || got.pointer.Valid || got.deadLettered {
			t.Fatalf("outcome after the canonical Fail = %+v, want still failed, no spare, no dead-letter stamp", got)
		}
	})
}

// siblingHolders is cell g's fixture: the canonical re-open row and the
// refinalize_ row of gen-a, both running under one lease owner at attempt 1.
type siblingHolders struct {
	t                  *testing.T
	p                  *reprojectProof
	queue              ProjectorQueue
	canonical, sibling string
}

// openSiblingHolders projects gen-a, re-opens it, refinalizes it, and leases
// both projector rows to "dead-letter-proof" at attempt 1.
func openSiblingHolders(t *testing.T) *siblingHolders {
	t.Helper()
	p := openReprojectProof(t)
	ctx := context.Background()
	p.commit(p.generation("gen-a", "hint-a", "sha-a", ""))
	p.project()
	p.commit(p.generation("gen-r", "hint-a", "sha-a", "interval_elapsed"))
	if _, err := NewRecoveryStore(SQLDB{DB: p.db}).RefinalizeScopeProjections(ctx,
		recovery.RefinalizeFilter{ScopeIDs: []string{p.scope.ScopeID}}, time.Now().UTC()); err != nil {
		t.Fatalf("refinalize: %v", err)
	}
	owned, err := p.db.ExecContext(ctx, `UPDATE fact_work_items
SET status = 'running', lease_owner = 'dead-letter-proof', attempt_count = 1, claim_until = now() + interval '1 minute'
WHERE stage = 'projector' AND generation_id = 'gen-a' AND status = 'pending'`)
	if n, _ := owned.RowsAffected(); err != nil || n != 2 {
		t.Fatalf("seed two owned rows = %d (%v), want the canonical and the refinalize_ row", n, err)
	}
	return &siblingHolders{
		t: t, p: p, queue: NewProjectorQueue(SQLDB{DB: p.db}, "dead-letter-proof", time.Minute),
		canonical: projectorWorkItemID(p.scope.ScopeID, "gen-a"),
		sibling:   "refinalize_" + p.scope.ScopeID + "_gen-a",
	}
}

// fail dead-letters workItemID through its holder's production Fail, which
// must match exactly that row.
func (g *siblingHolders) fail(workItemID string) {
	g.t.Helper()
	work := projector.ScopeGenerationWork{
		Scope: g.p.scope, Generation: scope.ScopeGeneration{GenerationID: "gen-a"},
		WorkItemID: workItemID, AttemptCount: 1,
	}
	if err := g.queue.Fail(context.Background(), work, errors.New("proof: non-retryable projection failure")); err != nil {
		g.t.Fatalf("Fail(%s) = %v, want nil (exactly its own row)", workItemID, err)
	}
}

// wantRows checks both rows' status; a row still running keeps its owner and
// attempt.
func (g *siblingHolders) wantRows(canonical, sibling string) {
	g.t.Helper()
	for workItemID, want := range map[string]string{g.canonical: canonical, g.sibling: sibling} {
		var status string
		var owner sql.NullString
		var attempt int
		if err := g.p.db.QueryRowContext(context.Background(), `
SELECT status, lease_owner, attempt_count FROM fact_work_items WHERE work_item_id = $1`, workItemID).Scan(
			&status, &owner, &attempt); err != nil {
			g.t.Fatalf("read %s: %v", workItemID, err)
		}
		if status != want || (want == "running" && (owner.String != "dead-letter-proof" || attempt != 1)) {
			g.t.Fatalf("%s = (%s, owner %q, attempt %d), want %s", workItemID, status, owner.String, attempt, want)
		}
	}
}
