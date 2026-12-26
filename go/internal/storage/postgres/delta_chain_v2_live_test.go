// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason Incremental Indexing v2 disposable PostgreSQL 18 proof for cycle-safe incremental delta chains (F->D1->D2 revert/delete parity across all 7 Postgres readers, commit-SHA cycle F(A)->D1(B)->D2(A)->D3(C), over-depth/pruned refusal, unfenced incremental filesystem chain, retention clock-skew protection across all 3 retention queries, and O(changed) projector fast-path equivalence including PurgeEntities and delete-only deltas)
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE ESHU_GENERATION_RETENTION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/goldengate"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/searchdocs"
	"github.com/eshu-hq/eshu/go/internal/status/changedsince"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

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

		links, refused, _, err := resolveDeltaChainWithQueryer(ctx, sqlDB, nil, scopeID, "cyc-d3", deltaUnionCommitsFor("sha-a", "sha-a"))
		if err != nil || refused != nil {
			t.Fatalf("resolveDeltaChainWithQueryer(cycle) = (%+v, refused=%v, err=%v), want [cyc-f cyc-d1 cyc-d2 cyc-d3]", links, refused, err)
		}
		gotIDs := []string{links[0].generationID, links[1].generationID, links[2].generationID, links[3].generationID}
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
			retentionHashID("scope", scopeID), retentionHashID("generation", "cyc-d1"), now)
		if err != nil {
			t.Fatalf("insert retention event: %v", err)
		}
		_, refused, _, err = resolveDeltaChainWithQueryer(ctx, sqlDB, nil, scopeID, "cyc-d3", deltaUnionCommitsFor("sha-a", "sha-a"))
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
		_, refused, _, err := resolveDeltaChainWithQueryer(ctx, sqlDB, nil, scopeID, lastID, commits)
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

		links, refused, _, err := resolveDeltaChainWithQueryer(ctx, sqlDB, nil, scopeID, "fs-d2", deltaUnionCommits{})
		if err != nil || refused != nil {
			t.Fatalf("unfenced fs chain = (%+v, refused=%v, err=%v), want [fs-f fs-d1 fs-d2]", links, refused, err)
		}
		gotIDs := []string{links[0].generationID, links[1].generationID, links[2].generationID}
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

	policy := GenerationRetentionPolicy{
		MinSupersededGenerations: 24,
		MaxSupersededAge:         7 * 24 * time.Hour,
		HardMaxSupersededAge:     90 * 24 * time.Hour,
		BatchGenerationLimit:     20,
		BatchRowLimit:            1_000_000_000,
		PolicyScope:              "global",
		PolicyRevision:           "v2-clock-skew-live",
	}
	store := NewGenerationRetentionStore(SQLDB{DB: database})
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
		mkEnv("r-f", t0, EshuSearchDocumentFactKind, "doc:keep", "rf-doc-keep", searchDocPayload("doc:keep", "keep.go", "keep-f")),
		mkEnv("r-f", t0, EshuSearchDocumentFactKind, "doc:del", "rf-doc-del", searchDocPayload("doc:del", "del_d1.go", "del-f")),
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
		mkEnv("r-d1", t1, EshuSearchDocumentFactKind, "doc:d1_keep", "rd1-doc-keep", searchDocPayload("doc:d1_keep", "d1_keep.go", "d1-keep")),
		mkEnv("r-d1", t1, EshuSearchDocumentFactKind, "doc:d1_gone", "rd1-doc-gone", searchDocPayload("doc:d1_gone", "d1_gone.go", "d1-gone")),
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
		mkEnv("r-d2", t2, EshuSearchDocumentFactKind, "doc:d2_new", "rd2-doc-new", searchDocPayload("doc:d2_new", "d2_new.go", "d2-new")),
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

	// Reader 3: EshuSearchDocumentStore folds F -> D1 -> D2.
	docs, err := NewEshuSearchDocumentStore(sqlDB).ListActiveDocuments(ctx, EshuSearchDocumentFilter{ScopeID: scopeID, Limit: 50})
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
	cs, err := NewStatusStore(sqlDB).ComputeChangedSinceDelta(ctx, changedsince.Filter{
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
	snap, err := factStore.ReadDeltaUnionActive(ctx, []string{scopeID})
	if err != nil {
		t.Fatalf("Reader 5 ReadDeltaUnionActive: %v", err)
	}
	exps := goldengate.AssembleDeltaUnionExpectations(snap.Rows, snap.Deltas)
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
	if err := ingStore.persistArgoCDManifestScopeIndex(ctx, sqlDB, scope.IngestionScope{ScopeID: scopeID},
		scope.ScopeGeneration{GenerationID: "r-d1", ScopeID: scopeID, IsDelta: true},
		successorPrior{hasActive: true, activeID: "r-f"}, obsD1); err != nil {
		t.Fatalf("Reader 7 persist D1 argocd index: %v", err)
	}
	obsD2 := backfill.NewArgoCDManifestScopeObserver()
	_ = obsD2.Observe(d2Facts)
	if err := ingStore.persistArgoCDManifestScopeIndex(ctx, sqlDB, scope.IngestionScope{ScopeID: scopeID},
		scope.ScopeGeneration{GenerationID: "r-d2", ScopeID: scopeID, IsDelta: true},
		successorPrior{hasActive: true, activeID: "r-d1", anchorID: "r-f"}, obsD2); err != nil {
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
	contentWriter := NewContentWriter(sqlDB)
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
