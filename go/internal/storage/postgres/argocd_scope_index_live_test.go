// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Live proof for issue #11942. Runs against disposable PostgreSQL named by
// ESHU_POSTGRES_DSN (or ESHU_BACKFILL_BOUNDS_PROOF_DSN with
// ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1) inside an isolated schema.
package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"io"
	"log/slog"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type noFactRecordsFallbackQueryer struct {
	db.Queryer
	t *testing.T
}

func (q noFactRecordsFallbackQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if strings.Contains(strings.ToLower(query), "fact_records") || strings.Contains(strings.ToLower(query), "argoproj.io") {
		q.t.Fatalf("LoadArgoCDBearingPartitions must never query fact_records or argoproj.io in Stage 2A:\n%s", query)
	}
	return q.Queryer.QueryContext(ctx, query, args...)
}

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
	ctx, database := openArgoCDScopeIndexLiveDB(t)

	sqlDB := postgres.SQLDB{DB: database}
	ingStore := postgres.NewIngestionStore(sqlDB)
	ingStore.SkipRelationshipBackfill = true
	baseTime := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

	// 1. Seed the realistic skewed corpus (~8.6k facts, 2.1k scopes) plus 200
	// non-config filler repos (50 heavy x 100 facts = 5,000 filler content rows)
	// so Before/After EXPLAIN proves real speedup on realistic pages.
	argoCDSeedSkewedScopeFilterCorpus(t, ctx, database)
	heavyFillerParts, heavyFillerRepoIDs := seed11942FillerRepos(t, ctx, database, baseTime)

	// 2. Seed pre-existing generations (active, superseded, tombstoned, empty, non-prefixed) then backfill.
	argoCDSeed11918Partitions(t, ctx, database)
	// Add tombstoned matching generation, empty generation, config-only generation, non-prefixed config scope, and unindexed fallback generation.
	argoCDSeedLiveScopeGen(t, ctx, database, "git-repository-scope:repo-tombstone", "repository", "gen-tombstone", "active", sql.NullString{String: "gen-tombstone", Valid: true}, baseTime)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ('f-tomb-1', 'git-repository-scope:repo-tombstone', 'gen-tombstone', 'content', fact_domain_family('content'), 'f-tomb-1', 'git', 'f-tomb-1', $1, $1, true, '{"repo_id":"repo-tombstone","content_path":"deleted/app.yaml","content":"argoproj.io/v1alpha1"}'::jsonb)`, baseTime); err != nil {
		t.Fatalf("seed tombstone fact: %v", err)
	}
	argoCDSeedLiveScopeGen(t, ctx, database, "git-repository-scope:repo-empty", "repository", "gen-empty", "active", sql.NullString{String: "gen-empty", Valid: true}, baseTime)
	argoCDSeedLiveScopeGen(t, ctx, database, "git-repository-scope:repo-cfg-only", "repository", "gen-cfg-only", "active", sql.NullString{String: "gen-cfg-only", Valid: true}, baseTime)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('f-cfg-1', 'git-repository-scope:repo-cfg-only', 'gen-cfg-only', 'content', fact_domain_family('content'), 'f-cfg-1', 'git', 'f-cfg-1', $1, $1, '{"repo_id":"repo-cfg-only","content_path":"envs/prod/config.yml","content_body":"service: billing"}'::jsonb),
       ('f-cfg-2', 'git-repository-scope:repo-cfg-only', 'gen-cfg-only', 'file', fact_domain_family('file'), 'f-cfg-2', 'git', 'f-cfg-2', $1, $1, '{"repo_id":"repo-cfg-only","relative_path":"envs/stage/config.json"}'::jsonb)`, baseTime); err != nil {
		t.Fatalf("seed cfg-only facts: %v", err)
	}
	argoCDSeedLiveScopeGen(t, ctx, database, "synthetic-repo-nonprefixed", "repository", "gen-nonprefixed", "active", sql.NullString{String: "gen-nonprefixed", Valid: true}, baseTime)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('f-np-1', 'synthetic-repo-nonprefixed', 'gen-nonprefixed', 'content', fact_domain_family('content'), 'f-np-1', 'git', 'f-np-1', $1, $1, '{"repo_id":"repo-nonprefixed","content_path":"cfg/app.yaml"}'::jsonb)`, baseTime); err != nil {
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

	// 3. Seed UNINDEXED generations AFTER backfill (one ArgoCD-bearing, one plain non-ArgoCD)
	// so Stage 2A live proof verifies conservative fail-closed behavior (bearing=true for BOTH,
	// zero fact_records fallback SQL, conservative_unindexed telemetry) and strict JOIN exclusion
	// until BackfillArgoCDManifestScopeIndex converges them.
	argoCDSeedLiveScopeGen(t, ctx, database, "git-repository-scope:repo-unindexed-fallback", "repository", "gen-unindexed", "active", sql.NullString{String: "gen-unindexed", Valid: true}, baseTime)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('f-unidx-1', 'git-repository-scope:repo-unindexed-fallback', 'gen-unindexed', 'content', fact_domain_family('content'), 'f-unidx-1', 'git', 'f-unidx-1', $1, $1, '{"repo_id":"repo-unindexed-fallback","content_path":"gitops/appset.yaml","content":"apiVersion: argoproj.io/v1alpha1"}'::jsonb)`, baseTime); err != nil {
		t.Fatalf("seed unindexed fallback fact: %v", err)
	}
	argoCDSeedLiveScopeGen(t, ctx, database, "git-repository-scope:repo-unindexed-plain", "repository", "gen-unindexed-plain", "active", sql.NullString{String: "gen-unindexed-plain", Valid: true}, baseTime)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('f-unidx-plain', 'git-repository-scope:repo-unindexed-plain', 'gen-unindexed-plain', 'file', fact_domain_family('file'), 'f-unidx-plain', 'git', 'f-unidx-plain', $1, $1, '{"repo_id":"repo-unindexed-plain","relative_path":"src/main.go"}'::jsonb)`, baseTime); err != nil {
		t.Fatalf("seed unindexed plain fact: %v", err)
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
	argoCDAssertSymmetricExceptAllZero(t, ctx, database, "ArgoCDBearing(indexed+fallback vs legacy)",
		indexedBearingReadQuery, backfill.ListArgoCDBearingPartitionsQuery, sArr, gArr)

	allWithDeltas := append(append([]backfill.ScopeGenerationPartition(nil), nonDeltaCandidates...),
		backfill.ScopeGenerationPartition{ScopeID: "git-repository-scope:repo-delta-idxbase", GenerationID: "gen-dbase-2-delta"},
		backfill.ScopeGenerationPartition{ScopeID: "git-repository-scope:repo-delta-unidxbase", GenerationID: "gen-ubase-2-delta"},
		backfill.ScopeGenerationPartition{ScopeID: "git-repository-scope:repo-delta-plain", GenerationID: "gen-pbase-2-delta"},
	)
	sAll, gAll := toArrays(allWithDeltas)
	argoCDAssertSymmetricExceptAllZero(t, ctx, database, "ArgoCDBearing(all+deltas vs delta-effective oracle)",
		indexedBearingReadQuery, deltaEffectiveBearingOracleQuery, sAll, gAll)

	// Confirm Go LoadArgoCDBearingPartitions fails conservative (bearing=true) on unindexed
	// partitions (even non-ArgoCD ones!) with ZERO fact_records fallback queries and emits
	// conservative_unindexed telemetry.
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = meterProvider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(meterProvider.Meter("live-proof"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	probeWithUnindexed := append(append([]backfill.ScopeGenerationPartition(nil), allWithDeltas...),
		backfill.ScopeGenerationPartition{ScopeID: "git-repository-scope:repo-unindexed-plain", GenerationID: "gen-unindexed-plain"},
	)
	gotBearing, err := backfill.LoadArgoCDBearingPartitions(
		backfill.WithArgoCDScopeIndexInstruments(ctx, inst),
		noFactRecordsFallbackQueryer{Queryer: sqlDB, t: t},
		probeWithUnindexed,
	)
	if err != nil {
		t.Fatalf("LoadArgoCDBearingPartitions: %v", err)
	}
	for _, mustBear := range []backfill.ScopeGenerationPartition{
		{ScopeID: "git-repository-scope:repo-argo-url", GenerationID: "gen-argo-url"},
		{ScopeID: "git-repository-scope:repo-tombstone", GenerationID: "gen-tombstone"},
		{ScopeID: "git-repository-scope:repo-unindexed-fallback", GenerationID: "gen-unindexed"},
		{ScopeID: "git-repository-scope:repo-unindexed-plain", GenerationID: "gen-unindexed-plain"},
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

	// VerifyArgoCDManifestScopeIndexParity reports 0/0 drift across BOTH full
	// AND delta generations (#7797 base-resolution oracle).
	drift, err := backfill.VerifyArgoCDManifestScopeIndexParity(ctx, sqlDB, allWithDeltas, inst)
	if err != nil || len(drift.IndexOnly) != 0 || len(drift.LegacyOnly) != 0 {
		t.Fatalf("VerifyArgoCDManifestScopeIndexParity(allWithDeltas) = (%+v, %v), want 0/0 drift", drift, err)
	}

	// Generator config EXCEPT ALL = 0/0 across indexed active, superseded, tombstoned, empty, non-prefixed, filler, and delta repos.
	// Stage 2A uses strict JOIN argocd_manifest_scope_index (no LEFT JOIN fallback): unindexed rows are excluded until backfilled.
	indexedCfgRepos := array.StringArray{
		"repo-cfg-only", "repo-tombstone", "repo-empty",
		"repo-nonprefixed", "repo-argo-superseded", "repo-filler-000", "repo-filler-001",
		"repo-delta-idxbase", "repo-delta-unidxbase", "repo-delta-plain",
	}
	argoCDAssertSymmetricExceptAllZero(t, ctx, database, "ListArgoCDGeneratorConfigFactRecordsQuery(strict indexed vs legacy)",
		backfill.ListArgoCDGeneratorConfigFactRecordsQuery, legacy11942ArgoCDGeneratorConfigFactRecordsQuery, indexedCfgRepos)

	cfgLogs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler { return slog.NewTextHandler(w, nil) })
	cfgReposWithUnindexed := append(append([]string(nil), indexedCfgRepos...), "repo-unindexed-fallback")
	loadedCfg, err := backfill.LoadArgoCDGeneratorConfigFacts(backfill.WithArgoCDScopeIndexInstruments(ctx, inst), sqlDB, cfgReposWithUnindexed)
	if err != nil {
		t.Fatalf("LoadArgoCDGeneratorConfigFacts: %v", err)
	}
	gotCfgIDs := make([]string, 0, len(loadedCfg))
	for _, env := range loadedCfg {
		gotCfgIDs = append(gotCfgIDs, env.FactID)
	}
	wantCfgIDs := []string{"f-cfg-1", "f-cfg-2", "f-np-1", "f-tomb-1"}
	if !reflect.DeepEqual(gotCfgIDs, wantCfgIDs) {
		t.Fatalf("LoadArgoCDGeneratorConfigFacts IDs = %v, want %v (unindexed f-unidx-1 excluded by strict JOIN)", gotCfgIDs, wantCfgIDs)
	}
	// Verify Stage 2A telemetry and WARN log: bearing_probe recorded conservative_unindexed=2,
	// generator_config counted ONLY indexed partitions in index_hit, recorded conservative_unindexed=1
	// for repo-unindexed-fallback, and emitted the unindexed WARN log.
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	var cfgHits, cfgUnindexed, bearConservative int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_argocd_manifest_scope_index_lookups_total" {
				continue
			}
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, dp := range sum.DataPoints {
					op, _ := dp.Attributes.Value(attribute.Key("operation"))
					res, _ := dp.Attributes.Value(attribute.Key("result"))
					switch op.AsString() + ":" + res.AsString() {
					case "generator_config:index_hit":
						cfgHits += dp.Value
					case "generator_config:conservative_unindexed":
						cfgUnindexed += dp.Value
					case "bearing_probe:conservative_unindexed":
						bearConservative += dp.Value
					}
				}
			}
		}
	}
	if cfgHits != 12 || cfgUnindexed != 1 || bearConservative != 2 {
		t.Fatalf("telemetry generator_config index_hit=%d conservative_unindexed=%d bearing conservative_unindexed=%d, want 12, 1, 2", cfgHits, cfgUnindexed, bearConservative)
	}
	if gotLog := cfgLogs.String(); !strings.Contains(gotLog, "level=WARN") || !strings.Contains(gotLog, "argocd_manifest_scope_index_generator_config_unindexed") || !strings.Contains(gotLog, "unindexed_count=1") || !strings.Contains(gotLog, "indexed_candidate_count=12") {
		t.Fatalf("expected unindexed generator_config WARN log, got:\n%s", gotLog)
	}

	// 6. Same-corpus Before vs After EXPLAIN (ANALYZE, BUFFERS) + populated custom+generic plans.
	heavyS, heavyG := toArrays(heavyFillerParts)
	beforeBearStart := time.Now()
	beforeBearPlan := argoCDExplainBoundsShape(t, ctx, database, backfill.ListArgoCDBearingPartitionsQuery, heavyS, heavyG)
	beforeBearElapsed := time.Since(beforeBearStart)
	afterBearStart := time.Now()
	afterBearPlan := argoCDExplainBoundsShape(t, ctx, database, backfill.LookupArgoCDManifestScopeIndexQuery, heavyS, heavyG)
	afterBearElapsed := time.Since(afterBearStart)
	t.Logf("BEFORE ListArgoCDBearingPartitionsQuery (50 filler repos, 5000 facts, %s):\n%s", beforeBearElapsed, beforeBearPlan)
	t.Logf("AFTER  LookupArgoCDManifestScopeIndexQuery (50 filler repos, 5000 facts, %s):\n%s", afterBearElapsed, afterBearPlan)
	if err := checkArgoCDIndexedProbePlan(afterBearPlan); err != nil {
		t.Fatalf("AFTER bearing probe plan invalid: %v", err)
	}

	heavyCfgRepos := append(append([]string(nil), heavyFillerRepoIDs...), "repo-cfg-only")
	beforeCfgStart := time.Now()
	beforeCfgPlan := argoCDExplainBoundsShape(t, ctx, database, legacy11942ArgoCDGeneratorConfigFactRecordsFirstPageQuery, array.StringArray(heavyCfgRepos), 500)
	beforeCfgElapsed := time.Since(beforeCfgStart)
	afterCfgStart := time.Now()
	afterCfgPlan := argoCDExplainBoundsShape(t, ctx, database, backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery, array.StringArray(heavyCfgRepos), 500)
	afterCfgElapsed := time.Since(afterCfgStart)
	t.Logf("BEFORE legacy11942ArgoCDGeneratorConfigFactRecordsFirstPageQuery (50 filler + 1 cfg, %s):\n%s", beforeCfgElapsed, beforeCfgPlan)
	t.Logf("AFTER  ListArgoCDGeneratorConfigFactRecordsFirstPageQuery (50 filler + 1 cfg, %s):\n%s", afterCfgElapsed, afterCfgPlan)
	if err := checkArgoCDConfigNarrowedPlan(afterCfgPlan); err != nil {
		t.Fatalf("AFTER generator config plan invalid: %v", err)
	}

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	probeStart := time.Now()
	argoCDAssertPreparedPlans(t, ctx, conn, [][3]string{
		{
			"LookupArgoCDManifestScopeIndexQuery", backfill.LookupArgoCDManifestScopeIndexQuery,
			"ARRAY['git-repository-scope:repo-filler-000']::text[], ARRAY['gen-filler-000']::text[]",
		},
		{
			"LookupArgoCDGeneratorConfigScopeIndexCountsQuery", backfill.LookupArgoCDGeneratorConfigScopeIndexCountsQuery,
			"ARRAY['repo-filler-000', 'repo-filler-001', 'repo-cfg-only']::text[]",
		},
	}, checkArgoCDIndexedProbePlan)
	probeElapsed := time.Since(probeStart)
	t.Logf("EXPLAIN indexed probes (custom+generic on populated 2.4k index) completed in %s", probeElapsed)
	if probeElapsed > 100*time.Millisecond {
		t.Fatalf("indexed probes custom+generic took %s, want < 100ms", probeElapsed)
	}

	cfgPrepStart := time.Now()
	argoCDAssertPreparedPlans(t, ctx, conn, [][3]string{
		{
			"ListArgoCDGeneratorConfigFactRecordsFirstPageQuery",
			backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
			"ARRAY['repo-filler-000', 'repo-filler-001', 'repo-cfg-only']::text[], 500",
		},
		{
			"ListArgoCDGeneratorConfigFactRecordsCursorPageQuery",
			backfill.ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
			"ARRAY['repo-filler-000', 'repo-filler-001', 'repo-cfg-only']::text[], TIMESTAMPTZ '2026-11-01T00:00:00Z', 'f-0', 500",
		},
	}, checkArgoCDConfigNarrowedPlan)
	cfgPrepElapsed := time.Since(cfgPrepStart)
	t.Logf("EXPLAIN generator config FirstPage+CursorPage (custom+generic on populated 2.4k index) completed in %s", cfgPrepElapsed)
	if cfgPrepElapsed > 100*time.Millisecond {
		t.Fatalf("generator config custom+generic took %s, want < 100ms", cfgPrepElapsed)
	}

	// Verify (generation_id, scope_id) FK cascade index exists and is used.
	if idxCount := argoCDCountRows(t, ctx, database, `SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND tablename = 'argocd_manifest_scope_index' AND indexname = 'argocd_manifest_scope_index_generation_idx'`); idxCount != 1 {
		t.Fatalf("argocd_manifest_scope_index_generation_idx count = %d, want 1", idxCount)
	}
	proveArgoCDParitySampleCursorPlan(t, ctx, database, conn)

	// 7. Concurrent -race backfill proof over 20 newly unindexed generations:
	// FOR NO KEY UPDATE OF g SKIP LOCKED guarantees exact zero duplicate work.
	// First drain the intentional unindexed rows so only the 20 conc rows are unindexed.
	if n, err := backfill.BackfillArgoCDManifestScopeIndex(ctx, sqlDB, 10); err != nil || n != 3 {
		t.Fatalf("drain remaining unindexed rows (gen-unindexed + gen-unindexed-plain + gen-ubase-1) = (%d, %v), want (3, nil)", n, err)
	}
	for i := 0; i < 20; i++ {
		scopeID := fmt.Sprintf("git-repository-scope:repo-conc-%02d", i)
		genID := fmt.Sprintf("gen-conc-%02d", i)
		argoCDSeedLiveScopeGen(t, ctx, database, scopeID, "repository", genID, "active", sql.NullString{String: genID, Valid: true}, baseTime)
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
	if concTotal.Load() != 20 {
		t.Fatalf("concurrent backfill total_upserted = %d, want 20 (zero duplicate work)", concTotal.Load())
	}
	if got := argoCDCountRows(t, ctx, database, `SELECT count(*) FROM argocd_manifest_scope_index WHERE scope_id LIKE 'git-repository-scope:repo-conc-%'`); got != 20 {
		t.Fatalf("concurrent backfill indexed %d/20 rows", got)
	}
	if repeat, err := backfill.BackfillArgoCDManifestScopeIndex(ctx, sqlDB, 5); err != nil || repeat != 0 {
		t.Fatalf("post-concurrent backfill repeat = (%d, %v), want (0, nil)", repeat, err)
	}
	t.Logf("concurrent backfill workers completed cleanly (total_upserted=%d)", concTotal.Load())

	// 8. Monotonic conflict guard: concurrent backfill NEVER clobbers a pending retry's TRUE to FALSE.
	proveBackfillNeverClobbersPendingRetryTrue(t, ctx, database, baseTime)

	// 9. Maintainer RunOnce audits cleanly with 0/0 drift once caught up.
	maintainer := backfill.ArgoCDManifestScopeIndexMaintainer{DB: sqlDB, BatchLimit: 50, ParitySampleLimit: 32, Instruments: inst}
	report, err := maintainer.RunOnce(ctx)
	if err != nil || report.Backfilled != 0 || report.Audited == 0 || len(report.Drift.IndexOnly) != 0 || len(report.Drift.LegacyOnly) != 0 {
		t.Fatalf("ArgoCDManifestScopeIndexMaintainer.RunOnce = (%+v, %v), want backfilled=0 audited>0 drift=0/0", report, err)
	}

	t.Run("ParityTimeoutAndLeadershipRecovery", testArgoCDManifestScopeIndexParityTimeoutAndLeadershipRecoveryLive)
	t.Run("PoolOfOneLockSeparationNoDeadlock", testArgoCDManifestScopeIndexPoolOfOneLockSeparationLive)
}

type liveArgoCDSessionConn struct{ conn *sql.Conn }

func (c liveArgoCDSessionConn) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return c.conn.QueryContext(ctx, query, args...)
}

func (c liveArgoCDSessionConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(ctx, query, args...)
}

func (c liveArgoCDSessionConn) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := c.conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return postgres.SQLTx{Tx: tx}, nil
}

type realPGTimeoutInjectorDB struct {
	inner       postgres.SQLDB
	injectSleep func(query string, args []any) bool
	// wantTimeoutSQL is the exact SET LOCAL statement the maintainer must run
	// before any injected parity query.
	wantTimeoutSQL string
}

func (d realPGTimeoutInjectorDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.inner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &realPGTimeoutInjectorTx{Transaction: tx, injectSleep: d.injectSleep, wantTimeoutSQL: d.wantTimeoutSQL}, nil
}

func (d realPGTimeoutInjectorDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return d.inner.QueryContext(ctx, query, args...)
}

func (d realPGTimeoutInjectorDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.inner.ExecContext(ctx, query, args...)
}

type realPGTimeoutInjectorTx struct {
	db.Transaction
	injectSleep       func(query string, args []any) bool
	wantTimeoutSQL    string
	maintainerTimeout string
}

func (t *realPGTimeoutInjectorTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	res, err := t.Transaction.ExecContext(ctx, query, args...)
	if trimmed := strings.TrimSpace(query); err == nil && strings.HasPrefix(trimmed, "SET LOCAL statement_timeout") {
		t.maintainerTimeout = trimmed
	}
	return res, err
}

func (t *realPGTimeoutInjectorTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if t.injectSleep != nil && t.injectSleep(query, args) {
		if t.maintainerTimeout != t.wantTimeoutSQL {
			return nil, fmt.Errorf("parity audit transaction statement_timeout = %q, want %q before query", t.maintainerTimeout, t.wantTimeoutSQL)
		}
		// Tighten statement_timeout locally for the injected query only so real
		// parity queries keep the generous maintainer timeout while PG still
		// cancels this statement with SQLSTATE 57014.
		if _, err := t.Transaction.ExecContext(ctx, "SET LOCAL statement_timeout = '10ms'"); err != nil {
			return nil, err
		}
		if _, err := t.Transaction.ExecContext(ctx, "SELECT pg_sleep(0.5)"); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("injected pg_sleep completed without PostgreSQL statement_timeout")
	}
	return t.Transaction.QueryContext(ctx, query, args...)
}

// testArgoCDManifestScopeIndexParityTimeoutAndLeadershipRecoveryLive proves on
// live PG18 that a real SQLSTATE 57014 timeout on pooled m.DB never taints the
// session advisory lock connection, bisects 1-by-1 without wedging the cursor,
// and emits coverage_audit conservative_unindexed without reading fact_records.
func testArgoCDManifestScopeIndexParityTimeoutAndLeadershipRecoveryLive(t *testing.T) {
	ctx, database := openArgoCDScopeIndexLiveDB(t)
	sqlDB := postgres.SQLDB{DB: database}
	baseTime := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	for i := 1; i <= 4; i++ {
		scopeID := fmt.Sprintf("git-repository-scope:timeout-bisect-%d", i)
		genID := fmt.Sprintf("gen-tb-%d", i)
		argoCDSeedLiveScopeGen(t, ctx, database, scopeID, "repository", genID, "active", sql.NullString{String: genID, Valid: true}, baseTime)
	}
	if _, err := backfill.BackfillArgoCDManifestScopeIndex(ctx, sqlDB, 32); err != nil {
		t.Fatalf("BackfillArgoCDManifestScopeIndex initial drain: %v", err)
	}
	// Verify CountActiveUnindexedArgoCDPartitionsQuery executes in <5ms without reading fact_records.
	var planRaw strings.Builder
	var execMS float64
	planRows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+backfill.CountActiveUnindexedArgoCDPartitionsQuery)
	if err != nil {
		t.Fatalf("EXPLAIN CountActiveUnindexedArgoCDPartitionsQuery: %v", err)
	}
	for planRows.Next() {
		var line string
		if err := planRows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN: %v", err)
		}
		planRaw.WriteString(line)
		planRaw.WriteByte('\n')
		if strings.Contains(line, "Execution Time:") {
			_, _ = fmt.Sscanf(strings.TrimSpace(line), "Execution Time: %f ms", &execMS)
		}
	}
	_ = planRows.Close()
	if strings.Contains(strings.ToLower(planRaw.String()), "fact_records") {
		t.Fatalf("coverage audit plan touched fact_records:\n%s", planRaw.String())
	}
	if execMS > 5.0 {
		t.Fatalf("coverage audit exec=%.3fms > 5ms:\n%s", execMS, planRaw.String())
	}

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(mp.Meter("argocd-live-timeout"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	const lockKey = int64(9911942)
	const parityTimeout = 5 * time.Second
	pooledTimedOut := realPGTimeoutInjectorDB{
		inner:          sqlDB,
		wantTimeoutSQL: fmt.Sprintf("SET LOCAL statement_timeout = '%d'", parityTimeout.Milliseconds()),
		injectSleep: func(query string, args []any) bool {
			if query != backfill.ListArgoCDBearingPartitionsParityOracleQuery || len(args) == 0 {
				return false
			}
			scopes, ok := args[0].(array.StringArray)
			if !ok {
				return false
			}
			return len(scopes) > 1 || (len(scopes) == 1 && scopes[0] == "git-repository-scope:timeout-bisect-2")
		},
	}

	var advisoryHeldThenReleased bool
	maintainer := &backfill.ArgoCDManifestScopeIndexMaintainer{
		DB:                pooledTimedOut,
		BatchLimit:        32,
		ParitySampleLimit: 4,
		ParityTimeout:     parityTimeout,
		Instruments:       inst,
		TryLeadership: func(passCtx context.Context, fn func(context.Context, db.ExecQueryer) error) (bool, error) {
			conn, err := database.Conn(passCtx)
			if err != nil {
				return false, err
			}
			defer func() { _ = conn.Close() }()
			var acquired bool
			if err := conn.QueryRowContext(passCtx, "SELECT pg_try_advisory_lock($1)", lockKey).Scan(&acquired); err != nil || !acquired {
				return acquired, err
			}
			passErr := fn(passCtx, liveArgoCDSessionConn{conn: conn})
			var unlocked bool
			unlockErr := conn.QueryRowContext(context.Background(), "SELECT pg_advisory_unlock($1)", lockKey).Scan(&unlocked)
			if unlockErr != nil || !unlocked {
				return true, fmt.Errorf("advisory unlock failed after pass (passErr=%v): unlockErr=%v unlocked=%t", passErr, unlockErr, unlocked)
			}
			advisoryHeldThenReleased = true
			return true, passErr
		},
	}

	rep, err := maintainer.RunOnce(ctx)
	if err != nil {
		t.Fatalf("RunOnce with injected PG18 57014 timeout failed: %v", err)
	}
	if !advisoryHeldThenReleased {
		t.Fatal("advisory lock was not cleanly released after parity timeout")
	}
	if rep.Audited != 3 {
		t.Fatalf("rep.Audited = %d, want 3 (1 timed out, 3 verified)", rep.Audited)
	}

	// Verify another session can immediately acquire the advisory lock.
	var reacquired bool
	if err := database.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1) AND pg_advisory_unlock($1)", lockKey).Scan(&reacquired); err != nil || !reacquired {
		t.Fatalf("failed to reacquire advisory lock after pass: (%t, %v)", reacquired, err)
	}

	// Verify telemetry recorded both timeout (1) and success (3).
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var timeouts, successes uint64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "eshu_dp_argocd_manifest_scope_probe_duration_seconds" {
				if hist, ok := m.Data.(metricdata.Histogram[float64]); ok {
					for _, dp := range hist.DataPoints {
						op, _ := dp.Attributes.Value("operation")
						out, _ := dp.Attributes.Value("outcome")
						if op.AsString() == "parity_audit" && out.AsString() == "timeout" {
							timeouts += dp.Count
						} else if op.AsString() == "parity_audit" && out.AsString() == "success" {
							successes += dp.Count
						}
					}
				}
			}
		}
	}
	if timeouts != 1 || successes != 3 {
		t.Fatalf("parity_audit histogram counts timeout=%d success=%d, want 1/3", timeouts, successes)
	}
}

// testArgoCDManifestScopeIndexPoolOfOneLockSeparationLive proves on live PG18
// that setting MaxOpenConns=1 on m.DB never self-deadlocks when TryLeadership
// acquires the session advisory lock from a dedicated MaxOpenConns=1 lock pool
// (mirroring cmd/reducer's openArgoCDScopeIndexLockPool, #11942 F1).
func testArgoCDManifestScopeIndexPoolOfOneLockSeparationLive(t *testing.T) {
	ctx, database := openArgoCDScopeIndexLiveDB(t)
	var schema string
	if err := database.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatalf("read current_schema: %v", err)
	}
	rawDSN := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if rawDSN == "" {
		rawDSN = strings.TrimSpace(os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DSN"))
	}
	parsed, err := url.Parse(rawDSN)
	if err != nil {
		t.Fatalf("parse DSN: %v", err)
	}
	q := parsed.Query()
	q.Set("search_path", schema+",public")
	parsed.RawQuery = q.Encode()
	schemaDSN := parsed.String()

	baseTime := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	argoCDSeedLiveScopeGen(t, ctx, database, "git-repository-scope:pool-of-one", "repository", "gen-pool-1", "active", sql.NullString{String: "gen-pool-1", Valid: true}, baseTime)

	readPool, err := sql.Open("pgx", schemaDSN)
	if err != nil {
		t.Fatalf("open readPool: %v", err)
	}
	defer func() { _ = readPool.Close() }()
	readPool.SetMaxOpenConns(1)
	readPool.SetMaxIdleConns(1)

	lockPool, err := sql.Open("pgx", schemaDSN)
	if err != nil {
		t.Fatalf("open lockPool: %v", err)
	}
	defer func() { _ = lockPool.Close() }()
	lockPool.SetMaxOpenConns(1)
	lockPool.SetMaxIdleConns(0)

	const lockKey = int64(9911943)
	maintainer := &backfill.ArgoCDManifestScopeIndexMaintainer{
		DB:                postgres.SQLDB{DB: readPool},
		BatchLimit:        32,
		ParitySampleLimit: 4,
		TryLeadership: func(passCtx context.Context, fn func(context.Context, db.ExecQueryer) error) (bool, error) {
			conn, err := lockPool.Conn(passCtx)
			if err != nil {
				return false, err
			}
			defer func() { _ = conn.Close() }()
			var acquired bool
			if err := conn.QueryRowContext(passCtx, "SELECT pg_try_advisory_lock($1)", lockKey).Scan(&acquired); err != nil || !acquired {
				return acquired, err
			}
			passErr := fn(passCtx, liveArgoCDSessionConn{conn: conn})
			var unlocked bool
			if unlockErr := conn.QueryRowContext(context.Background(), "SELECT pg_advisory_unlock($1)", lockKey).Scan(&unlocked); unlockErr != nil || !unlocked {
				return true, fmt.Errorf("advisory unlock failed: unlockErr=%v unlocked=%t", unlockErr, unlocked)
			}
			return true, passErr
		},
	}

	passCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// Pass 1: backfills the unindexed row on lockPool while querying unindexed count on MaxOpenConns=1 readPool.
	rep1, err := maintainer.RunOnce(passCtx)
	if err != nil || rep1.Backfilled != 1 {
		t.Fatalf("pool-of-one backfill RunOnce = (%+v, %v), want Backfilled=1, err=nil", rep1, err)
	}
	// Pass 2: runs coverage audit + parity audit on MaxOpenConns=1 readPool while lockPool holds the session lock.
	rep2, err := maintainer.RunOnce(passCtx)
	if err != nil || rep2.Backfilled != 0 || rep2.Audited != 1 || len(rep2.Drift.IndexOnly) != 0 || len(rep2.Drift.LegacyOnly) != 0 {
		t.Fatalf("pool-of-one parity RunOnce = (%+v, %v), want Backfilled=0 Audited=1 Drift=0/0", rep2, err)
	}
}

// baselineSQLForTest returns the joined v1 baseline SQL (001+002+003).
// Wave 2A squash: tests that asserted on a single pre-squash migration
// file now assert on the final baseline shape instead.
func baselineSQLForTest() string {
	var sb strings.Builder
	for _, def := range migrations.BootstrapDefinitions() {
		sb.WriteString(def.SQL)
		sb.WriteByte('\n')
	}
	return sb.String()
}

// baselineStatementsForTest returns the non-PublicOnly baseline
// statements for exec fixtures that used to stitch minimal schemas from
// individual pre-squash migration files.
func baselineStatementsForTest() []string {
	var out []string
	for _, def := range migrations.BootstrapDefinitions() {
		if !def.PublicOnly {
			out = append(out, def.SQL)
		}
	}
	return out
}

type baselineTestExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func execBaselineForTest(ctx context.Context, exec baselineTestExecutor) error {
	for _, stmt := range baselineStatementsForTest() {
		if _, err := exec.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// containsSQLForTest is strings.Contains over case/whitespace-normalized
// SQL (baseline dump form differs from migration-era form in casing and
// line wrapping, which presence assertions should not pin).
func containsSQLForTest(s, substr string) bool {
	normalize := func(x string) string {
		return strings.Join(strings.Fields(strings.ToLower(x)), " ")
	}
	return strings.Contains(normalize(s), normalize(substr))
}
