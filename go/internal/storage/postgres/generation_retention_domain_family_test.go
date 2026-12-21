// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
	"github.com/jackc/pgx/v5/stdlib"
)

// TestGenerationRetentionDomainFamilyDriftGuard pins #13121 Slice 5: every
// fact_kind-pinned fact_records scan in generation_retention*.go (chunk
// predrain prunes, direct content prunes, and row-count doomed CTEs) carries
// a NULL-safe `(alias.domain_family = 'code' OR alias.domain_family IS NULL)`
// predicate whose family matches facts.DomainFamilyForFactKind, while generic
// cross-family generation paging/deletion/counting queries carry no
// domain_family filter.
func TestGenerationRetentionDomainFamilyDriftGuard(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"file", "content_entity"} {
		resolved, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if resolved != "code" {
			t.Fatalf("DomainFamilyForFactKind(%q) = %q, want %q", kind, resolved, "code")
		}
	}

	const (
		factCodeNullSafe     = "(fact.domain_family = 'code' OR fact.domain_family IS NULL)"
		retainedCodeNullSafe = "(retained.domain_family = 'code' OR retained.domain_family IS NULL)"
	)

	pruned := []struct {
		name              string
		query             string
		wantFactCount     int
		wantRetainedCount int
		wantKinds         []string
	}{
		{
			name:              "generationRetentionChunkPruneFilesQuery",
			query:             generationRetentionChunkPruneFilesQuery,
			wantFactCount:     0,
			wantRetainedCount: 1,
			wantKinds:         []string{"retained.fact_kind = 'file'"},
		},
		{
			name:              "generationRetentionChunkPruneEntitiesQuery",
			query:             generationRetentionChunkPruneEntitiesQuery,
			wantFactCount:     0,
			wantRetainedCount: 1,
			wantKinds:         []string{"retained.fact_kind = 'content_entity'"},
		},
		{
			name:              "pruneContentFileReferencesForGenerationsQuery",
			query:             pruneContentFileReferencesForGenerationsQuery,
			wantFactCount:     1,
			wantRetainedCount: 1,
			wantKinds:         []string{"fact.fact_kind = 'file'", "retained.fact_kind = 'file'"},
		},
		{
			name:              "pruneContentFilesForGenerationsQuery",
			query:             pruneContentFilesForGenerationsQuery,
			wantFactCount:     1,
			wantRetainedCount: 1,
			wantKinds:         []string{"fact.fact_kind = 'file'", "retained.fact_kind = 'file'"},
		},
		{
			name:              "pruneContentEntitiesForGenerationsQuery",
			query:             pruneContentEntitiesForGenerationsQuery,
			wantFactCount:     1,
			wantRetainedCount: 1,
			wantKinds:         []string{"fact.fact_kind = 'content_entity'", "retained.fact_kind = 'content_entity'"},
		},
		{
			name:              "generationRetentionRowCountsQuery",
			query:             generationRetentionRowCountsQuery,
			wantFactCount:     2,
			wantRetainedCount: 2,
			wantKinds: []string{
				"fact.fact_kind = 'file'",
				"retained.fact_kind = 'file'",
				"fact.fact_kind = 'content_entity'",
				"retained.fact_kind = 'content_entity'",
			},
		},
		{
			name:              "rowCountCache.DoomedFilesQuery",
			query:             generationRetentionRowCountCacheQueries.DoomedFilesQuery,
			wantFactCount:     1,
			wantRetainedCount: 1,
			wantKinds:         []string{"fact.fact_kind = 'file'", "retained.fact_kind = 'file'"},
		},
		{
			name:              "rowCountCache.DoomedEntitiesQuery",
			query:             generationRetentionRowCountCacheQueries.DoomedEntitiesQuery,
			wantFactCount:     1,
			wantRetainedCount: 1,
			wantKinds:         []string{"fact.fact_kind = 'content_entity'", "retained.fact_kind = 'content_entity'"},
		},
		{
			name:              "statements.LiveContentFactFlagsQuery",
			query:             statements.LiveContentFactFlagsQuery,
			wantFactCount:     1,
			wantRetainedCount: 0,
			wantKinds:         []string{"fact.fact_kind IN ('file', 'content_entity')"},
		},
	}

	for _, tc := range pruned {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := strings.Count(tc.query, factCodeNullSafe); got != tc.wantFactCount {
				t.Errorf("%s: count(%q) = %d, want %d", tc.name, factCodeNullSafe, got, tc.wantFactCount)
			}
			if got := strings.Count(tc.query, retainedCodeNullSafe); got != tc.wantRetainedCount {
				t.Errorf("%s: count(%q) = %d, want %d", tc.name, retainedCodeNullSafe, got, tc.wantRetainedCount)
			}
			// Every domain_family mention must be part of a NULL-safe OR clause
			// so pre-524 NULL rows stay visible and protect retained content.
			totalExpectedMentions := 2 * (tc.wantFactCount + tc.wantRetainedCount)
			if got := strings.Count(tc.query, "domain_family"); got != totalExpectedMentions {
				t.Errorf("%s: total domain_family mentions = %d, want %d (no bare domain_family filters allowed)", tc.name, got, totalExpectedMentions)
			}
			for _, kindPred := range tc.wantKinds {
				if !strings.Contains(tc.query, kindPred) {
					t.Errorf("%s: missing expected fact_kind predicate %q", tc.name, kindPred)
				}
			}
		})
	}

	// Generic cross-family generation paging/deletion/counting queries must
	// never filter by domain_family: they operate across all 8 families.
	crossFamily := map[string]string{
		"generationRetentionChunkPageQuery":        generationRetentionChunkPageQuery,
		"generationRetentionChunkDeleteFactsQuery": generationRetentionChunkDeleteFactsQuery,
		"rowCountCache.OwnedQuery":                 generationRetentionRowCountCacheQueries.OwnedQuery,
	}
	for name, query := range crossFamily {
		t.Run("cross_family/"+name, func(t *testing.T) {
			t.Parallel()
			if strings.Contains(query, "domain_family") {
				t.Errorf("%s must stay cross-family and not filter by domain_family", name)
			}
		})
	}
}

// verify13121RetentionPartitionPruningLive proves #13121 Slice 5 on the
// post-524 8-leaf LIST-partitioned fact_records corpus in live PostgreSQL 18:
// every pruned retention statement (chunk file/entity prunes, direct content
// prunes, and derived doomed-content row-count queries) prunes strictly to
// fact_records_code (zero scans of the other 7 leaves) under both
// EXPLAIN (ANALYZE, BUFFERS) and EXPLAIN (GENERIC_PLAN), and seeks the
// partition-local fact_records_file_key_idx / fact_records_content_entity_key_idx
// on fact_records_code.
func verify13121RetentionPartitionPruningLive(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	ddl := []string{
		`CREATE INDEX IF NOT EXISTS fact_records_scope_generation_idx ON fact_records (scope_id, generation_id)`,
		`CREATE TABLE IF NOT EXISTS content_files (repo_id TEXT NOT NULL, relative_path TEXT NOT NULL, PRIMARY KEY (repo_id, relative_path))`,
		`CREATE TABLE IF NOT EXISTS content_file_references (repo_id TEXT NOT NULL, relative_path TEXT NOT NULL, PRIMARY KEY (repo_id, relative_path))`,
		`CREATE TABLE IF NOT EXISTS content_file_secret_lines (repo_id TEXT NOT NULL, relative_path TEXT NOT NULL, line_number INT NOT NULL, PRIMARY KEY (repo_id, relative_path, line_number))`,
		`CREATE TABLE IF NOT EXISTS content_entities (repo_id TEXT NOT NULL, entity_id TEXT NOT NULL, PRIMARY KEY (repo_id, entity_id))`,
		`CREATE TABLE IF NOT EXISTS infra_resource_entities (repo_id TEXT NOT NULL, entity_id TEXT NOT NULL, PRIMARY KEY (repo_id, entity_id))`,
		`CREATE TABLE IF NOT EXISTS repository_content_coverage_summaries (repo_id TEXT PRIMARY KEY)`,
	}
	for _, stmt := range ddl {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply 13121 retention pruning DDL %q: %v", stmt, err)
		}
	}

	now := time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)
	ts := now.Format(time.RFC3339)

	seedStmts := []string{
		fmt.Sprintf(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, active_generation_id, observed_at, ingested_at, status) VALUES
			('scope:13121:code', 'repository', 'git', 'scope:13121:code', 'git', 'scope:13121:code', NULL, '%s', '%s', 'active')
			ON CONFLICT (scope_id) DO NOTHING`, ts, ts),
		fmt.Sprintf(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at) VALUES
			('gen:13121:old', 'scope:13121:code', 'synthetic', '%s', '%s', 'superseded', '%s'),
			('gen:13121:active', 'scope:13121:code', 'synthetic', '%s', '%s', 'active', '%s')
			ON CONFLICT (generation_id) DO NOTHING`, ts, ts, ts, ts, ts, ts),
		`UPDATE ingestion_scopes SET active_generation_id = 'gen:13121:active' WHERE scope_id = 'scope:13121:code'`,
		fmt.Sprintf(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
			SELECT 'gen:13121:fill:' || g, 'scope:13121:code', 'synthetic', '%s', '%s', 'superseded', '%s'
			FROM generate_series(1, 200) AS g
			ON CONFLICT (generation_id) DO NOTHING`, ts, ts, ts),
		// Seed 200 generations x (10 file + 10 content_entity + 30 repository
		// filler) = 10,000 rows in fact_records_code so average keys per
		// generation stay small while fact_records_code is large enough that
		// the planner naturally chooses fact_records_file_key_idx and
		// fact_records_content_entity_key_idx for both analyze and generic plans.
		fmt.Sprintf(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			SELECT 'f13121:file:fill:' || g || ':' || n, 'scope:13121:code', 'gen:13121:fill:' || g, 'file', 'code', 'k:f:' || g || ':' || n, 'git', 'k:f:' || g || ':' || n, '%s', '%s', FALSE,
			       jsonb_build_object('repo_id', 'repo-13121', 'relative_path', 'pkg/g' || g || '/file_' || n || '.go')
			FROM generate_series(1, 200) AS g, generate_series(1, 10) AS n
			ON CONFLICT (domain_family, fact_id) DO NOTHING`, ts, ts),
		fmt.Sprintf(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			SELECT 'f13121:ent:fill:' || g || ':' || n, 'scope:13121:code', 'gen:13121:fill:' || g, 'content_entity', 'code', 'k:e:' || g || ':' || n, 'git', 'k:e:' || g || ':' || n, '%s', '%s', FALSE,
			       jsonb_build_object('repo_id', 'repo-13121', 'entity_id', 'ent-g' || g || '-' || n)
			FROM generate_series(1, 200) AS g, generate_series(1, 10) AS n
			ON CONFLICT (domain_family, fact_id) DO NOTHING`, ts, ts),
		fmt.Sprintf(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			SELECT 'f13121:repo:fill:' || g || ':' || n, 'scope:13121:code', 'gen:13121:fill:' || g, 'repository', 'code', 'k:r:' || g || ':' || n, 'git', 'k:r:' || g || ':' || n, '%s', '%s', FALSE,
			       jsonb_build_object('repo_id', 'repo-13121', 'padding', repeat('x', 120))
			FROM generate_series(1, 200) AS g, generate_series(1, 30) AS n
			ON CONFLICT (domain_family, fact_id) DO NOTHING`, ts, ts),
		// Doomed-only and retained keys in gen:13121:old (plus active holder).
		fmt.Sprintf(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload) VALUES
			('f13121:file:active:kept', 'scope:13121:code', 'gen:13121:active', 'file', 'code', 'k:f:active:kept', 'git', 'k:f:active:kept', '%s', '%s', FALSE, '{"repo_id":"repo-13121","relative_path":"pkg/file_1.go"}'::jsonb),
			('f13121:ent:active:kept', 'scope:13121:code', 'gen:13121:active', 'content_entity', 'code', 'k:e:active:kept', 'git', 'k:e:active:kept', '%s', '%s', FALSE, '{"repo_id":"repo-13121","entity_id":"ent-fill-1"}'::jsonb),
			('f13121:file:old:doomed', 'scope:13121:code', 'gen:13121:old', 'file', 'code', 'k:f:doomed', 'git', 'k:f:doomed', '%s', '%s', FALSE, '{"repo_id":"repo-13121","relative_path":"pkg/doomed.go"}'::jsonb),
			('f13121:file:old:kept', 'scope:13121:code', 'gen:13121:old', 'file', 'code', 'k:f:kept', 'git', 'k:f:kept', '%s', '%s', FALSE, '{"repo_id":"repo-13121","relative_path":"pkg/file_1.go"}'::jsonb),
			('f13121:ent:old:doomed', 'scope:13121:code', 'gen:13121:old', 'content_entity', 'code', 'k:e:doomed', 'git', 'k:e:doomed', '%s', '%s', FALSE, '{"repo_id":"repo-13121","entity_id":"ent-doomed"}'::jsonb),
			('f13121:ent:old:kept', 'scope:13121:code', 'gen:13121:old', 'content_entity', 'code', 'k:e:kept', 'git', 'k:e:kept', '%s', '%s', FALSE, '{"repo_id":"repo-13121","entity_id":"ent-fill-1"}'::jsonb)
			ON CONFLICT (domain_family, fact_id) DO NOTHING`, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts, ts),
		`INSERT INTO content_files (repo_id, relative_path) VALUES ('repo-13121', 'pkg/doomed.go'), ('repo-13121', 'pkg/file_1.go') ON CONFLICT DO NOTHING`,
		`INSERT INTO content_file_references (repo_id, relative_path) VALUES ('repo-13121', 'pkg/doomed.go'), ('repo-13121', 'pkg/file_1.go') ON CONFLICT DO NOTHING`,
		`INSERT INTO content_file_secret_lines (repo_id, relative_path, line_number) VALUES ('repo-13121', 'pkg/doomed.go', 7), ('repo-13121', 'pkg/file_1.go', 9) ON CONFLICT DO NOTHING`,
		`INSERT INTO content_entities (repo_id, entity_id) VALUES ('repo-13121', 'ent-doomed'), ('repo-13121', 'ent-fill-1') ON CONFLICT DO NOTHING`,
		`INSERT INTO infra_resource_entities (repo_id, entity_id) VALUES ('repo-13121', 'ent-doomed'), ('repo-13121', 'ent-fill-1') ON CONFLICT DO NOTHING`,
		`INSERT INTO repository_content_coverage_summaries (repo_id) VALUES ('repo-13121') ON CONFLICT DO NOTHING`,
	}
	// Populate non-code leaves so any unpruned partition scan shows up clearly.
	for _, fam := range allEightFactRecordPartitions {
		if fam == "code" {
			continue
		}
		seedStmts = append(seedStmts, fmt.Sprintf(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			SELECT 'f13121:other:%s:' || n, 'scope:13121:code', 'gen:13121:active', 'other', '%s', 'k:o:%s:' || n, 'test', 'k:o:%s:' || n, '%s', '%s', FALSE, '{}'::jsonb
			FROM generate_series(1, 50) AS n
			ON CONFLICT (domain_family, fact_id) DO NOTHING`, fam, fam, fam, fam, ts, ts))
	}
	seedStmts = append(seedStmts,
		`ANALYZE fact_records`,
		`ANALYZE scope_generations`,
		`ANALYZE content_files`,
		`ANALYZE content_file_references`,
		`ANALYZE content_file_secret_lines`,
		`ANALYZE content_entities`,
		`ANALYZE infra_resource_entities`,
	)
	for _, stmt := range seedStmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed 13121 retention corpus: %v", err)
		}
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open pinned conn for 13121 explain: %v", err)
	}
	defer func() { _ = conn.Close() }()

	explainAnalyzeRolledBack := func(label, sqlText string, args ...any) string {
		t.Helper()
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("%s begin tx: %v", label, err)
		}
		defer func() { _ = tx.Rollback() }()
		rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+sqlText, args...)
		if err != nil {
			t.Fatalf("%s exec EXPLAIN (ANALYZE, BUFFERS): %v", label, err)
		}
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				_ = rows.Close()
				t.Fatalf("%s scan EXPLAIN: %v", label, err)
			}
			lines = append(lines, line)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatalf("%s rows.Err: %v", label, err)
		}
		return strings.Join(lines, "\n")
	}

	explainGenericPlan := func(label, sqlText string) string {
		t.Helper()
		var lines []string
		err := conn.Raw(func(driverConn any) error {
			sc, ok := driverConn.(*stdlib.Conn)
			if !ok {
				return fmt.Errorf("unexpected driver conn %T", driverConn)
			}
			res, err := sc.Conn().PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN) "+sqlText).ReadAll()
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
			t.Fatalf("%s exec EXPLAIN (GENERIC_PLAN): %v", label, err)
		}
		return strings.Join(lines, "\n")
	}

	checks := []struct {
		name      string
		query     string
		args      []any
		wantIndex string
	}{
		{
			name:      "chunk_prune_files",
			query:     generationRetentionChunkPruneFilesQuery,
			args:      []any{[]string{"repo-13121", "repo-13121"}, []string{"pkg/doomed-chunk-only.go", "pkg/file_1.go"}},
			wantIndex: "fact_records_file_key_idx",
		},
		{
			name:      "chunk_prune_entities",
			query:     generationRetentionChunkPruneEntitiesQuery,
			args:      []any{[]string{"repo-13121", "repo-13121"}, []string{"ent-doomed-chunk-only", "ent-fill-1"}},
			wantIndex: "fact_records_content_entity_key_idx",
		},
		{
			name:      "prune_content_file_references",
			query:     pruneContentFileReferencesForGenerationsQuery,
			args:      []any{[]string{"gen:13121:old"}},
			wantIndex: "fact_records_file_key_idx",
		},
		{
			name:      "prune_content_files",
			query:     pruneContentFilesForGenerationsQuery,
			args:      []any{[]string{"gen:13121:old"}},
			wantIndex: "fact_records_file_key_idx",
		},
		{
			name:      "prune_content_entities",
			query:     pruneContentEntitiesForGenerationsQuery,
			args:      []any{[]string{"gen:13121:old"}},
			wantIndex: "fact_records_content_entity_key_idx",
		},
		{
			name:      "row_counts_doomed_files",
			query:     generationRetentionRowCountCacheQueries.DoomedFilesQuery,
			args:      []any{[]string{"gen:13121:old"}},
			wantIndex: "fact_records_file_key_idx",
		},
		{
			name:      "row_counts_doomed_entities",
			query:     generationRetentionRowCountCacheQueries.DoomedEntitiesQuery,
			args:      []any{[]string{"gen:13121:old"}},
			wantIndex: "fact_records_content_entity_key_idx",
		},
		{
			name:      "live_content_fact_flags",
			query:     statements.LiveContentFactFlagsQuery,
			args:      []any{[]string{"gen:13121:old"}},
			wantIndex: "fact_records_code_scope_id_generation_id_idx",
		},
	}

	for _, tc := range checks {
		for _, mode := range []struct {
			name string
			plan string
		}{
			{"analyze", explainAnalyzeRolledBack(tc.name+" (analyze)", tc.query, tc.args...)},
			{"generic", explainGenericPlan(tc.name+" (generic)", tc.query)},
		} {
			if !strings.Contains(mode.plan, "fact_records_code") {
				t.Errorf("%s (%s): plan did not reference fact_records_code:\n%s", tc.name, mode.name, mode.plan)
			}
			for _, fam := range allEightFactRecordPartitions {
				if fam == "code" {
					continue
				}
				leaf := "fact_records_" + fam
				if strings.Contains(mode.plan, leaf) {
					t.Errorf("%s (%s): scanned unpruned partition %s:\n%s", tc.name, mode.name, leaf, mode.plan)
				}
			}
			if !strings.Contains(mode.plan, tc.wantIndex) {
				t.Errorf("%s (%s): did not seek %s on fact_records_code:\n%s", tc.name, mode.name, tc.wantIndex, mode.plan)
			}
			t.Logf("%s (%s):\n%s", tc.name, mode.name, mode.plan)
		}
	}
}

// verify13121ChunkPrunesPreserveNullDomainFamilyRows proves on the pre-524
// unpartitioned nullable schema that generationRetentionChunkPruneFilesQuery
// and generationRetentionChunkPruneEntitiesQuery preserve content rows
// protected by an active fact_records row whose domain_family IS NULL while
// deleting rows with no remaining live fact.
func verify13121ChunkPrunesPreserveNullDomainFamilyRows(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS content_file_secret_lines (repo_id TEXT NOT NULL, relative_path TEXT NOT NULL, line_number INT NOT NULL, PRIMARY KEY (repo_id, relative_path, line_number))`,
		`INSERT INTO content_files (repo_id, relative_path) VALUES ('repo-1', 'chunk-obsolete.go') ON CONFLICT DO NOTHING`,
		`INSERT INTO content_file_references (repo_id, relative_path) VALUES ('repo-1', 'chunk-obsolete.go') ON CONFLICT DO NOTHING`,
		`INSERT INTO content_file_secret_lines (repo_id, relative_path, line_number) VALUES ('repo-1', 'chunk-obsolete.go', 1), ('repo-1', 'main.go', 1) ON CONFLICT DO NOTHING`,
		`INSERT INTO content_entities (repo_id, entity_id) VALUES ('repo-1', 'ent-chunk-obsolete') ON CONFLICT DO NOTHING`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed 13121 nullable chunk proof %q: %v", stmt, err)
		}
	}

	// main.go and ent-active are retained ONLY by domain_family IS NULL rows
	// in gen:code:active; chunk-obsolete.go and ent-chunk-obsolete have no
	// live fact_records row and must be pruned.
	var refs, files, secrets int64
	if err := db.QueryRowContext(ctx, generationRetentionChunkPruneFilesQuery,
		[]string{"repo-1", "repo-1"}, []string{"chunk-obsolete.go", "main.go"},
	).Scan(&refs, &files, &secrets); err != nil {
		t.Fatalf("exec generationRetentionChunkPruneFilesQuery on nullable schema: %v", err)
	}
	if refs != 1 || files != 1 || secrets != 1 {
		t.Fatalf("chunk file prune deleted (refs=%d, files=%d, secrets=%d), want (1, 1, 1)", refs, files, secrets)
	}
	var entities int64
	if err := db.QueryRowContext(ctx, generationRetentionChunkPruneEntitiesQuery,
		[]string{"repo-1", "repo-1"}, []string{"ent-chunk-obsolete", "ent-active"},
	).Scan(&entities); err != nil {
		t.Fatalf("exec generationRetentionChunkPruneEntitiesQuery on nullable schema: %v", err)
	}
	if entities != 1 {
		t.Fatalf("chunk entity prune deleted %d entities, want 1", entities)
	}
	var genID string
	var liveFiles, liveEntities int64
	if err := db.QueryRowContext(ctx, statements.LiveContentFactFlagsQuery,
		[]string{"gen:code:active"},
	).Scan(&genID, &liveFiles, &liveEntities); err != nil {
		t.Fatalf("exec statements.LiveContentFactFlagsQuery on nullable schema: %v", err)
	}
	if genID != "gen:code:active" || liveFiles != 1 || liveEntities != 1 {
		t.Fatalf("LiveContentFactFlagsQuery on NULL-family active gen = (%q, %d, %d), want (gen:code:active, 1, 1)", genID, liveFiles, liveEntities)
	}

	for _, tc := range []struct {
		name, query string
		want        int
	}{
		{"surviving NULL-retained file", `SELECT count(*) FROM content_files WHERE repo_id = 'repo-1' AND relative_path = 'main.go'`, 1},
		{"surviving NULL-retained ref", `SELECT count(*) FROM content_file_references WHERE repo_id = 'repo-1' AND relative_path = 'main.go'`, 1},
		{"surviving NULL-retained entity", `SELECT count(*) FROM content_entities WHERE repo_id = 'repo-1' AND entity_id = 'ent-active'`, 1},
		{"pruned obsolete file", `SELECT count(*) FROM content_files WHERE repo_id = 'repo-1' AND relative_path = 'chunk-obsolete.go'`, 0},
		{"pruned obsolete entity", `SELECT count(*) FROM content_entities WHERE repo_id = 'repo-1' AND entity_id = 'ent-chunk-obsolete'`, 0},
	} {
		var got int
		if err := db.QueryRowContext(ctx, tc.query).Scan(&got); err != nil {
			t.Fatalf("check %s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Fatalf("%s = %d, want %d", tc.name, got, tc.want)
		}
	}
}
