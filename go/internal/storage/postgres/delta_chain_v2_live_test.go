// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason Incremental Indexing v2 disposable PostgreSQL 18 proof for cycle-safe incremental delta chains (F->D1->D2 revert/delete parity across all 9 Postgres readers, commit-SHA cycle F(A)->D1(B)->D2(A)->D3(C), over-depth/pruned refusal, unfenced incremental filesystem chain, retention clock-skew protection across all 3 retention queries, O(changed) projector fast-path equivalence including PurgeEntities and delete-only deltas, and concurrent multi-worker contention)
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE ESHU_GENERATION_RETENTION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	searchdocs "github.com/eshu-hq/eshu/go/internal/search/docs"
	"github.com/eshu-hq/eshu/go/internal/status/changedsince"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	contentstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/content"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltaunion"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/search"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
	testdeltaunion "github.com/eshu-hq/eshu/go/internal/testutil/deltaunion"
)

func assembleDeltaUnionExpectationsForTest(snapshot deltaunion.ActiveSnapshot) []testdeltaunion.Expectation {
	rows := make([]testdeltaunion.ActiveRow, len(snapshot.Rows))
	for i, row := range snapshot.Rows {
		rows[i] = testdeltaunion.ActiveRow(row)
	}
	deltas := make(map[string]testdeltaunion.DeltaPaths, len(snapshot.Deltas))
	for scopeID, paths := range snapshot.Deltas {
		var chain []testdeltaunion.ChainLink
		if len(paths.Chain) > 0 {
			chain = make([]testdeltaunion.ChainLink, len(paths.Chain))
			for i, link := range paths.Chain {
				chain[i] = testdeltaunion.ChainLink(link)
			}
		}
		deltas[scopeID] = testdeltaunion.DeltaPaths{
			BaselineCommit: paths.BaselineCommit,
			Changed:        paths.Changed,
			Deleted:        paths.Deleted,
			Chain:          chain,
		}
	}
	return testdeltaunion.AssembleExpectations(rows, deltas)
}

func seedV2ScopeAndGeneration(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID, repoID, genID string,
	isDelta, deltaIncremental bool,
	status string,
	commitSHA, baselineSHA, unionBaseSHA string,
	ingestedAt, activatedAt time.Time,
	setActive bool,
) {
	t.Helper()
	_, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id, payload
) VALUES (
    $1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', NULL, $4::jsonb
) ON CONFLICT (scope_id) DO NOTHING`,
		scopeID, repoID, ingestedAt, fmt.Sprintf(`{"repo_id":%q}`, repoID))
	if err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	payload := "{}"
	if deltaIncremental {
		payload = `{"delta_incremental":true}`
	}
	var act any
	if !activatedAt.IsZero() {
		act = activatedAt
	}
	var sup any
	if status == "superseded" {
		sup = activatedAt.Add(time.Second)
	}
	nullStr := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	_, err = db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, source_commit_sha, is_delta,
    observed_at, ingested_at, status, activated_at, superseded_at,
    payload, delta_baseline_commit_sha, delta_union_base_commit_sha
) VALUES (
    $1, $2, 'snapshot', $3, $4,
    $5, $5, $6, $7, $8,
    $9::jsonb, $10, $11
)`, genID, scopeID, nullStr(commitSHA), isDelta,
		ingestedAt, status, act, sup,
		payload, nullStr(baselineSHA), nullStr(unionBaseSHA))
	if err != nil {
		t.Fatalf("seed generation %s: %v", genID, err)
	}
	if setActive {
		if _, err := db.ExecContext(ctx,
			`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`,
			scopeID, genID); err != nil {
			t.Fatalf("set active generation %s: %v", genID, err)
		}
	}
}

func TestDeltaChainV2CommitSHACycleAndDepthBoundsLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	sqlDB := SQLDB{DB: database}
	now := time.Now().UTC().Truncate(time.Second)

	t.Run("git revert commit-SHA cycle resolves cleanly without looping", func(t *testing.T) {
		const scopeID = "v2-cycle-scope"
		const repoID = "repo-v2-cycle"
		// F(A) -> D1(B) -> D2(A) -> D3(C)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "cyc-f", false, false, "superseded", "sha-a", "", "", now.Add(-4*time.Minute), now.Add(-4*time.Minute), false)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "cyc-d1", true, true, "superseded", "sha-b", "sha-a", "sha-a", now.Add(-3*time.Minute), now.Add(-3*time.Minute), false)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "cyc-d2", true, true, "superseded", "sha-a", "sha-b", "sha-a", now.Add(-2*time.Minute), now.Add(-2*time.Minute), false)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "cyc-d3", true, true, "active", "sha-c", "sha-a", "sha-a", now.Add(-1*time.Minute), now.Add(-1*time.Minute), true)

		links, refused, _, err := deltachain.Resolve(ctx, sqlDB, nil, scopeID, "cyc-d3", deltaUnionCommitsFor("sha-a", "sha-a"))
		if err != nil || refused != nil {
			t.Fatalf("deltachain.Resolve(cycle) = (%+v, refused=%v, err=%v), want [cyc-f cyc-d1 cyc-d2 cyc-d3]", links, refused, err)
		}
		gotIDs := []string{links[0].GenerationID, links[1].GenerationID, links[2].GenerationID, links[3].GenerationID}
		wantIDs := []string{"cyc-f", "cyc-d1", "cyc-d2", "cyc-d3"}
		if !reflect.DeepEqual(gotIDs, wantIDs) {
			t.Fatalf("resolved cycle chain = %v, want %v", gotIDs, wantIDs)
		}
		depth, err := NewIngestionStore(sqlDB).DeltaChainDepth(ctx, scopeID)
		if err != nil || depth != 3 {
			t.Fatalf("DeltaChainDepth(cycle) = (%d, %v), want (3, nil)", depth, err)
		}

		// Pruning intermediate link cyc-d1 must fail closed with DeltaBaseMissingError.
		_, err = database.ExecContext(ctx, `
INSERT INTO generation_retention_events (
    event_id, scope_id_hash, generation_id_hash, scope_class,
    generation_observed_at, pruned_at, policy_scope, policy_revision, reason
) VALUES ('evt-cyc-d1', $1, $2, 'repository', $3, $3, 'global', 'test', 'expired')`,
			generation.RetentionHashID("scope", scopeID), generation.RetentionHashID("generation", "cyc-d1"), now)
		if err != nil {
			t.Fatalf("insert retention event: %v", err)
		}
		_, refused, _, err = deltachain.Resolve(ctx, sqlDB, nil, scopeID, "cyc-d3", deltaUnionCommitsFor("sha-a", "sha-a"))
		if err != nil || refused == nil {
			t.Fatalf("pruned intermediate link = (refused=%v, err=%v), want DeltaBaseMissingError", refused, err)
		}
	})

	t.Run("over-depth chain past MaxDeltaChainDepth fails closed", func(t *testing.T) {
		const scopeID = "v2-overdepth-scope"
		const repoID = "repo-v2-overdepth"
		baseTime := now.Add(-60 * time.Minute)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "od-f", false, false, "superseded", "od-sha-0", "", "", baseTime, baseTime, false)
		for i := 1; i <= MaxDeltaChainDepth+1; i++ {
			at := baseTime.Add(time.Duration(i) * time.Minute)
			status := "superseded"
			setActive := false
			if i == MaxDeltaChainDepth+1 {
				status = "active"
				setActive = true
			}
			seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID,
				fmt.Sprintf("od-d%02d", i), true, true, status,
				fmt.Sprintf("od-sha-%d", i), fmt.Sprintf("od-sha-%d", i-1), "od-sha-0",
				at, at, setActive)
		}
		lastID := fmt.Sprintf("od-d%02d", MaxDeltaChainDepth+1)
		commits := deltaUnionCommitsFor(fmt.Sprintf("od-sha-%d", MaxDeltaChainDepth), "od-sha-0")
		_, refused, _, err := deltachain.Resolve(ctx, sqlDB, nil, scopeID, lastID, commits)
		if err != nil || refused == nil {
			t.Fatalf("over-depth chain (33 deltas) = (refused=%v, err=%v), want DeltaBaseMissingError", refused, err)
		}
		depth, err := NewIngestionStore(sqlDB).DeltaChainDepth(ctx, scopeID)
		if err != nil || depth != MaxDeltaChainDepth {
			t.Fatalf("DeltaChainDepth(over-depth) = (%d, %v), want (%d, nil)", depth, err, MaxDeltaChainDepth)
		}
	})

	t.Run("unfenced incremental filesystem chain resolves by activated_at chronology", func(t *testing.T) {
		const scopeID = "v2-fs-unfenced-scope"
		const repoID = "repo-v2-fs-unfenced"
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "fs-f", false, false, "superseded", "", "", "", now.Add(-3*time.Minute), now.Add(-3*time.Minute), false)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "fs-d1", true, true, "superseded", "", "", "", now.Add(-2*time.Minute), now.Add(-2*time.Minute), false)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "fs-d2", true, true, "active", "", "", "", now.Add(-1*time.Minute), now.Add(-1*time.Minute), true)

		links, refused, _, err := deltachain.Resolve(ctx, sqlDB, nil, scopeID, "fs-d2", deltaUnionCommits{})
		if err != nil || refused != nil {
			t.Fatalf("unfenced fs chain = (%+v, refused=%v, err=%v), want [fs-f fs-d1 fs-d2]", links, refused, err)
		}
		gotIDs := []string{links[0].GenerationID, links[1].GenerationID, links[2].GenerationID}
		if !reflect.DeepEqual(gotIDs, []string{"fs-f", "fs-d1", "fs-d2"}) {
			t.Fatalf("unfenced fs chain IDs = %v, want [fs-f fs-d1 fs-d2]", gotIDs)
		}
		depth, err := NewIngestionStore(sqlDB).DeltaChainDepth(ctx, scopeID)
		if err != nil || depth != 2 {
			t.Fatalf("DeltaChainDepth(unfenced fs) = (%d, %v), want (2, nil)", depth, err)
		}
	})
}

func TestDeltaChainV2RetentionClockSkewProtectionLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	now := time.Now().UTC().Truncate(time.Second)

	const scopeID = "v2-clock-skew"
	testfixtures.SeedScope(t, ctx, database, scopeID)
	fAge := now.Add(-100 * 24 * time.Hour)
	// Seed F and D1 past the 90-day hard ceiling.
	testfixtures.SeedSupersededGeneration(t, ctx, database, scopeID, scopeID+"-f", fAge)
	testfixtures.SeedSupersededGeneration(t, ctx, database, scopeID, scopeID+"-d1", fAge.Add(5*24*time.Hour))

	// Simulate collector pod clock skew: D1.ingested_at is 10 minutes EARLIER than
	// F.ingested_at, while D1.activated_at is AFTER F.activated_at.
	for _, stmt := range []string{
		`UPDATE scope_generations
		 SET source_commit_sha = 'sha-f', activated_at = ingested_at
		 WHERE generation_id = 'v2-clock-skew-f'`,
		`UPDATE scope_generations
		 SET is_delta = true,
		     source_commit_sha = 'sha-d1',
		     delta_baseline_commit_sha = 'sha-f',
		     delta_union_base_commit_sha = 'sha-f',
		     payload = '{"delta_incremental":true}'::jsonb,
		     ingested_at = (SELECT ingested_at - interval '10 minutes' FROM scope_generations WHERE generation_id = 'v2-clock-skew-f'),
		     activated_at = (SELECT activated_at + interval '1 minute' FROM scope_generations WHERE generation_id = 'v2-clock-skew-f')
		 WHERE generation_id = 'v2-clock-skew-d1'`,
		`UPDATE scope_generations
		 SET is_delta = true,
		     source_commit_sha = 'sha-d2',
		     delta_baseline_commit_sha = 'sha-d1',
		     delta_union_base_commit_sha = 'sha-f',
		     payload = '{"delta_incremental":true}'::jsonb,
		     activated_at = now()
		 WHERE generation_id = 'v2-clock-skew-active'`,
	} {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("shape clock-skew fixture: %v", err)
		}
	}

	policy := generation.GenerationRetentionPolicy{
		MinSupersededGenerations: 24,
		MaxSupersededAge:         7 * 24 * time.Hour,
		HardMaxSupersededAge:     90 * 24 * time.Hour,
		BatchGenerationLimit:     20,
		BatchRowLimit:            1_000_000_000,
		PolicyScope:              "global",
		PolicyRevision:           "v2-clock-skew-live",
	}
	store := generation.NewGenerationRetentionStore(SQLDB{DB: database})
	store.Now = func() time.Time { return now }

	// 1 & 2: CandidateQuery + TargetedCandidateLock via PruneSupersededGenerations.
	result, err := store.PruneSupersededGenerations(ctx, policy)
	if err != nil {
		t.Fatalf("PruneSupersededGenerations() error = %v", err)
	}
	if result.GenerationsPruned != 0 {
		t.Fatalf("GenerationsPruned = %d, want 0 (clock-skewed D1 and base F must both survive)", result.GenerationsPruned)
	}
	if got := result.Skipped["delta_base"]; got != 2 {
		t.Fatalf("Skipped[delta_base] = %d, want 2 (F and clock-skewed D1)", got)
	}
	remaining := remainingScopeGenerations(t, ctx, database, []string{scopeID + "-f", scopeID + "-d1"})
	if !remaining[scopeID+"-f"] || !remaining[scopeID+"-d1"] {
		t.Fatalf("remaining = %v, want both F and clock-skewed D1 preserved", remaining)
	}

	// 3: generationRetentionExpiredReportQuery via SelectExpiredGenerations.
	expired, err := store.SelectExpiredGenerations(ctx, policy)
	if err != nil {
		t.Fatalf("SelectExpiredGenerations() error = %v", err)
	}
	protected := map[string]bool{}
	for _, row := range expired {
		if row.ScopeID == scopeID {
			protected[row.GenerationID] = row.DeltaProtected
		}
	}
	if !protected[scopeID+"-f"] || !protected[scopeID+"-d1"] {
		t.Fatalf("expired report delta_protected = %v, want true for both F and clock-skewed D1", protected)
	}
}

func TestDeltaChainV2AllSevenReadersParityLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	sqlDB := SQLDB{DB: database}
	factStore := NewFactStore(sqlDB)
	now := time.Now().UTC().Truncate(time.Second)

	const scopeID = "v2-readers-scope"
	const repoID = "repo-v2-readers"
	t0 := now.Add(-3 * time.Minute)
	t1 := now.Add(-2 * time.Minute)
	t2 := now.Add(-1 * time.Minute)

	seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "r-f", false, false, "superseded", "sha-f", "", "", t0, t0, false)
	seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "r-d1", true, true, "superseded", "sha-d1", "sha-f", "sha-f", t1, t1, false)
	seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "r-d2", true, true, "active", "sha-d2", "sha-d1", "sha-f", t2, t2, true)

	mkEnv := func(genID string, at time.Time, kind, stableKey, factID string, payload map[string]any) facts.Envelope {
		return facts.Envelope{
			FactID:        factID,
			ScopeID:       scopeID,
			GenerationID:  genID,
			FactKind:      kind,
			StableFactKey: stableKey,
			SchemaVersion: "1.0.0",
			CollectorKind: "git",
			ObservedAt:    at,
			Payload:       payload,
		}
	}
	searchDocPayload := func(id, relPath, title string) map[string]any {
		return map[string]any{
			"repo_id":      repoID,
			"source_kind":  string(searchdocs.SourceKindRepositoryFile),
			"content_hash": "hash-" + id + "-" + title,
			"document": map[string]any{
				"ID":         id,
				"RepoID":     repoID,
				"SourceKind": string(searchdocs.SourceKindRepositoryFile),
				"Path":       "/repo/" + relPath,
				"Title":      title,
			},
		}
	}

	// F: keep.go, edit.go (v0), del_d1.go, plus search docs.
	fFacts := []facts.Envelope{
		mkEnv("r-f", t0, "repository", "repository:"+repoID, "rf-repo", map[string]any{"repo_id": repoID, "path": "/repo"}),
		mkEnv("r-f", t0, "file", "file:"+repoID+":keep.go", "rf-keep", map[string]any{"repo_id": repoID, "relative_path": "keep.go"}),
		mkEnv("r-f", t0, "content_entity", "ce:"+repoID+":keep.go:Keep", "rf-keep-fn", map[string]any{"repo_id": repoID, "relative_path": "keep.go", "entity_type": "Function", "entity_name": "Keep"}),
		mkEnv("r-f", t0, "file", "file:"+repoID+":edit.go", "rf-edit", map[string]any{"repo_id": repoID, "relative_path": "edit.go", "body": "v0"}),
		mkEnv("r-f", t0, "file", "file:"+repoID+":del_d1.go", "rf-del", map[string]any{"repo_id": repoID, "relative_path": "del_d1.go"}),
		mkEnv("r-f", t0, search.EshuSearchDocumentFactKind, "doc:keep", "rf-doc-keep", searchDocPayload("doc:keep", "keep.go", "keep-f")),
		mkEnv("r-f", t0, search.EshuSearchDocumentFactKind, "doc:del", "rf-doc-del", searchDocPayload("doc:del", "del_d1.go", "del-f")),
	}
	// D1: edits edit.go (v1), deletes del_d1.go, adds d1_keep.go, d1_gone.go, argocd/app.yaml, and search doc for d1_keep.go.
	d1Facts := []facts.Envelope{
		mkEnv("r-d1", t1, "repository", "repository:"+repoID, "rd1-repo", map[string]any{
			"repo_id":                      repoID,
			"path":                         "/repo",
			"delta_generation":             true,
			"delta_incremental":            true,
			"delta_relative_paths":         []any{"edit.go", "d1_keep.go", "d1_gone.go", "argocd/app.yaml"},
			"delta_deleted_relative_paths": []any{"del_d1.go"},
		}),
		mkEnv("r-d1", t1, "file", "file:"+repoID+":edit.go", "rd1-edit", map[string]any{"repo_id": repoID, "relative_path": "edit.go", "body": "v1"}),
		mkEnv("r-d1", t1, "file", "file:"+repoID+":d1_keep.go", "rd1-keep", map[string]any{"repo_id": repoID, "relative_path": "d1_keep.go"}),
		mkEnv("r-d1", t1, "content_entity", "ce:"+repoID+":d1_keep.go:D1Fn", "rd1-keep-fn", map[string]any{"repo_id": repoID, "relative_path": "d1_keep.go", "entity_type": "Function", "entity_name": "D1Fn"}),
		mkEnv("r-d1", t1, "file", "file:"+repoID+":d1_gone.go", "rd1-gone", map[string]any{"repo_id": repoID, "relative_path": "d1_gone.go"}),
		mkEnv("r-d1", t1, "file", "file:"+repoID+":argocd/app.yaml", "rd1-argocd", map[string]any{"repo_id": repoID, "relative_path": "argocd/app.yaml", "artifact_type": "argocd"}),
		mkEnv("r-d1", t1, search.EshuSearchDocumentFactKind, "doc:d1_keep", "rd1-doc-keep", searchDocPayload("doc:d1_keep", "d1_keep.go", "d1-keep")),
		mkEnv("r-d1", t1, search.EshuSearchDocumentFactKind, "doc:d1_gone", "rd1-doc-gone", searchDocPayload("doc:d1_gone", "d1_gone.go", "d1-gone")),
	}
	// D2: reverts edit.go back to v0, deletes d1_gone.go, adds d2_new.go + search doc.
	d2Facts := []facts.Envelope{
		mkEnv("r-d2", t2, "repository", "repository:"+repoID, "rd2-repo", map[string]any{
			"repo_id":                      repoID,
			"path":                         "/repo",
			"delta_generation":             true,
			"delta_incremental":            true,
			"delta_relative_paths":         []any{"edit.go", "d2_new.go"},
			"delta_deleted_relative_paths": []any{"d1_gone.go"},
		}),
		mkEnv("r-d2", t2, "file", "file:"+repoID+":edit.go", "rd2-edit", map[string]any{"repo_id": repoID, "relative_path": "edit.go", "body": "v0"}),
		mkEnv("r-d2", t2, "file", "file:"+repoID+":d2_new.go", "rd2-new", map[string]any{"repo_id": repoID, "relative_path": "d2_new.go"}),
		mkEnv("r-d2", t2, search.EshuSearchDocumentFactKind, "doc:d2_new", "rd2-doc-new", searchDocPayload("doc:d2_new", "d2_new.go", "d2-new")),
	}
	if err := factStore.UpsertFacts(ctx, append(append(fFacts, d1Facts...), d2Facts...)); err != nil {
		t.Fatalf("UpsertFacts: %v", err)
	}

	// Reader 1: FactStore.ListFacts folds F -> D1 -> D2 and synthesizes net deleted paths.
	listed, err := factStore.ListFacts(ctx, scopeID, "r-d2")
	if err != nil {
		t.Fatalf("Reader 1 ListFacts: %v", err)
	}
	gotFiles := []string{}
	var foldedDeleted []string
	for _, env := range listed {
		if env.FactKind == "file" {
			gotFiles = append(gotFiles, env.Payload["relative_path"].(string))
		}
		if env.FactKind == "repository" {
			raw, _ := json.Marshal(env.Payload["delta_deleted_relative_paths"])
			_ = json.Unmarshal(raw, &foldedDeleted)
		}
	}
	sort.Strings(gotFiles)
	sort.Strings(foldedDeleted)
	wantFiles := []string{"argocd/app.yaml", "d1_keep.go", "d2_new.go", "edit.go", "keep.go"}
	if !reflect.DeepEqual(gotFiles, wantFiles) {
		t.Fatalf("Reader 1 files = %v, want %v", gotFiles, wantFiles)
	}
	if !reflect.DeepEqual(foldedDeleted, []string{"d1_gone.go", "del_d1.go"}) {
		t.Fatalf("Reader 1 net deleted = %v, want [d1_gone.go del_d1.go]", foldedDeleted)
	}

	// Reader 2: delta_overlay targets include both F and D1 and overlay folds F -> D1 -> D2.
	targets, err := factStore.readDeltaOverlayTargets(ctx)
	if err != nil {
		t.Fatalf("Reader 2 readDeltaOverlayTargets: %v", err)
	}
	var target deltaOverlayTarget
	for _, item := range targets {
		if item.scopeID == scopeID {
			target = item
		}
	}
	if !target.deltaIncremental || !reflect.DeepEqual(target.baseCandidates, []string{"r-d1", "r-f"}) {
		t.Fatalf("Reader 2 target = %+v, want incremental with candidates [r-d1 r-f]", target)
	}
	activeFileRows := []facts.Envelope{d2Facts[1], d2Facts[2]}
	baseFileRows := []facts.Envelope{fFacts[1], fFacts[3], fFacts[4], d1Facts[1], d1Facts[2], d1Facts[4], d1Facts[5]}
	overlaid, err := factStore.overlayDeltaBase(ctx, deltaOverlayTelemetry{read: "test"}, []deltaOverlayTarget{target}, activeFileRows, baseFileRows)
	if err != nil {
		t.Fatalf("Reader 2 overlayDeltaBase: %v", err)
	}
	overlaidFiles := []string{}
	for _, env := range overlaid {
		if env.FactKind == "file" {
			overlaidFiles = append(overlaidFiles, env.Payload["relative_path"].(string))
		}
	}
	sort.Strings(overlaidFiles)
	if !reflect.DeepEqual(overlaidFiles, wantFiles) {
		t.Fatalf("Reader 2 overlaid files = %v, want %v", overlaidFiles, wantFiles)
	}

	// Reader 3: search.EshuSearchDocumentStore folds F -> D1 -> D2.
	docs, err := search.NewEshuSearchDocumentStore(sqlDB).ListActiveDocuments(ctx, search.EshuSearchDocumentFilter{ScopeID: scopeID, Limit: 50})
	if err != nil {
		t.Fatalf("Reader 3 ListActiveDocuments: %v", err)
	}
	docIDs := make([]string, 0, len(docs))
	for _, d := range docs {
		docIDs = append(docIDs, d.Document.ID)
	}
	sort.Strings(docIDs)
	if !reflect.DeepEqual(docIDs, []string{"doc:d1_keep", "doc:d2_new", "doc:keep"}) {
		t.Fatalf("Reader 3 search docs = %v, want [doc:d1_keep doc:d2_new doc:keep]", docIDs)
	}

	// Reader 4: StatusStore.ComputeChangedSinceDelta folds F -> D1 -> D2 vs prior F.
	cs, err := statusstore.NewStatusStore(sqlDB).ComputeChangedSinceDelta(ctx, changedsince.Filter{
		ScopeID:           scopeID,
		SinceGenerationID: "r-f",
		SampleLimit:       25,
	})
	if err != nil || cs.Unavailable {
		t.Fatalf("Reader 4 ComputeChangedSinceDelta = (unavailable=%v reason=%q err=%v), want available", cs.Unavailable, cs.UnavailableReason, err)
	}
	var fileCounts changedsince.Counts
	for _, cat := range cs.Categories {
		if cat.Category == changedsince.CategoryFiles {
			fileCounts = cat.Counts
		}
	}
	// Compared to F ({keep.go, edit.go(v0), del_d1.go}):
	// Added: argocd/app.yaml, d1_keep.go, d2_new.go (3)
	// Unchanged: keep.go, edit.go (reverted back to v0!) (2)
	// Superseded (deleted without tombstone): del_d1.go (1)
	if fileCounts.Added != 3 || fileCounts.Unchanged != 2 || fileCounts.Superseded != 1 || fileCounts.Updated != 0 {
		t.Fatalf("Reader 4 file counts = %+v, want added=3 unchanged=2 superseded=1 updated=0", fileCounts)
	}

	// Reader 5: ReadDeltaUnionActive + goldengate.AssembleDeltaUnionExpectations folds F -> D1 -> D2.
	snap, err := deltaunion.NewCompletenessStore(sqlDB).ReadActive(ctx, []string{scopeID})
	if err != nil {
		t.Fatalf("Reader 5 ReadDeltaUnionActive: %v", err)
	}
	exps := assembleDeltaUnionExpectationsForTest(snap)
	if len(exps) != 1 {
		t.Fatalf("Reader 5 expectations = %d, want 1", len(exps))
	}
	wantExpFiles := map[string]int64{
		"argocd/app.yaml": 0,
		"d1_keep.go":      1,
		"d2_new.go":       0,
		"edit.go":         0,
		"keep.go":         1,
	}
	if !reflect.DeepEqual(exps[0].Files, wantExpFiles) {
		t.Fatalf("Reader 5 assembled files = %v, want %v", exps[0].Files, wantExpFiles)
	}

	// Reader 6: countGuardFacts sums across [F, D1, D2].
	guardCounts, unioned, err := factStore.countGuardFacts(ctx, scopeID, "r-d2")
	if err != nil || !unioned {
		t.Fatalf("Reader 6 countGuardFacts = (%+v, unioned=%v, err=%v), want unioned=true", guardCounts, unioned, err)
	}
	if guardCounts.Files != 9 { // F(3) + D1(4) + D2(2)
		t.Fatalf("Reader 6 guardCounts.Files = %d, want 9 (F + D1 + D2)", guardCounts.Files)
	}

	// Reader 7: ArgoCD scope index monotonic inheritance + parity oracle query.
	ingStore := NewIngestionStore(sqlDB)
	obsF := backfill.NewArgoCDManifestScopeObserver()
	_ = obsF.Observe(fFacts)
	if err := backfill.UpsertArgoCDManifestScopeIndex(ctx, sqlDB, obsF.Entry(scopeID, "r-f"), "", t0); err != nil {
		t.Fatalf("Reader 7 upsert F argocd index: %v", err)
	}
	obsD1 := backfill.NewArgoCDManifestScopeObserver()
	_ = obsD1.Observe(d1Facts)
	if err := ingStore.PersistArgoCDManifestScopeIndex(ctx, sqlDB, scope.IngestionScope{ScopeID: scopeID},
		scope.ScopeGeneration{GenerationID: "r-d1", ScopeID: scopeID, IsDelta: true},
		SuccessorPrior{HasActive: true, ActiveID: "r-f"}, obsD1); err != nil {
		t.Fatalf("Reader 7 persist D1 argocd index: %v", err)
	}
	obsD2 := backfill.NewArgoCDManifestScopeObserver()
	_ = obsD2.Observe(d2Facts)
	if err := ingStore.PersistArgoCDManifestScopeIndex(ctx, sqlDB, scope.IngestionScope{ScopeID: scopeID},
		scope.ScopeGeneration{GenerationID: "r-d2", ScopeID: scopeID, IsDelta: true},
		SuccessorPrior{HasActive: true, ActiveID: "r-d1", AnchorID: "r-f"}, obsD2); err != nil {
		t.Fatalf("Reader 7 persist D2 argocd index: %v", err)
	}
	var d2HasArgoCD bool
	if err := database.QueryRowContext(ctx,
		`SELECT has_argocd_manifest FROM argocd_manifest_scope_index WHERE scope_id = $1 AND generation_id = 'r-d2'`,
		scopeID).Scan(&d2HasArgoCD); err != nil {
		t.Fatalf("Reader 7 query D2 argocd index: %v", err)
	}
	if !d2HasArgoCD {
		t.Fatal("Reader 7 D2 has_argocd_manifest = false, want true inherited monotonically from D1")
	}
	oracleRows, err := database.QueryContext(ctx, backfill.ListArgoCDBearingPartitionsParityOracleQuery, []string{scopeID}, []string{"r-d2"})
	if err != nil {
		t.Fatalf("Reader 7 parity oracle query: %v", err)
	}
	defer func() { _ = oracleRows.Close() }()
	if !oracleRows.Next() {
		t.Fatal("Reader 7 parity oracle missed ArgoCD manifest introduced in intermediate delta D1")
	}
}

func TestDeltaFastPathProjectorEquivalenceLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	sqlDB := SQLDB{DB: database}
	factStore := NewFactStore(sqlDB)
	contentWriter := contentstore.NewContentWriter(sqlDB)
	now := time.Now().UTC().Truncate(time.Second)

	makeRepoFacts := func(scopeID, repoID, genID string, at time.Time, isDelta bool, changed, deleted []any, files map[string]string, funcs map[string][]string) []facts.Envelope {
		repoPayload := map[string]any{
			"graph_id":   repoID,
			"graph_kind": "repository",
			"repo_id":    repoID,
			"name":       repoID,
			"path":       "/repos/" + repoID,
		}
		if isDelta {
			repoPayload["delta_generation"] = true
			repoPayload["delta_incremental"] = true
			repoPayload["delta_relative_paths"] = changed
			repoPayload["delta_deleted_relative_paths"] = deleted
		}
		envs := []facts.Envelope{{
			FactID: genID + ":repo", ScopeID: scopeID, GenerationID: genID,
			FactKind: "repository", StableFactKey: "repository:" + repoID,
			SchemaVersion: "1.0.0", CollectorKind: "git", ObservedAt: at,
			Payload: repoPayload, SourceRef: facts.Ref{SourceSystem: "git", FactKey: genID + ":repo"},
		}}
		for rel, body := range files {
			envs = append(envs,
				facts.Envelope{
					FactID: genID + ":file:" + rel, ScopeID: scopeID, GenerationID: genID,
					FactKind: "file", StableFactKey: "file:" + repoID + ":" + rel,
					SchemaVersion: "1.0.0", CollectorKind: "git", ObservedAt: at,
					Payload: map[string]any{
						"graph_id": repoID + ":" + rel, "graph_kind": "file",
						"repo_id": repoID, "relative_path": rel, "language": "go",
						"parsed_file_data": map[string]any{"path": "/repos/" + repoID + "/" + rel, "language": "go"},
					},
					SourceRef: facts.Ref{SourceSystem: "git", FactKey: genID + ":file:" + rel},
				},
				facts.Envelope{
					FactID: genID + ":content:" + rel, ScopeID: scopeID, GenerationID: genID,
					FactKind: "content", StableFactKey: "content:" + repoID + ":" + rel,
					SchemaVersion: "1.0.0", CollectorKind: "git", ObservedAt: at,
					Payload: map[string]any{
						"repo_id": repoID, "content_path": rel, "content_body": body,
						"content_hash": "hash-" + genID + "-" + rel,
					},
					SourceRef: facts.Ref{SourceSystem: "git", FactKey: genID + ":content:" + rel},
				},
			)
		}
		for rel, names := range funcs {
			for idx, fn := range names {
				envs = append(envs, facts.Envelope{
					FactID: genID + ":ent:" + rel + ":" + fn, ScopeID: scopeID, GenerationID: genID,
					FactKind: "content_entity", StableFactKey: "content_entity:" + repoID + ":" + rel + ":" + fn,
					SchemaVersion: "1.0.0", CollectorKind: "git", ObservedAt: at,
					Payload: map[string]any{
						"repo_id": repoID, "entity_id": repoID + ":" + rel + ":" + fn,
						"relative_path": rel, "entity_type": "Function", "entity_name": fn,
						"start_line": idx + 1, "end_line": idx + 1, "language": "go",
					},
					SourceRef: facts.Ref{SourceSystem: "git", FactKey: genID + ":ent:" + rel + ":" + fn},
				})
			}
		}
		for _, rawDel := range deleted {
			delPath := rawDel.(string)
			envs = append(envs, facts.Envelope{
				FactID: genID + ":del:" + delPath, ScopeID: scopeID, GenerationID: genID,
				FactKind: "content", StableFactKey: "content:" + repoID + ":" + delPath,
				SchemaVersion: "1.0.0", CollectorKind: "git", ObservedAt: at,
				IsTombstone: true,
				Payload:     map[string]any{"repo_id": repoID, "content_path": delPath, "content_body": ""},
				SourceRef:   facts.Ref{SourceSystem: "git", FactKey: genID + ":del:" + delPath},
			})
		}
		return envs
	}

	readContentState := func(repoID string) (map[string]string, map[string][]string) {
		t.Helper()
		fileBodies := map[string]string{}
		rows, err := database.QueryContext(ctx, `SELECT relative_path, content FROM content_files WHERE repo_id = $1`, repoID)
		if err != nil {
			t.Fatalf("query content_files: %v", err)
		}
		for rows.Next() {
			var p, body string
			if err := rows.Scan(&p, &body); err != nil {
				t.Fatalf("scan content_files: %v", err)
			}
			fileBodies[p] = body
		}
		_ = rows.Close()

		entities := map[string][]string{}
		erows, err := database.QueryContext(ctx, `SELECT relative_path, entity_name FROM content_entities WHERE repo_id = $1 AND entity_type <> 'repository' ORDER BY relative_path, entity_name`, repoID)
		if err != nil {
			t.Fatalf("query content_entities: %v", err)
		}
		for erows.Next() {
			var p, name string
			if err := erows.Scan(&p, &name); err != nil {
				t.Fatalf("scan content_entities: %v", err)
			}
			entities[p] = append(entities[p], name)
		}
		_ = erows.Close()
		return fileBodies, entities
	}

	runProject := func(scopeID, repoID string, gen scope.ScopeGeneration, loaded projector.ProjectionFacts) {
		t.Helper()
		projGen, err := loaded.ProjectionGeneration(gen)
		if err != nil {
			t.Fatalf("ProjectionGeneration(%s): %v", gen.GenerationID, err)
		}
		rt := projectorruntime.Runtime{
			CanonicalWriter: canonicalWriterFunc(func(context.Context, canonical.CanonicalMaterialization) error { return nil }),
			ContentWriter:   contentWriter,
			IntentWriter: intentWriterFunc(func(_ context.Context, intents []projectorruntime.ReducerIntent) (projectorruntime.IntentResult, error) {
				return projectorruntime.IntentResult{Count: len(intents)}, nil
			}),
		}
		scopeVal := scope.IngestionScope{
			ScopeID: scopeID, SourceSystem: "git", ScopeKind: scope.KindRepository,
			CollectorKind: scope.CollectorGit, PartitionKey: repoID,
			Metadata: map[string]string{"repo_id": repoID},
		}
		if _, err := rt.Project(loaded.WithProjectionContext(ctx), scopeVal, projGen, loaded.Facts); err != nil {
			t.Fatalf("Project(%s): %v", gen.GenerationID, err)
		}
	}

	// State A: keep.go (Keep), emptied.go (OldFn), gone.go (GoneFn)
	// State B: keep.go (Keep), emptied.go (0 functions — PurgeEntities!), gone.go deleted, added.go (NewFn)
	stateAFiles := map[string]string{
		"keep.go":    "package p\nfunc Keep() {}\n",
		"emptied.go": "package p\nfunc OldFn() {}\n",
		"gone.go":    "package p\nfunc GoneFn() {}\n",
	}
	stateAFuncs := map[string][]string{
		"keep.go":    {"Keep"},
		"emptied.go": {"OldFn"},
		"gone.go":    {"GoneFn"},
	}
	stateBFiles := map[string]string{
		"keep.go":    "package p\nfunc Keep() {}\n",
		"emptied.go": "package p\n// all functions removed\n",
		"added.go":   "package p\nfunc NewFn() {}\n",
	}
	stateBFuncs := map[string][]string{
		"keep.go":  {"Keep"},
		"added.go": {"NewFn"},
	}

	// Path 1: Full(A) + FastPathDelta(B)
	const fastScope = "v2-equiv-fast"
	const fastRepo = "repo-v2-equiv-fast"
	seedV2ScopeAndGeneration(t, ctx, database, fastScope, fastRepo, "fast-a", false, false, "active", "sha-a", "", "", now.Add(-2*time.Minute), now.Add(-2*time.Minute), true)
	seedV2ScopeAndGeneration(t, ctx, database, fastScope, fastRepo, "fast-b", true, true, "pending", "sha-b", "sha-a", "sha-a", now.Add(-1*time.Minute), time.Time{}, false)
	if err := factStore.UpsertFacts(ctx, makeRepoFacts(fastScope, fastRepo, "fast-a", now.Add(-2*time.Minute), false, nil, nil, stateAFiles, stateAFuncs)); err != nil {
		t.Fatalf("upsert fast-a: %v", err)
	}
	if err := factStore.UpsertFacts(ctx, makeRepoFacts(fastScope, fastRepo, "fast-b", now.Add(-1*time.Minute), true,
		[]any{"emptied.go", "added.go"}, []any{"gone.go"},
		map[string]string{"emptied.go": stateBFiles["emptied.go"], "added.go": stateBFiles["added.go"]},
		map[string][]string{"added.go": {"NewFn"}},
	)); err != nil {
		t.Fatalf("upsert fast-b: %v", err)
	}
	genA := scope.ScopeGeneration{GenerationID: "fast-a", ScopeID: fastScope, ObservedAt: now.Add(-2 * time.Minute), IngestedAt: now.Add(-2 * time.Minute), Status: scope.GenerationStatusActive, TriggerKind: scope.TriggerKindSnapshot}
	loadedA, err := factStore.LoadProjectionFacts(ctx, projector.ScopeGenerationWork{Scope: scope.IngestionScope{ScopeID: fastScope}, Generation: genA})
	if err != nil {
		t.Fatalf("LoadProjectionFacts(fast-a): %v", err)
	}
	runProject(fastScope, fastRepo, genA, loadedA)

	genB := scope.ScopeGeneration{GenerationID: "fast-b", ScopeID: fastScope, ObservedAt: now.Add(-1 * time.Minute), IngestedAt: now.Add(-1 * time.Minute), Status: scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot, IsDelta: true}
	loadedB, err := factStore.LoadProjectionFacts(ctx, projector.ScopeGenerationWork{Scope: scope.IngestionScope{ScopeID: fastScope}, Generation: genB})
	if err != nil {
		t.Fatalf("LoadProjectionFacts(fast-b): %v", err)
	}
	if !loadedB.FastPath || loadedB.UnionOutcome != projector.DeltaUnionFastPath {
		t.Fatalf("fast-b load = (FastPath=%v, Outcome=%q), want fast_path", loadedB.FastPath, loadedB.UnionOutcome)
	}
	runProject(fastScope, fastRepo, genB, loadedB)
	fastFiles, fastEntities := readContentState(fastRepo)

	// Path 2: Full(B) from scratch
	const fullScope = "v2-equiv-full"
	const fullRepo = "repo-v2-equiv-full"
	seedV2ScopeAndGeneration(t, ctx, database, fullScope, fullRepo, "full-b", false, false, "active", "sha-b", "", "", now, now, true)
	if err := factStore.UpsertFacts(ctx, makeRepoFacts(fullScope, fullRepo, "full-b", now, false, nil, nil, stateBFiles, stateBFuncs)); err != nil {
		t.Fatalf("upsert full-b: %v", err)
	}
	genFullB := scope.ScopeGeneration{GenerationID: "full-b", ScopeID: fullScope, ObservedAt: now, IngestedAt: now, Status: scope.GenerationStatusActive, TriggerKind: scope.TriggerKindSnapshot}
	loadedFullB, err := factStore.LoadProjectionFacts(ctx, projector.ScopeGenerationWork{Scope: scope.IngestionScope{ScopeID: fullScope}, Generation: genFullB})
	if err != nil {
		t.Fatalf("LoadProjectionFacts(full-b): %v", err)
	}
	runProject(fullScope, fullRepo, genFullB, loadedFullB)
	fullFiles, fullEntities := readContentState(fullRepo)

	// Path 3: Rebuild(Delta(B)) onto empty content tables (simulating active refinalize/recover)
	const rebuildScope = "v2-equiv-rebuild"
	const rebuildRepo = "repo-v2-equiv-rebuild"
	seedV2ScopeAndGeneration(t, ctx, database, rebuildScope, rebuildRepo, "reb-a", false, false, "superseded", "sha-a", "", "", now.Add(-2*time.Minute), now.Add(-2*time.Minute), false)
	seedV2ScopeAndGeneration(t, ctx, database, rebuildScope, rebuildRepo, "reb-b", true, true, "active", "sha-b", "sha-a", "sha-a", now.Add(-1*time.Minute), now.Add(-1*time.Minute), true)
	if err := factStore.UpsertFacts(ctx, makeRepoFacts(rebuildScope, rebuildRepo, "reb-a", now.Add(-2*time.Minute), false, nil, nil, stateAFiles, stateAFuncs)); err != nil {
		t.Fatalf("upsert reb-a: %v", err)
	}
	if err := factStore.UpsertFacts(ctx, makeRepoFacts(rebuildScope, rebuildRepo, "reb-b", now.Add(-1*time.Minute), true,
		[]any{"emptied.go", "added.go"}, []any{"gone.go"},
		map[string]string{"emptied.go": stateBFiles["emptied.go"], "added.go": stateBFiles["added.go"]},
		map[string][]string{"added.go": {"NewFn"}},
	)); err != nil {
		t.Fatalf("upsert reb-b: %v", err)
	}
	genRebB := scope.ScopeGeneration{GenerationID: "reb-b", ScopeID: rebuildScope, ObservedAt: now.Add(-1 * time.Minute), IngestedAt: now.Add(-1 * time.Minute), Status: scope.GenerationStatusActive, TriggerKind: scope.TriggerKindSnapshot, IsDelta: true}
	loadedRebB, err := factStore.LoadProjectionFacts(ctx, projector.ScopeGenerationWork{Scope: scope.IngestionScope{ScopeID: rebuildScope}, Generation: genRebB})
	if err != nil {
		t.Fatalf("LoadProjectionFacts(reb-b): %v", err)
	}
	if loadedRebB.FastPath || loadedRebB.UnionOutcome != projector.DeltaUnionRebuild {
		t.Fatalf("reb-b load = (FastPath=%v, Outcome=%q), want union_rebuild", loadedRebB.FastPath, loadedRebB.UnionOutcome)
	}
	runProject(rebuildScope, rebuildRepo, genRebB, loadedRebB)
	rebFiles, rebEntities := readContentState(rebuildRepo)

	if !reflect.DeepEqual(fastFiles, fullFiles) || !reflect.DeepEqual(rebFiles, fullFiles) {
		t.Fatalf("content_files mismatch:\nfast=%v\nfull=%v\nreb=%v", fastFiles, fullFiles, rebFiles)
	}
	if !reflect.DeepEqual(fastEntities, fullEntities) || !reflect.DeepEqual(rebEntities, fullEntities) {
		t.Fatalf("content_entities mismatch (including PurgeEntities on emptied.go):\nfast=%v\nfull=%v\nreb=%v", fastEntities, fullEntities, rebEntities)
	}
	if _, hasStale := fastEntities["emptied.go"]; hasStale {
		t.Fatalf("emptied.go retained stale entities %v after fast-path PurgeEntities", fastEntities["emptied.go"])
	}

	// Delete-only fast-path delta removes added.go cleanly.
	if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded', superseded_at = now() WHERE generation_id = 'fast-a'`); err != nil {
		t.Fatalf("supersede fast-a: %v", err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'active', activated_at = now() WHERE generation_id = 'fast-b'`); err != nil {
		t.Fatalf("activate fast-b: %v", err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = 'fast-b' WHERE scope_id = $1`, fastScope); err != nil {
		t.Fatalf("set active fast-b: %v", err)
	}
	seedV2ScopeAndGeneration(t, ctx, database, fastScope, fastRepo, "fast-c-delonly", true, true, "pending", "sha-c", "sha-b", "sha-a", now, time.Time{}, false)
	if err := factStore.UpsertFacts(ctx, makeRepoFacts(fastScope, fastRepo, "fast-c-delonly", now, true, nil, []any{"added.go"}, nil, nil)); err != nil {
		t.Fatalf("upsert delete-only delta: %v", err)
	}
	genC := scope.ScopeGeneration{GenerationID: "fast-c-delonly", ScopeID: fastScope, ObservedAt: now, IngestedAt: now, Status: scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot, IsDelta: true}
	loadedC, err := factStore.LoadProjectionFacts(ctx, projector.ScopeGenerationWork{Scope: scope.IngestionScope{ScopeID: fastScope}, Generation: genC})
	if err != nil {
		t.Fatalf("LoadProjectionFacts(delete-only): %v", err)
	}
	if !loadedC.FastPath {
		t.Fatalf("delete-only delta FastPath = false, want true")
	}
	runProject(fastScope, fastRepo, genC, loadedC)
	delFiles, delEntities := readContentState(fastRepo)
	if _, exists := delFiles["added.go"]; exists {
		t.Fatalf("added.go still in content_files after delete-only fast path: %v", delFiles)
	}
	if _, exists := delEntities["added.go"]; exists {
		t.Fatalf("added.go still in content_entities after delete-only fast path: %v", delEntities)
	}
	if _, exists := delFiles["keep.go"]; !exists {
		t.Fatalf("keep.go lost after delete-only fast path: %v", delFiles)
	}

	// Pending Helm delta falls back to union_cross_file_fallback and loads full base + chain.
	seedV2ScopeAndGeneration(t, ctx, database, fastScope, fastRepo, "fast-d-helm", true, true, "pending", "sha-d", "sha-b", "sha-a", now.Add(time.Second), time.Time{}, false)
	if err := factStore.UpsertFacts(ctx, makeRepoFacts(fastScope, fastRepo, "fast-d-helm", now.Add(time.Second), true,
		[]any{"charts/app/values.yaml"}, nil,
		map[string]string{"charts/app/values.yaml": "replicaCount: 2\n"}, nil,
	)); err != nil {
		t.Fatalf("upsert helm delta: %v", err)
	}
	genD := scope.ScopeGeneration{GenerationID: "fast-d-helm", ScopeID: fastScope, ObservedAt: now.Add(time.Second), IngestedAt: now.Add(time.Second), Status: scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot, IsDelta: true}
	loadedD, err := factStore.LoadProjectionFacts(ctx, projector.ScopeGenerationWork{Scope: scope.IngestionScope{ScopeID: fastScope}, Generation: genD})
	if err != nil {
		t.Fatalf("LoadProjectionFacts(helm-fallback): %v", err)
	}
	if loadedD.FastPath || loadedD.UnionOutcome != projector.DeltaUnionCrossFileFallback {
		t.Fatalf("helm delta = (FastPath=%v, Outcome=%q), want union_cross_file_fallback", loadedD.FastPath, loadedD.UnionOutcome)
	}

	// Pending vs active CountFacts behavior.
	pendingCount, err := factStore.CountFacts(ctx, fastScope, "fast-c-delonly")
	if err != nil {
		t.Fatalf("CountFacts(pending): %v", err)
	}
	if pendingCount == 0 {
		t.Fatalf("CountFacts(pending) = 0, want > 0 delta facts")
	}
	activeCount, err := factStore.CountFacts(ctx, rebuildScope, "reb-b")
	if err != nil {
		t.Fatalf("CountFacts(active): %v", err)
	}
	if activeCount <= pendingCount {
		t.Fatalf("CountFacts(active chain) = %d, expected > pending delta-only count %d", activeCount, pendingCount)
	}
}

type canonicalWriterFunc func(context.Context, canonical.CanonicalMaterialization) error

func (f canonicalWriterFunc) Write(ctx context.Context, mat canonical.CanonicalMaterialization) error {
	return f(ctx, mat)
}

type intentWriterFunc func(context.Context, []projectorruntime.ReducerIntent) (projectorruntime.IntentResult, error)

func (f intentWriterFunc) Enqueue(ctx context.Context, intents []projectorruntime.ReducerIntent) (projectorruntime.IntentResult, error) {
	return f(ctx, intents)
}

// TestDeltaChainV2ReviewFindingsLive proves R-F3, R-F4, R-F6, M-4(a), and
// M-4(b) end-to-end against disposable PostgreSQL 18.
func TestDeltaChainV2ReviewFindingsLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	sqlDB := SQLDB{DB: database}
	factStore := NewFactStore(sqlDB)
	ingStore := NewIngestionStore(sqlDB)
	now := time.Now().UTC().Truncate(time.Second)

	mkEnv := func(scopeID, genID string, at time.Time, kind, stableKey, factID string, payload map[string]any) facts.Envelope {
		return facts.Envelope{
			FactID: factID, ScopeID: scopeID, GenerationID: genID,
			FactKind: kind, StableFactKey: stableKey,
			SchemaVersion: "1.0.0", CollectorKind: "git", ObservedAt: at,
			Payload: payload,
		}
	}
	searchDocPayload := func(repoID, id, relPath, title string) map[string]any {
		return map[string]any{
			"repo_id": repoID, "source_kind": string(searchdocs.SourceKindRepositoryFile),
			"content_hash": "hash-" + id + "-" + title,
			"document": map[string]any{
				"ID": id, "RepoID": repoID, "SourceKind": string(searchdocs.SourceKindRepositoryFile),
				"Path": "/repo/" + relPath, "Title": title,
			},
		}
	}

	t.Run("R-F3 mixed fenced-to-unfenced chain resolves across all readers", func(t *testing.T) {
		const scopeID = "v2-rf3-mixed-scope"
		const repoID = "repo-v2-rf3"
		t0, t1, t2 := now.Add(-3*time.Minute), now.Add(-2*time.Minute), now.Add(-1*time.Minute)
		// F(sha-a) -> D1(sha-b, fenced) -> D2(dirty, unfenced: empty commit SHAs)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "rf3-f", false, false, "superseded", "sha-a", "", "", t0, t0, false)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "rf3-d1", true, true, "superseded", "sha-b", "sha-a", "sha-a", t1, t1, false)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "rf3-d2", true, true, "active", "", "", "", t2, t2, true)

		links, refused, _, err := deltachain.Resolve(ctx, sqlDB, nil, scopeID, "rf3-d2", deltachain.Commits{})
		if err != nil || refused != nil {
			t.Fatalf("deltachain.Resolve(mixed) = (%+v, refused=%v, err=%v), want [rf3-f rf3-d1 rf3-d2]", links, refused, err)
		}
		if got := []string{links[0].GenerationID, links[1].GenerationID, links[2].GenerationID}; !reflect.DeepEqual(got, []string{"rf3-f", "rf3-d1", "rf3-d2"}) {
			t.Fatalf("mixed chain IDs = %v, want [rf3-f rf3-d1 rf3-d2]", got)
		}

		fFacts := []facts.Envelope{
			mkEnv(scopeID, "rf3-f", t0, "repository", "repository:"+repoID, "rf3-f-repo", map[string]any{"repo_id": repoID, "path": "/repo"}),
			mkEnv(scopeID, "rf3-f", t0, "file", "file:"+repoID+":base.go", "rf3-f-base", map[string]any{"repo_id": repoID, "relative_path": "base.go"}),
			mkEnv(scopeID, "rf3-f", t0, search.EshuSearchDocumentFactKind, "doc:base", "rf3-f-doc", searchDocPayload(repoID, "doc:base", "base.go", "base")),
		}
		d1Facts := []facts.Envelope{
			mkEnv(scopeID, "rf3-d1", t1, "repository", "repository:"+repoID, "rf3-d1-repo", map[string]any{
				"repo_id": repoID, "path": "/repo", "delta_generation": true, "delta_incremental": true,
				"delta_relative_paths": []any{"d1.go"},
			}),
			mkEnv(scopeID, "rf3-d1", t1, "file", "file:"+repoID+":d1.go", "rf3-d1-file", map[string]any{"repo_id": repoID, "relative_path": "d1.go"}),
			mkEnv(scopeID, "rf3-d1", t1, search.EshuSearchDocumentFactKind, "doc:d1", "rf3-d1-doc", searchDocPayload(repoID, "doc:d1", "d1.go", "d1")),
		}
		d2Facts := []facts.Envelope{
			mkEnv(scopeID, "rf3-d2", t2, "repository", "repository:"+repoID, "rf3-d2-repo", map[string]any{
				"repo_id": repoID, "path": "/repo", "delta_generation": true, "delta_incremental": true,
				"delta_relative_paths": []any{"d2_dirty.go"},
			}),
			mkEnv(scopeID, "rf3-d2", t2, "file", "file:"+repoID+":d2_dirty.go", "rf3-d2-file", map[string]any{"repo_id": repoID, "relative_path": "d2_dirty.go"}),
			mkEnv(scopeID, "rf3-d2", t2, search.EshuSearchDocumentFactKind, "doc:d2", "rf3-d2-doc", searchDocPayload(repoID, "doc:d2", "d2_dirty.go", "d2")),
		}
		if err := factStore.UpsertFacts(ctx, append(append(fFacts, d1Facts...), d2Facts...)); err != nil {
			t.Fatalf("UpsertFacts(mixed): %v", err)
		}

		// 1. Projector / ListFacts
		listed, err := factStore.ListFacts(ctx, scopeID, "rf3-d2")
		if err != nil {
			t.Fatalf("ListFacts(mixed): %v", err)
		}
		var files []string
		for _, env := range listed {
			if env.FactKind == "file" {
				files = append(files, env.Payload["relative_path"].(string))
			}
		}
		sort.Strings(files)
		wantFiles := []string{"base.go", "d1.go", "d2_dirty.go"}
		if !reflect.DeepEqual(files, wantFiles) {
			t.Fatalf("ListFacts(mixed) files = %v, want %v", files, wantFiles)
		}

		// 2. Search documents
		docs, err := search.NewEshuSearchDocumentStore(sqlDB).ListActiveDocuments(ctx, search.EshuSearchDocumentFilter{ScopeID: scopeID, Limit: 50})
		if err != nil {
			t.Fatalf("ListActiveDocuments(mixed): %v", err)
		}
		docIDs := make([]string, 0, len(docs))
		for _, d := range docs {
			docIDs = append(docIDs, d.Document.ID)
		}
		sort.Strings(docIDs)
		if !reflect.DeepEqual(docIDs, []string{"doc:base", "doc:d1", "doc:d2"}) {
			t.Fatalf("search docs(mixed) = %v, want [doc:base doc:d1 doc:d2]", docIDs)
		}

		// 3. Changed-since
		cs, err := statusstore.NewStatusStore(sqlDB).ComputeChangedSinceDelta(ctx, changedsince.Filter{
			ScopeID: scopeID, SinceGenerationID: "rf3-f", SampleLimit: 25,
		})
		if err != nil || cs.Unavailable {
			t.Fatalf("ComputeChangedSinceDelta(mixed) = (unavailable=%v reason=%q err=%v)", cs.Unavailable, cs.UnavailableReason, err)
		}
		var fileCounts changedsince.Counts
		for _, cat := range cs.Categories {
			if cat.Category == changedsince.CategoryFiles {
				fileCounts = cat.Counts
			}
		}
		if fileCounts.Added != 2 || fileCounts.Unchanged != 1 {
			t.Fatalf("changed-since(mixed) files = %+v, want added=2 unchanged=1", fileCounts)
		}

		// 4. Overlay (batched ResolveBatch)
		targets, err := factStore.readDeltaOverlayTargets(ctx)
		if err != nil {
			t.Fatalf("readDeltaOverlayTargets(mixed): %v", err)
		}
		var target deltaOverlayTarget
		for _, item := range targets {
			if item.scopeID == scopeID {
				target = item
			}
		}
		overlaid, err := factStore.overlayDeltaBase(ctx, deltaOverlayTelemetry{read: "test"}, []deltaOverlayTarget{target},
			[]facts.Envelope{d2Facts[1]}, []facts.Envelope{fFacts[1], d1Facts[1]})
		if err != nil {
			t.Fatalf("overlayDeltaBase(mixed): %v", err)
		}
		var overlayFiles []string
		for _, env := range overlaid {
			if env.FactKind == "file" {
				overlayFiles = append(overlayFiles, env.Payload["relative_path"].(string))
			}
		}
		sort.Strings(overlayFiles)
		if !reflect.DeepEqual(overlayFiles, wantFiles) {
			t.Fatalf("overlayDeltaBase(mixed) files = %v, want %v", overlayFiles, wantFiles)
		}

		// 5. Completeness
		snap, err := deltaunion.NewCompletenessStore(sqlDB).ReadActive(ctx, []string{scopeID})
		if err != nil {
			t.Fatalf("ReadDeltaUnionActive(mixed): %v", err)
		}
		exps := assembleDeltaUnionExpectationsForTest(snap)
		if len(exps) != 1 || len(exps[0].Files) != 3 {
			t.Fatalf("completeness(mixed) = %+v, want 3 files", exps)
		}
	})

	t.Run("R-F4 chained deletions and unfenced filesystem successor guard", func(t *testing.T) {
		// Subcase A: F has 2 files {f1, f2}; D1 adds {d1_a, d1_b} (effective = 4).
		// D2 deletes {d1_a, d1_b} leaving 2 files (exact half of 4 -> must STORE).
		// Old F-only anchor math computed 2 - 2 + 0 = 0 < 1 and falsely refused!
		const chainScope = "v2-rf4-chain-scope"
		const chainRepo = "repo-v2-rf4-chain"
		t0, t1, t2 := now.Add(-3*time.Minute), now.Add(-2*time.Minute), now.Add(-1*time.Minute)
		seedV2ScopeAndGeneration(t, ctx, database, chainScope, chainRepo, "rf4-f", false, false, "superseded", "sha-f", "", "", t0, t0, false)
		seedV2ScopeAndGeneration(t, ctx, database, chainScope, chainRepo, "rf4-d1", true, true, "active", "sha-d1", "sha-f", "sha-f", t1, t1, true)
		if err := factStore.UpsertFacts(ctx, []facts.Envelope{
			mkEnv(chainScope, "rf4-f", t0, "repository", "repository:"+chainRepo, "rf4-f-repo", map[string]any{"repo_id": chainRepo, "path": "/repo"}),
			mkEnv(chainScope, "rf4-f", t0, "file", "file:"+chainRepo+":f1.go", "rf4-f-1", map[string]any{"repo_id": chainRepo, "relative_path": "f1.go"}),
			mkEnv(chainScope, "rf4-f", t0, "file", "file:"+chainRepo+":f2.go", "rf4-f-2", map[string]any{"repo_id": chainRepo, "relative_path": "f2.go"}),
			mkEnv(chainScope, "rf4-d1", t1, "repository", "repository:"+chainRepo, "rf4-d1-repo", map[string]any{
				"repo_id": chainRepo, "path": "/repo", "delta_generation": true, "delta_incremental": true,
				"delta_relative_paths": []any{"d1_a.go", "d1_b.go"},
			}),
			mkEnv(chainScope, "rf4-d1", t1, "file", "file:"+chainRepo+":d1_a.go", "rf4-d1-a", map[string]any{"repo_id": chainRepo, "relative_path": "d1_a.go"}),
			mkEnv(chainScope, "rf4-d1", t1, "file", "file:"+chainRepo+":d1_b.go", "rf4-d1-b", map[string]any{"repo_id": chainRepo, "relative_path": "d1_b.go"}),
		}); err != nil {
			t.Fatalf("UpsertFacts(rf4 chain): %v", err)
		}
		cand := backfill.UnchangedGenerationCandidate{GenerationID: "rf4-d1", Status: scope.GenerationStatusActive}
		genD2 := scope.ScopeGeneration{
			GenerationID: "rf4-d2", ScopeID: chainScope, TriggerKind: scope.TriggerKindSnapshot,
			IsDelta: true, DeltaBaselineCommitSHA: "sha-d1", DeltaUnionBaseCommitSHA: "sha-f",
			ObservedAt: t2, IngestedAt: t2, Status: scope.GenerationStatusPending,
		}
		prior, err := ingStore.SuccessorPriorForGuard(ctx, sqlDB, scope.IngestionScope{ScopeID: chainScope}, cand, true, genD2)
		if err != nil {
			t.Fatalf("SuccessorPriorForGuard(rf4 chain): %v", err)
		}
		if prior.AnchorMissing || prior.AnchorFiles != 4 {
			t.Fatalf("prior = (missing=%v anchorFiles=%d), want (false, 4)", prior.AnchorMissing, prior.AnchorFiles)
		}
		obs := newSuccessorObserver(genD2)
		obs.Observe(mkEnv(chainScope, "rf4-d2", t2, "repository", "repository:"+chainRepo, "rf4-d2-repo", map[string]any{
			"repo_id": chainRepo, "path": "/repo", "delta_generation": true, "delta_incremental": true,
			"delta_deleted_relative_paths": []any{"d1_a.go", "d1_b.go"},
		}))
		touchedOrLive, liveFiles := obs.UnionSets()
		touched := deltachain.CountEffectivePathsTouched(prior.AnchorEffectivePaths, obs.Scope, touchedOrLive)
		refuse, unionFiles := backfill.DecideDeltaFileUnion(prior.AnchorFiles, touched, liveFiles)
		if refuse || unionFiles != 2 {
			t.Fatalf("DecideDeltaFileUnion(delete D1 files) = (refuse=%v unionFiles=%d), want (false, 2)", refuse, unionFiles)
		}

		// Subcase B: Unfenced incremental filesystem delta resolves newest prior
		// activated full + intervening deltas instead of anchor_missing.
		const fsScope = "v2-rf4-fs-scope"
		const fsRepo = "repo-v2-rf4-fs"
		seedV2ScopeAndGeneration(t, ctx, database, fsScope, fsRepo, "rf4-fs-f", false, false, "superseded", "", "", "", t0, t0, false)
		seedV2ScopeAndGeneration(t, ctx, database, fsScope, fsRepo, "rf4-fs-d1", true, true, "active", "", "", "", t1, t1, true)
		if err := factStore.UpsertFacts(ctx, []facts.Envelope{
			mkEnv(fsScope, "rf4-fs-f", t0, "repository", "repository:"+fsRepo, "rf4-fs-f-repo", map[string]any{"repo_id": fsRepo, "path": "/fs"}),
			mkEnv(fsScope, "rf4-fs-f", t0, "file", "file:"+fsRepo+":a.go", "rf4-fs-f-a", map[string]any{"repo_id": fsRepo, "relative_path": "a.go"}),
			mkEnv(fsScope, "rf4-fs-f", t0, "file", "file:"+fsRepo+":b.go", "rf4-fs-f-b", map[string]any{"repo_id": fsRepo, "relative_path": "b.go"}),
			mkEnv(fsScope, "rf4-fs-d1", t1, "repository", "repository:"+fsRepo, "rf4-fs-d1-repo", map[string]any{
				"repo_id": fsRepo, "path": "/fs", "delta_generation": true, "delta_incremental": true,
				"delta_relative_paths": []any{"c.go"}, "delta_deleted_relative_paths": []any{"b.go"},
			}),
			mkEnv(fsScope, "rf4-fs-d1", t1, "file", "file:"+fsRepo+":c.go", "rf4-fs-d1-c", map[string]any{"repo_id": fsRepo, "relative_path": "c.go"}),
		}); err != nil {
			t.Fatalf("UpsertFacts(rf4 fs): %v", err)
		}
		fsCand := backfill.UnchangedGenerationCandidate{GenerationID: "rf4-fs-d1", Status: scope.GenerationStatusActive}
		fsGenD2 := scope.ScopeGeneration{
			GenerationID: "rf4-fs-d2", ScopeID: fsScope, TriggerKind: scope.TriggerKindSnapshot,
			IsDelta: true, ObservedAt: t2, IngestedAt: t2, Status: scope.GenerationStatusPending,
		}
		fsPrior, err := ingStore.SuccessorPriorForGuard(ctx, sqlDB, scope.IngestionScope{ScopeID: fsScope}, fsCand, true, fsGenD2)
		if err != nil {
			t.Fatalf("SuccessorPriorForGuard(rf4 fs): %v", err)
		}
		if fsPrior.AnchorMissing || fsPrior.AnchorID != "rf4-fs-f" || !reflect.DeepEqual(fsPrior.AnchorIDs, []string{"rf4-fs-f", "rf4-fs-d1"}) || fsPrior.AnchorFiles != 2 {
			t.Fatalf("unfenced fs prior = (missing=%v anchorID=%q anchorIDs=%v anchorFiles=%d), want (false, rf4-fs-f, [rf4-fs-f rf4-fs-d1], 2)",
				fsPrior.AnchorMissing, fsPrior.AnchorID, fsPrior.AnchorIDs, fsPrior.AnchorFiles)
		}
	})

	t.Run("M-4(a) supply chain asset manifest reader folds incremental chain on live PG18", func(t *testing.T) {
		const scopeID = "git://org/m4a-live"
		const repoID = "repo-m4a-live"
		t0, t1, t2 := now.Add(-3*time.Minute), now.Add(-2*time.Minute), now.Add(-1*time.Minute)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "m4a-f", false, false, "superseded", "sha-f", "", "", t0, t0, false)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "m4a-d1", true, true, "superseded", "sha-d1", "sha-f", "sha-f", t1, t1, false)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "m4a-d2", true, true, "active", "sha-d2", "sha-d1", "sha-f", t2, t2, true)
		if err := factStore.UpsertFacts(ctx, []facts.Envelope{
			{FactID: "m4a-f-repo", ScopeID: scopeID, GenerationID: "m4a-f", FactKind: "repository", StableFactKey: "repository:" + repoID, SchemaVersion: "1.0.0", CollectorKind: "git", ObservedAt: t0, SourceRef: facts.Ref{SourceSystem: "git", FactKey: "m4a-f-repo"}, Payload: map[string]any{"repo_id": repoID, "path": "/repo"}},
			{FactID: "m4a-f-lodash", ScopeID: scopeID, GenerationID: "m4a-f", FactKind: "content_entity", StableFactKey: "dep:lodash", SchemaVersion: "1.0.0", CollectorKind: "git", ObservedAt: t0, SourceRef: facts.Ref{SourceSystem: "git", FactKey: "m4a-f-lodash"}, Payload: map[string]any{"repo_id": repoID, "relative_path": "package.json", "entity_type": "Variable", "entity_metadata": map[string]any{"config_kind": "dependency", "package_name": "lodash", "version": "4.17.20"}}},
			{FactID: "m4a-f-gone", ScopeID: scopeID, GenerationID: "m4a-f", FactKind: "content_entity", StableFactKey: "dep:gone", SchemaVersion: "1.0.0", CollectorKind: "git", ObservedAt: t0, SourceRef: facts.Ref{SourceSystem: "git", FactKey: "m4a-f-gone"}, Payload: map[string]any{"repo_id": repoID, "relative_path": "gone/package.json", "entity_type": "Variable", "entity_metadata": map[string]any{"config_kind": "dependency", "package_name": "gone", "version": "1.0.0"}}},
			{FactID: "m4a-d1-repo", ScopeID: scopeID, GenerationID: "m4a-d1", FactKind: "repository", StableFactKey: "repository:" + repoID, SchemaVersion: "1.0.0", CollectorKind: "git", ObservedAt: t1, SourceRef: facts.Ref{SourceSystem: "git", FactKey: "m4a-d1-repo"}, Payload: map[string]any{"repo_id": repoID, "path": "/repo", "delta_generation": true, "delta_incremental": true, "delta_relative_paths": []any{"package.json"}, "delta_deleted_relative_paths": []any{"gone/package.json"}}},
			{FactID: "m4a-d1-lodash", ScopeID: scopeID, GenerationID: "m4a-d1", FactKind: "content_entity", StableFactKey: "dep:lodash", SchemaVersion: "1.0.0", CollectorKind: "git", ObservedAt: t1, SourceRef: facts.Ref{SourceSystem: "git", FactKey: "m4a-d1-lodash"}, Payload: map[string]any{"repo_id": repoID, "relative_path": "package.json", "entity_type": "Variable", "entity_metadata": map[string]any{"config_kind": "dependency", "package_name": "lodash", "version": "4.17.21"}}},
			{FactID: "m4a-d2-repo", ScopeID: scopeID, GenerationID: "m4a-d2", FactKind: "repository", StableFactKey: "repository:" + repoID, SchemaVersion: "1.0.0", CollectorKind: "git", ObservedAt: t2, SourceRef: facts.Ref{SourceSystem: "git", FactKey: "m4a-d2-repo"}, Payload: map[string]any{"repo_id": repoID, "path": "/repo", "delta_generation": true, "delta_incremental": true, "delta_relative_paths": []any{"README.md"}}},
		}); err != nil {
			t.Fatalf("UpsertFacts(m4a): %v", err)
		}

		for name, st := range map[string]supplychainindex.Store{
			"direct":          supplychainindex.NewStore(sqlDB),
			"manifest_reader": supplychainindex.NewStore(sqlDB).WithManifestReader(supplyfanout.SupplyChainImpactFanOutStore{Beginner: sqlDB, DB: sqlDB}),
		} {
			envs, refused, err := st.LoadEffectiveAssetManifestEnvelopes(ctx, scopeID, "m4a-d2")
			if err != nil || refused {
				t.Fatalf("%s LoadEffectiveAssetManifestEnvelopes = (refused=%v, err=%v), want loaded", name, refused, err)
			}
			versions := map[string]string{}
			for _, env := range envs {
				if env.FactKind != "content_entity" {
					continue
				}
				meta, _ := env.Payload["entity_metadata"].(map[string]any)
				pkg, _ := meta["package_name"].(string)
				ver, _ := meta["version"].(string)
				versions[pkg] = ver
			}
			if versions["lodash"] != "4.17.21" {
				t.Fatalf("%s lodash = %q, want 4.17.21 from D1", name, versions["lodash"])
			}
			if _, ok := versions["gone"]; ok {
				t.Fatalf("%s gone dependency resurrected from F: %v", name, versions)
			}
		}
	})

	t.Run("M-4(b) BackfillArgoCDManifestScopeIndexBatchQuery inherits monotonically across incremental chain", func(t *testing.T) {
		const scopeID = "v2-m4b-argocd-scope"
		const repoID = "repo-v2-m4b-argocd"
		t0, t1, t2 := now.Add(-3*time.Minute), now.Add(-2*time.Minute), now.Add(-1*time.Minute)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "m4b-f", false, false, "superseded", "sha-f", "", "", t0, t0, false)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "m4b-d1", true, true, "superseded", "sha-d1", "sha-f", "sha-f", t1, t1, false)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, "m4b-d2", true, true, "active", "sha-d2", "sha-d1", "sha-f", t2, t2, true)
		if err := factStore.UpsertFacts(ctx, []facts.Envelope{
			mkEnv(scopeID, "m4b-f", t0, "file", "file:"+repoID+":main.go", "m4b-f-main", map[string]any{"repo_id": repoID, "relative_path": "main.go"}),
			mkEnv(scopeID, "m4b-d1", t1, "file", "file:"+repoID+":argocd/app.yaml", "m4b-d1-argo", map[string]any{"repo_id": repoID, "relative_path": "argocd/app.yaml", "artifact_type": "argocd"}),
			mkEnv(scopeID, "m4b-d2", t2, "file", "file:"+repoID+":README.md", "m4b-d2-readme", map[string]any{"repo_id": repoID, "relative_path": "README.md"}),
		}); err != nil {
			t.Fatalf("UpsertFacts(m4b): %v", err)
		}
		if _, err := database.ExecContext(ctx, `DELETE FROM argocd_manifest_scope_index WHERE scope_id = $1`, scopeID); err != nil {
			t.Fatalf("clear argocd index: %v", err)
		}
		for range 5 {
			n, err := backfill.BackfillArgoCDManifestScopeIndex(ctx, sqlDB, 100)
			if err != nil {
				t.Fatalf("BackfillArgoCDManifestScopeIndex: %v", err)
			}
			if n == 0 {
				break
			}
		}
		var d2Argo, d2Config bool
		if err := database.QueryRowContext(ctx,
			`SELECT has_argocd_manifest, has_generator_config FROM argocd_manifest_scope_index WHERE scope_id = $1 AND generation_id = 'm4b-d2'`,
			scopeID).Scan(&d2Argo, &d2Config); err != nil {
			t.Fatalf("query backfilled m4b-d2: %v", err)
		}
		if !d2Argo || !d2Config {
			t.Fatalf("backfilled m4b-d2 = (has_argocd_manifest=%v, has_generator_config=%v), want (true, true) inherited from D1", d2Argo, d2Config)
		}
	})
}

// TestDeltaChainV2ConcurrentMultiWorkerContentionLive proves concurrent
// multi-worker delta ingestion, fast-path projection fact loads, batched
// ReadDeltaUnionActive completeness reads, and delta overlay reads converge
// cleanly on live PostgreSQL 18 without deadlocks, serialization errors, or
// dropped facts.
func TestDeltaChainV2ConcurrentMultiWorkerContentionLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	sqlDB := SQLDB{DB: database}
	factStore := NewFactStore(sqlDB)
	now := time.Now().UTC().Truncate(time.Second)
	mkEnv := func(scopeID, genID string, at time.Time, kind, stableKey, factID string, payload map[string]any) facts.Envelope {
		return facts.Envelope{
			FactID: factID, ScopeID: scopeID, GenerationID: genID,
			FactKind: kind, StableFactKey: stableKey,
			SchemaVersion: "1.0.0", CollectorKind: "git", ObservedAt: at,
			Payload: payload,
		}
	}

	const repoCount = 4
	const deltaSteps = 3
	scopeIDs := make([]string, repoCount)

	// Seed active full generation F for each repo before concurrent workers start.
	for r := range repoCount {
		scopeID := fmt.Sprintf("v2-contention-scope-%d", r)
		repoID := fmt.Sprintf("repo-v2-contention-%d", r)
		scopeIDs[r] = scopeID
		fGen := fmt.Sprintf("cont-r%d-f", r)
		t0 := now.Add(-10 * time.Minute)
		seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, fGen, false, false, "active", "sha-f", "", "", t0, t0, true)
		if err := factStore.UpsertFacts(ctx, []facts.Envelope{
			mkEnv(scopeID, fGen, t0, "repository", "repo:"+repoID, fGen+"-repo", map[string]any{"repo_id": repoID, "path": "/src/" + repoID}),
			mkEnv(scopeID, fGen, t0, "file", "file:"+repoID+":base.go", fGen+"-base", map[string]any{"repo_id": repoID, "relative_path": "base.go"}),
			mkEnv(scopeID, fGen, t0, "file", "file:"+repoID+":hot.go", fGen+"-hot", map[string]any{"repo_id": repoID, "relative_path": "hot.go"}),
		}); err != nil {
			t.Fatalf("seed full repo %d: %v", r, err)
		}
	}

	errCh := make(chan error, repoCount*2+4)
	var wg sync.WaitGroup

	// Writer workers: advance each repo through 3 chained incremental deltas concurrently,
	// exercising LoadProjectionFacts fast-path on every pending delta before activating it.
	for r := range repoCount {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			scopeID := scopeIDs[idx]
			repoID := fmt.Sprintf("repo-v2-contention-%d", idx)
			prevSHA := "sha-f"
			prevGen := fmt.Sprintf("cont-r%d-f", idx)
			for step := 1; step <= deltaSteps; step++ {
				genID := fmt.Sprintf("cont-r%d-d%d", idx, step)
				curSHA := fmt.Sprintf("sha-d%d", step)
				ts := now.Add(time.Duration(step) * time.Second)
				seedV2ScopeAndGeneration(t, ctx, database, scopeID, repoID, genID, true, true, "pending", curSHA, prevSHA, "sha-f", ts, time.Time{}, false)
				if err := factStore.UpsertFacts(ctx, []facts.Envelope{
					mkEnv(scopeID, genID, ts, "repository", "repo:"+repoID, genID+"-repo", map[string]any{
						"repo_id":                     repoID,
						"path":                        "/src/" + repoID,
						"delta_generation":            true,
						"delta_incremental":           true,
						"delta_baseline_commit_sha":   prevSHA,
						"delta_union_base_commit_sha": "sha-f",
						"delta_relative_paths":        []string{"hot.go"},
					}),
					mkEnv(scopeID, genID, ts, "file", "file:"+repoID+":hot.go", genID+"-hot", map[string]any{
						"repo_id":       repoID,
						"relative_path": "hot.go",
						"revision":      step,
					}),
				}); err != nil {
					errCh <- fmt.Errorf("repo %d step %d UpsertFacts: %w", idx, step, err)
					return
				}
				loaded, err := factStore.LoadProjectionFacts(ctx, projector.ScopeGenerationWork{
					Scope: scope.IngestionScope{
						ScopeID:                  scopeID,
						ActiveGenerationID:       prevGen,
						PreviousGenerationExists: true,
					},
					Generation: scope.ScopeGeneration{
						ScopeID:                 scopeID,
						GenerationID:            genID,
						Status:                  scope.GenerationStatusPending,
						IsDelta:                 true,
						SourceCommitSHA:         curSHA,
						DeltaBaselineCommitSHA:  prevSHA,
						DeltaUnionBaseCommitSHA: "sha-f",
					},
				})
				if err != nil {
					errCh <- fmt.Errorf("repo %d step %d LoadProjectionFacts: %w", idx, step, err)
					return
				}
				if loaded.UnionOutcome != projector.DeltaUnionFastPath {
					errCh <- fmt.Errorf("repo %d step %d outcome = %q, want fast_path", idx, step, loaded.UnionOutcome)
					return
				}
				if _, err := database.ExecContext(ctx,
					`UPDATE scope_generations SET status = 'superseded', superseded_at = $3 WHERE scope_id = $1 AND generation_id = $2`,
					scopeID, prevGen, ts,
				); err != nil {
					errCh <- fmt.Errorf("repo %d step %d supersede prev: %w", idx, step, err)
					return
				}
				if _, err := database.ExecContext(ctx,
					`UPDATE scope_generations SET status = 'active', activated_at = $3 WHERE scope_id = $1 AND generation_id = $2`,
					scopeID, genID, ts,
				); err != nil {
					errCh <- fmt.Errorf("repo %d step %d activate cur: %w", idx, step, err)
					return
				}
				if _, err := database.ExecContext(ctx,
					`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`,
					scopeID, genID,
				); err != nil {
					errCh <- fmt.Errorf("repo %d step %d update scope active: %w", idx, step, err)
					return
				}
				prevSHA = curSHA
				prevGen = genID
			}
		}(r)
	}

	// Reader workers: continuously run batched ReadDeltaUnionActive concurrently with writers.
	for reader := range 2 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for iter := range 6 {
				if _, err := deltaunion.NewCompletenessStore(sqlDB).ReadActive(ctx, scopeIDs); err != nil {
					errCh <- fmt.Errorf("reader %d iter %d ReadDeltaUnionActive: %w", id, iter, err)
					return
				}
			}
		}(reader)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	// Final convergence check: batched ReadDeltaUnionActive across all 4 scopes sees
	// both unchanged base.go (from F) and hot.go (from D3) for every scope.
	snap, err := deltaunion.NewCompletenessStore(sqlDB).ReadActive(ctx, scopeIDs)
	if err != nil {
		t.Fatalf("final ReadDeltaUnionActive: %v", err)
	}
	expectations := assembleDeltaUnionExpectationsForTest(snap)
	if len(expectations) != repoCount {
		t.Fatalf("len(expectations) = %d, want %d", len(expectations), repoCount)
	}
	for _, exp := range expectations {
		if _, ok := exp.Files["base.go"]; !ok {
			t.Fatalf("scope %s missing unchanged base.go after concurrent deltas: %v", exp.ScopeID, exp.Files)
		}
		if _, ok := exp.Files["hot.go"]; !ok {
			t.Fatalf("scope %s missing hot.go after concurrent deltas: %v", exp.ScopeID, exp.Files)
		}
	}
}
