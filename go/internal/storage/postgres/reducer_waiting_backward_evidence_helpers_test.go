// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	pgphase "github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"

	"github.com/eshu-hq/eshu/go/internal/facts"
	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/group"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
	crossrepo "github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// Helpers for the #11104 backward-evidence wake proofs. The waiter is a real
// deployment_mapping row deferred by the real cross-repo handler gate (the
// production readiness prefetch over graph_projection_phase_state), and the
// provider is the real deferred-backfill fan-in entry
// (backfill.Store.PublishDeferredBackfillPartitions) built through the root
// seam, so the proofs exercise the shipped park, publish, wake, and audit SQL.

// backwardEvidenceEmptyLoader returns no evidence, so a handler that passed
// the readiness gate takes the empty-evidence path and succeeds.
type backwardEvidenceEmptyLoader struct{}

func (backwardEvidenceEmptyLoader) ListEvidenceFacts(context.Context, string) ([]relationships.EvidenceFact, error) {
	return nil, nil
}

// backwardEvidenceIntentSink accepts retract intents without writing them.
type backwardEvidenceIntentSink struct{}

func (backwardEvidenceIntentSink) UpsertIntents(context.Context, []sharedintent.Row) error {
	return nil
}

// backwardEvidenceHandler is the production cross-repo handler gate wired to
// the durable readiness table.
func backwardEvidenceHandler(db *sql.DB) *crossrepo.CrossRepoRelationshipHandler {
	return &crossrepo.CrossRepoRelationshipHandler{
		EvidenceLoader:    backwardEvidenceEmptyLoader{},
		IntentWriter:      backwardEvidenceIntentSink{},
		ReadinessPrefetch: pgphase.NewGraphProjectionReadinessPrefetch(SQLDB{DB: db}),
	}
}

// seedBackwardEvidenceScope seeds one active repository scope generation with
// a pending deployment_mapping waiter and, when sibling is set, a sibling
// reducer row that succeeded before the waiter parks (the CI order: the
// audit's terminal-progress proxy then never fires).
func seedBackwardEvidenceScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID, waiterID, siblingID string, at time.Time) {
	t.Helper()
	seedOwnGateScope(t, ctx, db, scopeID, genID, at.Add(-time.Hour))
	addOwnGateItem(t, ctx, db, waiterID, scopeID, genID, reducer.DomainDeploymentMapping, at.Add(-time.Minute))
	if siblingID == "" {
		return
	}
	addOwnGateItem(t, ctx, db, siblingID, scopeID, genID, reducer.DomainCodeImportRepoEdge, at.Add(-2*time.Minute))
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items SET status = 'succeeded', updated_at = $2 WHERE work_item_id = $1`,
		siblingID, at.Add(-30*time.Second)); err != nil {
		t.Fatalf("mark sibling %s succeeded: %v", siblingID, err)
	}
}

// claimGatedBackwardEvidence claims the deployment_mapping waiter and runs
// the real handler gate, which must refuse with the backward-evidence error.
func claimGatedBackwardEvidence(t *testing.T, ctx context.Context, db *sql.DB, clock *time.Time) (reducerqueue.ReducerQueue, reducercontract.Intent, error) {
	t.Helper()
	queue := newOwnGateQueue(db, clock, reducer.DomainDeploymentMapping)
	intent, ok, err := queue.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("claim deployment_mapping waiter: ok=%v err=%v", ok, err)
	}
	_, gateErr := backwardEvidenceHandler(db).Resolve(ctx, intent.ScopeID, intent.GenerationID)
	var notReady crossrepo.BackwardEvidenceNotReadyError
	if !errors.As(gateErr, &notReady) {
		t.Fatalf("handler gate err = %v, want BackwardEvidenceNotReadyError", gateErr)
	}
	return queue, intent, gateErr
}

// parkBackwardEvidenceWaiter claims, gates, and fails the waiter into the
// waiting set-aside.
func parkBackwardEvidenceWaiter(t *testing.T, ctx context.Context, db *sql.DB, clock *time.Time) {
	t.Helper()
	queue, intent, gateErr := claimGatedBackwardEvidence(t, ctx, db, clock)
	if err := queue.Fail(ctx, intent, gateErr); err != nil {
		t.Fatalf("fail waiter into wait: %v", err)
	}
	state := readWaitingRow(t, ctx, db, intent.IntentID)
	if state.status != "retrying" || state.waitRows != 1 {
		t.Fatalf("waiter not parked: status=%s waitRows=%d", state.status, state.waitRows)
	}
}

// backwardEvidenceFanIn is the root-built deferred-backfill store, the same
// construction every production fan-in uses.
func backwardEvidenceFanIn(db *sql.DB) backfill.Store {
	return NewIngestionStore(SQLDB{DB: db}).BackfillStore()
}

// publishBackwardEvidence runs the real fan-in entry for one partition.
func publishBackwardEvidence(t *testing.T, ctx context.Context, store backfill.Store, scopeID, genID string) {
	t.Helper()
	published, err := store.PublishDeferredBackfillPartitions(ctx,
		map[backfill.ScopeGenerationPartition][]string{
			{ScopeID: scopeID, GenerationID: genID}: {"repository:" + scopeID},
		}, nil, "", 1, nil)
	if err != nil {
		t.Fatalf("publish backward evidence %s/%s: %v", scopeID, genID, err)
	}
	if published != 1 {
		t.Fatalf("published = %d, want 1", published)
	}
}

// assertBackwardEvidenceReopened asserts the woken shape: claimable now, still
// retrying in its non-counting class, attempt count frozen, wait row gone.
func assertBackwardEvidenceReopened(t *testing.T, ctx context.Context, db *sql.DB, id string, wantAttempts int) {
	t.Helper()
	state := readWaitingRow(t, ctx, db, id)
	if state.status != "retrying" {
		t.Fatalf("woken status = %q, want retrying", state.status)
	}
	if state.attempts != wantAttempts {
		t.Fatalf("woken attempt_count = %d, want %d (a wake never counts)", state.attempts, wantAttempts)
	}
	if !state.visibleAt.Valid || state.visibleAt.Time.After(time.Now().Add(time.Second)) {
		t.Fatalf("woken visible_at = %v, want <= now (parked rows sit on the 10-minute backstop)", state.visibleAt)
	}
	if state.waitRows != 0 {
		t.Fatalf("wait rows after wake = %d, want 0", state.waitRows)
	}
}

// assertBackwardEvidenceParked asserts the waiter is still parked on the
// backstop with its wait row.
func assertBackwardEvidenceParked(t *testing.T, ctx context.Context, db *sql.DB, id string) {
	t.Helper()
	state := readWaitingRow(t, ctx, db, id)
	if state.status != "retrying" || state.waitRows != 1 {
		t.Fatalf("waiter status=%s waitRows=%d, want retrying with its wait row", state.status, state.waitRows)
	}
	if !state.visibleAt.Valid || state.visibleAt.Time.Before(time.Now().Add(5*time.Minute)) {
		t.Fatalf("waiter visible_at = %v, want the 10-minute backstop (not woken)", state.visibleAt)
	}
}

// ReplaceRepoDependencyGenerationIntents forwards the replace's rows to
// UpsertIntents; this double does not model same-generation pruning.
func (w backwardEvidenceIntentSink) ReplaceRepoDependencyGenerationIntents(
	ctx context.Context,
	req crossrepo.RepoDependencyGenerationReplace,
) (crossrepo.RepoDependencyGenerationReplaceResult, error) {
	rows := append(append([]sharedintent.Row(nil), req.RetractRows...), req.Rows...)
	if len(rows) == 0 {
		return crossrepo.RepoDependencyGenerationReplaceResult{}, nil
	}
	return crossrepo.RepoDependencyGenerationReplaceResult{}, w.UpsertIntents(ctx, rows)
}

func addOwnGateItem(t *testing.T, ctx context.Context, db *sql.DB, id, scopeID, genID string, domain reducercontract.Domain, at time.Time) {
	t.Helper()
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: id, scopeID: scopeID, generationID: genID, domain: string(domain),
		conflictDomain: "scope", conflictKey: id, sourceSystem: "git", updatedAt: at,
	})
}

func newOwnGateQueue(db *sql.DB, clock *time.Time, domains ...reducercontract.Domain) reducerqueue.ReducerQueue {
	return func() reducerqueue.ReducerQueue {
		queue := reducerqueue.NewReducerQueue(SQLDB{DB: db}, "own-gate-7597", 5*time.Minute)
		queue.RetryDelay = 30 * time.Second
		queue.MaxRetryDelay = time.Hour
		queue.JitterFraction = 0.1
		queue.MaxAttempts = 3
		queue.ClaimDomains = domains
		queue.Now = func() time.Time { return *clock }
		return queue
	}()
}

func seedOwnGateScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, NULL, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`, scopeID, at, genID); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	addOwnGateGeneration(t, ctx, db, scopeID, genID, at, "active")
}

func addOwnGateGeneration(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string, at time.Time, status string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload)
VALUES ($1, $2, 'snapshot', 'x', $3, $3, $4, $3, NULL, '{}'::jsonb)`, genID, scopeID, at, status); err != nil {
		t.Fatalf("seed generation %s: %v", genID, err)
	}
}

type ownGateConsumer struct {
	domain reducercontract.Domain
	class  string
	run    func(context.Context, reducercontract.Intent) error
}

func ownGateConsumers(db *sql.DB) []ownGateConsumer {
	store := NewRelationshipStore(SQLDB{DB: db})
	active := NewRelationshipGenerationActiveLookup(store)
	producer := NewResolutionProducerLookup(SQLDB{DB: db})
	duc := correlation.DeployableUnitCorrelationHandler{
		FactLoader: producerTerminalFactLoader{}, ResolvedLoader: store,
		ResolutionActiveLookup: active, ResolutionProducerLookup: producer,
	}
	wm := correlation.CorrelatedWorkloadProjectionInputLoader{
		FactLoader: producerTerminalFactLoader{}, ResolvedLoader: store,
		ResolutionActiveLookup: active, ResolutionProducerLookup: producer,
	}
	return []ownGateConsumer{
		{
			domain: reducer.DomainDeployableUnitCorrelation,
			class:  crossrepo.DeployableUnitCorrelationProducerDeadLetteredFailureClass,
			run: func(ctx context.Context, intent reducercontract.Intent) error {
				_, err := duc.Handle(ctx, intent)
				return err
			},
		},
		{
			domain: reducer.DomainWorkloadMaterialization,
			class:  crossrepo.WorkloadMaterializationProducerDeadLetteredFailureClass,
			run: func(ctx context.Context, intent reducercontract.Intent) error {
				_, err := wm.LoadWorkloadProjectionScopeInputs(ctx, intent)
				return err
			},
		},
	}
}

func consumerFor(db *sql.DB, domain reducercontract.Domain) ownGateConsumer {
	for _, consumer := range ownGateConsumers(db) {
		if consumer.domain == domain {
			return consumer
		}
	}
	panic("unknown own-gate consumer " + string(domain))
}

type producerTerminalFactLoader struct{}

func (producerTerminalFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	now := time.Now().UTC()
	return []facts.Envelope{
		{
			FactID: "fact-repo", FactKind: "repository", ObservedAt: now,
			Payload: map[string]any{"graph_id": "repo-edge-api", "name": "edge-api"},
		},
		{FactID: "fact-file", FactKind: "file", ObservedAt: now, Payload: map[string]any{
			"repo_id": "repo-edge-api", "language": "dockerfile", "relative_path": "Dockerfile",
			"parsed_file_data": map[string]any{"dockerfile_stages": []any{map[string]any{"name": "runtime"}}},
		}},
	}, nil
}

func readProducerTerminalRow(t *testing.T, ctx context.Context, db *sql.DB, id string) (string, string, string, int, time.Time) {
	t.Helper()
	var status string
	var class, message sql.NullString
	var attempts int
	var visible sql.NullTime
	if err := db.QueryRowContext(ctx, `SELECT status, failure_class, failure_message, attempt_count, visible_at
FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&status, &class, &message, &attempts, &visible); err != nil {
		t.Fatalf("read %s: %v", id, err)
	}
	return status, class.String, message.String, attempts, visible.Time
}

func seedFailureEvidenceScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, generationID string) {
	t.Helper()
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	exec(`
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id, payload
) VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
		scopeID, base, generationID)
	exec(`
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload
) VALUES ($1, $2, 'snapshot', $3, $3, 'active', $3, '{}'::jsonb)`,
		generationID, scopeID, base)
}

type failureEvidenceProofWriter struct{}

func (failureEvidenceProofWriter) ReconcileAdvisoryGroup(_ context.Context, _ advisorygroup.Group) (advisorygroup.WriteStats, error) {
	return advisorygroup.WriteStats{}, nil
}
