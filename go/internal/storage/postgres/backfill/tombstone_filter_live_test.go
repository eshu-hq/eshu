// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Live proof for issue #10822 S2b. It runs only against the disposable
// PostgreSQL named by ESHU_BACKFILL_BOUNDS_PROOF_DSN with
// ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1.
package backfill_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10822 S2b disposable PostgreSQL 18 proof that a repository with an open repository_retirements tombstone (readmitted_at IS NULL) is excluded from deferred-backfill partition enumeration, active-generation selection, and per-partition fact loads, that a re-admitted repository (readmitted_at IS NOT NULL) and non-retired siblings flow normally, and that the open-tombstone anti-join is served by repository_retirements_open_repo_idx with no Seq Scan on repository_retirements; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE ESHU_BACKFILL_BOUNDS_PROOF_DSN

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	scopestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/scope"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func seedTombstoneCorpus(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	at := time.Date(2026, time.November, 3, 0, 0, 0, 0, time.UTC)
	exec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
	}
	for _, repo := range []string{"repo-retired-repoarm-z1", "repo-retired-scopearm-z1", "repo-readmitted-z2", "repo-sibling-z3", "repo-target-zz"} {
		scopeID := "git-repository-scope:" + repo
		genID := "gen-" + repo
		exec("scope "+repo, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', $4)`, scopeID, repo, at, genID)
		exec("gen "+repo, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ($1, $2, 'snapshot', $3, $3, 'active')`, genID, scopeID, at)
		exec("repository fact "+repo, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'repository', fact_domain_family('repository'), $1, 'git', $1, $4, $4,
        jsonb_build_object('repo_id', $5::text, 'name', $5::text))`,
			"fact-repo-"+repo, scopeID, genID, at, repo)
		exec("content fact "+repo, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'content', fact_domain_family('content'), $1, 'git', $1, $4, $4,
        jsonb_build_object('repo_id', $5::text, 'artifact_type', 'terraform',
                           'content_path', 'main.tf',
                           'content_body', 'module "x" { source = "payments-target-anchor" }'))`,
			"fact-content-"+repo, scopeID, genID, at, repo)
		exec("argocd config fact "+repo, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'content', fact_domain_family('content'), $1, 'git', $1, $4, $4,
        jsonb_build_object('repo_id', $5::text, 'artifact_type', 'yaml',
                           'content_path', 'services/demo/config.yaml',
                           'content_body', 'service: demo'))`,
			"fact-argocd-cfg-"+repo, scopeID, genID, at, repo)
		exec("argocd scope index "+repo, `
INSERT INTO argocd_manifest_scope_index (scope_id, generation_id, has_argocd_manifest, has_generator_config, updated_at)
VALUES ($1, $2, FALSE, TRUE, $3)`, scopeID, genID, at)
	}
	// Distinct open tombstones isolating each anti-join arm:
	// - rr-retired-repoarm matches ONLY retirement.repo_id = scope.partition_key
	//   (different retirement.scope_id).
	// - rr-retired-scopearm matches ONLY retirement.scope_id = scope.scope_id
	//   (different retirement.repo_id).
	// Closed (re-admitted) tombstone for repo-readmitted-z2.
	exec("tombstones", `
INSERT INTO repository_retirements
    (retirement_id, repo_id, scope_id, state, phase, reason_code, reason_hash,
     actor_class, actor_id_hash, idempotency_key_hash, scope_id_hash,
     generation_ids_hash, requested_at, updated_at, readmitted_at)
VALUES ('rr-retired-repoarm', 'repo-retired-repoarm-z1', 'git-repository-scope:other-scope-only',
        'pending', 'fenced', 'operator_retired', 'h1a', 'operator', '', 'k1a', '', '', $1, $1, NULL),
       ('rr-retired-scopearm', 'other-repo-only', 'git-repository-scope:repo-retired-scopearm-z1',
        'pending', 'fenced', 'operator_retired', 'h1b', 'operator', '', 'k1b', '', '', $1, $1, NULL),
       ('rr-readmitted', 'repo-readmitted-z2', 'git-repository-scope:repo-readmitted-z2',
        'complete', 'done', 'operator_retired', 'h2', 'operator', '', 'k2', '', '', $1, $1, $1)`, at)
	// Retirement bulk at fleet scale so the planner's index choice is
	// cost-driven, not a tie-break: 4,000 re-admitted history rows plus
	// 20,000 open rows (for repositories with no scope in this corpus, so
	// they cannot perturb the partition assertions) carrying realistic
	// 64-char idempotency hashes. At that scale
	// repository_retirements_open_repo_idx is several times smaller than
	// its twin repository_retirements_idempotency_idx — both partial on
	// readmitted_at IS NULL with repo_id leading — so a correct
	// anti-join is served by the open-repo index on cost alone.
	exec("tombstone history", `
INSERT INTO repository_retirements
    (retirement_id, repo_id, scope_id, state, phase, reason_code, reason_hash,
     actor_class, actor_id_hash, idempotency_key_hash, scope_id_hash,
     generation_ids_hash, requested_at, updated_at, readmitted_at)
SELECT 'rr-hist-' || g, 'repo-hist-' || g, 'git-repository-scope:repo-hist-' || g,
       'complete', 'done', 'operator_retired', 'hh', 'operator', '', 'kh-' || g, '', '', $1, $1, $1
FROM generate_series(1, 4000) g`, at)
	exec("tombstone open bulk", `
INSERT INTO repository_retirements
    (retirement_id, repo_id, scope_id, state, phase, reason_code, reason_hash,
     actor_class, actor_id_hash, idempotency_key_hash, scope_id_hash,
     generation_ids_hash, requested_at, updated_at, readmitted_at)
SELECT 'rr-open-' || g, 'repo-open-' || g, 'git-repository-scope:repo-open-' || g,
       'pending', 'fenced', 'operator_retired', 'hh', 'operator', '',
       md5(g::text) || md5((g + 7)::text), '', '', $1, $1, NULL
FROM generate_series(1, 20000) g`, at)
	exec("analyze", `ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_records; ANALYZE argocd_manifest_scope_index; ANALYZE repository_retirements;`)
}

func deferredFactIDs(t *testing.T, ctx context.Context, database *sql.DB, scopeID, genID string) []string {
	t.Helper()
	catalog := []relationships.CatalogEntry{
		{RepoID: "repo-target-zz", Aliases: []string{"repo-target-zz", "payments-target-anchor"}},
		{RepoID: "repo-retired-repoarm-z1", Aliases: []string{"repo-retired-repoarm-z1"}},
		{RepoID: "repo-retired-scopearm-z1", Aliases: []string{"repo-retired-scopearm-z1"}},
		{RepoID: "repo-readmitted-z2", Aliases: []string{"repo-readmitted-z2"}},
		{RepoID: "repo-sibling-z3", Aliases: []string{"repo-sibling-z3"}},
	}
	params, ok := backfill.BuildDeferredScopedFactQueryParams(catalog)
	if !ok {
		t.Fatal("BuildDeferredScopedFactQueryParams returned ok=false")
	}
	ownRepoID := scopestore.RepoIDFromScopeID(scopeID)
	regex, regexOK := backfill.BuildDeferredRepoIDRegex([]string(params.RepoIDValues), ownRepoID)
	var regexParam sql.NullString
	if regexOK {
		regexParam = sql.NullString{String: regex, Valid: true}
	}
	rows, err := database.QueryContext(ctx, backfill.ListDeferredScopedRelationshipFactRecordsQuery,
		params.NonRepoIDLike, params.RepoIDValues, scopeID, genID, regexParam, ownRepoID,
		backfill.DeferredRepoIDReferenceKeys(params.RepoIDValues, params.RepoIDReferenceKey),
		params.NonRepoIDRawAnchors)
	if err != nil {
		t.Fatalf("deferred fact load %s/%s: %v", scopeID, genID, err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		env, err := backfill.ScanFactEnvelope(rows)
		if err != nil {
			t.Fatalf("scan deferred fact: %v", err)
		}
		ids = append(ids, env.FactID)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("deferred fact rows: %v", err)
	}
	return ids
}

func TestBackfillOpenTombstoneSourceFilterLiveProof(t *testing.T) {
	dsn := backfillBoundsProofDSN(t)
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t, dsn, os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE"), 10*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		},
	)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	seedTombstoneCorpus(t, ctx, database)
	sqlDB := postgres.SQLDB{DB: database}

	// 1. Partition enumeration excludes the open tombstone, keeps the
	// re-admitted repository and the non-retired sibling.
	partitions, err := backfill.LoadActiveScopeGenerationPartitions(ctx, sqlDB)
	if err != nil {
		t.Fatalf("LoadActiveScopeGenerationPartitions: %v", err)
	}
	partitionScopes := map[string]bool{}
	for _, p := range partitions {
		partitionScopes[p.ScopeID] = true
	}
	for _, excluded := range []string{"git-repository-scope:repo-retired-repoarm-z1", "git-repository-scope:repo-retired-scopearm-z1"} {
		if partitionScopes[excluded] {
			t.Fatalf("open-tombstone repository %s leaked into partitions: %v", excluded, partitions)
		}
	}
	for _, want := range []string{"git-repository-scope:repo-readmitted-z2", "git-repository-scope:repo-sibling-z3"} {
		if !partitionScopes[want] {
			t.Fatalf("partition %s missing, want present: %v", want, partitions)
		}
	}

	// 2. Active-generation selection (the under-lock write re-read) matches
	// both isolated arms.
	gens, err := backfill.LoadActiveRepositoryGenerations(ctx, sqlDB)
	if err != nil {
		t.Fatalf("LoadActiveRepositoryGenerations: %v", err)
	}
	for _, excluded := range []string{"repo-retired-repoarm-z1", "repo-retired-scopearm-z1"} {
		if _, leaked := gens[excluded]; leaked {
			t.Fatalf("open-tombstone repository %s leaked into active generations: %v", excluded, gens)
		}
	}
	for _, want := range []string{"repo-readmitted-z2", "repo-sibling-z3", "repo-target-zz"} {
		if _, ok := gens[want]; !ok {
			t.Fatalf("active generation %s missing, want present: %v", want, gens)
		}
	}

	// 3. Per-partition fact loads: both tombstoned partitions (repo_id arm
	// and scope_id arm independently) yield zero facts, while re-admitted
	// and sibling partitions yield theirs.
	for _, excluded := range []string{"repo-retired-repoarm-z1", "repo-retired-scopearm-z1"} {
		if got := deferredFactIDs(t, ctx, database, "git-repository-scope:"+excluded, "gen-"+excluded); len(got) != 0 {
			t.Fatalf("open-tombstone partition %s loaded facts %v, want none", excluded, got)
		}
	}
	for _, repo := range []string{"repo-readmitted-z2", "repo-sibling-z3"} {
		got := deferredFactIDs(t, ctx, database, "git-repository-scope:"+repo, "gen-"+repo)
		if len(got) != 1 || got[0] != "fact-content-"+repo {
			t.Fatalf("%s deferred facts = %v, want [fact-content-%s]", repo, got, repo)
		}
	}

	// 3b. Phase-two ArgoCD generator config reload: excludes both isolated
	// open-tombstone repos while loading re-admitted and sibling config facts.
	cfgFacts, err := backfill.LoadArgoCDGeneratorConfigFacts(ctx, sqlDB, []string{
		"repo-retired-repoarm-z1",
		"repo-retired-scopearm-z1",
		"repo-readmitted-z2",
		"repo-sibling-z3",
	})
	if err != nil {
		t.Fatalf("LoadArgoCDGeneratorConfigFacts: %v", err)
	}
	cfgFactIDs := map[string]bool{}
	for _, f := range cfgFacts {
		cfgFactIDs[f.FactID] = true
	}
	for _, excluded := range []string{"fact-argocd-cfg-repo-retired-repoarm-z1", "fact-argocd-cfg-repo-retired-scopearm-z1"} {
		if cfgFactIDs[excluded] {
			t.Fatalf("open-tombstone ArgoCD config fact %s leaked into phase-two reload: %v", excluded, cfgFactIDs)
		}
	}
	for _, want := range []string{"fact-argocd-cfg-repo-readmitted-z2", "fact-argocd-cfg-repo-sibling-z3"} {
		if !cfgFactIDs[want] {
			t.Fatalf("ArgoCD config fact %s missing from phase-two reload: %v", want, cfgFactIDs)
		}
	}

	// 4. Plan proof: at the seeded fleet scale the anti-join is served by
	// repository_retirements_open_repo_idx with no Seq Scan on
	// repository_retirements. The #11918 plan-shape guards at production
	// scale stay owned by TestBackfillMemoProbeAndAdvisoryLockStallLiveProof
	// and TestBackfillScopeKindFilterAndArgoCDConfigScopeLiveProof.
	partPlan := explainBoundsShape(t, ctx, database, backfill.ActiveScopeGenerationPartitionsQuery)
	t.Logf("ActiveScopeGenerationPartitionsQuery plan:\n%s", partPlan)
	if strings.Contains(partPlan, "Seq Scan on repository_retirements") {
		t.Fatalf("partition plan Seq Scans repository_retirements:\n%s", partPlan)
	}
	if !strings.Contains(partPlan, "repository_retirements_open_repo_idx") {
		t.Fatalf("partition plan does not use repository_retirements_open_repo_idx:\n%s", partPlan)
	}
	repoPlan := explainBoundsShape(t, ctx, database, backfill.ActiveRepositoryGenerationsQuery)
	t.Logf("ActiveRepositoryGenerationsQuery plan:\n%s", repoPlan)
	if strings.Contains(repoPlan, "Seq Scan on repository_retirements") {
		t.Fatalf("active-generations plan Seq Scans repository_retirements:\n%s", repoPlan)
	}
	if !strings.Contains(repoPlan, "repository_retirements_open_repo_idx") {
		t.Fatalf("active-generations plan does not use repository_retirements_open_repo_idx:\n%s", repoPlan)
	}
	cfgPlan := explainBoundsShape(t, ctx, database, backfill.ListArgoCDGeneratorConfigFactRecordsQuery,
		array.StringArray{"repo-retired-repoarm-z1", "repo-retired-scopearm-z1", "repo-readmitted-z2", "repo-sibling-z3"})
	t.Logf("ListArgoCDGeneratorConfigFactRecordsQuery plan:\n%s", cfgPlan)
	if strings.Contains(cfgPlan, "Seq Scan on repository_retirements") {
		t.Fatalf("argocd-config plan Seq Scans repository_retirements:\n%s", cfgPlan)
	}
	if !strings.Contains(cfgPlan, "repository_retirements_open_repo_idx") {
		t.Fatalf("argocd-config plan does not use repository_retirements_open_repo_idx:\n%s", cfgPlan)
	}
}
