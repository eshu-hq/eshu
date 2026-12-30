// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7584 activation obligation repo_id collision loser retired inapplicable after one callback against exported backfill.ActiveRepositoryGenerationsQuery from the targeted package external proof, on the full bootstrap schema in an isolated disposable PostgreSQL schema
//eshu:readiness:env ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_TARGETED_MAINTENANCE_PROOF_DISPOSABLE ESHU_TARGETED_MAINTENANCE_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector"
	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/obligation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/activation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

// This external targeted-package proof checks the shipped active-repository
// read through backfill.ActiveRepositoryGenerationsQuery. A repo_id collision
// loser is retired inapplicable. The other activation live proofs remain in
// the activation package's external tests.

// TestActivationObligationInapplicableCollisionLoserLive (#7584):
// two repository scopes share one repo_id; the shipped active-repository read
// (DISTINCT ON repo_id) maps it to the newer scope only. The maintainer
// decides from that read: the loser gets obligation.ErrInapplicable and is
// retired after exactly one callback; the winner runs the control-arm pass
// and completes.
func TestActivationObligationInapplicableCollisionLoserLive(t *testing.T) {
	ctx, database := openActivationObligationProofDB(t, "activation_collision")
	store := pgingestion.NewIngestionStore(postgres.SQLDB{DB: database})
	store.SkipRelationshipBackfill = true
	queue := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: database}, "7584-collision-projector", time.Minute)
	for _, r := range []struct {
		scope, generation string
		later             time.Duration
	}{{"git:collision-loser", "gen-loser", 0}, {"git:collision-winner", "gen-winner", time.Hour}} {
		fact := testfixtures.ActivationRepositoryFact("fact-"+r.generation, r.scope, r.generation,
			"repo-shared", "https://github.com/acme/shared.git")
		fact.ObservedAt = fact.ObservedAt.Add(r.later)
		commitActivationRepository(t, ctx, store, fact, "repo-shared")
		work := claimActivationProjectorWork(t, ctx, queue, r.scope, r.generation)
		if err := queue.Ack(ctx, work, projectorruntime.Result{}); err != nil {
			t.Fatal(err)
		}
	}
	maintainer := &countingActivationMaintainer{decide: func(ctx context.Context, work obligation.Obligation) error {
		mapped, err := shippedReadMapsGeneration(ctx, database, work.ScopeID, work.GenerationID)
		if err != nil {
			return err
		}
		if !mapped {
			return fmt.Errorf("owed partition %s/%s: %w", work.ScopeID, work.GenerationID, obligation.ErrInapplicable)
		}
		return pgingestion.NewIngestionStore(postgres.SQLDB{DB: database}).RunDeferredRelationshipMaintenance(ctx, nil, nil)
	}}
	runner := newLiveActivationRunner(database, maintainer, 300*time.Millisecond)
	if _, err := runner.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	testfixtures.AssertObligationStateToken(t, ctx, database, "git:collision-loser", "gen-loser", "inapplicable", 1)
	testfixtures.AssertObligationStateToken(t, ctx, database, "git:collision-winner", "gen-winner", "completed", 1)
	time.Sleep(450 * time.Millisecond)
	if _, err := runner.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := maintainer.callsFor("gen-loser"); got != 1 {
		t.Fatalf("maintenance callbacks for the collision loser = %d, want exactly 1", got)
	}
	testfixtures.AssertObligationStateToken(t, ctx, database, "git:collision-loser", "gen-loser", "inapplicable", 1)
}

// shippedReadMapsGeneration reports whether the shipped active-repository read
// maps any repository to the exact scope generation.
func shippedReadMapsGeneration(ctx context.Context, database *sql.DB, scopeID, generationID string) (bool, error) {
	rows, err := database.QueryContext(ctx, backfill.ActiveRepositoryGenerationsQuery)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var repoID, s, g string
		if err := rows.Scan(&repoID, &s, &g); err != nil {
			return false, err
		}
		if s == scopeID && g == generationID {
			return true, nil
		}
	}
	return false, rows.Err()
}

// openActivationObligationProofDB opens a disposable database with the full
// production bootstrap applied. Every activation obligation proof drives real
// queue Claims, so it must never share a database (#7479).
func openActivationObligationProofDB(t *testing.T, prefix string) (context.Context, *sql.DB) {
	t.Helper()
	if os.Getenv("ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE") != "1" {
		t.Skip("set ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE=1 for disposable PostgreSQL proof")
	}
	dsn := testfixtures.DSNForDeferredPartitionMemoProof(t)
	database := openIsolatedBootstrapSchema(t, dsn, os.Getenv("ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE"), prefix)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)
	return ctx, database
}

func commitActivationRepository(t *testing.T, ctx context.Context, store pgingestion.IngestionStore,
	envelope facts.Envelope, repoID string,
) {
	t.Helper()
	now := envelope.ObservedAt.Add(time.Minute)
	if err := store.CommitScopeGeneration(ctx,
		testfixtures.CatalogScope(envelope.ScopeID, repoID),
		testfixtures.CatalogGeneration(envelope.ScopeID, envelope.GenerationID, now),
		testfixtures.FactChannel([]facts.Envelope{envelope})); err != nil {
		t.Fatalf("repository CommitScopeGeneration: %v", err)
	}
}

// claimActivationProjectorWork claims through the same queue (and therefore
// the same lease owner) the caller later Acks with; Ack fences on the owner.
func claimActivationProjectorWork(t *testing.T, ctx context.Context, queue projectorqueue.ProjectorQueue,
	wantScope, wantGeneration string,
) projector.ScopeGenerationWork {
	t.Helper()
	work, ok, err := queue.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("Claim: ok=%v err=%v", ok, err)
	}
	if work.Scope.ScopeID != wantScope || work.Generation.GenerationID != wantGeneration {
		t.Fatalf("Claim = %s/%s, want %s/%s", work.Scope.ScopeID,
			work.Generation.GenerationID, wantScope, wantGeneration)
	}
	return work
}

type countingActivationMaintainer struct {
	decide func(context.Context, obligation.Obligation) error
	calls  map[string]int
}

func (m *countingActivationMaintainer) MaintainActivation(ctx context.Context, work obligation.Obligation) error {
	if m.calls == nil {
		m.calls = map[string]int{}
	}
	m.calls[work.GenerationID]++
	if m.decide == nil {
		return nil
	}
	return m.decide(ctx, work)
}

func (m *countingActivationMaintainer) callsFor(generationID string) int {
	return m.calls[generationID]
}

func newLiveActivationRunner(database *sql.DB, maintainer obligation.Maintainer, lease time.Duration) *obligation.Runner {
	return &obligation.Runner{
		Store:      activation.RunnerStore{Store: activation.NewStore(postgres.SQLDB{DB: database})},
		Maintainer: maintainer,
		Config:     obligation.Config{Owner: "7584-terminal-consumer", Lease: lease},
	}
}
