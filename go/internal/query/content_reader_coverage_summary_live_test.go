// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestRepositoryCoverageSummaryRollupLive proves migration 473 (#12420) end to
// end against real PostgreSQL:
//  1. ContentWriter.Write populates repository_content_coverage_summaries.
//  2. ContentReader.RepositoryCoverage serves the rollup via an O(1) Index Scan
//     on repository_content_coverage_summaries_pkey (verified by EXPLAIN ANALYZE).
//  3. Reindexing through ContentWriter.Write refreshes the rollup accurately.
//  4. Cold miss + ON CONFLICT (repo_id) DO NOTHING write-through populates a
//     missing row without overwriting an authoritative writer row, and skips
//     zero-count/nonexistent repos so no zombie zero rows are created.
//  5. RetirementPurger.PurgeRetired deletes the rollup row and records it in
//     the retirement ledger.
//  6. Proves asserted read (<50 ms, well below 2 s budget) and write-side
//     refresh (<500 ms budget on 50-file / 250-entity ContentWriter.Write)
//     thresholds with EXPLAIN (ANALYZE, BUFFERS) on a 25,000-file / 125,000-
//     entity repository.
func TestRepositoryCoverageSummaryRollupLive(t *testing.T) {
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN"),
		os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE"),
		4*time.Minute,
	)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("ApplyBootstrap(): %v", err)
	}

	const repoID = "repository:r_coverage_summary_live"
	const scopeID = "scope:git:coverage-summary-live"
	t1 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 1, 11, 0, 0, 0, time.UTC)

	writer := storagepostgres.NewContentWriter(storagepostgres.SQLDB{DB: db})
	writer.Now = func() time.Time { return t1 }

	// 1. Initial ContentWriter.Write populates repository_content_coverage_summaries.
	if _, err := writer.Write(ctx, content.Materialization{
		RepoID:       repoID,
		ScopeID:      scopeID,
		GenerationID: "gen-1",
		Records: []content.Record{
			{Path: "a.go", Body: "package a\nfunc Alpha() {}\n", Metadata: map[string]string{"language": "go"}},
			{Path: "b.go", Body: "package a\nfunc Beta() {}\n", Metadata: map[string]string{"language": "go"}},
			{Path: "deploy.yaml", Body: "kind: Deployment\n", Metadata: map[string]string{"language": "yaml"}},
		},
		Entities: []content.EntityRecord{
			{EntityID: "e-alpha", Path: "a.go", EntityType: "Function", EntityName: "Alpha", StartLine: 2, EndLine: 2, Language: "go"},
			{EntityID: "e-beta", Path: "b.go", EntityType: "Function", EntityName: "Beta", StartLine: 2, EndLine: 2, Language: "go"},
			{EntityID: "e-deploy", Path: "deploy.yaml", EntityType: "K8sResource", EntityName: "app", StartLine: 1, EndLine: 1, Language: "yaml"},
		},
	}); err != nil {
		t.Fatalf("initial ContentWriter.Write(): %v", err)
	}

	reader := NewContentReader(db).WithCoverageSummaryWriter(db)
	got, err := reader.RepositoryCoverage(ctx, repoID)
	if err != nil {
		t.Fatalf("RepositoryCoverage(initial): %v", err)
	}
	if !got.Available || got.FileCount != 3 || got.EntityCount != 3 {
		t.Fatalf("initial coverage = %+v, want Available=true FileCount=3 EntityCount=3", got)
	}
	wantLangs := []querycontract.RepositoryLanguageCount{
		{Language: "go", FileCount: 2},
		{Language: "yaml", FileCount: 1},
	}
	if !reflect.DeepEqual(got.Languages, wantLangs) {
		t.Fatalf("initial Languages = %#v, want %#v", got.Languages, wantLangs)
	}
	wantTypes := []querycontract.RepositoryEntityTypeCount{
		{EntityType: "Function", Count: 2},
		{EntityType: "K8sResource", Count: 1},
	}
	if !reflect.DeepEqual(got.EntityTypes, wantTypes) {
		t.Fatalf("initial EntityTypes = %#v, want %#v", got.EntityTypes, wantTypes)
	}
	if !got.FileIndexedAt.Equal(t1) || !got.EntityIndexedAt.Equal(t1) {
		t.Fatalf("initial timestamps = (%v, %v), want (%v, %v)", got.FileIndexedAt, got.EntityIndexedAt, t1, t1)
	}

	// 2. Verify O(1) PK Index Scan on repository_content_coverage_summaries_pkey
	// (seed enough rows first so Postgres picks the primary-key index scan
	// rather than a 1-row sequential scan).
	if _, err := db.ExecContext(ctx, `
INSERT INTO repository_content_coverage_summaries (repo_id, file_count, entity_count, languages, entity_types, updated_at)
SELECT 'repository:r_filler_' || i, 10, 50, '[{"language":"go","file_count":10}]'::jsonb, '[{"entity_type":"Function","count":50}]'::jsonb, NOW()
FROM generate_series(1, 500) AS i
`); err != nil {
		t.Fatalf("seed filler summary rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, "ANALYZE repository_content_coverage_summaries"); err != nil {
		t.Fatalf("analyze summaries: %v", err)
	}
	planText := explainCoverageText(t, ctx, db, repositoryCoverageSummarySQL, repoID)
	if !strings.Contains(planText, "Index Scan") || !strings.Contains(planText, "repository_content_coverage_summaries_pkey") {
		t.Fatalf("expected Index Scan on repository_content_coverage_summaries_pkey, got plan:\n%s", planText)
	}

	// 3. Reindex refresh updates the rollup row accurately.
	writer.Now = func() time.Time { return t2 }
	if _, err := writer.Write(ctx, content.Materialization{
		RepoID:       repoID,
		ScopeID:      scopeID,
		GenerationID: "gen-2",
		Records: []content.Record{
			{Path: "c.py", Body: "def gamma(): pass\n", Metadata: map[string]string{"language": "python"}},
			{Path: "deploy.yaml", Deleted: true},
		},
		Entities: []content.EntityRecord{
			{EntityID: "e-gamma", Path: "c.py", EntityType: "Function", EntityName: "gamma", StartLine: 1, EndLine: 1, Language: "python"},
			{EntityID: "e-deploy", Path: "deploy.yaml", EntityType: "K8sResource", EntityName: "app", StartLine: 1, EndLine: 1, Language: "yaml", Deleted: true},
		},
	}); err != nil {
		t.Fatalf("reindex ContentWriter.Write(): %v", err)
	}
	refreshed, err := reader.RepositoryCoverage(ctx, repoID)
	if err != nil {
		t.Fatalf("RepositoryCoverage(refreshed): %v", err)
	}
	if refreshed.FileCount != 3 || refreshed.EntityCount != 3 {
		t.Fatalf("refreshed counts = (%d, %d), want (3, 3)", refreshed.FileCount, refreshed.EntityCount)
	}
	wantRefreshedLangs := []querycontract.RepositoryLanguageCount{
		{Language: "go", FileCount: 2},
		{Language: "python", FileCount: 1},
	}
	if !reflect.DeepEqual(refreshed.Languages, wantRefreshedLangs) {
		t.Fatalf("refreshed Languages = %#v, want %#v", refreshed.Languages, wantRefreshedLangs)
	}
	if !refreshed.FileIndexedAt.Equal(t2) || !refreshed.EntityIndexedAt.Equal(t2) {
		t.Fatalf("refreshed timestamps = (%v, %v), want (%v, %v)", refreshed.FileIndexedAt, refreshed.EntityIndexedAt, t2, t2)
	}

	// 4a. Stale write-through (ON CONFLICT DO NOTHING) never overwrites an
	// authoritative ContentWriter rollup row.
	if _, err := db.ExecContext(ctx, insertRepositoryCoverageSummaryWriteThroughSQL,
		repoID, int64(999), int64(999), t1, t1, `[{"language":"rust","file_count":999}]`, `[{"entity_type":"Struct","count":999}]`,
	); err != nil {
		t.Fatalf("stale write-through exec: %v", err)
	}
	afterStale, err := reader.RepositoryCoverage(ctx, repoID)
	if err != nil {
		t.Fatalf("RepositoryCoverage(after stale write-through): %v", err)
	}
	if afterStale.FileCount != 3 || afterStale.EntityCount != 3 || !reflect.DeepEqual(afterStale.Languages, wantRefreshedLangs) {
		t.Fatalf("stale write-through clobbered authoritative rollup: got %+v", afterStale)
	}

	// 4b. Cold miss populates missing rollup row on fallback read.
	if _, err := db.ExecContext(ctx, `DELETE FROM repository_content_coverage_summaries WHERE repo_id = $1`, repoID); err != nil {
		t.Fatalf("delete summary row for cold miss: %v", err)
	}
	cold, err := reader.RepositoryCoverage(ctx, repoID)
	if err != nil {
		t.Fatalf("RepositoryCoverage(cold miss): %v", err)
	}
	if cold.FileCount != 3 || cold.EntityCount != 3 || !reflect.DeepEqual(cold.Languages, wantRefreshedLangs) {
		t.Fatalf("cold miss coverage = %+v, want (3, 3, %#v)", cold, wantRefreshedLangs)
	}
	var summaryRows int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM repository_content_coverage_summaries WHERE repo_id = $1`, repoID).Scan(&summaryRows); err != nil {
		t.Fatalf("count summary rows after write-through: %v", err)
	}
	if summaryRows != 1 {
		t.Fatalf("summary rows after cold write-through = %d, want 1", summaryRows)
	}

	// 4c. Zero-count / nonexistent repo creates no zombie zero-count rollup row.
	absent, err := reader.RepositoryCoverage(ctx, "repository:r_does_not_exist")
	if err != nil {
		t.Fatalf("RepositoryCoverage(nonexistent): %v", err)
	}
	if absent.FileCount != 0 || absent.EntityCount != 0 {
		t.Fatalf("nonexistent coverage = %+v, want zero counts", absent)
	}
	var absentRows int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM repository_content_coverage_summaries WHERE repo_id = $1`, "repository:r_does_not_exist").Scan(&absentRows); err != nil {
		t.Fatalf("count nonexistent summary rows: %v", err)
	}
	if absentRows != 0 {
		t.Fatalf("nonexistent repo created %d zombie summary rows, want 0", absentRows)
	}

	// 5. RetirementPurger.PurgeRetired deletes the rollup row cleanly.
	if _, err := db.ExecContext(ctx, `
INSERT INTO repository_retirements (
    retirement_id, repo_id, scope_id, state, phase, reason_code, reason_hash,
    actor_class, idempotency_key_hash, scope_id_hash, generation_ids_hash
) VALUES (
    'ret-coverage-live', $1, $2, 'pending', 'fenced', 'operator_retired', 'rh',
    'operator', 'ikh', 'sih', 'gih'
)
`, repoID, scopeID); err != nil {
		t.Fatalf("insert retirement tombstone: %v", err)
	}
	purger := storagepostgres.NewRetirementPurger(storagepostgres.SQLDB{DB: db}, storagepostgres.SQLDB{DB: db})
	purgeRes, err := purger.PurgeRetired(ctx, storagepostgres.PurgeRequest{RepoIDs: []string{repoID}})
	if err != nil {
		t.Fatalf("PurgeRetired(): %v", err)
	}
	if !reflect.DeepEqual(purgeRes.Completed, []string{repoID}) || len(purgeRes.Blocked) != 0 {
		t.Fatalf("PurgeRetired() = %+v, want Completed=[%s] Blocked=[]", purgeRes, repoID)
	}
	var afterPurgeRows int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM repository_content_coverage_summaries WHERE repo_id = $1`, repoID).Scan(&afterPurgeRows); err != nil {
		t.Fatalf("count summary rows after purge: %v", err)
	}
	if afterPurgeRows != 0 {
		t.Fatalf("summary rows after PurgeRetired = %d, want 0", afterPurgeRows)
	}
	var rowsDeletedRaw []byte
	if err := db.QueryRowContext(ctx, `SELECT rows_deleted FROM repository_retirements WHERE retirement_id = 'ret-coverage-live'`).Scan(&rowsDeletedRaw); err != nil {
		t.Fatalf("read rows_deleted ledger: %v", err)
	}
	var ledger map[string]int64
	if err := json.Unmarshal(rowsDeletedRaw, &ledger); err != nil {
		t.Fatalf("decode rows_deleted ledger: %v", err)
	}
	if ledger["repository_content_coverage_summaries"] != 1 {
		t.Fatalf("rows_deleted[repository_content_coverage_summaries] = %d, want 1 (ledger=%v)", ledger["repository_content_coverage_summaries"], ledger)
	}

	// 5b. GenerationRetentionStore.PruneSupersededGenerations invalidates
	// repository_content_coverage_summaries whenever content_files or
	// content_entities rows are pruned, so RepositoryCoverage returns exact
	// post-prune counts instead of stale pre-prune rollup numbers while leaving
	// unrelated repositories' summary rows intact (#12420).
	const retRepoID = "repository:r_coverage_retention_live"
	const retScopeID = "scope:git:coverage-retention-live"
	const untouchedRepoID = "repository:r_coverage_retention_untouched"
	oldAt := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	activeAt := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	writer.Now = func() time.Time { return activeAt }
	if _, err := writer.Write(ctx, content.Materialization{
		RepoID:       untouchedRepoID,
		ScopeID:      "scope:git:coverage-retention-untouched",
		GenerationID: "gen-untouched-1",
		Records:      []content.Record{{Path: "stay.go", Body: "package stay\n", Metadata: map[string]string{"language": "go"}}},
	}); err != nil {
		t.Fatalf("seed untouched repo via ContentWriter.Write(): %v", err)
	}
	if _, err := writer.Write(ctx, content.Materialization{
		RepoID:       retRepoID,
		ScopeID:      retScopeID,
		GenerationID: "gen-ret-old",
		Records: []content.Record{
			{Path: "keep.go", Body: "package p\nfunc Keep() {}\n", Metadata: map[string]string{"language": "go"}},
			{Path: "stale.py", Body: "def stale(): pass\n", Metadata: map[string]string{"language": "python"}},
		},
		Entities: []content.EntityRecord{
			{EntityID: "e-ret-keep", Path: "keep.go", EntityType: "Function", EntityName: "Keep", StartLine: 2, EndLine: 2, Language: "go"},
			{EntityID: "e-ret-stale", Path: "stale.py", EntityType: "Function", EntityName: "stale", StartLine: 1, EndLine: 1, Language: "python"},
		},
	}); err != nil {
		t.Fatalf("seed retention content via ContentWriter.Write(): %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id, payload
) VALUES (
    $1, 'repository', 'git', 'coverage-retention-live', 'git',
    'coverage-retention-live', $2, $2, 'active', 'gen-ret-active', '{}'::jsonb
)
`, retScopeID, activeAt); err != nil {
		t.Fatalf("seed retention scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, superseded_at
) VALUES
    ('gen-ret-old',    $1, 'snapshot', $2, $2, 'superseded', $2, $2),
    ('gen-ret-active', $1, 'snapshot', $3, $3, 'active',     $3, NULL)
`, retScopeID, oldAt, activeAt); err != nil {
		t.Fatalf("seed retention generations: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES
    ('f-old-keep',    $1, 'gen-ret-old',    'file',           'keep.go',     'git', 'keep.go',     $2, $2, FALSE, jsonb_build_object('repo_id', $4::text, 'relative_path', 'keep.go'), fact_domain_family('file')),
    ('f-old-stale',   $1, 'gen-ret-old',    'file',           'stale.py',    'git', 'stale.py',    $2, $2, FALSE, jsonb_build_object('repo_id', $4::text, 'relative_path', 'stale.py'), fact_domain_family('file')),
    ('f-act-keep',    $1, 'gen-ret-active', 'file',           'keep.go',     'git', 'keep.go',     $3, $3, FALSE, jsonb_build_object('repo_id', $4::text, 'relative_path', 'keep.go'), fact_domain_family('file')),
    ('e-old-keep',    $1, 'gen-ret-old',    'content_entity', 'e-ret-keep',  'git', 'e-ret-keep',  $2, $2, FALSE, jsonb_build_object('repo_id', $4::text, 'entity_id', 'e-ret-keep'), fact_domain_family('content_entity')),
    ('e-old-stale',   $1, 'gen-ret-old',    'content_entity', 'e-ret-stale', 'git', 'e-ret-stale', $2, $2, FALSE, jsonb_build_object('repo_id', $4::text, 'entity_id', 'e-ret-stale'), fact_domain_family('content_entity')),
    ('e-act-keep',    $1, 'gen-ret-active', 'content_entity', 'e-ret-keep',  'git', 'e-ret-keep',  $3, $3, FALSE, jsonb_build_object('repo_id', $4::text, 'entity_id', 'e-ret-keep'), fact_domain_family('content_entity'))
`, retScopeID, oldAt, activeAt, retRepoID); err != nil {
		t.Fatalf("seed retention facts: %v", err)
	}
	prePrune, err := reader.RepositoryCoverage(ctx, retRepoID)
	if err != nil || prePrune.FileCount != 2 || prePrune.EntityCount != 2 {
		t.Fatalf("pre-prune coverage = (%+v, %v), want 2 files / 2 entities", prePrune, err)
	}
	retStore := storagepostgres.NewGenerationRetentionStore(storagepostgres.SQLDB{DB: db})
	retStore.Now = func() time.Time { return activeAt.Add(2 * time.Hour) }
	retRes, err := retStore.PruneSupersededGenerations(ctx, storagepostgres.GenerationRetentionPolicy{
		MinSupersededGenerations: 0,
		MaxSupersededAge:         time.Hour,
		BatchGenerationLimit:     10,
		BatchRowLimit:            10000,
		PolicyScope:              "global",
		PolicyRevision:           "12420-coverage-invalidation",
	})
	if err != nil {
		t.Fatalf("PruneSupersededGenerations(): %v", err)
	}
	if retRes.GenerationsPruned != 1 || retRes.RowsPruned["content_files"] != 1 || retRes.RowsPruned["content_entities"] != 1 {
		t.Fatalf("PruneSupersededGenerations() = %+v, want 1 generation, 1 content_file, 1 content_entity pruned", retRes)
	}
	var retSummaryRows int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM repository_content_coverage_summaries WHERE repo_id = $1`, retRepoID).Scan(&retSummaryRows); err != nil {
		t.Fatalf("count retention summary rows after prune: %v", err)
	}
	if retSummaryRows != 0 {
		t.Fatalf("summary rows after generation-retention prune = %d, want 0 (invalidated)", retSummaryRows)
	}
	var untouchedSummaryRows int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM repository_content_coverage_summaries WHERE repo_id = $1`, untouchedRepoID).Scan(&untouchedSummaryRows); err != nil {
		t.Fatalf("count untouched summary rows after prune: %v", err)
	}
	if untouchedSummaryRows != 1 {
		t.Fatalf("untouched repo summary rows after prune = %d, want 1", untouchedSummaryRows)
	}
	postPrune, err := reader.RepositoryCoverage(ctx, retRepoID)
	if err != nil {
		t.Fatalf("RepositoryCoverage(post-prune): %v", err)
	}
	if !postPrune.Available || postPrune.FileCount != 1 || postPrune.EntityCount != 1 {
		t.Fatalf("post-prune coverage = %+v, want Available=true FileCount=1 EntityCount=1", postPrune)
	}
	wantPostPruneLangs := []querycontract.RepositoryLanguageCount{{Language: "go", FileCount: 1}}
	if !reflect.DeepEqual(postPrune.Languages, wantPostPruneLangs) {
		t.Fatalf("post-prune Languages = %#v, want %#v", postPrune.Languages, wantPostPruneLangs)
	}

	// 5c. Migration 475 (#12415) idempotent backfill against real PostgreSQL:
	// pre-existing content_files / content_entities rows across files-only,
	// entities-only, files+entities, and pre-existing summary repositories.
	t.Run("migration_475_backfill_idempotent_and_preserves_existing", func(t *testing.T) {
		const (
			repoFilesOnly    = "repository:r_mig475_files_only"
			repoEntitiesOnly = "repository:r_mig475_entities_only"
			repoBoth         = "repository:r_mig475_both"
			repoExisting     = "repository:r_mig475_existing"
		)
		tF1 := time.Date(2026, 6, 2, 10, 0, 0, 0, time.UTC)
		tF2 := time.Date(2026, 6, 2, 11, 0, 0, 0, time.UTC)
		tE1 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
		tE2 := time.Date(2026, 6, 2, 13, 0, 0, 0, time.UTC)
		tSentinel := time.Date(2026, 5, 15, 8, 0, 0, 0, time.UTC)

		if _, err := db.ExecContext(ctx, `
INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at, language)
VALUES
    ($1, 'a.go', 'package a', 'hf1', 1, $4, 'go'),
    ($1, 'b.go', 'package b', 'hf2', 1, $5, 'go'),
    ($1, 'README', 'hello', 'hf3', 1, $4, NULL),
    ($2, 'main.py', 'print(1)', 'hb1', 1, $4, 'python'),
    ($2, 'util.py', 'print(2)', 'hb2', 1, $5, 'python'),
    ($2, 'cmd.go', 'package main', 'hb3', 1, $4, 'go'),
    ($3, 'cfg.yaml', 'k: v', 'he1', 1, $4, 'yaml')
`, repoFilesOnly, repoBoth, repoExisting, tF1, tF2); err != nil {
			t.Fatalf("seed mig475 content_files: %v", err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO content_entities (entity_id, repo_id, relative_path, entity_type, entity_name, start_line, end_line, source_cache, indexed_at)
VALUES
    ('e474:eo:1', $1, 'x.go', 'Function', 'F1', 1, 2, 'func F1(){}', $3),
    ('e474:eo:2', $1, 'x.go', 'Function', 'F2', 3, 4, 'func F2(){}', $4),
    ('e474:eo:3', $1, 'x.go', 'Struct',   'S1', 5, 6, 'type S1 struct{}', $3),
    ('e474:b:1',  $2, 'main.py', 'Class', 'C1', 1, 2, 'class C1: pass', $3),
    ('e474:b:2',  $2, 'main.py', 'Class', 'C2', 3, 4, 'class C2: pass', $4),
    ('e474:b:3',  $2, 'util.py', 'Class', 'C3', 1, 2, 'class C3: pass', $3),
    ('e474:b:4',  $2, 'cmd.go', 'Function', 'main', 1, 2, 'func main(){}', $3)
`, repoEntitiesOnly, repoBoth, tE1, tE2); err != nil {
			t.Fatalf("seed mig475 content_entities: %v", err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO repository_content_coverage_summaries (
    repo_id, file_count, entity_count, file_indexed_at, entity_indexed_at, languages, entity_types, updated_at
) VALUES (
    $1, 777, 888, $2, $2, '[{"language":"sentinel","file_count":777}]'::jsonb, '[{"entity_type":"Sentinel","count":888}]'::jsonb, $2
)
`, repoExisting, tSentinel); err != nil {
			t.Fatalf("seed mig475 pre-existing summary: %v", err)
		}

		mig475SQL := storagepostgres.MigrationSQL("backfill_repository_content_coverage_summaries")
		if mig475SQL == "" {
			t.Fatal("MigrationSQL(backfill_repository_content_coverage_summaries) is empty")
		}
		res1, err := db.ExecContext(ctx, mig475SQL)
		if err != nil {
			t.Fatalf("migration 475 first run: %v", err)
		}
		inserted1, err := res1.RowsAffected()
		if err != nil {
			t.Fatalf("migration 475 first run RowsAffected: %v", err)
		}
		if inserted1 < 3 {
			t.Fatalf("migration 475 first run inserted %d rows, want >= 3", inserted1)
		}

		// Read purely from the backfilled summary rows (no write-through writer).
		readOnlyReader := NewContentReader(db)

		gotFilesOnly, err := readOnlyReader.RepositoryCoverage(ctx, repoFilesOnly)
		if err != nil {
			t.Fatalf("RepositoryCoverage(files_only): %v", err)
		}
		wantFilesOnly := RepositoryContentCoverage{
			Available:     true,
			FileCount:     3,
			EntityCount:   0,
			FileIndexedAt: tF2,
			Languages: []querycontract.RepositoryLanguageCount{
				{Language: "go", FileCount: 2},
				{Language: "unknown", FileCount: 1},
			},
			EntityTypes: []querycontract.RepositoryEntityTypeCount{},
		}
		if !reflect.DeepEqual(gotFilesOnly, wantFilesOnly) {
			t.Fatalf("files_only coverage = %+v, want %+v", gotFilesOnly, wantFilesOnly)
		}

		gotEntitiesOnly, err := readOnlyReader.RepositoryCoverage(ctx, repoEntitiesOnly)
		if err != nil {
			t.Fatalf("RepositoryCoverage(entities_only): %v", err)
		}
		wantEntitiesOnly := RepositoryContentCoverage{
			Available:       true,
			FileCount:       0,
			EntityCount:     3,
			EntityIndexedAt: tE2,
			Languages:       []querycontract.RepositoryLanguageCount{},
			EntityTypes: []querycontract.RepositoryEntityTypeCount{
				{EntityType: "Function", Count: 2},
				{EntityType: "Struct", Count: 1},
			},
		}
		if !reflect.DeepEqual(gotEntitiesOnly, wantEntitiesOnly) {
			t.Fatalf("entities_only coverage = %+v, want %+v", gotEntitiesOnly, wantEntitiesOnly)
		}

		gotBoth, err := readOnlyReader.RepositoryCoverage(ctx, repoBoth)
		if err != nil {
			t.Fatalf("RepositoryCoverage(both): %v", err)
		}
		wantBoth := RepositoryContentCoverage{
			Available:       true,
			FileCount:       3,
			EntityCount:     4,
			FileIndexedAt:   tF2,
			EntityIndexedAt: tE2,
			Languages: []querycontract.RepositoryLanguageCount{
				{Language: "python", FileCount: 2},
				{Language: "go", FileCount: 1},
			},
			EntityTypes: []querycontract.RepositoryEntityTypeCount{
				{EntityType: "Class", Count: 3},
				{EntityType: "Function", Count: 1},
			},
		}
		if !reflect.DeepEqual(gotBoth, wantBoth) {
			t.Fatalf("both coverage = %+v, want %+v", gotBoth, wantBoth)
		}

		gotExisting, err := readOnlyReader.RepositoryCoverage(ctx, repoExisting)
		if err != nil {
			t.Fatalf("RepositoryCoverage(existing): %v", err)
		}
		if gotExisting.FileCount != 777 || gotExisting.EntityCount != 888 ||
			!reflect.DeepEqual(gotExisting.Languages, []querycontract.RepositoryLanguageCount{{Language: "sentinel", FileCount: 777}}) {
			t.Fatalf("pre-existing summary row was clobbered by migration 475: got %+v", gotExisting)
		}

		var existingUpdatedAt time.Time
		if err := db.QueryRowContext(ctx, `SELECT updated_at FROM repository_content_coverage_summaries WHERE repo_id = $1`, repoExisting).Scan(&existingUpdatedAt); err != nil {
			t.Fatalf("read existing updated_at: %v", err)
		}
		if !existingUpdatedAt.Equal(tSentinel) {
			t.Fatalf("existing updated_at = %v, want %v (preserved by ON CONFLICT DO NOTHING)", existingUpdatedAt, tSentinel)
		}

		// Re-running migration 475 must be strictly idempotent (0 rows affected).
		res2, err := db.ExecContext(ctx, mig475SQL)
		if err != nil {
			t.Fatalf("migration 475 second run: %v", err)
		}
		inserted2, err := res2.RowsAffected()
		if err != nil {
			t.Fatalf("migration 475 second run RowsAffected: %v", err)
		}
		if inserted2 != 0 {
			t.Fatalf("migration 475 second run affected %d rows, want 0 (strict idempotency)", inserted2)
		}
	})

	// 6. Seed a 25,000-file / 125,000-entity monorepo and assert both read-side
	// O(1) PK rollup (<50 ms vs 2,000 ms budget) and write-side refresh
	// (<500 ms budget on a 50-file / 250-entity incremental ContentWriter.Write).
	const benchRepo = "repository:r_coverage_bench"
	const benchFiles = 25000
	const benchEntities = 125000
	if _, err := db.ExecContext(ctx, `
INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at, language)
SELECT $1, 'src/pkg' || (i % 50) || '/file_' || i || '.go', 'package p', 'h' || i, 10,
       timestamptz '2026-06-01 00:00:00+00' + (i % 3600) * interval '1 second',
       (ARRAY['go','go','typescript','yaml','python'])[1 + (i % 5)]
FROM generate_series(1, $2::int) AS i
`, benchRepo, benchFiles); err != nil {
		t.Fatalf("seed bench content_files: %v", err)
	}
	seedCoverageEntities(t, ctx, db, benchRepo, benchEntities)
	if _, err := db.ExecContext(ctx, `ANALYZE content_files; ANALYZE content_entities;`); err != nil {
		t.Fatalf("analyze bench tables: %v", err)
	}
	// Populate the rollup row via cold read write-through, then ANALYZE.
	benchCov, err := reader.RepositoryCoverage(ctx, benchRepo)
	if err != nil || benchCov.FileCount != benchFiles || benchCov.EntityCount != benchEntities {
		t.Fatalf("bench cold read = (%+v, %v), want %d files / %d entities", benchCov, err, benchFiles, benchEntities)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE repository_content_coverage_summaries`); err != nil {
		t.Fatalf("analyze summaries: %v", err)
	}

	var liveFileMS, liveEntityMS, rollupMS []float64
	for i := 0; i < 5; i++ {
		liveFileMS = append(liveFileMS, explainCoverageStatementForRepo(t, ctx, db, repositoryFileCoverageSQL, benchRepo))
		liveEntityMS = append(liveEntityMS, explainCoverageStatementForRepo(t, ctx, db, repositoryEntityCoverageSQL, benchRepo))
		rollupMS = append(rollupMS, explainCoverageStatementForRepo(t, ctx, db, repositoryCoverageSummarySQL, benchRepo))
	}
	rollupPlan := explainCoverageText(t, ctx, db, repositoryCoverageSummarySQL, benchRepo)
	liveFilePlan := explainCoverageText(t, ctx, db, repositoryFileCoverageSQL, benchRepo)
	liveEntityPlan := explainCoverageText(t, ctx, db, repositoryEntityCoverageSQL, benchRepo)
	liveTotalMedian := median(liveFileMS) + median(liveEntityMS)
	rollupMedian := median(rollupMS)
	rollupMax := slices.Max(rollupMS)
	if !strings.Contains(rollupPlan, "repository_content_coverage_summaries_pkey") {
		t.Fatalf("bench rollup plan did not use PK index:\n%s", rollupPlan)
	}
	if rollupMax >= 50.0 {
		t.Fatalf("bench rollup max = %.3f ms, want < 50.0 ms (2,000 ms read budget)", rollupMax)
	}
	if rollupMedian >= liveTotalMedian {
		t.Fatalf("bench rollup median = %.3f ms >= live fallback median = %.3f ms", rollupMedian, liveTotalMedian)
	}

	// Assert write-side incremental delta ContentWriter.Write (50 files / 250 entities)
	// including refresh_coverage_summary stays strictly below the 500 ms budget
	// (1 warmup + 5 measured runs).
	delta := buildCoverageBenchDelta(benchRepo, 50, 5)
	if _, err := writer.Write(ctx, delta); err != nil {
		t.Fatalf("warmup ContentWriter.Write(25k/125k delta): %v", err)
	}
	var writeMS []float64
	for i := 0; i < 5; i++ {
		start := time.Now()
		if _, err := writer.Write(ctx, delta); err != nil {
			t.Fatalf("measured ContentWriter.Write(run=%d): %v", i, err)
		}
		writeMS = append(writeMS, float64(time.Since(start).Microseconds())/1000.0)
	}
	writeMax := slices.Max(writeMS)
	if writeMax >= 500.0 {
		t.Fatalf("bench write max (50f/250e delta + refresh_coverage_summary on 25k/125k repo) = %.3f ms, want < 500.0 ms", writeMax)
	}
	postWriteCov, err := reader.RepositoryCoverage(ctx, benchRepo)
	if err != nil || postWriteCov.FileCount != benchFiles+50 || postWriteCov.EntityCount != benchEntities+250 {
		t.Fatalf("post-write bench coverage = (%+v, %v), want %d files / %d entities", postWriteCov, err, benchFiles+50, benchEntities+250)
	}
	t.Logf("COVERAGE_ROLLUP_BENCH files=%d entities=%d live_total_median_ms=%.3f rollup_pk_median_ms=%.3f rollup_pk_max_ms=%.3f write_delta_median_ms=%.3f write_delta_max_ms=%.3f",
		benchFiles, benchEntities, liveTotalMedian, rollupMedian, rollupMax, median(writeMS), writeMax)
	t.Logf("EXPLAIN_ROLLUP_PK:\n%s", rollupPlan)
	t.Logf("EXPLAIN_LIVE_FILES:\n%s", liveFilePlan)
	t.Logf("EXPLAIN_LIVE_ENTITIES:\n%s", liveEntityPlan)
}

func buildCoverageBenchDelta(repoID string, fileCount, entitiesPerFile int) content.Materialization {
	records := make([]content.Record, 0, fileCount)
	entities := make([]content.EntityRecord, 0, fileCount*entitiesPerFile)
	for i := 0; i < fileCount; i++ {
		path := fmt.Sprintf("src/delta/file_%03d.go", i)
		records = append(records, content.Record{Path: path, Body: "package delta\nfunc Delta() {}\n", Metadata: map[string]string{"language": "go"}})
		for j := 0; j < entitiesPerFile; j++ {
			entities = append(entities, content.EntityRecord{
				EntityID: fmt.Sprintf("e-bench-delta-%03d-%02d", i, j), Path: path, EntityType: "Function",
				EntityName: fmt.Sprintf("Delta_%d_%d", i, j), StartLine: 2, EndLine: 2, Language: "go",
			})
		}
	}
	return content.Materialization{RepoID: repoID, ScopeID: "scope:git:coverage-bench", GenerationID: "gen-coverage-bench-delta", Records: records, Entities: entities}
}

func explainCoverageText(t *testing.T, ctx context.Context, db *sql.DB, statement, repoID string) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+statement, repoID)
	if err != nil {
		t.Fatalf("explain text: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("explain rows err: %v", err)
	}
	return strings.Join(lines, "\n")
}

func explainCoverageStatementForRepo(t *testing.T, ctx context.Context, db *sql.DB, statement, repoID string) float64 {
	t.Helper()
	var raw []byte
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+statement, repoID).Scan(&raw); err != nil {
		t.Fatalf("explain coverage statement: %v", err)
	}
	return executionTimeMS(t, raw)
}
