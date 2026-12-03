// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Live proof for issue #11942. Runs only against the disposable PostgreSQL 18
// instance named by ESHU_BACKFILL_BOUNDS_PROOF_DSN with
// ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1.
package backfill_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11942 disposable PostgreSQL 18 proof that argocd_manifest_scope_index transactional population, delta-base inheritance (indexed and unindexed bases), resumable concurrent backfill, LoadArgoCDBearingPartitions indexed lookup + unindexed fallback, and LoadArgoCDGeneratorConfigFacts index narrowing achieve 0/0 EXCEPT ALL parity against legacy queries across active, superseded, tombstoned, empty, unindexed-fallback, and delta generations with sub-100ms EXPLAIN (ANALYZE, BUFFERS) plans under custom and generic plans; enrolled in live-postgres-readiness; wall time is logged, not gated
//eshu:readiness:env ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE ESHU_BACKFILL_BOUNDS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func commitLiveGen(
	t *testing.T,
	ctx context.Context,
	store postgres.IngestionStore,
	database *sql.DB,
	scopeID, repoID, genID, commitSHA string,
	isDelta bool,
	baselineSHA, unionBaseSHA string,
	at time.Time,
	activate bool,
	envelopes []facts.Envelope,
) {
	t.Helper()
	ch := make(chan facts.Envelope, len(envelopes))
	for _, env := range envelopes {
		ch <- env
	}
	close(ch)
	scopeVal := scope.IngestionScope{
		ScopeID:       scopeID,
		ScopeKind:     scope.KindRepository,
		SourceSystem:  "git",
		CollectorKind: scope.CollectorGit,
		PartitionKey:  repoID,
		Metadata:      map[string]string{"repo_id": repoID},
	}
	gen := scope.ScopeGeneration{
		GenerationID:            genID,
		ScopeID:                 scopeID,
		TriggerKind:             scope.TriggerKindSnapshot,
		SourceCommitSHA:         commitSHA,
		IsDelta:                 isDelta,
		DeltaBaselineCommitSHA:  baselineSHA,
		DeltaUnionBaseCommitSHA: unionBaseSHA,
		ObservedAt:              at,
		IngestedAt:              at,
		Status:                  scope.GenerationStatusPending,
	}
	if err := store.CommitScopeGeneration(ctx, scopeVal, gen, ch); err != nil {
		t.Fatalf("CommitScopeGeneration(%s/%s): %v", scopeID, genID, err)
	}
	if activate {
		if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND generation_id <> $2 AND status = 'active'`, scopeID, genID); err != nil {
			t.Fatalf("supersede prior active %s: %v", scopeID, err)
		}
		if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'active', activated_at = $2 WHERE generation_id = $1`, genID, at); err != nil {
			t.Fatalf("activate gen %s: %v", genID, err)
		}
		if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, genID, scopeID); err != nil {
			t.Fatalf("point active gen %s: %v", scopeID, err)
		}
	}
}

func TestArgoCDManifestScopeIndexLiveProof(t *testing.T) {
	dsn := backfillBoundsProofDSN(t)
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t, dsn, os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE"), 10*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		},
	)
	database.SetMaxOpenConns(8)
	database.SetMaxIdleConns(8)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	sqlDB := postgres.SQLDB{DB: database}
	ingStore := postgres.NewIngestionStore(sqlDB)
	ingStore.SkipRelationshipBackfill = true
	baseTime := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

	// 1. Seed the realistic skewed corpus (~8.6k facts, 2.1k scopes) plus 200
	// non-config filler repos so EXPLAIN proves index selectivity on realistic pages.
	seedSkewedScopeFilterCorpus(t, ctx, database)
	for i := 0; i < 200; i++ {
		repoID := fmt.Sprintf("repo-filler-%03d", i)
		scopeID := scope.GitRepositoryScopePrefix + repoID
		genID := fmt.Sprintf("gen-filler-%03d", i)
		seedLiveScopeGen(t, ctx, database, scopeID, "repository", genID, "active", sql.NullString{String: genID, Valid: true}, baseTime)
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'content', $1, 'git', $1, $4, $4, $5::jsonb)`,
			"f-fill-"+genID, scopeID, genID, baseTime,
			fmt.Sprintf(`{"repo_id":%q,"content_path":"src/main.go","content_body":"package main"}`, repoID)); err != nil {
			t.Fatalf("seed filler fact %d: %v", i, err)
		}
	}

	// 2. Seed pre-existing generations (active, superseded, tombstoned, empty, non-prefixed) then backfill.
	seed11918ArgoCDPartitions(t, ctx, database)
	// Add tombstoned matching generation, empty generation, config-only generation, non-prefixed config scope, and unindexed fallback generation.
	seedLiveScopeGen(t, ctx, database, "git-repository-scope:repo-tombstone", "repository", "gen-tombstone", "active", sql.NullString{String: "gen-tombstone", Valid: true}, baseTime)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ('f-tomb-1', 'git-repository-scope:repo-tombstone', 'gen-tombstone', 'content', 'f-tomb-1', 'git', 'f-tomb-1', $1, $1, true, '{"repo_id":"repo-tombstone","content_path":"deleted/app.yaml","content":"argoproj.io/v1alpha1"}'::jsonb)`, baseTime); err != nil {
		t.Fatalf("seed tombstone fact: %v", err)
	}
	seedLiveScopeGen(t, ctx, database, "git-repository-scope:repo-empty", "repository", "gen-empty", "active", sql.NullString{String: "gen-empty", Valid: true}, baseTime)
	seedLiveScopeGen(t, ctx, database, "git-repository-scope:repo-cfg-only", "repository", "gen-cfg-only", "active", sql.NullString{String: "gen-cfg-only", Valid: true}, baseTime)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('f-cfg-1', 'git-repository-scope:repo-cfg-only', 'gen-cfg-only', 'content', 'f-cfg-1', 'git', 'f-cfg-1', $1, $1, '{"repo_id":"repo-cfg-only","content_path":"envs/prod/config.yml","content_body":"service: billing"}'::jsonb),
       ('f-cfg-2', 'git-repository-scope:repo-cfg-only', 'gen-cfg-only', 'file', 'f-cfg-2', 'git', 'f-cfg-2', $1, $1, '{"repo_id":"repo-cfg-only","relative_path":"envs/stage/config.json"}'::jsonb)`, baseTime); err != nil {
		t.Fatalf("seed cfg-only facts: %v", err)
	}
	seedLiveScopeGen(t, ctx, database, "synthetic-repo-nonprefixed", "repository", "gen-nonprefixed", "active", sql.NullString{String: "gen-nonprefixed", Valid: true}, baseTime)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('f-np-1', 'synthetic-repo-nonprefixed', 'gen-nonprefixed', 'content', 'f-np-1', 'git', 'f-np-1', $1, $1, '{"repo_id":"repo-nonprefixed","content_path":"cfg/app.yaml"}'::jsonb)`, baseTime); err != nil {
		t.Fatalf("seed non-prefixed fact: %v", err)
	}

	// Resumable backfill in bounded batches until drained + idempotency re-check.
	var totalBackfilled int64
	batches := 0
	for {
		n, err := backfill.BackfillArgoCDManifestScopeIndex(ctx, sqlDB, 250)
		if err != nil {
			t.Fatalf("BackfillArgoCDManifestScopeIndex batch %d: %v", batches, err)
		}
		if n == 0 {
			break
		}
		if n > 250 {
			t.Fatalf("BackfillArgoCDManifestScopeIndex affected %d rows > limit 250", n)
		}
		totalBackfilled += n
		batches++
	}
	if totalBackfilled < 210 || batches < 5 {
		t.Fatalf("resumable backfill total=%d batches=%d, want >=210 rows across >=5 batches", totalBackfilled, batches)
	}
	if repeat, err := backfill.BackfillArgoCDManifestScopeIndex(ctx, sqlDB, 250); err != nil || repeat != 0 {
		t.Fatalf("idempotent backfill repeat = (%d, %v), want (0, nil)", repeat, err)
	}

	// 3. Seed an UNINDEXED fallback generation AFTER backfill so it stays absent from argocd_manifest_scope_index.
	seedLiveScopeGen(t, ctx, database, "git-repository-scope:repo-unindexed-fallback", "repository", "gen-unindexed", "active", sql.NullString{String: "gen-unindexed", Valid: true}, baseTime)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('f-unidx-1', 'git-repository-scope:repo-unindexed-fallback', 'gen-unindexed', 'content', 'f-unidx-1', 'git', 'f-unidx-1', $1, $1, '{"repo_id":"repo-unindexed-fallback","content_path":"gitops/appset.yaml","content":"apiVersion: argoproj.io/v1alpha1"}'::jsonb)`, baseTime); err != nil {
		t.Fatalf("seed unindexed fallback fact: %v", err)
	}

	// 4. Transactional commit + delta-base inheritance (indexed base, unindexed base, non-bearing delta, delta adding ArgoCD).
	commitLiveGen(t, ctx, ingStore, database, "git-repository-scope:repo-delta-idxbase", "repo-delta-idxbase", "gen-dbase-1", "sha-idx-base", false, "", "", baseTime, true, []facts.Envelope{
		{FactID: "f-db-repo", ScopeID: "git-repository-scope:repo-delta-idxbase", GenerationID: "gen-dbase-1", FactKind: "repository", StableFactKey: "repo:idxbase", ObservedAt: baseTime, SourceRef: facts.Ref{SourceSystem: "git", FactKey: "repo"}, Payload: map[string]any{"repo_id": "repo-delta-idxbase"}},
		{FactID: "f-db-argo", ScopeID: "git-repository-scope:repo-delta-idxbase", GenerationID: "gen-dbase-1", FactKind: "content", StableFactKey: "content:appset", ObservedAt: baseTime, SourceRef: facts.Ref{SourceSystem: "git", FactKey: "appset"}, Payload: map[string]any{"repo_id": "repo-delta-idxbase", "content_path": "apps/appset.yaml", "content": "apiVersion: argoproj.io/v1alpha1"}},
	})
	commitLiveGen(t, ctx, ingStore, database, "git-repository-scope:repo-delta-idxbase", "repo-delta-idxbase", "gen-dbase-2-delta", "sha-idx-head", true, "sha-idx-base", "sha-idx-base", baseTime.Add(time.Minute), true, []facts.Envelope{
		{FactID: "f-dd-repo", ScopeID: "git-repository-scope:repo-delta-idxbase", GenerationID: "gen-dbase-2-delta", FactKind: "repository", StableFactKey: "repo:idxbase", ObservedAt: baseTime.Add(time.Minute), SourceRef: facts.Ref{SourceSystem: "git", FactKey: "repo"}, Payload: map[string]any{"repo_id": "repo-delta-idxbase", "delta_generation": true, "changed_files": []any{"README.md"}}},
		{FactID: "f-dd-readme", ScopeID: "git-repository-scope:repo-delta-idxbase", GenerationID: "gen-dbase-2-delta", FactKind: "file", StableFactKey: "file:readme", ObservedAt: baseTime.Add(time.Minute), SourceRef: facts.Ref{SourceSystem: "git", FactKey: "readme"}, Payload: map[string]any{"repo_id": "repo-delta-idxbase", "relative_path": "README.md"}},
	})

	// Unindexed base full generation (rolling-upgrade case): commit full, delete its index row, then commit delta.
	commitLiveGen(t, ctx, ingStore, database, "git-repository-scope:repo-delta-unidxbase", "repo-delta-unidxbase", "gen-ubase-1", "sha-unidx-base", false, "", "", baseTime, true, []facts.Envelope{
		{FactID: "f-ub-repo", ScopeID: "git-repository-scope:repo-delta-unidxbase", GenerationID: "gen-ubase-1", FactKind: "repository", StableFactKey: "repo:ubase", ObservedAt: baseTime, SourceRef: facts.Ref{SourceSystem: "git", FactKey: "repo"}, Payload: map[string]any{"repo_id": "repo-delta-unidxbase"}},
		{FactID: "f-ub-argo", ScopeID: "git-repository-scope:repo-delta-unidxbase", GenerationID: "gen-ubase-1", FactKind: "content", StableFactKey: "content:appset", ObservedAt: baseTime, SourceRef: facts.Ref{SourceSystem: "git", FactKey: "appset"}, Payload: map[string]any{"repo_id": "repo-delta-unidxbase", "content_path": "deploy/appset.yml", "content": "apiVersion: argoproj.io/v1alpha1"}},
	})
	if _, err := database.ExecContext(ctx, `DELETE FROM argocd_manifest_scope_index WHERE scope_id = 'git-repository-scope:repo-delta-unidxbase' AND generation_id = 'gen-ubase-1'`); err != nil {
		t.Fatalf("simulate pre-backfill unindexed base: %v", err)
	}
	commitLiveGen(t, ctx, ingStore, database, "git-repository-scope:repo-delta-unidxbase", "repo-delta-unidxbase", "gen-ubase-2-delta", "sha-unidx-head", true, "sha-unidx-base", "sha-unidx-base", baseTime.Add(time.Minute), true, []facts.Envelope{
		{FactID: "f-ud-repo", ScopeID: "git-repository-scope:repo-delta-unidxbase", GenerationID: "gen-ubase-2-delta", FactKind: "repository", StableFactKey: "repo:ubase", ObservedAt: baseTime.Add(time.Minute), SourceRef: facts.Ref{SourceSystem: "git", FactKey: "repo"}, Payload: map[string]any{"repo_id": "repo-delta-unidxbase", "delta_generation": true, "changed_files": []any{"docs/notes.md"}}},
		{FactID: "f-ud-doc", ScopeID: "git-repository-scope:repo-delta-unidxbase", GenerationID: "gen-ubase-2-delta", FactKind: "file", StableFactKey: "file:notes", ObservedAt: baseTime.Add(time.Minute), SourceRef: facts.Ref{SourceSystem: "git", FactKey: "notes"}, Payload: map[string]any{"repo_id": "repo-delta-unidxbase", "relative_path": "docs/notes.md"}},
	})

	// Non-bearing delta over non-bearing base.
	commitLiveGen(t, ctx, ingStore, database, "git-repository-scope:repo-delta-plain", "repo-delta-plain", "gen-pbase-1", "sha-plain-base", false, "", "", baseTime, true, []facts.Envelope{
		{FactID: "f-pb-repo", ScopeID: "git-repository-scope:repo-delta-plain", GenerationID: "gen-pbase-1", FactKind: "repository", StableFactKey: "repo:plain", ObservedAt: baseTime, SourceRef: facts.Ref{SourceSystem: "git", FactKey: "repo"}, Payload: map[string]any{"repo_id": "repo-delta-plain"}},
		{FactID: "f-pb-go", ScopeID: "git-repository-scope:repo-delta-plain", GenerationID: "gen-pbase-1", FactKind: "file", StableFactKey: "file:go", ObservedAt: baseTime, SourceRef: facts.Ref{SourceSystem: "git", FactKey: "go"}, Payload: map[string]any{"repo_id": "repo-delta-plain", "relative_path": "main.go"}},
	})
	commitLiveGen(t, ctx, ingStore, database, "git-repository-scope:repo-delta-plain", "repo-delta-plain", "gen-pbase-2-delta", "sha-plain-head", true, "sha-plain-base", "sha-plain-base", baseTime.Add(time.Minute), true, []facts.Envelope{
		{FactID: "f-pd-repo", ScopeID: "git-repository-scope:repo-delta-plain", GenerationID: "gen-pbase-2-delta", FactKind: "repository", StableFactKey: "repo:plain", ObservedAt: baseTime.Add(time.Minute), SourceRef: facts.Ref{SourceSystem: "git", FactKey: "repo"}, Payload: map[string]any{"repo_id": "repo-delta-plain", "delta_generation": true, "changed_files": []any{"util.go"}}},
		{FactID: "f-pd-go", ScopeID: "git-repository-scope:repo-delta-plain", GenerationID: "gen-pbase-2-delta", FactKind: "file", StableFactKey: "file:util", ObservedAt: baseTime.Add(time.Minute), SourceRef: facts.Ref{SourceSystem: "git", FactKey: "util"}, Payload: map[string]any{"repo_id": "repo-delta-plain", "relative_path": "util.go"}},
	})

	if _, err := database.ExecContext(ctx, `ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_records; ANALYZE argocd_manifest_scope_index;`); err != nil {
		t.Fatalf("ANALYZE: %v", err)
	}

	// 5. EXCEPT ALL = 0/0 parity proofs.
	nonDeltaCandidates := []backfill.ScopeGenerationPartition{
		{ScopeID: "git-repository-scope:repo-argo-url", GenerationID: "gen-argo-url"},
		{ScopeID: "git-repository-scope:repo-argo-appset", GenerationID: "gen-argo-appset"},
		{ScopeID: "git-repository-scope:repo-argo-app", GenerationID: "gen-argo-app"},
		{ScopeID: "git-repository-scope:repo-argo-artifact", GenerationID: "gen-argo-artifact"},
		{ScopeID: "gcp:project:argo-gcp:relationship:global", GenerationID: "gen-argo-gcp"},
		{ScopeID: "git-repository-scope:repo-nonargo-empty", GenerationID: "gen-nonargo-empty"},
		{ScopeID: "git-repository-scope:repo-nonargo-scalar", GenerationID: "gen-nonargo-scalar"},
		{ScopeID: "git-repository-scope:repo-argo-superseded", GenerationID: "gen-argo-sup-v1"},
		{ScopeID: "git-repository-scope:repo-argo-superseded", GenerationID: "gen-argo-sup-v2"},
		{ScopeID: "git-repository-scope:repo-tombstone", GenerationID: "gen-tombstone"},
		{ScopeID: "git-repository-scope:repo-empty", GenerationID: "gen-empty"},
		{ScopeID: "git-repository-scope:repo-cfg-only", GenerationID: "gen-cfg-only"},
		{ScopeID: "git-repository-scope:repo-unindexed-fallback", GenerationID: "gen-unindexed"},
		{ScopeID: "git-repository-scope:repo-filler-000", GenerationID: "gen-filler-000"},
	}
	toArrays := func(parts []backfill.ScopeGenerationPartition) (array.StringArray, array.StringArray) {
		ss, gs := make([]string, 0, len(parts)), make([]string, 0, len(parts))
		for _, p := range parts {
			ss, gs = append(ss, p.ScopeID), append(gs, p.GenerationID)
		}
		return array.StringArray(ss), array.StringArray(gs)
	}
	sArr, gArr := toArrays(nonDeltaCandidates)
	assertSymmetricExceptAllZero(t, ctx, database, "ArgoCDBearing(indexed+fallback vs legacy)",
		indexedBearingReadQuery, backfill.ListArgoCDBearingPartitionsQuery, sArr, gArr)

	allWithDeltas := append(append([]backfill.ScopeGenerationPartition(nil), nonDeltaCandidates...),
		backfill.ScopeGenerationPartition{ScopeID: "git-repository-scope:repo-delta-idxbase", GenerationID: "gen-dbase-2-delta"},
		backfill.ScopeGenerationPartition{ScopeID: "git-repository-scope:repo-delta-unidxbase", GenerationID: "gen-ubase-2-delta"},
		backfill.ScopeGenerationPartition{ScopeID: "git-repository-scope:repo-delta-plain", GenerationID: "gen-pbase-2-delta"},
	)
	sAll, gAll := toArrays(allWithDeltas)
	assertSymmetricExceptAllZero(t, ctx, database, "ArgoCDBearing(all+deltas vs delta-effective oracle)",
		indexedBearingReadQuery, deltaEffectiveBearingOracleQuery, sAll, gAll)

	// Confirm Go LoadArgoCDBearingPartitions matches and skips legacy when all indexed.
	gotBearing, err := backfill.LoadArgoCDBearingPartitions(ctx, sqlDB, allWithDeltas)
	if err != nil {
		t.Fatalf("LoadArgoCDBearingPartitions: %v", err)
	}
	for _, mustBear := range []backfill.ScopeGenerationPartition{
		{ScopeID: "git-repository-scope:repo-argo-url", GenerationID: "gen-argo-url"},
		{ScopeID: "git-repository-scope:repo-tombstone", GenerationID: "gen-tombstone"},
		{ScopeID: "git-repository-scope:repo-unindexed-fallback", GenerationID: "gen-unindexed"},
		{ScopeID: "git-repository-scope:repo-delta-idxbase", GenerationID: "gen-dbase-2-delta"},
		{ScopeID: "git-repository-scope:repo-delta-unidxbase", GenerationID: "gen-ubase-2-delta"},
	} {
		if _, ok := gotBearing[mustBear]; !ok {
			t.Fatalf("LoadArgoCDBearingPartitions missing %v; got=%v", mustBear, gotBearing)
		}
	}
	for _, mustNotBear := range []backfill.ScopeGenerationPartition{
		{ScopeID: "git-repository-scope:repo-empty", GenerationID: "gen-empty"},
		{ScopeID: "git-repository-scope:repo-argo-superseded", GenerationID: "gen-argo-sup-v1"},
		{ScopeID: "git-repository-scope:repo-delta-plain", GenerationID: "gen-pbase-2-delta"},
	} {
		if _, ok := gotBearing[mustNotBear]; ok {
			t.Fatalf("LoadArgoCDBearingPartitions unexpectedly flagged %v", mustNotBear)
		}
	}

	// VerifyArgoCDManifestScopeIndexParity reports 0 drift on clean non-delta set.
	drift, err := backfill.VerifyArgoCDManifestScopeIndexParity(ctx, sqlDB, nonDeltaCandidates, nil)
	if err != nil || len(drift.IndexOnly) != 0 || len(drift.LegacyOnly) != 0 {
		t.Fatalf("VerifyArgoCDManifestScopeIndexParity = (%+v, %v), want 0/0 drift", drift, err)
	}

	// Generator config EXCEPT ALL = 0/0 across active, superseded, tombstoned, empty, unindexed, non-prefixed, filler, and delta repos.
	cfgRepos := array.StringArray{
		"repo-cfg-only", "repo-tombstone", "repo-empty", "repo-unindexed-fallback",
		"repo-nonprefixed", "repo-argo-superseded", "repo-filler-000", "repo-filler-001",
		"repo-delta-idxbase", "repo-delta-unidxbase", "repo-delta-plain",
	}
	assertSymmetricExceptAllZero(t, ctx, database, "ListArgoCDGeneratorConfigFactRecordsQuery(indexed vs legacy)",
		backfill.ListArgoCDGeneratorConfigFactRecordsQuery, legacy11942ArgoCDGeneratorConfigFactRecordsQuery, cfgRepos)

	loadedCfg, err := backfill.LoadArgoCDGeneratorConfigFacts(ctx, sqlDB, cfgRepos)
	if err != nil {
		t.Fatalf("LoadArgoCDGeneratorConfigFacts: %v", err)
	}
	gotCfgIDs := make([]string, 0, len(loadedCfg))
	for _, env := range loadedCfg {
		gotCfgIDs = append(gotCfgIDs, env.FactID)
	}
	wantCfgIDs := []string{"f-cfg-1", "f-cfg-2", "f-np-1", "f-tomb-1", "f-unidx-1"}
	if !reflect.DeepEqual(gotCfgIDs, wantCfgIDs) {
		t.Fatalf("LoadArgoCDGeneratorConfigFacts IDs = %v, want %v", gotCfgIDs, wantCfgIDs)
	}

	// 6. EXPLAIN (ANALYZE, BUFFERS) under both force_custom_plan and force_generic_plan (< 100ms).
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	checkIndexedProbePlan := func(plan string) error {
		if strings.Contains(plan, "fact_records") {
			return fmt.Errorf("indexed probe touched fact_records:\n%s", plan)
		}
		if !strings.Contains(plan, "argocd_manifest_scope_index") {
			return fmt.Errorf("indexed probe did not read argocd_manifest_scope_index:\n%s", plan)
		}
		return nil
	}
	probeStart := time.Now()
	assertPreparedPlans(t, ctx, conn, [][3]string{
		{
			"LookupArgoCDManifestScopeIndexQuery", backfill.LookupArgoCDManifestScopeIndexQuery,
			"ARRAY['git-repository-scope:repo-filler-000']::text[], ARRAY['gen-filler-000']::text[]",
		},
	}, checkIndexedProbePlan)
	probeElapsed := time.Since(probeStart)
	t.Logf("EXPLAIN LookupArgoCDManifestScopeIndexQuery (custom+generic) completed in %s", probeElapsed)
	if probeElapsed > 100*time.Millisecond {
		t.Fatalf("indexed probe custom+generic took %s, want < 100ms", probeElapsed)
	}

	cfgStart := time.Now()
	cfgPlan := explainBoundsShape(t, ctx, database,
		backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
		array.StringArray{"repo-filler-000", "repo-filler-001", "repo-cfg-only"}, 500)
	cfgElapsed := time.Since(cfgStart)
	t.Logf("EXPLAIN ListArgoCDGeneratorConfigFactRecordsFirstPageQuery (%s):\n%s", cfgElapsed, cfgPlan)
	if !strings.Contains(cfgPlan, "argocd_manifest_scope_index") {
		t.Fatalf("generator config plan did not consult argocd_manifest_scope_index:\n%s", cfgPlan)
	}
	if !strings.Contains(cfgPlan, "Index Scan using fact_records_scope_generation_idx") {
		t.Fatalf("generator config plan did not use fact_records_scope_generation_idx:\n%s", cfgPlan)
	}
	if strings.Contains(cfgPlan, "Seq Scan on fact_records") {
		t.Fatalf("generator config plan Seq Scanned fact_records:\n%s", cfgPlan)
	}
	if cfgElapsed > 100*time.Millisecond {
		t.Fatalf("generator config EXPLAIN took %s, want < 100ms", cfgElapsed)
	}

	// 7. Concurrent -race backfill proof over 20 newly unindexed generations.
	for i := 0; i < 20; i++ {
		scopeID := fmt.Sprintf("git-repository-scope:repo-conc-%02d", i)
		genID := fmt.Sprintf("gen-conc-%02d", i)
		seedLiveScopeGen(t, ctx, database, scopeID, "repository", genID, "active", sql.NullString{String: genID, Valid: true}, baseTime)
	}
	var wg sync.WaitGroup
	var concTotal atomic.Int64
	errCh := make(chan error, 4)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				n, err := backfill.BackfillArgoCDManifestScopeIndex(ctx, sqlDB, 5)
				if err != nil {
					errCh <- err
					return
				}
				if n == 0 {
					return
				}
				concTotal.Add(n)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent BackfillArgoCDManifestScopeIndex: %v", err)
	}
	if got := countRows(t, ctx, database, `SELECT count(*) FROM argocd_manifest_scope_index WHERE scope_id LIKE 'git-repository-scope:repo-conc-%'`); got != 20 {
		t.Fatalf("concurrent backfill indexed %d/20 rows", got)
	}
	if repeat, err := backfill.BackfillArgoCDManifestScopeIndex(ctx, sqlDB, 5); err != nil || repeat != 0 {
		t.Fatalf("post-concurrent backfill repeat = (%d, %v), want (0, nil)", repeat, err)
	}
	t.Logf("concurrent backfill workers completed cleanly (total_upserted=%d)", concTotal.Load())
}
