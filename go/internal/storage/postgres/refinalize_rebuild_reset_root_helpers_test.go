// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"hash/crc32"
	"sync"
	"testing"
	"time"

	pgphase "github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/accepted"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
)

// refinalizeResetScope seeds one scope plus two generations: the active one a
// refinalize covers, and a retired one that must survive untouched. Returning
// both lets a test assert the affected-set predicate by generation, not only by
// scope, which is the difference between "rebuilds the current graph" and
// "re-drives retired history nobody asked for".
func refinalizeResetScope(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	suffix string,
) (scopeID, activeGeneration, retiredGeneration string) {
	t.Helper()

	scopeID = "refinalize-reset-scope-" + suffix
	activeGeneration = "refinalize-reset-active-" + suffix
	retiredGeneration = "refinalize-reset-retired-" + suffix
	now := time.Now().UTC()

	// The scope row lands first: scope_generations carries an FK to it.
	seedRefinalizeResetScopeRow(t, ctx, db, scopeID, activeGeneration, now)

	// Only one generation per scope may be 'active' (scope_generations_active_scope_idx),
	// which is also what makes the retired one a genuine out-of-set control: the
	// refinalize predicate selects ingestion_scopes.active_generation_id, so a
	// superseded generation is exactly the row a rebuild must not re-drive.
	for generationID, status := range map[string]string{
		activeGeneration:  "active",
		retiredGeneration: "superseded",
	} {
		if _, err := db.ExecContext(
			ctx, `
			INSERT INTO scope_generations
			  (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
			VALUES ($1, $2, 'manual', $4, $4, $3, $4)
			ON CONFLICT (generation_id) DO NOTHING`,
			generationID, scopeID, status, now,
		); err != nil {
			t.Fatalf("seed scope_generations %s: %v", generationID, err)
		}
	}

	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, statement := range []string{
			`DELETE FROM graph_projection_phase_state WHERE scope_id = $1`,
			`DELETE FROM shared_projection_intents WHERE scope_id = $1`,
			`DELETE FROM shared_projection_acceptance WHERE scope_id = $1`,
			`DELETE FROM fact_work_items WHERE scope_id = $1`,
			`DELETE FROM scope_generations WHERE scope_id = $1`,
			`DELETE FROM ingestion_scopes WHERE scope_id = $1`,
		} {
			_, _ = db.ExecContext(cleanupCtx, statement, scopeID)
		}
	})

	return scopeID, activeGeneration, retiredGeneration
}

// seedRefinalizeResetScopeRow inserts or re-points the scope row so
// active_generation_id names the generation the refinalize is expected to cover.
func seedRefinalizeResetScopeRow(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID, activeGeneration string,
	now time.Time,
) {
	t.Helper()

	if _, err := db.ExecContext(
		ctx, `
		INSERT INTO ingestion_scopes
		  (scope_id, scope_kind, source_system, source_key, collector_kind,
		   partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ($1::text, 'repository', 'git', $1::text, 'git', $1::text, $2, $2, 'active', $3::text, '{}'::jsonb)
		ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id`,
		scopeID, now, activeGeneration,
	); err != nil {
		t.Fatalf("seed ingestion_scopes %s: %v", scopeID, err)
	}
}

// refinalizeResetGatedAcceptedGen builds the production repo_dependency
// authority lookup: the raw acceptance-store lookup fenced by the production
// relationship-generation active check through
// accepted.GateOnActive, exactly as go/cmd/reducer wires
// the lane. Bypassed source runs (code-import, package-consumption) skip the
// fence; resolver runs ("repo_dependency[:<scope>]") must clear it.
func refinalizeResetGatedAcceptedGen(database *sql.DB) sharedintent.AcceptedGenerationLookup {
	return accepted.GateOnActive(
		liveness.NewAcceptedGenerationLookup(SQLDB{DB: database}),
		pgrel.NewRelationshipGenerationActiveLookup(pgrel.NewRelationshipStore(SQLDB{DB: database})),
		nil,
	)
}

// refinalizeResetLaneRunner builds a repo_dependency lane over live Postgres,
// mirroring causalFenceRunner except for the accepted-generation lookup: where
// the fence proof uses the raw store lookup, the #7673 lane proofs use the
// production gate (accepted.GateOnActive over the
// production lookup and the production relationship-generation active check),
// which is the authority under test. AcceptedGenPrefetch stays nil so both
// selection and filtering resolve through that one gate. The edge writer is the
// caller's recorder; everything else is production.
func refinalizeResetLaneRunner(
	database *sql.DB,
	queue reducerqueue.ReducerQueue,
	writer sharedintent.EdgeWriter,
	suffix string,
) *dependency.RepoDependencyProjectionRunner {
	const partitionCount = 1_000_000_000
	partitionID := int(crc32.ChecksumIEEE([]byte(suffix)) % partitionCount)
	store := intentsstore.NewSharedIntentStore(SQLDB{DB: database})
	return &dependency.RepoDependencyProjectionRunner{
		IntentReader:                    store,
		LeaseManager:                    store,
		AcceptanceUnitGate:              freshness.NewRepoDependencyAcceptanceUnitGate(SQLDB{DB: database}),
		EdgeWriter:                      writer,
		WorkloadMaterializationReplayer: queue,
		WorkloadReadinessPrefetch:       pgphase.NewGraphProjectionReadinessPrefetch(SQLDB{DB: database}),
		AcceptedGen:                     refinalizeResetGatedAcceptedGen(database),
		Config: dependency.RepoDependencyProjectionRunnerConfig{
			LeaseOwner:            "refinalize-reset-lane-" + suffix,
			PollInterval:          time.Millisecond,
			LeaseTTL:              35 * time.Second,
			CycleTimeout:          2 * time.Second,
			GraphQuiescenceBudget: time.Millisecond,
			BatchLimit:            100,
			PartitionID:           partitionID,
			PartitionCount:        partitionCount,
		},
	}
}

type causalFenceEdgeWriter struct {
	mu       sync.Mutex
	retracts int
	writes   int
}

func (w *causalFenceEdgeWriter) RetractEdges(context.Context, string, []sharedintent.Row, string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.retracts++
	return nil
}

func (w *causalFenceEdgeWriter) WriteEdges(context.Context, string, []sharedintent.Row, string) (sharedintent.WriteReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes++
	return sharedintent.WriteReport{}, nil
}

func (w *causalFenceEdgeWriter) writeCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writes
}

func startCausalFenceRunner(ctx context.Context, t *testing.T, runner *dependency.RepoDependencyProjectionRunner) func() {
	t.Helper()
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- runner.Run(runCtx) }()
	return func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("run repo dependency projection: %v", err)
		}
	}
}

func waitForCausalFence(t *testing.T, ctx context.Context, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for !ready() {
		select {
		case <-time.After(10 * time.Millisecond):
		case <-deadline.C:
			t.Fatal("causal fence condition did not converge")
		case <-ctx.Done():
			t.Fatal("causal fence context expired")
		}
	}
}

func sharedIntentCompleted(t *testing.T, ctx context.Context, database *sql.DB, intentID string) bool {
	t.Helper()
	var completed bool
	if err := database.QueryRowContext(ctx, `SELECT completed_at IS NOT NULL FROM shared_projection_intents WHERE intent_id=$1`, intentID).Scan(&completed); err != nil {
		t.Fatalf("read shared intent completion: %v", err)
	}
	return completed
}
