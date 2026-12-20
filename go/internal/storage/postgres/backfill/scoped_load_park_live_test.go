// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Live proof for issue #11536. It runs only against the disposable PostgreSQL
// named by ESHU_BACKFILL_BOUNDS_PROOF_DSN with
// ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1.
package backfill_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11536 disposable PostgreSQL 18 proof that the whole deferred pass parks one oversized (scope_id, generation_id) partition whose per-partition fact query dies on SQLSTATE 57014 (the 120s statement_timeout shape): the two healthy sibling scopes commit evidence and publish backward_evidence_committed readiness plus a partition memo row, the parked scope publishes neither, and a second pass with the timeout disarmed reconverges the parked scope (readiness and memo appear) without republishing it on partial facts; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE ESHU_BACKFILL_BOUNDS_PROOF_DSN

import (
	"context"
	"database/sql"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// parkProofDB wraps the real adapter and, while armed, fails exactly one
// scope's deferred per-partition fact query with SQLSTATE 57014 — the
// production shape of an oversized partition dying on its 120s
// statement_timeout guard. Every other statement reaches real Postgres,
// so readiness and memo rows are proven against durable state, not fakes.
type parkProofDB struct {
	inner     postgres.SQLDB
	parkScope string
	armed     atomic.Bool
}

// QueryContext delegates to the real database except for the armed
// oversized scope's partition query.
func (d *parkProofDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if d.armed.Load() && query == backfill.ListDeferredScopedRelationshipFactRecordsQuery &&
		len(args) > 2 && args[2] == d.parkScope {
		return nil, &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
	}
	return d.inner.QueryContext(ctx, query, args...)
}

// ExecContext delegates to the real database.
func (d *parkProofDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.inner.ExecContext(ctx, query, args...)
}

// Begin delegates to the real adapter's transaction beginner.
func (d *parkProofDB) Begin(ctx context.Context) (db.Transaction, error) {
	return d.inner.Begin(ctx)
}

// seedParkCorpus writes three repository scopes: two healthy siblings and
// one oversized scope carrying 3,000 content facts. Every scope's content
// references the next repository's name so evidence discovery has real
// cross-repo work in every direction.
func seedParkCorpus(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	at := time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC)
	scopes := []struct{ id, repo, gen, name, ref string }{
		{"git:scope-park-a", "repo-park-a", "gen-park-a", "park-alpha", "park-beta"},
		{"git:scope-park-b", "repo-park-b", "gen-park-b", "park-beta", "park-alpha"},
		{"git:scope-park-big", "repo-park-big", "gen-park-big", "park-big", "park-alpha"},
	}
	for _, scope := range scopes {
		if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'repository', 'git', $1, 'git', $2, $3, $3, 'active', $4)`,
			scope.id, scope.repo, at, scope.gen); err != nil {
			t.Fatalf("seed scope %s: %v", scope.id, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ($1, $2, 'snapshot', $3, $3, 'active')`,
			scope.gen, scope.id, at); err != nil {
			t.Fatalf("seed generation %s: %v", scope.gen, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'repository', fact_domain_family('repository'), $4, 'git', $4, $5, $5,
        jsonb_build_object('repo_id', $4::text, 'name', $6::text))`,
			"repo-fact-"+scope.repo, scope.id, scope.gen, scope.repo, at, scope.name); err != nil {
			t.Fatalf("seed repository fact %s: %v", scope.repo, err)
		}
	}
	// Index every partition as non-ArgoCD-bearing, as the production
	// maintainer does, so the memo write is not conservatively withheld
	// for an unindexed partition and the memo assertions below measure
	// the park, not the probe.
	if _, err := database.ExecContext(ctx, `
INSERT INTO argocd_manifest_scope_index (scope_id, generation_id, has_argocd_manifest, has_generator_config)
SELECT scope_id, generation_id, FALSE, FALSE FROM scope_generations
ON CONFLICT (scope_id, generation_id) DO NOTHING`); err != nil {
		t.Fatalf("seed argocd scope index: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'big-fact-' || LPAD(g::text, 6, '0'), 'git:scope-park-big', 'gen-park-big', 'content',
       fact_domain_family('content'),
       'big-stable-' || g, 'git', 'big-src-' || g, $1, $1,
       jsonb_build_object('repo_id', 'repo-park-big',
                          'content_path', 'svc.tf',
                          'content', 'module "x" { source = "./park-alpha" } # ' || g)
FROM generate_series(1, 3000) g`, at); err != nil {
		t.Fatalf("seed oversized scope facts: %v", err)
	}
	for _, scope := range scopes[:2] {
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'content', fact_domain_family('content'), $4, 'git', $4, $5, $5,
        jsonb_build_object('repo_id', $6::text, 'content_path', 'svc.tf',
                           'content', 'module "x" { source = "./' || $7::text || '" }'))`,
			"content-"+scope.repo, scope.id, scope.gen, "stable-"+scope.repo, at, scope.repo, scope.ref); err != nil {
			t.Fatalf("seed content fact %s: %v", scope.repo, err)
		}
	}
}

// parkPhaseAndMemo reports one partition's durable publication state.
func parkPhaseAndMemo(t *testing.T, ctx context.Context, database *sql.DB, scopeID, generationID string) (phase, memo bool) {
	t.Helper()
	if err := database.QueryRowContext(ctx, `
SELECT EXISTS (SELECT 1 FROM graph_projection_phase_state
WHERE scope_id = $1 AND generation_id = $2 AND keyspace = 'cross_repo_evidence'
  AND phase = 'backward_evidence_committed')`, scopeID, generationID).Scan(&phase); err != nil {
		t.Fatalf("read phase row %s/%s: %v", scopeID, generationID, err)
	}
	if err := database.QueryRowContext(ctx, `
SELECT EXISTS (SELECT 1 FROM deferred_backfill_partition_memo
WHERE scope_id = $1 AND generation_id = $2)`, scopeID, generationID).Scan(&memo); err != nil {
		t.Fatalf("read memo row %s/%s: %v", scopeID, generationID, err)
	}
	return phase, memo
}

// TestPerPartitionParkPublishesHealthySiblingsLive is the #11536 live
// proof on disposable PostgreSQL 18: pass one times out the oversized
// scope's partition query and must still publish both healthy siblings
// while the parked scope stays unpublished; pass two disarms the timeout
// and the parked scope reconverges.
func TestPerPartitionParkPublishesHealthySiblingsLive(t *testing.T) {
	dsn := backfillBoundsProofDSN(t)
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t, dsn, os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE"), 10*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		},
	)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	seedParkCorpus(t, ctx, database)
	wrapped := &parkProofDB{inner: postgres.SQLDB{DB: database}, parkScope: "git:scope-park-big"}
	wrapped.armed.Store(true)

	store := backfill.NewStore(wrapped)
	store.Beginner = wrapped
	store.Workers = 3
	store.LoadCatalog = backfill.LoadRepositoryCatalog
	store.LoadTerraformRemoteState = tfstate.PostgresTerraformBackendQuery{DB: wrapped}.LoadTerraformRemoteStateIndex
	store.NewEvidenceStore = func(tx db.Transaction) backfill.EvidenceStore {
		return postgres.NewRelationshipStore(tx)
	}
	store.NewPhaseStore = func(tx db.Transaction) backfill.PhaseStore {
		return postgres.NewTxGraphProjectionPhaseStateStore(tx)
	}

	start := time.Now()
	if _, err := store.RunAllRelationshipEvidence(ctx, nil, nil); err != nil {
		t.Fatalf("pass 1 RunAllRelationshipEvidence() error = %v, want nil (parked partition must not fail the pass)", err)
	}
	t.Logf("pass 1 (oversized scope timed out and parked) took %s", time.Since(start).Round(time.Millisecond))
	for _, healthy := range [][2]string{{"git:scope-park-a", "gen-park-a"}, {"git:scope-park-b", "gen-park-b"}} {
		phase, memo := parkPhaseAndMemo(t, ctx, database, healthy[0], healthy[1])
		if !phase || !memo {
			t.Fatalf("pass 1: healthy sibling %s phase=%v memo=%v, want both published", healthy[0], phase, memo)
		}
	}
	if phase, memo := parkPhaseAndMemo(t, ctx, database, "git:scope-park-big", "gen-park-big"); phase || memo {
		t.Fatalf("pass 1: parked scope phase=%v memo=%v, want neither published", phase, memo)
	}

	wrapped.armed.Store(false)
	start = time.Now()
	if _, err := store.RunAllRelationshipEvidence(ctx, nil, nil); err != nil {
		t.Fatalf("pass 2 RunAllRelationshipEvidence() error = %v, want nil", err)
	}
	t.Logf("pass 2 (timeout disarmed, parked scope reconverges) took %s", time.Since(start).Round(time.Millisecond))
	if phase, memo := parkPhaseAndMemo(t, ctx, database, "git:scope-park-big", "gen-park-big"); !phase || !memo {
		t.Fatalf("pass 2: formerly parked scope phase=%v memo=%v, want both published after reconvergence", phase, memo)
	}
}
