// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7597 each relationship-generation activation writer (claim-fenced, plain, CommitGeneration) reopens in the same transaction only the same scope-generation consumers dead-lettered in an own-gate counting class, keeps retry evidence and stamps reopened_at; the repo-dependency workload replay flips from DeadLettered to Scheduled and the woken workload item succeeds; isolated schema per subtest, about 4 s locally; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	crossrepo "github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"

	// The #7597 activation-wake live proofs: every statement that activates a
	// relationship generation reopens, in the same transaction, the own-gate
	// consumers of that scope generation that dead-lettered in an own-gate
	// counting class. Gated on ESHU_REDUCER_FAIRNESS_PROOF_DSN or
	// ESHU_POSTGRES_DSN.
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
)

// wakeFixture is the seeded queue state of one activation-wake proof.
type wakeFixture struct {
	scope, gen string
	wmEntity   string
	wmID       string
}

// wakeRowState is the state of one row the proofs assert.
type wakeRowState struct {
	status   string
	class    string
	attempts int
	reopened sql.NullTime
}

func readWakeRow(t *testing.T, ctx context.Context, db *sql.DB, id string) wakeRowState {
	t.Helper()
	var s wakeRowState
	var class sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT status, failure_class, attempt_count, reopened_at
FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&s.status, &class, &s.attempts, &s.reopened); err != nil {
		t.Fatalf("read %s: %v", id, err)
	}
	s.class = class.String
	return s
}

// setWakeRow moves one seeded row to a status and class.
func setWakeRow(t *testing.T, ctx context.Context, db *sql.DB, id, status, class string, attempts int) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `UPDATE fact_work_items
SET status = $2, failure_class = NULLIF($3, ''), failure_message = 'seeded', attempt_count = $4
WHERE work_item_id = $1`, id, status, class, attempts); err != nil {
		t.Fatalf("set %s: %v", id, err)
	}
}

// seedWakeFixture seeds a scope generation with its deployment_mapping row,
// three dead-lettered own-gate consumers (two producer-dead-lettered, one
// producer-missing), and controls the wake must not touch: the same class on
// an older generation and on another scope, another class on the same
// generation, and a retrying consumer.
func seedWakeFixture(t *testing.T, ctx context.Context, db *sql.DB, at time.Time) wakeFixture {
	t.Helper()
	f := wakeFixture{scope: "git-repository-scope:acme/app", gen: "gen-1", wmEntity: "repo:repo-edge-api"}
	f.wmID = reducerqueue.ReducerWorkItemID(runtime.ReducerIntent{
		ScopeID: f.scope, GenerationID: f.gen, Domain: reducer.DomainWorkloadMaterialization, EntityKey: f.wmEntity,
	})
	seedOwnGateScope(t, ctx, db, f.scope, f.gen, at)
	addOwnGateGeneration(t, ctx, db, f.scope, "gen-0", at.Add(-time.Hour), "superseded")
	seedOwnGateScope(t, ctx, db, "git-repository-scope:acme/other", "gen-other", at)
	duc := crossrepo.DeployableUnitCorrelationProducerDeadLetteredFailureClass
	for _, row := range []struct {
		id, scope, gen string
		domain         reducercontract.Domain
		status, class  string
	}{
		{"dm-1", f.scope, f.gen, reducer.DomainDeploymentMapping, "pending", ""},
		{"duc-1", f.scope, f.gen, reducer.DomainDeployableUnitCorrelation, "dead_letter", duc},
		{
			f.wmID, f.scope, f.gen, reducer.DomainWorkloadMaterialization, "dead_letter",
			crossrepo.WorkloadMaterializationProducerDeadLetteredFailureClass,
		},
		{
			"duc-missing", f.scope, f.gen, reducer.DomainDeployableUnitCorrelation, "dead_letter",
			crossrepo.DeployableUnitCorrelationProducerMissingFailureClass,
		},
		{"duc-old-gen", f.scope, "gen-0", reducer.DomainDeployableUnitCorrelation, "dead_letter", duc},
		{"duc-other-scope", "git-repository-scope:acme/other", "gen-other", reducer.DomainDeployableUnitCorrelation, "dead_letter", duc},
		{"code-call-1", f.scope, f.gen, reducer.DomainCodeCallMaterialization, "dead_letter", "graph_write_timeout"},
		{
			"duc-retrying", f.scope, f.gen, reducer.DomainDeployableUnitCorrelation, "retrying",
			correlation.DeployableUnitCorrelationResolutionNotReadyFailureClass,
		},
	} {
		if row.id == f.wmID {
			// Production enqueue writes payload.entity_key as the intent's entity
			// key; addOwnGateItem writes the work item id there instead, which
			// the #11270 collision guard rightly reads as a different intent.
			enqueueWakeWorkloadItem(t, ctx, db, f, at)
		} else {
			addOwnGateItem(t, ctx, db, row.id, row.scope, row.gen, row.domain, at)
		}
		if row.status != "pending" {
			setWakeRow(t, ctx, db, row.id, row.status, row.class, 3)
		}
	}
	return f
}

// enqueueWakeWorkloadItem queues the workload_materialization item through the
// production enqueue path so its stored identity (scope, generation, domain,
// payload.entity_key) is what a replay of the same intent later compares against.
func enqueueWakeWorkloadItem(t *testing.T, ctx context.Context, db *sql.DB, f wakeFixture, at time.Time) {
	t.Helper()
	clock := at
	result, err := newOwnGateQueue(db, &clock).Enqueue(ctx, []runtime.ReducerIntent{{
		ScopeID: f.scope, GenerationID: f.gen, Domain: reducer.DomainWorkloadMaterialization,
		EntityKey: f.wmEntity, Reason: "wake-fixture", SourceSystem: "git",
	}})
	if err != nil || result.Count != 1 {
		t.Fatalf("enqueue workload item = %+v, %v, want one inserted", result, err)
	}
}

// TestReplayOfDeadLetteredProductionItemIsNotACollisionLive pins that replaying
// the same workload intent the queue already holds, here dead-lettered, is the
// benign NotScheduled coalesce and not a work item id collision (#11288). The
// row is written by production enqueue, so payload.entity_key is the real key.
func TestReplayOfDeadLetteredProductionItemIsNotACollisionLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11288 replay proof")
	}
	ctx := context.Background()
	db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	clock := time.Now().UTC()
	f := seedWakeFixture(t, ctx, db, clock.Add(-2*time.Hour))
	var stored string
	if err := db.QueryRowContext(ctx, `SELECT payload ->> 'entity_key' FROM fact_work_items WHERE work_item_id = $1`, f.wmID).Scan(&stored); err != nil || stored != f.wmEntity {
		t.Fatalf("stored payload.entity_key = %q, %v, want %q", stored, err, f.wmEntity)
	}
	got, err := newOwnGateQueue(db, &clock).ReplayWorkloadMaterializationOutcome(ctx, f.scope, f.gen, f.wmEntity)
	if err != nil || got != dependency.WorkloadMaterializationReplayDeadLettered {
		t.Fatalf("replay of the same dead-lettered intent = %v, %v; want DeadLettered with no collision", got, err)
	}
}

// activationPath runs one of the three production activation writers.
type activationPath struct {
	name     string
	activate func(t *testing.T, ctx context.Context, db *sql.DB, clock *time.Time, f wakeFixture) reducercontract.Intent
}

func activationPaths() []activationPath {
	return []activationPath{
		{"ActivateResolutionGenerationForClaim", func(t *testing.T, ctx context.Context, db *sql.DB, clock *time.Time, f wakeFixture) reducercontract.Intent {
			dm, ok, err := newOwnGateQueue(db, clock, reducer.DomainDeploymentMapping).Claim(ctx)
			if err != nil || !ok {
				t.Fatalf("claim deployment_mapping: ok=%v err=%v", ok, err)
			}
			if err := NewRelationshipStore(SQLDB{DB: db}).ActivateResolutionGenerationForClaim(
				ctx, f.gen, f.scope, dm.IntentID, *dm.ClaimedAt); err != nil {
				t.Fatalf("activate for claim: %v", err)
			}
			return dm
		}},
		{"ActivateResolutionGeneration", func(t *testing.T, ctx context.Context, db *sql.DB, _ *time.Time, f wakeFixture) reducercontract.Intent {
			if err := NewRelationshipStore(SQLDB{DB: db}).ActivateResolutionGeneration(ctx, f.gen, f.scope); err != nil {
				t.Fatalf("activate: %v", err)
			}
			return reducercontract.Intent{}
		}},
		{"CommitGeneration", func(t *testing.T, ctx context.Context, db *sql.DB, _ *time.Time, f wakeFixture) reducercontract.Intent {
			if _, err := db.ExecContext(ctx, `INSERT INTO relationship_generations (generation_id, scope, status, created_at)
VALUES ($1, $2, 'pending', now())`, f.gen, f.scope); err != nil {
				t.Fatalf("seed pending relationship generation: %v", err)
			}
			if err := NewRelationshipStore(SQLDB{DB: db}).CommitGeneration(ctx, f.gen, f.scope); err != nil {
				t.Fatalf("commit generation: %v", err)
			}
			return reducercontract.Intent{}
		}},
	}
}

// TestActivationWakesOwnGateConsumersLive is RED before #7597's activation
// wake: activating the relationship generation leaves its dead-lettered
// consumers dead-lettered, and the repo-dependency runner's workload replay
// reports NotScheduled (fail closed, #7670) even after the producer succeeded.
func TestActivationWakesOwnGateConsumersLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #7597 activation-wake proof")
	}
	for _, path := range activationPaths() {
		t.Run(path.name, func(t *testing.T) {
			ctx := context.Background()
			db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
			clock := time.Now().UTC()
			f := seedWakeFixture(t, ctx, db, clock.Add(-2*time.Hour))
			q := newOwnGateQueue(db, &clock)
			before, err := q.ReplayWorkloadMaterializationOutcome(ctx, f.scope, f.gen, f.wmEntity)
			if err != nil || before != dependency.WorkloadMaterializationReplayDeadLettered {
				t.Fatalf("pre-activation workload replay = %v, %v; want DeadLettered", before, err)
			}

			start := time.Now().UTC().Add(-time.Second)
			dm := path.activate(t, ctx, db, &clock, f)
			end := time.Now().UTC().Add(time.Second)
			for _, id := range []string{"duc-1", f.wmID, "duc-missing"} {
				got := readWakeRow(t, ctx, db, id)
				if got.status != "pending" || got.class != "" || !got.reopened.Valid ||
					got.reopened.Time.Before(start) || got.reopened.Time.After(end) {
					t.Fatalf("%s after activation = %+v, want pending, no class, reopened_at in [%s, %s]", id, got, start, end)
				}
				if got.attempts != 3 {
					t.Fatalf("%s attempt_count = %d, want 3 (the wake keeps retry evidence like a replay)", id, got.attempts)
				}
			}
			for id, want := range map[string]string{
				"duc-old-gen": "dead_letter", "duc-other-scope": "dead_letter",
				"code-call-1": "dead_letter", "duc-retrying": "retrying",
			} {
				if got := readWakeRow(t, ctx, db, id); got.status != want || got.reopened.Valid {
					t.Fatalf("control %s = %+v, want untouched %s", id, got, want)
				}
			}
			// #7670: the wake commits with the activation, so by the time the
			// repo-dependency lane replays the workload item it is pending.
			after, err := q.ReplayWorkloadMaterializationOutcome(ctx, f.scope, f.gen, f.wmEntity)
			if err != nil || after != dependency.WorkloadMaterializationReplayScheduled {
				t.Fatalf("post-activation workload replay = %v, %v; want Scheduled", after, err)
			}
			if dm.IntentID != "" {
				dmq := newOwnGateQueue(db, &clock, reducer.DomainDeploymentMapping)
				if err := dmq.Ack(ctx, dm, reducercontract.Result{IntentID: dm.IntentID, Domain: dm.Domain, Status: reducer.ResultStatusSucceeded}); err != nil {
					t.Fatalf("ack deployment_mapping: %v", err)
				}
			}
			runWokenWorkload(t, ctx, db, &clock, f)
		})
	}
}

// runWokenWorkload claims the woken workload item, runs it through the
// production own gate (now open), and acks it.
func runWokenWorkload(t *testing.T, ctx context.Context, db *sql.DB, clock *time.Time, f wakeFixture) {
	t.Helper()
	wmq := newOwnGateQueue(db, clock, reducer.DomainWorkloadMaterialization)
	wm, ok, err := wmq.Claim(ctx)
	if err != nil || !ok || wm.IntentID != f.wmID {
		t.Fatalf("claim woken workload item: ok=%v id=%s err=%v", ok, wm.IntentID, err)
	}
	if err := consumerFor(db, reducer.DomainWorkloadMaterialization).run(ctx, wm); err != nil {
		t.Fatalf("woken workload materialization after activation: %v", err)
	}
	if err := wmq.Ack(ctx, wm, reducercontract.Result{IntentID: wm.IntentID, Domain: wm.Domain, Status: reducer.ResultStatusSucceeded}); err != nil {
		t.Fatalf("ack workload item: %v", err)
	}
	if got := readWakeRow(t, ctx, db, f.wmID); got.status != "succeeded" {
		t.Fatalf("workload item = %+v, want succeeded", got)
	}
}
