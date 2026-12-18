// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/search/unscoped"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// openSourcePartialLiveFixture seeds the #12975 corpus: 600 TOASTed ~250 KiB
// package-lock.json false positives for "context.succeed" (the tokens appear
// separately, never adjacent) plus small source files and entities with a
// handful of true matches, under both the full and the partial trigram
// indexes of migrations 177/525 and 004/526.
func openSourcePartialLiveFixture(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn, optIn := contentSearchFastPathLiveDSN()
	ctx, db := postgresproof.OpenDisposableDatabase(t, dsn, optIn, 10*time.Minute)
	postgresproof.InstallTrigramExtension(ctx, t, db)
	statements := []string{
		`CREATE TABLE content_files (
			repo_id text NOT NULL,
			relative_path text NOT NULL,
			commit_sha text,
			content text NOT NULL,
			content_lower text GENERATED ALWAYS AS (lower(content)) STORED,
			content_hash text NOT NULL,
			line_count integer NOT NULL,
			language text,
			artifact_type text,
			PRIMARY KEY (repo_id, relative_path)
		)`,
		`CREATE TABLE content_entities (
			entity_id text PRIMARY KEY,
			repo_id text NOT NULL,
			relative_path text NOT NULL,
			entity_type text NOT NULL,
			entity_name text NOT NULL,
			start_line integer NOT NULL,
			end_line integer NOT NULL,
			language text,
			source_cache text,
			metadata jsonb
		)`,
		`CREATE INDEX content_entities_repo_path_start_idx ON content_entities (repo_id, relative_path, start_line, entity_id)`,
		`CREATE FUNCTION eshu_require_content_substring_indexes_ready() RETURNS boolean
			LANGUAGE sql STABLE AS 'SELECT true'`,
		`CREATE FUNCTION eshu_require_content_lower_trgm_index_ready() RETURNS boolean
			LANGUAGE sql STABLE AS 'SELECT true'`,
		// 600 lockfiles, each ~250 KiB of token soup carrying every trigram
		// of "context.succeed" without the substring itself.
		`INSERT INTO content_files (repo_id, relative_path, commit_sha, content, content_hash, line_count, language, artifact_type)
		 SELECT 'repo-lock-' || lpad(g::text, 3, '0'), 'package-lock.json', 'sha',
		        repeat('context node user migration lambda succeed lockonlytoken ', 4400),
		        md5(g::text), 1, 'json', 'lockfile'
		 FROM generate_series(1, 600) g`,
		// 4,000 small source files; five true "context.succeed" matches.
		`INSERT INTO content_files (repo_id, relative_path, commit_sha, content, content_hash, line_count, language, artifact_type)
		 SELECT 'repo-' || lpad((g % 40)::text, 3, '0'), 'src/file-' || lpad(g::text, 6, '0') || '.js', 'sha',
		        (SELECT string_agg(md5(g::text || ':' || k::text), ' ') FROM generate_series(1, 16) k)
		          || CASE WHEN g IN (10, 1010, 2010, 3010, 3990) THEN ' context.succeed(done)' ELSE '' END,
		        md5('src' || g::text), 1, 'javascript', 'source'
		 FROM generate_series(1, 4000) g`,
		// 20,000 lockfile entity rows with the same false-positive shape:
		// lockfile variables dominate the entity table the way they do on a
		// lockfile-heavy corpus, so the partial index is much smaller. The
		// lockfile repos sort BEFORE every source repo in key order
		// (repo-000-lock-* < repo-100-*), so the 1,000-row ordered probe is
		// entirely lockfile rows: the P1#1 regression shape.
		`INSERT INTO content_entities (entity_id, repo_id, relative_path, entity_type, entity_name, start_line, end_line, language, source_cache, metadata)
		 SELECT 'lock-entity-' || g, 'repo-000-lock-' || lpad((g % 600)::text, 3, '0'), 'package-lock.json',
		        'Variable', 'lockvar' || g, g, g, 'json',
		        repeat('context node user migration lambda succeed lockonlytoken ', 40),
		        '{"lockfile":"true"}'::jsonb
		 FROM generate_series(1, 20000) g`,
		// 30,000 source entities (enough rows for the planner to price the
		// trigram bitmap below a sequential scan); five true matches. Repo
		// ids start at repo-100 so they sort after the lockfile repos.
		`INSERT INTO content_entities (entity_id, repo_id, relative_path, entity_type, entity_name, start_line, end_line, language, source_cache, metadata)
		 SELECT 'entity-' || g, 'repo-' || lpad((100 + (g % 40))::text, 3, '0'), 'src/file-' || lpad(g::text, 6, '0') || '.js',
		        'Function', 'fn' || g, 1, 5, 'javascript',
		        'function fn() { return ' || g || '; }' || CASE WHEN g IN (10, 510, 1010, 1510, 1990) THEN ' context.succeed(done)' ELSE '' END,
		        '{}'::jsonb
		 FROM generate_series(1, 30000) g`,
		`CREATE INDEX content_files_content_lower_trgm_idx ON content_files USING gin (content_lower gin_trgm_ops)`,
		`CREATE INDEX content_files_source_content_lower_trgm_idx ON content_files USING gin (content_lower gin_trgm_ops) WHERE ` + migrations.ContentFilesSourceOnlyPredicateSQL("") + ``,
		`CREATE INDEX content_entities_source_trgm_idx ON content_entities USING gin (source_cache gin_trgm_ops)`,
		`CREATE INDEX content_entities_source_non_lockfile_trgm_idx ON content_entities USING gin (source_cache gin_trgm_ops) WHERE ` + migrations.ContentEntitiesNonLockfilePredicateSQL("") + ``,
		`VACUUM ANALYZE content_files`,
		`VACUUM ANALYZE content_entities`,
	}
	for _, stmt := range statements {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed source-partial live fixture: %v\n%s", err, stmt)
		}
	}
	return ctx, db
}

type analyzePlan struct {
	Plan          fastPathExplainNode `json:"Plan"`
	ExecutionTime float64             `json:"Execution Time"`
}

// explainAnalyze runs EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) under the same
// indexscan-off setting the fast paths use, and returns the plan tree plus
// the server-reported execution time in milliseconds.
func explainAnalyze(t *testing.T, ctx context.Context, db *sql.DB, stmt string, args ...any) (fastPathExplainNode, float64) {
	t.Helper()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read-only tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, unscoped.FastPathStatements().DisableIndexScan); err != nil {
		t.Fatalf("disable indexscan: %v", err)
	}
	var raw string
	if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+stmt, args...).Scan(&raw); err != nil {
		t.Fatalf("explain analyze: %v", err)
	}
	var plans []analyzePlan
	if err := json.Unmarshal([]byte(raw), &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode explain analyze JSON: %v; raw=%s", err, raw)
	}
	return plans[0].Plan, plans[0].ExecutionTime
}

// TestSourcePartialIndexesChosenLive is the #12975 acceptance proof: the
// default grouped, unordered-file, and unordered-entity statements plan on
// the partial indexes and finish under 100 ms on the lockfile corpus, the
// full variants plan on the full indexes, and the default searches return
// no lockfile rows for a lockfile-only token while the opt-in returns them.
func TestSourcePartialIndexesChosenLive(t *testing.T) {
	ctx, db := openSourcePartialLiveFixture(t)
	pattern := querycontract.EscapeLikeLiteral("context.succeed")
	fast := unscoped.FastPathStatements()
	entities := unscoped.EntityStatements()

	for name, c := range map[string]struct {
		stmt      string
		args      []any
		wantIndex string
		maxMS     float64
	}{
		"grouped default":          {fast.GroupedFirst, []any{pattern, int64(51), int64(0), "", ""}, "content_files_source_content_lower_trgm_idx", 100},
		"grouped include":          {fast.GroupedFirstFull, []any{pattern, int64(51), int64(0), "", ""}, "content_files_content_lower_trgm_idx", 0},
		"unordered file default":   {fast.UnorderedFirst, []any{pattern, int64(26), "", ""}, "content_files_source_content_lower_trgm_idx", 100},
		"unordered file include":   {fast.UnorderedFirstFull, []any{pattern, int64(26), "", ""}, "content_files_content_lower_trgm_idx", 0},
		"unordered entity def":     {entities.UnorderedFirst, []any{pattern, int64(26)}, "content_entities_source_non_lockfile_trgm_idx", 100},
		"unordered entity incl":    {entities.UnorderedFirstFull, []any{pattern, int64(26)}, "content_entities_source_trgm_idx", 0},
		"entity tail default":      {entities.TailFirst, []any{pattern, int64(26)}, "content_entities_source_non_lockfile_trgm_idx", 100},
		"entity tail after lock":   {entities.TailAfter, []any{pattern, int64(26), "repo-000-lock-030", "package-lock.json", int32(20000), "lock-entity-20000"}, "content_entities_source_non_lockfile_trgm_idx", 100},
		"file tail (ordered walk)": {unscoped.Statements().TailFirst, []any{pattern, int64(26), "", ""}, "content_files_content_lower_trgm_idx", 0},
	} {
		plan, ms := explainAnalyze(t, ctx, db, c.stmt, c.args...)
		nodes := strings.Join(collectFastPathNodes(plan), " ")
		t.Logf("%s: %.3f ms via %s", name, ms, nodes)
		if !strings.Contains(nodes, "Bitmap Index Scan/"+c.wantIndex) {
			t.Errorf("%s plan missing Bitmap Index Scan/%s: %s", name, c.wantIndex, nodes)
		}
		if c.maxMS > 0 && ms >= c.maxMS {
			t.Errorf("%s execution time %.3f ms, want < %.0f ms", name, ms, c.maxMS)
		}
	}

	searcher := &unscoped.Searcher{Store: postgres.NewSQLReadStore(db), Budget: 10 * time.Second}
	defaultGroups, err := searcher.SearchGrouped(ctx, "lockonlytoken", 50, 0)
	if err != nil {
		t.Fatalf("SearchGrouped default: %v", err)
	}
	if len(defaultGroups.Groups) != 0 {
		t.Fatalf("default grouped matched lockfiles: %+v", defaultGroups.Groups)
	}
	fullGroups, err := searcher.SearchGroupedWithOptions(ctx, "lockonlytoken", 50, 0, unscoped.SearchOptions{IncludeLockfiles: true})
	if err != nil {
		t.Fatalf("SearchGrouped include: %v", err)
	}
	if len(fullGroups.Groups) == 0 {
		t.Fatal("include_lockfiles grouped matched no lockfile groups")
	}
	langGroups, err := searcher.SearchGroupedWithOptions(ctx, "context.succeed", 50, 0, unscoped.SearchOptions{Language: "javascript", PathPrefix: "src/"})
	if err != nil {
		t.Fatalf("SearchGrouped filters: %v", err)
	}
	var filtered int64
	for _, g := range langGroups.Groups {
		filtered += g.MatchCount
	}
	if filtered != 5 {
		t.Fatalf("language+path_prefix grouped matches = %d, want the 5 true matches (%+v)", filtered, langGroups.Groups)
	}
	// Lockfile-first key order (P1#1): the 1,000-row probe is all lockfile
	// rows, so this must finish via the partial-index tail in <100 ms
	// instead of detoasting lockfile windows in the ordered walk.
	entityStart := time.Now()
	entityDefault, err := searcher.SearchEntities(ctx, "lockonlytoken", 10, 0, querycontract.SearchCursor{})
	entityElapsed := time.Since(entityStart)
	t.Logf("SearchEntities lockfile-first lockonlytoken: %s", entityElapsed)
	if err != nil {
		t.Fatalf("SearchEntities default: %v", err)
	}
	if len(entityDefault.Hits) != 0 || entityDefault.Partial != nil {
		t.Fatalf("default entity search = %+v, want zero exact hits", entityDefault)
	}
	if entityElapsed >= 100*time.Millisecond {
		t.Errorf("SearchEntities lockfile-first took %s, want < 100ms via content_entities_source_non_lockfile_trgm_idx", entityElapsed)
	}
	entityTrueStart := time.Now()
	entityTrue, err := searcher.SearchEntities(ctx, "context.succeed", 10, 0, querycontract.SearchCursor{})
	entityTrueElapsed := time.Since(entityTrueStart)
	t.Logf("SearchEntities lockfile-first context.succeed: %s hits=%d", entityTrueElapsed, len(entityTrue.Hits))
	if err != nil {
		t.Fatalf("SearchEntities context.succeed: %v", err)
	}
	if len(entityTrue.Hits) != 5 || entityTrue.Partial != nil {
		t.Fatalf("lockfile-first entity search = %+v, want the 5 true matches exact", entityTrue)
	}
	if entityTrueElapsed >= 100*time.Millisecond {
		t.Errorf("SearchEntities lockfile-first true matches took %s, want < 100ms", entityTrueElapsed)
	}
	entityFull, err := searcher.SearchEntitiesWithOptions(ctx, "lockonlytoken", 10, 0, querycontract.SearchCursor{}, unscoped.SearchOptions{IncludeLockfiles: true})
	if err != nil {
		t.Fatalf("SearchEntities include: %v", err)
	}
	if len(entityFull.Hits) == 0 {
		t.Fatal("include_lockfiles entity search matched no lockfile rows")
	}
	unorderedEntities, err := searcher.SearchEntitiesUnordered(ctx, "context.succeed", 10, unscoped.SearchOptions{})
	if err != nil {
		t.Fatalf("SearchEntitiesUnordered: %v", err)
	}
	if len(unorderedEntities.Hits) != 5 {
		t.Fatalf("unordered entity hits = %d, want the 5 true matches", len(unorderedEntities.Hits))
	}
	// The ContentReader seam (budget + unordered + decode) over the same
	// corpus, at parity with SearchFilesUnordered.
	reader := NewContentReaderWithReadStore(postgres.NewSQLReadStore(db)).WithUnscopedSearch(10*time.Second, nil)
	readerPage, err := reader.SearchEntitiesUnscoped(ctx, "context.succeed", 10, 0, querycontract.SearchCursor{}, 5000, false, true)
	if err != nil {
		t.Fatalf("SearchEntitiesUnscoped unordered: %v", err)
	}
	if len(readerPage.Entities) != 5 {
		t.Fatalf("ContentReader unordered entities = %d, want 5", len(readerPage.Entities))
	}
	fmt.Println("source-partial live proof complete")
}
