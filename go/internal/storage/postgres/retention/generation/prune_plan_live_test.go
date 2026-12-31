// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation_test

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	retentiongeneration "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
)

// generationRetentionPruneCase is one content key shape the retention prunes
// must classify. candidate facts always sit in a generation being pruned.
type generationRetentionPruneCase struct {
	name string
	// retained lists the facts outside the pruned generations for the same key
	// (or a different repository or scope); each is "live" or "tombstone" and
	// names the generation that holds it.
	retained []generationRetentionRetainedFact
	// deleted is whether the content row for the key must be pruned.
	deleted bool
}

type generationRetentionRetainedFact struct {
	generation string
	repo       string
	tombstone  bool
}

// generationRetentionPruneCases cover every protection rule of the prunes: a
// live retained fact in the active generation or another scope protects a key;
// a tombstone, a different repository, or no retained fact does not.
var generationRetentionPruneCases = []generationRetentionPruneCase{
	{name: "candidate-only", deleted: true},
	{name: "kept-by-active", retained: []generationRetentionRetainedFact{{generation: "gen-active", repo: "repo-1"}}},
	{name: "tombstone-does-not-protect", retained: []generationRetentionRetainedFact{{generation: "gen-active", repo: "repo-1", tombstone: true}}, deleted: true},
	{name: "kept-by-other-scope", retained: []generationRetentionRetainedFact{{generation: "gen-other-scope", repo: "repo-1"}}},
	{name: "other-repo-does-not-protect", retained: []generationRetentionRetainedFact{{generation: "gen-active", repo: "repo-2"}}, deleted: true},
	{name: "tombstone-then-live-elsewhere-protects", retained: []generationRetentionRetainedFact{
		{generation: "gen-active", repo: "repo-1", tombstone: true},
		{generation: "gen-other-scope", repo: "repo-1"},
	}},
}

// generationRetentionContentPrunes are the three content prunes, in the order
// PruneSupersededGenerations runs them.
var generationRetentionContentPrunes = []struct{ name, statement string }{
	{"refs", pruneContentFileReferencesForGenerationsQuery},
	{"entities", pruneContentEntitiesForGenerationsQuery},
	{"files", pruneContentFilesForGenerationsQuery},
}

// TestGenerationRetentionContentPrunesDeleteExactRowsLive proves the three
// content prunes delete exactly the rows whose facts live only in the pruned
// generations, on the real migrated schema. The expected set is written out per
// case, not derived from the statements under test.
func TestGenerationRetentionContentPrunesDeleteExactRowsLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	seedGenerationRetentionPruneScopes(t, ctx, database)

	var wantEntities, wantFiles, wantRefs []string
	for _, c := range generationRetentionPruneCases {
		seedGenerationRetentionPruneCase(t, ctx, database, c)
		key := "repo-1|" + c.name
		if !c.deleted {
			wantEntities = append(wantEntities, key)
			wantFiles = append(wantFiles, key)
			wantRefs = append(wantRefs, key+"|r1", key+"|r2")
		}
	}
	// Rows no candidate fact names stay, as do rows behind an empty key.
	for _, row := range []struct{ repo, key string }{{"repo-1", "retained-only"}, {"repo-1", "no-fact"}} {
		seedGenerationRetentionPruneRows(t, ctx, database, row.repo, row.key)
		wantEntities = append(wantEntities, row.repo+"|"+row.key)
		wantFiles = append(wantFiles, row.repo+"|"+row.key)
		wantRefs = append(wantRefs, row.repo+"|"+row.key+"|r1", row.repo+"|"+row.key+"|r2")
	}
	seedGenerationRetentionPruneRows(t, ctx, database, "repo-1", "")
	wantEntities = append(wantEntities, "repo-1|")
	wantFiles = append(wantFiles, "repo-1|")
	wantRefs = append(wantRefs, "repo-1||r1", "repo-1||r2")
	for _, kind := range []string{"content_entity", "file"} {
		execRetentionSeed(t, ctx, database, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
    source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('empty-'||$1, 'scope-a', 'gen-cand-1', $1, 'empty-'||$1, 'git', 'empty-'||$1, now(), now(),
    '{"repo_id":"repo-1","entity_id":"","relative_path":""}'::jsonb, fact_domain_family($1))`, kind)
	}
	// A retained-only key: its only fact is in the active generation.
	seedGenerationRetentionPruneFact(t, ctx, database, "gen-active", "retained-only", "repo-1", false)

	candidates := []string{"gen-cand-1", "gen-cand-2"}
	for _, prune := range generationRetentionContentPrunes {
		name, statement := prune.name, prune.statement
		if _, err := database.ExecContext(ctx, statement, candidates); err != nil {
			t.Fatalf("prune %s: %v", name, err)
		}
	}

	assertGenerationRetentionKeys(t, ctx, database, "content_entities",
		`SELECT repo_id||'|'||entity_id FROM content_entities`, wantEntities)
	assertGenerationRetentionKeys(t, ctx, database, "content_files",
		`SELECT repo_id||'|'||relative_path FROM content_files`, wantFiles)
	assertGenerationRetentionKeys(t, ctx, database, "content_file_references",
		`SELECT repo_id||'|'||relative_path||'|'||reference_value FROM content_file_references`, wantRefs)
}

// TestGenerationRetentionContentPrunesFinishWithoutPlannerStatisticsLive fails
// when a prune's plan depends on planner statistics. A freshly bulk-loaded
// database has none, and the previous NOT EXISTS shape then estimated one
// retained row, chose a nested loop, and rescanned the retained facts once per
// candidate key: minutes of work for a few thousand keys (#6809).
//
// The per-statement phase gets its RED power from the entities statement: on
// the old SQL only the entities prune reliably outlives the 10s timeout (the
// references prune took 9.0s and the files prune under 20s on a loaded laptop,
// so they do not fail this test on their own). The second phase runs the
// production row-count statement and a whole retention batch on the same cold
// seed; the row-count statement did not stall cold when it was measured, so that
// phase is a guard against a later regression, not a demonstrated RED.
func TestGenerationRetentionContentPrunesFinishWithoutPlannerStatisticsLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	for _, table := range []string{"fact_records", "content_entities", "content_files", "content_file_references"} {
		if table == "fact_records" {
			for _, fam := range allEightFactRecordPartitions {
				execRetentionSeed(t, ctx, database, "ALTER TABLE fact_records_"+fam+" SET (autovacuum_enabled = false)")
			}
			continue
		}
		execRetentionSeed(t, ctx, database, "ALTER TABLE "+table+" SET (autovacuum_enabled = false)")
	}
	const keys = 6000
	seedGenerationRetentionColdShape(t, ctx, database, keys)

	candidates := make([]string, 0, 10)
	for g := 1; g <= 10; g++ {
		candidates = append(candidates, fmt.Sprintf("gen-cold-%d", g))
	}
	for _, prune := range generationRetentionContentPrunes {
		name, statement := prune.name, prune.statement
		start := time.Now()
		tx, err := database.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin %s: %v", name, err)
		}
		if _, err := tx.ExecContext(ctx, "SET LOCAL statement_timeout = '10s'"); err != nil {
			_ = tx.Rollback()
			t.Fatalf("set statement_timeout: %v", err)
		}
		result, err := tx.ExecContext(ctx, statement, candidates)
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("cold prune %s did not finish inside 10s without planner statistics: %v", name, err)
		}
		deleted, _ := result.RowsAffected()
		_ = tx.Rollback()
		// Keys with key%10 >= 6 exist only in pruned generations: 40% of keys.
		wantDeleted := int64(keys * 4 / 10)
		if name == "refs" {
			wantDeleted *= 3
		}
		if deleted != wantDeleted {
			t.Errorf("cold prune %s deleted %d rows, want %d", name, deleted, wantDeleted)
		}
		t.Logf("cold prune %s: %d rows in %s", name, deleted, time.Since(start))
	}
	assertChunkPruneColdPlansUseKeyIndexSeek(t, ctx, database, keys)
	assertGenerationRetentionColdBatch(t, ctx, database, keys)
}

// assertChunkPruneColdPlansUseKeyIndexSeek proves #13742 on the unanalyzed
// cold seed: both ChunkPruneEntitiesQuery and ChunkPruneFilesQuery must seek
// their #7279 partial key index per page key in both custom and generic plan
// modes, never collapsing into a Nested Loop Anti Join + Materialize or
// BitmapAnd scan of fact_records_code.
func assertChunkPruneColdPlansUseKeyIndexSeek(t *testing.T, ctx context.Context, database *sql.DB, keys int) {
	t.Helper()
	repos := make([]string, keys)
	entityIDs := make([]string, keys)
	filePaths := make([]string, keys)
	for i := 0; i < keys; i++ {
		repos[i] = "repo-cold"
		entityIDs[i] = fmt.Sprintf("e-%d", i+1)
		filePaths[i] = fmt.Sprintf("p-%d", i+1)
	}
	cases := []struct {
		name      string
		query     string
		arg1      []string
		arg2      []string
		wantIndex string
	}{
		{
			name:      "chunk_prune_entities",
			query:     retentiongeneration.ChunkPruneEntitiesQuery,
			arg1:      repos,
			arg2:      entityIDs,
			wantIndex: "fact_records_content_entity_key_idx",
		},
		{
			name:      "chunk_prune_files",
			query:     retentiongeneration.ChunkPruneFilesQuery,
			arg1:      repos,
			arg2:      filePaths,
			wantIndex: "fact_records_file_key_idx",
		},
	}
	explainGeneric := func(label, query string) string {
		t.Helper()
		conn, err := database.Conn(ctx)
		if err != nil {
			t.Fatalf("%s: conn: %v", label, err)
		}
		defer func() { _ = conn.Close() }()
		var lines []string
		err = conn.Raw(func(driverConn any) error {
			sc, ok := driverConn.(*stdlib.Conn)
			if !ok {
				return fmt.Errorf("unexpected driver conn %T", driverConn)
			}
			res, err := sc.Conn().PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF) "+query).ReadAll()
			if err != nil {
				return err
			}
			for _, r := range res {
				for _, row := range r.Rows {
					if len(row) > 0 {
						lines = append(lines, string(row[0]))
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("%s: EXPLAIN (GENERIC_PLAN): %v", label, err)
		}
		return strings.Join(lines, "\n")
	}

	for _, tc := range cases {
		tx, err := database.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("%s (custom): begin: %v", tc.name, err)
		}
		if _, err := tx.ExecContext(ctx, "SET LOCAL statement_timeout = '10s'"); err != nil {
			_ = tx.Rollback()
			t.Fatalf("%s (custom): set timeout: %v", tc.name, err)
		}
		rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, COSTS OFF) "+tc.query, tc.arg1, tc.arg2)
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("%s (custom): EXPLAIN: %v", tc.name, err)
		}
		var customLines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				_ = rows.Close()
				_ = tx.Rollback()
				t.Fatalf("%s (custom): scan plan: %v", tc.name, err)
			}
			customLines = append(customLines, line)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			_ = tx.Rollback()
			t.Fatalf("%s (custom): rows: %v", tc.name, err)
		}
		_ = rows.Close()
		_ = tx.Rollback()
		customPlan := strings.Join(customLines, "\n")
		genericPlan := explainGeneric(tc.name+" (generic)", tc.query)
		if !strings.Contains(genericPlan, "$1") {
			t.Errorf("%s (generic): EXPLAIN (GENERIC_PLAN) did not retain $1 parameter:\n%s", tc.name, genericPlan)
		}
		for _, mode := range []struct {
			name string
			plan string
		}{
			{name: "custom", plan: customPlan},
			{name: "generic", plan: genericPlan},
		} {
			wantSeek := "Index Scan using " + tc.wantIndex
			if !strings.Contains(mode.plan, wantSeek) {
				t.Errorf("%s (%s): cold plan did not use %q:\n%s", tc.name, mode.name, wantSeek, mode.plan)
			}
			for _, forbidden := range []string{"Nested Loop Anti Join", "Materialize", "BitmapAnd"} {
				if strings.Contains(mode.plan, forbidden) {
					t.Errorf("%s (%s): cold plan regressed to %q:\n%s", tc.name, mode.name, forbidden, mode.plan)
				}
			}
		}
	}
}

// assertGenerationRetentionColdBatch runs the production row-count statement
// and then a whole PruneSupersededGenerations batch on the cold seed, each under
// a 20s deadline, and checks the per-generation counts and the rows the batch deletes.
func assertGenerationRetentionColdBatch(t *testing.T, ctx context.Context, database *sql.DB, keys int) {
	t.Helper()
	batchCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	candidates := make([]string, 0, 10)
	for g := 1; g <= 10; g++ {
		candidates = append(candidates, fmt.Sprintf("gen-cold-%d", g))
	}
	store := retentiongeneration.NewGenerationRetentionStore(postgres.SQLDB{DB: database})
	tx, err := postgres.SQLDB{DB: database}.Begin(batchCtx)
	if err != nil {
		t.Fatalf("begin row count: %v", err)
	}
	start := time.Now()
	counted, perGeneration, _, err := store.CountRows(batchCtx, tx, retentionTestScopes("scope-cold", len(candidates)), candidates)
	_ = tx.Rollback()
	if err != nil {
		t.Fatalf("cold row counts did not finish inside 20s without planner statistics: %v", err)
	}
	t.Logf("cold row counts: %d tables in %s", len(counted), time.Since(start))
	// Every pruned generation holds all keys, and keys with key%10 >= 6 exist only
	// in the pruned generations. A doomed content row is attributed to the newest
	// candidate naming its key, the last one passed, so gen-cold-10 holds every
	// doomed content row and gen-cold-1..9 hold none; fact_records stay exact.
	doomed := int64(keys * 4 / 10)
	for i, generation := range candidates {
		content := int64(0)
		if i == len(candidates)-1 {
			content = doomed
		}
		wantPerGeneration := map[string]int64{
			"fact_records":            int64(keys * 2),
			"content_entities":        content,
			"content_files":           content,
			"content_file_references": content * 3,
		}
		for table, wantCount := range wantPerGeneration {
			if got := perGeneration[generation][table]; got != wantCount {
				t.Errorf("cold row count for %s in %s = %d, want %d", table, generation, got, wantCount)
			}
		}
	}
	sessionWorkMem := currentWorkMem(t, batchCtx, database)
	probe := &workMemProbeDB{inner: postgres.SQLDB{DB: database}}
	store = retentiongeneration.NewGenerationRetentionStore(probe)
	start = time.Now()
	result, err := store.PruneSupersededGenerations(batchCtx, retentiongeneration.GenerationRetentionPolicy{
		MinSupersededGenerations: 0,
		MaxSupersededAge:         time.Hour,
		BatchGenerationLimit:     10,
		BatchRowLimit:            10_000_000,
		PolicyScope:              "global",
		PolicyRevision:           "6809-cold-batch",
	})
	if err != nil {
		t.Fatalf("cold retention batch did not finish inside 20s without planner statistics: %v", err)
	}
	t.Logf("cold retention batch: %d generations in %s", result.GenerationsPruned, time.Since(start))
	if result.GenerationsPruned != 10 {
		t.Errorf("GenerationsPruned = %d, want 10", result.GenerationsPruned)
	}
	// work_mem is 64MB inside the batch transaction, right after the setting and
	// again just before commit, and the pooled session is unchanged afterward.
	if !slices.Equal(probe.observed, []string{"64MB", "64MB"}) {
		t.Errorf("work_mem observed inside the retention transaction = %v, want [64MB 64MB]", probe.observed)
	}
	if got := currentWorkMem(t, batchCtx, database); got != sessionWorkMem {
		t.Errorf("session work_mem after the batch = %q, want the unchanged %q", got, sessionWorkMem)
	}
	wantPruned := map[string]int64{"content_entities": doomed, "content_files": doomed, "content_file_references": doomed * 3}
	for table, wantCount := range wantPruned {
		if result.RowsPruned[table] != wantCount {
			t.Errorf("batch pruned %d %s rows, want %d", result.RowsPruned[table], table, wantCount)
		}
		// The per-generation counts sum to exactly the rows the prunes delete, so
		// the row limit sees the real batch size.
		if counted[table] != result.RowsPruned[table] {
			t.Errorf("row count for %s sums to %d, want the %d rows pruned", table, counted[table], result.RowsPruned[table])
		}
	}
}

// seedGenerationRetentionPruneScopes creates scope-a with an active generation
// and two candidate generations, and scope-b with one retained generation.
func seedGenerationRetentionPruneScopes(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	for _, scope := range []string{"scope-a", "scope-b"} {
		execRetentionSeed(t, ctx, database, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'repository', 'git', $1, 'git', $1, now(), now(), 'active', '{}'::jsonb)`, scope)
	}
	for _, gen := range []struct{ id, scope, status string }{
		{"gen-active", "scope-a", "active"},
		{"gen-cand-1", "scope-a", "superseded"},
		{"gen-cand-2", "scope-a", "superseded"},
		{"gen-other-scope", "scope-b", "active"},
	} {
		execRetentionSeed(t, ctx, database, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ($1, $2, 'snapshot', now(), now(), $3)`, gen.id, gen.scope, gen.status)
	}
}

// seedGenerationRetentionPruneCase inserts the candidate fact for a case in
// gen-cand-1 (and gen-cand-2, so a key repeats across pruned generations), its
// retained facts, and its content rows.
func seedGenerationRetentionPruneCase(t *testing.T, ctx context.Context, database *sql.DB, c generationRetentionPruneCase) {
	t.Helper()
	for _, gen := range []string{"gen-cand-1", "gen-cand-2"} {
		seedGenerationRetentionPruneFact(t, ctx, database, gen, c.name, "repo-1", false)
	}
	for _, retained := range c.retained {
		seedGenerationRetentionPruneFact(t, ctx, database, retained.generation, c.name, retained.repo, retained.tombstone)
	}
	seedGenerationRetentionPruneRows(t, ctx, database, "repo-1", c.name)
}

// seedGenerationRetentionPruneFact writes one entity fact and one file fact for
// key in generation. The scope is looked up from the generation.
func seedGenerationRetentionPruneFact(t *testing.T, ctx context.Context, database *sql.DB, generation, key, repo string, tombstone bool) {
	t.Helper()
	for _, kind := range []string{"content_entity", "file"} {
		execRetentionSeed(t, ctx, database, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
    source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT $1 || '/' || $2 || '/' || $3 || '/' || $4, g.scope_id, g.generation_id, $2, $1 || '/' || $3, 'git',
    $1 || '/' || $3, now(), now(), $5,
    jsonb_build_object('repo_id', $4::text, 'entity_id', $3::text, 'relative_path', $3::text),
    fact_domain_family($2)
FROM scope_generations AS g WHERE g.generation_id = $1`, generation, kind, key, repo, tombstone)
	}
}

// seedGenerationRetentionPruneRows inserts the content_entities, content_files
// and two content_file_references rows for (repo, key). Keys are unique across
// the test because content_entities.entity_id is globally unique.
func seedGenerationRetentionPruneRows(t *testing.T, ctx context.Context, database *sql.DB, repo, key string) {
	t.Helper()
	execRetentionSeed(t, ctx, database, `
INSERT INTO content_entities (entity_id, repo_id, relative_path, entity_type, entity_name,
    start_line, end_line, source_cache, indexed_at)
VALUES ($1, $2, $1, 'Function', 'n', 1, 2, 'x', now())`, key, repo)
	execRetentionSeed(t, ctx, database, `
INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at)
VALUES ($1, $2, 'x', 'h', 1, now())`, repo, key)
	for _, ref := range []string{"r1", "r2"} {
		execRetentionSeed(t, ctx, database, `
INSERT INTO content_file_references (repo_id, relative_path, reference_kind, reference_value, indexed_at)
VALUES ($1, $2, 'import', $3, now())`, repo, key, ref)
	}
}

// seedGenerationRetentionColdShape loads keys distinct keys across 10 pruned
// generations plus one active generation that still holds keys with key%10 < 6,
// without running ANALYZE, so the planner has no statistics.
func seedGenerationRetentionColdShape(t *testing.T, ctx context.Context, database *sql.DB, keys int) {
	t.Helper()
	execRetentionSeed(t, ctx, database, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload)
VALUES ('scope-cold', 'repository', 'git', 'cold', 'git', 'cold', now(), now(), 'active', '{}'::jsonb)`)
	execRetentionSeed(t, ctx, database, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('gen-cold-active', 'scope-cold', 'snapshot', now(), now(), 'active')`)
	execRetentionSeed(t, ctx, database, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, superseded_at)
SELECT 'gen-cold-' || g, 'scope-cold', 'snapshot', now(), now(), 'superseded', now() - interval '30 days'
FROM generate_series(1, 10) g`)
	for _, kind := range []string{"content_entity", "file"} {
		execRetentionSeed(t, ctx, database, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
    source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'cold/' || $1 || '/' || g || '/' || k, 'scope-cold', 'gen-cold-' || g, $1,
    'cold/' || $1 || '/' || g || '/' || k, 'git', 'cold/' || $1 || '/' || g || '/' || k, now(), now(),
    jsonb_build_object('repo_id', 'repo-cold', 'entity_id', 'e-' || k, 'relative_path', 'p-' || k),
    fact_domain_family($1)
FROM generate_series(1, 10) g, generate_series(1, $2::int) k`, kind, keys)
		execRetentionSeed(t, ctx, database, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
    source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'cold/' || $1 || '/active/' || k, 'scope-cold', 'gen-cold-active', $1,
    'cold/' || $1 || '/active/' || k, 'git', 'cold/' || $1 || '/active/' || k, now(), now(),
    jsonb_build_object('repo_id', 'repo-cold', 'entity_id', 'e-' || k, 'relative_path', 'p-' || k),
    fact_domain_family($1)
FROM generate_series(1, $2::int) k WHERE k % 10 < 6`, kind, keys)
	}
	execRetentionSeed(t, ctx, database, `
INSERT INTO content_entities (entity_id, repo_id, relative_path, entity_type, entity_name,
    start_line, end_line, source_cache, indexed_at)
SELECT 'e-' || k, 'repo-cold', 'p-' || k, 'Function', 'n', 1, 2, 'x', now() FROM generate_series(1, $1::int) k`, keys)
	execRetentionSeed(t, ctx, database, `
INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at)
SELECT 'repo-cold', 'p-' || k, 'x', 'h', 1, now() FROM generate_series(1, $1::int) k`, keys)
	execRetentionSeed(t, ctx, database, `
INSERT INTO content_file_references (repo_id, relative_path, reference_kind, reference_value, indexed_at)
SELECT 'repo-cold', 'p-' || k, 'import', 'v' || r, now() FROM generate_series(1, $1::int) k, generate_series(1, 3) r`, keys)
}

// assertGenerationRetentionKeys compares the rows a query returns with want,
// ignoring order.
func assertGenerationRetentionKeys(t *testing.T, ctx context.Context, database *sql.DB, table, query string, want []string) {
	t.Helper()
	rows, err := database.QueryContext(ctx, query)
	if err != nil {
		t.Fatalf("read %s: %v", table, err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatalf("scan %s: %v", table, err)
		}
		got = append(got, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read %s: %v", table, err)
	}
	slices.Sort(got)
	want = slices.Clone(want)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s rows after prune:\n got  %v\n want %v", table, got, want)
	}
}

// currentWorkMem reads work_mem as a fresh pooled session sees it.
func currentWorkMem(t *testing.T, ctx context.Context, database *sql.DB) string {
	t.Helper()
	var value string
	if err := database.QueryRowContext(ctx, "SELECT current_setting('work_mem')").Scan(&value); err != nil {
		t.Fatalf("read work_mem: %v", err)
	}
	return value
}

// workMemProbeDB wraps the store's database so the test can read work_mem from
// inside the retention transaction: after the setting statement and before
// commit.
type workMemProbeDB struct {
	inner    postgres.SQLDB
	observed []string
}

func (p *workMemProbeDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return p.inner.ExecContext(ctx, query, args...)
}

func (p *workMemProbeDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return p.inner.QueryContext(ctx, query, args...)
}

func (p *workMemProbeDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := p.inner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &workMemProbeTx{Transaction: tx, probe: p}, nil
}

type workMemProbeTx struct {
	db.Transaction
	probe *workMemProbeDB
	// retention marks the transaction that set the retention work_mem; the
	// #7427 pre-delete's batch transactions never do, so their commits are
	// not observed.
	retention bool
}

func (tx *workMemProbeTx) observe(ctx context.Context) error {
	rows, err := tx.QueryContext(ctx, "SELECT current_setting('work_mem')")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return err
		}
		tx.probe.observed = append(tx.probe.observed, value)
	}
	return rows.Err()
}

func (tx *workMemProbeTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	result, err := tx.Transaction.ExecContext(ctx, query, args...)
	if err == nil && query == generationRetentionWorkMemStatement {
		tx.retention = true
		err = tx.observe(ctx)
	}
	return result, err
}

func (tx *workMemProbeTx) Commit() error {
	if !tx.retention {
		return tx.Transaction.Commit()
	}
	if err := tx.observe(context.Background()); err != nil {
		return err
	}
	return tx.Transaction.Commit()
}
