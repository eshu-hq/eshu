// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	manifestGenericPlanRepoAlpha      = "repository:r_alpha"
	manifestGenericPlanRepoBeta       = "repository:r_beta"
	manifestGenericPlanRepoUnanchored = "repository:r_unanchored"
	manifestGenericPlanNoiseEntities  = 3200
	manifestGenericPlanNoiseFiles     = 500
)

const legacyManifestGenerationColumns = `
    fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind,
    fact.stable_fact_key, fact.schema_version, fact.collector_kind,
    fact.fencing_token, fact.source_confidence, fact.source_system,
    fact.source_fact_key, COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''), fact.observed_at,
    fact.is_tombstone, fact.payload`

const legacyManifestGenerationRepositoryQuery = `SELECT` + legacyManifestGenerationColumns + `
FROM fact_records AS fact
WHERE fact.scope_id = $1 AND fact.generation_id = $2
  AND fact.fact_kind IN ('repository', 'repositoryFact')`

const legacyManifestGenerationRepoIDsQuery = `
SELECT DISTINCT BTRIM(fact.payload->>'repo_id')
FROM fact_records AS fact
WHERE fact.scope_id = $1 AND fact.generation_id = $2
  AND fact.fact_kind IN ('repository', 'repositoryFact')
  AND COALESCE(BTRIM(fact.payload->>'repo_id'), '') <> ''`

const legacyManifestGenerationDependencyQuery = `SELECT` + legacyManifestGenerationColumns + `
FROM fact_records AS fact
WHERE (fact.payload->>'repo_id') = ANY($3::text[])
  AND fact.scope_id = $1 AND fact.generation_id = $2
  AND fact.fact_kind = 'content_entity' AND fact.source_system = 'git'
  AND fact.is_tombstone = FALSE AND fact.payload->>'entity_type' = 'Variable'
  AND (fact.payload->'entity_metadata'->>'config_kind') = 'dependency'`

type recordedManifestCall struct {
	query string
	args  []any
}

type manifestPlanRecordingBeginner struct {
	inner postgres.SQLDB
	calls *[]recordedManifestCall
}

type manifestPlanRecordingTx struct {
	db.Transaction
	calls *[]recordedManifestCall
}

func (b manifestPlanRecordingBeginner) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := b.inner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return manifestPlanRecordingTx{Transaction: tx, calls: b.calls}, nil
}

func (x manifestPlanRecordingTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	*x.calls = append(*x.calls, recordedManifestCall{query: query, args: append([]any(nil), args...)})
	return x.Transaction.QueryContext(ctx, query, args...)
}

func seedManifestGenericPlanFixture(t *testing.T, ctx context.Context, sqldb *sql.DB) {
	t.Helper()
	manifestLiveSeedGitScope(t, ctx, sqldb, "gen-multi",
		manifestLiveGeneration{id: "gen-single", status: "superseded", commit: "c1", activated: true, ingested: manifestLiveAt(1)},
		manifestLiveGeneration{id: "gen-multi", status: "active", commit: "c2", activated: true, ingested: manifestLiveAt(2)},
	)
	manifestLiveSeedMarker(t, ctx, sqldb, "gen-single", "succeeded", true)

	seedRepo := func(gen, factID, kind, repoID string) {
		manifestLiveSeedFact(t, ctx, sqldb, manifestLiveGitScope, gen, facts.Envelope{
			FactID: factID, FactKind: kind, StableFactKey: kind + ":" + factID,
			Payload: map[string]any{"repo_id": repoID, "graph_kind": "repository", "path": "/repos/" + factID},
		})
	}
	seedDep := func(gen, factID, repoID, name, version string, tombstone bool) {
		env := manifestLiveDependency(factID, "package-lock.json", name, version)
		env.Payload["repo_id"] = repoID
		env.IsTombstone = tombstone
		manifestLiveSeedFact(t, ctx, sqldb, manifestLiveGitScope, gen, env)
	}

	// Single-repo_id generation.
	seedRepo("gen-single", "single-repo-alpha", "repository", manifestGenericPlanRepoAlpha)
	seedDep("gen-single", "single-dep-1", manifestGenericPlanRepoAlpha, "lodash", "4.17.20", false)
	seedDep("gen-single", "single-dep-2", manifestGenericPlanRepoAlpha, "react", "18.2.0", false)
	seedDep("gen-single", "single-dep-tomb", manifestGenericPlanRepoAlpha, "left-pad", "1.3.0", true)
	seedDep("gen-single", "single-dep-unanchored", manifestGenericPlanRepoUnanchored, "axios", "1.6.0", false)

	// Multi-repo_id generation with both 'repository' and 'repositoryFact',
	// a whitespace-padded duplicate repo_id, and a blank repo_id.
	seedRepo("gen-multi", "multi-repo-alpha", "repository", manifestGenericPlanRepoAlpha)
	seedRepo("gen-multi", "multi-repo-alpha-dup", "repositoryFact", "  "+manifestGenericPlanRepoAlpha+"  ")
	seedRepo("gen-multi", "multi-repo-beta", "repositoryFact", manifestGenericPlanRepoBeta)
	seedRepo("gen-multi", "multi-repo-blank", "repository", "   ")
	seedDep("gen-multi", "multi-dep-alpha-1", manifestGenericPlanRepoAlpha, "lodash", "4.17.21", false)
	seedDep("gen-multi", "multi-dep-alpha-2", manifestGenericPlanRepoAlpha, "express", "4.19.2", false)
	seedDep("gen-multi", "multi-dep-beta-1", manifestGenericPlanRepoBeta, "chalk", "5.3.0", false)
	seedDep("gen-multi", "multi-dep-beta-tomb", manifestGenericPlanRepoBeta, "debug", "4.3.4", true)
	seedDep("gen-multi", "multi-dep-unanchored", manifestGenericPlanRepoUnanchored, "axios", "1.7.0", false)

	// >= 3,000 non-dependency content_entity noise rows + non-repository facts
	// per generation so ANALYZE reflects realistic selectivity under PG18.
	for _, gen := range []string{"gen-single", "gen-multi"} {
		if _, err := sqldb.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT $2 || '-noise-ce-' || n, $1, $2, 'content_entity', fact_domain_family('content_entity'), 'entity:noise:' || n, '1.0.0',
  'git', $2 || '-noise-ce-' || n, now(), now(), FALSE,
  jsonb_build_object(
    'entity_type', CASE WHEN n % 2 = 0 THEN 'Function' ELSE 'Variable' END,
    'entity_name', 'sym_' || n, 'repo_id', $3::text,
    'relative_path', 'src/file_' || (n % 100) || '.go',
    'entity_metadata', jsonb_build_object('config_kind', 'constant'))
FROM generate_series(1, $4) AS n`,
			manifestLiveGitScope, gen, manifestGenericPlanRepoAlpha, manifestGenericPlanNoiseEntities); err != nil {
			t.Fatalf("seed noise content_entity (%s): %v", gen, err)
		}
		if _, err := sqldb.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT $2 || '-noise-file-' || n, $1, $2, 'file', fact_domain_family('file'), 'file:noise:' || n, '1.0.0',
  'git', $2 || '-noise-file-' || n, now(), now(), FALSE,
  jsonb_build_object('repo_id', $3::text, 'path', 'src/file_' || n || '.go')
FROM generate_series(1, $4) AS n`,
			manifestLiveGitScope, gen, manifestGenericPlanRepoAlpha, manifestGenericPlanNoiseFiles); err != nil {
			t.Fatalf("seed noise file facts (%s): %v", gen, err)
		}
	}

	// Extra scopes keep scope_id/generation_id selectivity realistic for generic planning.
	if _, err := sqldb.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload)
SELECT 'git-noise-' || g, 'repository', 'git', 'git-noise-' || g, 'git',
  'git-noise-' || g, now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, 20) AS g`); err != nil {
		t.Fatalf("seed noise scopes: %v", err)
	}
	if _, err := sqldb.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
SELECT 'git-noise-' || g || '/g1', 'git-noise-' || g, 'synthetic', now(), now(), 'active', now(), '{}'::jsonb
FROM generate_series(1, 20) AS g`); err != nil {
		t.Fatalf("seed noise generations: %v", err)
	}
	if _, err := sqldb.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'noise-scope-' || g || '-ce-' || n, 'git-noise-' || g, 'git-noise-' || g || '/g1',
  'content_entity', fact_domain_family('content_entity'), 'entity:ns:' || g || ':' || n, '1.0.0', 'git', 'noise-scope-' || g || '-' || n,
  now(), now(), FALSE,
  jsonb_build_object('entity_type', 'Function', 'entity_name', 'fn_' || n,
    'repo_id', 'repository:noise_' || g, 'entity_metadata', jsonb_build_object('config_kind', 'constant'))
FROM generate_series(1, 20) AS g CROSS JOIN generate_series(1, 200) AS n`); err != nil {
		t.Fatalf("seed noise scope facts: %v", err)
	}
	if _, err := sqldb.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze fact_records: %v", err)
	}
}

func explainPreparedGenericPlan(t *testing.T, ctx context.Context, conn *sql.Conn, name, query string, args ...any) string {
	t.Helper()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin %s: %v", name, err)
	}
	defer func() {
		_, _ = tx.ExecContext(ctx, "DEALLOCATE "+name)
		_ = tx.Rollback()
	}()
	if _, err := tx.ExecContext(ctx, `SET LOCAL plan_cache_mode = force_generic_plan`); err != nil {
		t.Fatalf("set plan_cache_mode (%s): %v", name, err)
	}
	if _, err := tx.ExecContext(ctx, "PREPARE "+name+" AS "+query); err != nil {
		t.Fatalf("prepare %s: %v\nquery:\n%s", name, err, query)
	}
	lits := make([]string, len(args))
	for i, arg := range args {
		s, ok := arg.(string)
		if !ok {
			t.Fatalf("%s arg[%d] = %T, want scalar string", name, i, arg)
		}
		lits[i] = "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	rows, err := tx.QueryContext(ctx, fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE %s(%s)", name, strings.Join(lits, ", ")))
	if err != nil {
		t.Fatalf("explain execute %s: %v", name, err)
	}
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			_ = rows.Close()
			t.Fatalf("scan plan %s: %v", name, err)
		}
		lines = append(lines, line)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows %s: %v", name, err)
	}
	if _, err := tx.ExecContext(ctx, "DEALLOCATE "+name); err != nil {
		t.Fatalf("deallocate %s: %v", name, err)
	}
	return strings.Join(lines, "\n")
}

func queryManifestFactIDs(t *testing.T, ctx context.Context, conn *sql.Conn, query string, args ...any) []string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query fact ids: %v", err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns: %v", err)
	}
	dest := make([]any, len(cols))
	var id string
	dest[0] = &id
	for i := 1; i < len(cols); i++ {
		var discard any
		dest[i] = &discard
	}
	var ids []string
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			t.Fatalf("scan fact id: %v", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows err: %v", err)
	}
	sort.Strings(ids)
	return ids
}

func queryManifestStringCol(t *testing.T, ctx context.Context, conn *sql.Conn, query string, args ...any) []string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query strings: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("scan string: %v", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows err: %v", err)
	}
	return out
}

// TestReadManifestDependencyGenerationGenericPlanLive proves #11958 on live
// PostgreSQL 18: row-set equivalence against the legacy = ANY($3::text[]) and
// IN ('repository', 'repositoryFact') queries, and index-locked generic plans
// under SET LOCAL plan_cache_mode = force_generic_plan with PREPARE + EXECUTE.
func TestReadManifestDependencyGenerationGenericPlanLive(t *testing.T) {
	ctx, sqldb := fanOutLiveDB(t)
	seedManifestGenericPlanFixture(t, ctx, sqldb)

	var recorded []recordedManifestCall
	store := fanOutLiveStore(sqldb)
	store.Beginner = manifestPlanRecordingBeginner{inner: postgres.SQLDB{DB: sqldb}, calls: &recorded}

	got, err := store.ReadManifestDependencyGeneration(ctx, manifestLiveGitScope, "gen-multi")
	if err != nil {
		t.Fatalf("ReadManifestDependencyGeneration(gen-multi) error = %v", err)
	}
	if !got.HasBaseline || got.Baseline.GenerationID != "gen-single" {
		t.Fatalf("baseline = %q (has=%v), want gen-single", got.Baseline.GenerationID, got.HasBaseline)
	}

	var repoCall, repoIDsCall, depCall recordedManifestCall
	for _, call := range recorded {
		if len(call.args) < 2 || fmt.Sprint(call.args[1]) != "gen-multi" {
			continue
		}
		switch {
		case strings.Contains(call.query, "SELECT DISTINCT BTRIM(fact.payload->>'repo_id')"):
			repoIDsCall = call
		case strings.Contains(call.query, "repositoryFact"):
			repoCall = call
		case strings.Contains(call.query, "entity_type") && strings.Contains(call.query, "is_tombstone = FALSE"):
			if depCall.query == "" {
				depCall = call
			}
		}
	}
	if repoCall.query == "" || repoIDsCall.query == "" || depCall.query == "" {
		t.Fatalf("failed to capture all 3 manifest queries: repo=%v repoIDs=%v dep=%v",
			repoCall.query != "", repoIDsCall.query != "", depCall.query != "")
	}

	conn, err := sqldb.Conn(ctx)
	if err != nil {
		t.Fatalf("conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	for _, tc := range []struct {
		gen, tomb    string
		gotRows      []facts.Envelope
		wantRepoIDs  []string
		wantRepoFact []string
		wantLiveDeps []string
	}{
		{
			gen: "gen-single", tomb: "single-dep-tomb", gotRows: got.Baseline.Rows,
			wantRepoIDs:  []string{manifestGenericPlanRepoAlpha},
			wantRepoFact: []string{"single-repo-alpha"},
			wantLiveDeps: []string{"single-dep-1", "single-dep-2"},
		},
		{
			gen: "gen-multi", tomb: "multi-dep-beta-tomb", gotRows: got.Current.Rows,
			wantRepoIDs:  []string{manifestGenericPlanRepoAlpha, manifestGenericPlanRepoBeta},
			wantRepoFact: []string{"multi-repo-alpha", "multi-repo-alpha-dup", "multi-repo-beta", "multi-repo-blank"},
			wantLiveDeps: []string{"multi-dep-alpha-1", "multi-dep-alpha-2", "multi-dep-beta-1"},
		},
	} {
		for _, dir := range []struct{ label, left, right string }{
			{"shipped EXCEPT ALL legacy", repoCall.query, legacyManifestGenerationRepositoryQuery},
			{"legacy EXCEPT ALL shipped", legacyManifestGenerationRepositoryQuery, repoCall.query},
		} {
			var diff int64
			if err := conn.QueryRowContext(ctx,
				`SELECT count(*) FROM ((`+dir.left+`) EXCEPT ALL (`+dir.right+`)) d`,
				manifestLiveGitScope, tc.gen).Scan(&diff); err != nil {
				t.Fatalf("%s repo %s: %v", tc.gen, dir.label, err)
			}
			if diff != 0 {
				t.Fatalf("%s repo %s = %d, want 0", tc.gen, dir.label, diff)
			}
		}
		if gotRepoFacts := queryManifestFactIDs(t, ctx, conn, repoCall.query, manifestLiveGitScope, tc.gen); !reflect.DeepEqual(gotRepoFacts, tc.wantRepoFact) {
			t.Fatalf("%s repo facts = %v, want %v", tc.gen, gotRepoFacts, tc.wantRepoFact)
		}

		shippedIDs := queryManifestStringCol(t, ctx, conn, repoIDsCall.query, manifestLiveGitScope, tc.gen)
		legacyIDs := queryManifestStringCol(t, ctx, conn, legacyManifestGenerationRepoIDsQuery, manifestLiveGitScope, tc.gen)
		sort.Strings(legacyIDs)
		if !reflect.DeepEqual(shippedIDs, tc.wantRepoIDs) || !reflect.DeepEqual(shippedIDs, legacyIDs) {
			t.Fatalf("%s repoIDs shipped=%v legacy=%v want=%v", tc.gen, shippedIDs, legacyIDs, tc.wantRepoIDs)
		}

		legacyDeps := queryManifestFactIDs(t, ctx, conn, legacyManifestGenerationDependencyQuery, manifestLiveGitScope, tc.gen, legacyIDs)
		var shippedDeps []string
		for _, repoID := range shippedIDs {
			shippedDeps = append(shippedDeps, queryManifestFactIDs(t, ctx, conn, depCall.query, manifestLiveGitScope, tc.gen, repoID)...)
		}
		sort.Strings(shippedDeps)
		if !reflect.DeepEqual(shippedDeps, tc.wantLiveDeps) || !reflect.DeepEqual(shippedDeps, legacyDeps) {
			t.Fatalf("%s deps shipped=%v legacy=%v want=%v", tc.gen, shippedDeps, legacyDeps, tc.wantLiveDeps)
		}

		wantAll := append(append(append([]string(nil), tc.wantRepoFact...), tc.wantLiveDeps...), tc.tomb)
		sort.Strings(wantAll)
		if gotIDs := factIDs(tc.gotRows); !reflect.DeepEqual(gotIDs, wantAll) {
			t.Fatalf("%s ReadManifestDependencyGeneration rows = %v, want %v", tc.gen, gotIDs, wantAll)
		}
	}

	assertGenericPlan := func(label, prepName string, call recordedManifestCall, wantIdxs []string, minCount int, forbidden ...string) {
		t.Helper()
		plan := explainPreparedGenericPlan(t, ctx, conn, prepName, call.query, call.args...)
		t.Logf("%s generic plan:\n%s", label, plan)
		gotCount := 0
		for _, wantIdx := range wantIdxs {
			gotCount += strings.Count(plan, wantIdx)
		}
		if gotCount < minCount {
			t.Errorf("%s generic plan used %v %d times, want >= %d:\n%s", label, wantIdxs, gotCount, minCount, plan)
		}
		for _, bad := range forbidden {
			if strings.Contains(plan, bad) {
				t.Errorf("%s generic plan used forbidden %q:\n%s", label, bad, plan)
			}
		}
	}

	assertGenericPlan("manifestGenerationDependencyQuery", "manifest_dep_generic_plan", depCall,
		[]string{"fact_records_content_entity_dependency_variable_repo_idx"}, 1,
		"fact_records_collector_status_active_idx", "fact_records_scope_generation_keyset_idx", "Seq Scan", "= ANY (")
	scopeGenIdxs := []string{
		"fact_records_scope_generation_idx",
		"fact_records_code_scope_id_generation_id_fact_kind_observed_idx",
	}
	assertGenericPlan("manifestGenerationRepositoryQuery", "manifest_repo_generic_plan", repoCall,
		scopeGenIdxs, 2,
		"fact_records_scope_generation_keyset_idx", "Seq Scan", "= ANY (")
	assertGenericPlan("manifestGenerationRepoIDsQuery", "manifest_repoids_generic_plan", repoIDsCall,
		scopeGenIdxs, 2,
		"fact_records_scope_generation_keyset_idx", "Seq Scan", "= ANY (")
}
