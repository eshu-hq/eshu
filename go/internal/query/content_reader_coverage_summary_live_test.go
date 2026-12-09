// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestRepositoryCoverageSummaryRollupLive proves migration 468 (#12420) end to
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
//  6. Logs EXPLAIN (ANALYZE, BUFFERS) timing and shared buffer hits comparing
//     live aggregate vs O(1) PK rollup hit on a seeded multi-thousand-row repo.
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
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
) VALUES
    ('f-old-keep',    $1, 'gen-ret-old',    'file',           'keep.go',     'git', 'keep.go',     $2, $2, FALSE, jsonb_build_object('repo_id', $4::text, 'relative_path', 'keep.go')),
    ('f-old-stale',   $1, 'gen-ret-old',    'file',           'stale.py',    'git', 'stale.py',    $2, $2, FALSE, jsonb_build_object('repo_id', $4::text, 'relative_path', 'stale.py')),
    ('f-act-keep',    $1, 'gen-ret-active', 'file',           'keep.go',     'git', 'keep.go',     $3, $3, FALSE, jsonb_build_object('repo_id', $4::text, 'relative_path', 'keep.go')),
    ('e-old-keep',    $1, 'gen-ret-old',    'content_entity', 'e-ret-keep',  'git', 'e-ret-keep',  $2, $2, FALSE, jsonb_build_object('repo_id', $4::text, 'entity_id', 'e-ret-keep')),
    ('e-old-stale',   $1, 'gen-ret-old',    'content_entity', 'e-ret-stale', 'git', 'e-ret-stale', $2, $2, FALSE, jsonb_build_object('repo_id', $4::text, 'entity_id', 'e-ret-stale')),
    ('e-act-keep',    $1, 'gen-ret-active', 'content_entity', 'e-ret-keep',  'git', 'e-ret-keep',  $3, $3, FALSE, jsonb_build_object('repo_id', $4::text, 'entity_id', 'e-ret-keep'))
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

	// 6. Seed a multi-thousand-row repo and log EXPLAIN (ANALYZE, BUFFERS)
	// before (live aggregate) vs after (O(1) PK rollup lookup) measurements.
	const benchRepo = "repository:r_coverage_bench"
	if _, err := db.ExecContext(ctx, `
INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at, language)
SELECT $1, 'src/pkg' || (i % 50) || '/file_' || i || '.go', 'package p', 'h' || i, 10,
       timestamptz '2026-06-01 00:00:00+00' + (i % 3600) * interval '1 second',
       (ARRAY['go','go','typescript','yaml','python'])[1 + (i % 5)]
FROM generate_series(1, 5000) AS i
`, benchRepo); err != nil {
		t.Fatalf("seed bench content_files: %v", err)
	}
	seedCoverageEntities(t, ctx, db, benchRepo, 20000)
	if _, err := db.ExecContext(ctx, `ANALYZE content_files; ANALYZE content_entities;`); err != nil {
		t.Fatalf("analyze bench tables: %v", err)
	}
	// Populate the rollup row via cold read write-through, then ANALYZE.
	benchCov, err := reader.RepositoryCoverage(ctx, benchRepo)
	if err != nil || benchCov.FileCount != 5000 || benchCov.EntityCount != 20000 {
		t.Fatalf("bench cold read = (%+v, %v), want 5000 files / 20000 entities", benchCov, err)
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
	t.Logf("COVERAGE_ROLLUP_BENCH files=5000 entities=20000 live_file_median_ms=%.3f live_entity_median_ms=%.3f live_total_median_ms=%.3f rollup_pk_median_ms=%.3f",
		median(liveFileMS), median(liveEntityMS), median(liveFileMS)+median(liveEntityMS), median(rollupMS))
	t.Logf("EXPLAIN_ROLLUP_PK:\n%s", rollupPlan)
	t.Logf("EXPLAIN_LIVE_FILES:\n%s", liveFilePlan)
	t.Logf("EXPLAIN_LIVE_ENTITIES:\n%s", liveEntityPlan)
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
