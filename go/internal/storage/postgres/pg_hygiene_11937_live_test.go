// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	retentioncache "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/cache"
	retentiongeneration "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
)

// TestFactRecords11937IndexDropsAndIdempotentReplayLive proves on live
// Postgres 18 that migrations 391-399 drop all nine verified zero-scan
// fact_records indexes, keep every required surviving index valid and ready,
// and rebuild zero indexes on tracked ApplyBootstrap replay.
func TestFactRecords11937IndexDropsAndIdempotentReplayLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)

	for _, retired := range retired11937FactRecordIndexes {
		if n := mustQueryInt(t, ctx, database,
			`SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND tablename = 'fact_records' AND indexname = $1`,
			retired.indexName); n != 0 {
			t.Fatalf("retired index %s still exists on fact_records", retired.indexName)
		}
	}

	requiredSurviving := []string{
		"fact_records_changed_since_live_keys_idx_code",
		"fact_records_identity_epoch_idx_v2_code",
		"fact_records_vulnerability_active_cve_lookup_v2_idx",
		"fact_records_vulnerability_active_advisory_lookup_v2_idx",
		"fact_records_vulnerability_active_ghsa_lookup_v2_idx",
		"fact_records_vulnerability_active_package_lookup_v2_idx",
		"fact_records_vulnerability_active_purl_lookup_v2_idx",
	}
	oidsBefore := make(map[string]uint32, len(requiredSurviving))
	for _, idxName := range requiredSurviving {
		var oid uint32
		var valid, ready bool
		if err := database.QueryRowContext(ctx, `
SELECT c.oid, i.indisvalid, i.indisready FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema()
WHERE c.relname = $1`, idxName).Scan(&oid, &valid, &ready); err != nil {
			t.Fatalf("required surviving index %s missing: %v", idxName, err)
		}
		if !valid || !ready {
			t.Fatalf("required surviving index %s valid=%t ready=%t, want true/true", idxName, valid, ready)
		}
		oidsBefore[idxName] = oid
	}

	var supportsIdxCount, supportsValidCount int
	if err := database.QueryRowContext(ctx, `
SELECT count(*), count(*) FILTER (WHERE i.indisvalid AND i.indisready)
FROM pg_index i JOIN pg_class tbl ON tbl.oid = i.indrelid
JOIN pg_namespace n ON n.oid = tbl.relnamespace AND n.nspname = current_schema()
WHERE tbl.relname = 'supply_chain_impact_finding_supports'`).Scan(&supportsIdxCount, &supportsValidCount); err != nil {
		t.Fatalf("count supports indexes: %v", err)
	}
	if supportsIdxCount < 17 || supportsValidCount != supportsIdxCount {
		t.Fatalf("supports indexes = %d (%d valid), want >= 17 all valid", supportsIdxCount, supportsValidCount)
	}

	if err := ApplyBootstrap(ctx, SQLDB{DB: database}); err != nil {
		t.Fatalf("second ApplyBootstrap replay: %v", err)
	}
	for _, retired := range retired11937FactRecordIndexes {
		if n := mustQueryInt(t, ctx, database,
			`SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND indexname = $1`,
			retired.indexName); n != 0 {
			t.Fatalf("retired index %s was rebuilt on tracked replay", retired.indexName)
		}
	}
	for idxName, wantOID := range oidsBefore {
		var gotOID uint32
		if err := database.QueryRowContext(ctx,
			`SELECT c.oid FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema() WHERE c.relname = $1`,
			idxName).Scan(&gotOID); err != nil {
			t.Fatalf("recheck oid for %s: %v", idxName, err)
		}
		if gotOID != wantOID {
			t.Fatalf("surviving index %s oid changed from %d to %d on replay", idxName, wantOID, gotOID)
		}
	}
}

// TestGenerationRetentionRowCountCacheParityAndLatencyLive proves on live
// Postgres 18 that generation_retention_row_count_cache matches the full
// generationRetentionRowCountsQuery oracle with EXCEPT ALL = 0/0 across cold
// miss, warm hit, partial miss, reordered batches, predrain + search predelete
// invalidation, trigger cleanup, and concurrent invalidation under -race,
// while serving cached counts well under 100 ms.
func TestGenerationRetentionRowCountCacheParityAndLatencyLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	now := time.Now().UTC()

	var genIDs []string
	for s := range 6 {
		scopeID, repoID, activeGen := fmt.Sprintf("cache-scope-%02d", s), fmt.Sprintf("cache-repo-%02d", s), fmt.Sprintf("cache-act-%02d", s)
		execSQL(t, ctx, database, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload) VALUES ($1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', '{}'::jsonb)`, scopeID, repoID, now.Add(-30*24*time.Hour))
		execSQL(t, ctx, database, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at) VALUES ($1, $2, 'snapshot', $3, $3, 'active', $3)`, activeGen, scopeID, now.Add(-time.Hour))
		execSQL(t, ctx, database, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, activeGen, scopeID)
		execSQL(t, ctx, database, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family) VALUES ($1, $2, $3, 'file', 'f0', 'git', 'f0', $4, $4, jsonb_build_object('repo_id', $5::text, 'relative_path', 'p0.go'), fact_domain_family('file')), ($6, $2, $3, 'content_entity', 'e0', 'git', 'e0', $4, $4, jsonb_build_object('repo_id', $5::text, 'entity_id', $5 || ':e0'), fact_domain_family('content_entity'))`,
			fmt.Sprintf("act-f-%02d", s), scopeID, activeGen, now, repoID, fmt.Sprintf("act-e-%02d", s))
		for k := range 21 {
			relPath, entID := fmt.Sprintf("p%d.go", k), fmt.Sprintf("%s:e%d", repoID, k)
			execSQL(t, ctx, database, `INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at) VALUES ($1, $2, 'x', 'h', 1, $3) ON CONFLICT DO NOTHING`, repoID, relPath, now)
			execSQL(t, ctx, database, `INSERT INTO content_file_references (repo_id, relative_path, reference_kind, reference_value, indexed_at) VALUES ($1, $2, 'import', 'fmt', $3) ON CONFLICT DO NOTHING`, repoID, relPath, now)
			execSQL(t, ctx, database, `INSERT INTO content_entities (entity_id, repo_id, relative_path, entity_type, entity_name, start_line, end_line, source_cache, indexed_at) VALUES ($1, $2, $3, 'Function', 'F', 1, 2, 'x', $4) ON CONFLICT DO NOTHING`, entID, repoID, relPath, now)
			if k%2 == 0 {
				execSQL(t, ctx, database, `INSERT INTO infra_resource_entities (entity_id, repo_id, relative_path, label, entity_name, updated_at) VALUES ($1, $2, $3, 'Function', 'F', $4) ON CONFLICT DO NOTHING`, entID, repoID, relPath, now)
			}
		}
		for g := range 5 {
			genID := fmt.Sprintf("cache-old-%02d-%02d", s, g)
			ts := now.Add(-time.Duration(20-g) * 24 * time.Hour)
			execSQL(t, ctx, database, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, superseded_at) VALUES ($1, $2, 'snapshot', $3, $3, 'superseded', $3, $4)`, genID, scopeID, ts, ts.Add(time.Hour))
			genIDs = append(genIDs, genID)
			execSQL(t, ctx, database, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family) SELECT $1 || '-f-' || n, $2, $1, 'file', 'f' || n, 'git', 'f' || n, $3, $3, jsonb_build_object('repo_id', $4::text, 'relative_path', 'p' || n || '.go'), fact_domain_family('file') FROM generate_series(0, 20) AS n`, genID, scopeID, ts, repoID)
			execSQL(t, ctx, database, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family) SELECT $1 || '-e-' || n, $2, $1, 'content_entity', 'e' || n, 'git', 'e' || n, $3, $3, jsonb_build_object('repo_id', $4::text, 'entity_id', $4 || ':e' || n), fact_domain_family('content_entity') FROM generate_series(0, 20) AS n`, genID, scopeID, ts, repoID)
			execSQL(t, ctx, database, `INSERT INTO supply_chain_impact_finding_supports (fact_id, canonical_key, scope_id, generation_id, finding_id, has_payload_finding_id, priority_score, source_confidence, suppression_state, payload) SELECT $1 || '-sup-' || n, 'ck-' || n, $2, $1, 'fid-' || n, 1, 10, 'high', 'active', '{}'::jsonb FROM generate_series(1, 30) AS n`, genID, scopeID)
			execSQL(t, ctx, database, `INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at) SELECT $1 || '-wi-' || n, $2, $1, 'reducer', 'domain', 'succeeded', $3, $3 FROM generate_series(1, 5) AS n`, genID, scopeID, ts)
			execSQL(t, ctx, database, `INSERT INTO eshu_search_index_terms (scope_id, generation_id, document_id, term_key, term, term_frequency) SELECT $1, $2, 'doc-' || n, 'tk-' || n, 'term-' || n, 1 FROM generate_series(1, 25) AS n`, scopeID, genID)
		}
	}
	execSQL(t, ctx, database, `ANALYZE`)

	oracle := func(ids []string) map[string]map[string]int64 {
		t.Helper()
		rows, err := database.QueryContext(ctx, generationRetentionRowCountsQuery, ids)
		if err != nil {
			t.Fatalf("oracle query: %v", err)
		}
		defer rows.Close()
		out := make(map[string]map[string]int64, len(ids))
		for rows.Next() {
			var g, tbl string
			var cnt int64
			if err := rows.Scan(&g, &tbl, &cnt); err != nil {
				t.Fatalf("scan oracle: %v", err)
			}
			if out[g] == nil {
				out[g] = make(map[string]int64)
			}
			out[g][tbl] = cnt
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("oracle rows err: %v", err)
		}
		return out
	}

	assertParity := func(label string, got, want map[string]map[string]int64) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: gen count = %d, want %d", label, len(got), len(want))
		}
		for g, wantTables := range want {
			if !maps.Equal(got[g], wantTables) {
				t.Fatalf("%s: gen %s got %v, want %v", label, g, got[g], wantTables)
			}
		}
	}

	runCachedCount := func(ids []string) (map[string]map[string]int64, time.Duration) {
		t.Helper()
		tx, err := SQLDB{DB: database}.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		start := time.Now()
		_, perGen, _, err := retentioncache.CountRows(ctx, tx, SQLDB{DB: database}, generationRetentionRowCountCacheQueries, ids, now)
		elapsed := time.Since(start)
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("CountRows: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit: %v", err)
		}
		return perGen, elapsed
	}

	// 1. Cold miss + EXPLAIN BEFORE.
	wantAll := oracle(genIDs)
	beforePlan := explainTextLines(t, ctx, database, generationRetentionRowCountsQuery, genIDs)
	t.Logf("BEFORE full 48-arm EXPLAIN (ANALYZE, BUFFERS) tail:\n%s", lastLines(beforePlan, 12))
	gotCold, coldDur := runCachedCount(genIDs)
	assertParity("cold_miss", gotCold, wantAll)

	// 2. Warm hit + reordered batch parity.
	gotWarm, warmDur := runCachedCount(genIDs)
	assertParity("warm_hit", gotWarm, wantAll)
	reversed := slices.Clone(genIDs)
	slices.Reverse(reversed)
	gotRev, _ := runCachedCount(reversed)
	assertParity("warm_reordered", gotRev, oracle(reversed))

	// 3. Partial miss (5 invalidated generations).
	for _, g := range genIDs[:5] {
		if err := retentioncache.Invalidate(ctx, SQLDB{DB: database}, g); err != nil {
			t.Fatalf("invalidate %s: %v", g, err)
		}
	}
	gotPartial, _ := runCachedCount(genIDs)
	assertParity("partial_miss", gotPartial, wantAll)

	// 4. Full PruneSupersededGenerations on 10 generations + trigger cleanup check.
	store := retentiongeneration.NewGenerationRetentionStore(SQLDB{DB: database})
	store.Now = func() time.Time { return now }
	policy := retentiongeneration.DefaultGenerationRetentionPolicy()
	policy.MinSupersededGenerations = 0
	policy.MaxSupersededAge = time.Hour
	policy.BatchGenerationLimit = 10
	policy.BatchRowLimit = 1_000_000
	policy.PolicyRevision = "11937-live-parity"
	res, err := store.PruneSupersededGenerations(ctx, policy)
	if err != nil || res.GenerationsPruned != 10 {
		t.Fatalf("PruneSupersededGenerations = %+v, err=%v; want 10 pruned", res, err)
	}
	if n := mustQueryInt(t, ctx, database, `SELECT count(*) FROM generation_retention_row_count_cache AS c WHERE NOT EXISTS (SELECT 1 FROM scope_generations AS g WHERE g.generation_id = c.generation_id)`); n != 0 {
		t.Fatalf("generation_retention_row_count_cache has %d orphan rows after prune, want 0", n)
	}

	// 5. Post-predrain steady-state latency (< 100 ms) + AFTER EXPLAIN.
	var remaining []string
	rows, err := database.QueryContext(ctx, `SELECT generation_id FROM scope_generations WHERE generation_id LIKE 'cache-old-%' ORDER BY generation_id`)
	if err != nil {
		t.Fatalf("list remaining gens: %v", err)
	}
	for rows.Next() {
		var g string
		if err := rows.Scan(&g); err != nil {
			t.Fatalf("scan remaining: %v", err)
		}
		remaining = append(remaining, g)
	}
	_ = rows.Close()
	execSQL(t, ctx, database, `DELETE FROM fact_records WHERE generation_id = ANY($1::text[])`, remaining)
	execSQL(t, ctx, database, `DELETE FROM eshu_search_index_terms WHERE generation_id = ANY($1::text[])`, remaining)
	for _, g := range remaining {
		if err := retentioncache.Invalidate(ctx, SQLDB{DB: database}, g); err != nil {
			t.Fatalf("invalidate post-drain %s: %v", g, err)
		}
	}
	wantPostDrain := oracle(remaining)
	gotPostDrainMiss, _ := runCachedCount(remaining)
	assertParity("post_drain_miss", gotPostDrainMiss, wantPostDrain)
	afterPlan := explainTextLines(t, ctx, database, statements.ReadRowCountCacheQuery, remaining)
	t.Logf("AFTER cache-hit EXPLAIN (ANALYZE, BUFFERS):\n%s", afterPlan)
	gotPostDrainHit, postDrainHitDur := runCachedCount(remaining)
	assertParity("post_drain_hit", gotPostDrainHit, wantPostDrain)
	t.Logf("Timings: cold=%s warm_with_facts=%s warm_post_drain=%s", coldDur, warmDur, postDrainHitDur)
	if postDrainHitDur >= 100*time.Millisecond {
		t.Fatalf("warm post-drain CountRows took %s, want < 100ms", postDrainHitDur)
	}

	// 6. Concurrent invalidation + CountRows race (-race): zero deadlocks, exact post-race parity.
	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				tx, err := SQLDB{DB: database}.Begin(ctx)
				if err != nil {
					errCh <- err
					return
				}
				if _, _, _, err := retentioncache.CountRows(ctx, tx, SQLDB{DB: database}, generationRetentionRowCountCacheQueries, remaining, now); err != nil {
					_ = tx.Rollback()
					errCh <- err
					return
				}
				if err := tx.Commit(); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for step := range 10 {
				g := remaining[(idx*5+step)%len(remaining)]
				if err := retentioncache.Invalidate(ctx, SQLDB{DB: database}, g); err != nil {
					errCh <- err
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}
	gotAfterRace, _ := runCachedCount(remaining)
	assertParity("after_concurrent_race", gotAfterRace, oracle(remaining))
}

func mustQueryInt(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("query int (%s): %v", query, err)
	}
	return n
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) <= n {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}

// retired11937FactRecordIndexes lists the nine verified zero-scan fact_records
// indexes retired concurrently in migrations 391-399 (#11937 Part 1A).
var retired11937FactRecordIndexes = []struct {
	indexName     string
	migrationName string
}{
	{"fact_records_active_container_image_refs_idx", "drop_fact_records_active_container_image_refs_idx"},
	{"fact_records_supply_chain_impact_lookup_idx", "drop_fact_records_supply_chain_impact_lookup_idx"},
	{"fact_records_supply_chain_impact_status_lookup_idx", "drop_fact_records_supply_chain_impact_status_lookup_idx"},
	{"fact_records_supply_chain_impact_priority_lookup_idx", "drop_fact_records_supply_chain_impact_priority_lookup_idx"},
	{"fact_records_supply_chain_impact_repository_lookup_idx", "drop_fact_records_supply_chain_impact_repository_lookup_idx"},
	{"fact_records_supply_chain_impact_finding_id_idx", "drop_fact_records_supply_chain_impact_finding_id_idx"},
	{"fact_records_supply_chain_impact_advisory_lookup_idx", "drop_fact_records_supply_chain_impact_advisory_lookup_idx"},
	{"fact_records_supply_chain_impact_group_members_idx", "drop_fact_records_supply_chain_impact_group_members_idx"},
	{"fact_records_sci_foreign_member_tokens_v4_idx", "drop_fact_records_sci_foreign_member_tokens_v4_idx"},
}
