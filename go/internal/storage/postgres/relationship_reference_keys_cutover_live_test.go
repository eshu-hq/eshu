// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12019 disposable PostgreSQL 18 proof of four-pass relationship_reference_candidate_keys backfill fail-closed readiness, pre- vs post-marker EXCEPT ALL 0/0 and Go-level []facts.Envelope + []EvidenceFact parity across active/superseded/delta/keyless/overlapping/multi-page/tombstone/repository_ref fixtures, default and force_generic_plan EXPLAIN (ANALYZE, BUFFERS) index guards for Query A/Query B/Pass 1/Pass 2/Pass 3, and concurrent retention vs Pass 1/Pass 2 race with 0 deadlocks and 0 resurrected orphans; disposable database from ESHU_POSTGRES_DSN with ESHU_POSTGRES_DISPOSABLE=1
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func open12019DisposableDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run #12019 live proofs")
	}
	return postgresproof.OpenDisposableBootstrapDatabase(t, dsn, os.Getenv("ESHU_POSTGRES_DISPOSABLE"), 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		return ApplyBootstrap(ctx, SQLDB{DB: database})
	})
}

func explain12019Plan(t *testing.T, ctx context.Context, conn *sql.Conn, name, query, mode, paramTypes, argsSQL string) string {
	t.Helper()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", mode, err)
	}
	stmtName := name + "_" + mode
	prep := fmt.Sprintf("PREPARE %s (%s) AS %s", stmtName, paramTypes, query)
	if paramTypes == "" {
		prep = fmt.Sprintf("PREPARE %s AS %s", stmtName, query)
	}
	if _, err := conn.ExecContext(ctx, prep); err != nil {
		t.Fatalf("prepare %s (%s): %v", name, mode, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()
	execSQL := fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE %s(%s)", stmtName, argsSQL)
	if argsSQL == "" {
		execSQL = fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE %s", stmtName)
	}
	rows, err := conn.QueryContext(ctx, execSQL)
	if err != nil {
		t.Fatalf("explain %s (%s): %v", name, mode, err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain %s: %v", name, err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows explain %s: %v", name, err)
	}
	return strings.Join(lines, "\n")
}

func seed12019Corpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	exec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
	}

	// Background skew: 300 vulnerability_intelligence scopes + 40 repository scopes (v1 superseded, v2 active).
	exec("vuln scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'vuln:' || g, 'vulnerability_intelligence', 'vulnerability_intelligence', 'cve-' || g, 'vulnerability_intelligence', 'p0', $1, $1, 'active', 'vgen-' || g
FROM generate_series(1, 300) g`, at)
	exec("vuln gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'vgen-' || g, 'vuln:' || g, 'snapshot', $1, $1, 'active'
FROM generate_series(1, 300) g`, at)
	exec("vuln facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'vf-' || g || '-' || k, 'vuln:' || g, 'vgen-' || g, 'vulnerability.cve', 'v-' || g || '-' || k, 'vulnerability_intelligence', 'v-' || g || '-' || k, $1, $1,
       jsonb_build_object('cve_id', 'CVE-2026-' || g, 'pad', repeat('v', 200))
FROM generate_series(1, 300) g, generate_series(1, 10) k`, at)

	exec("repo scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'git-repository-scope:repo-' || LPAD(g::text, 3, '0'), 'repository', 'git', 'repo-' || LPAD(g::text, 3, '0'), 'git', 'p0', $1, $1, 'active', 'gen-r-' || g || '-v2'
FROM generate_series(1, 40) g`, at)
	exec("repo gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-r-' || g || '-v' || v, 'git-repository-scope:repo-' || LPAD(g::text, 3, '0'),
       CASE WHEN g = 4 AND v = 2 THEN 'delta' ELSE 'snapshot' END,
       $1::timestamptz + ((v - 2) || ' hours')::interval, $1::timestamptz + ((v - 2) || ' hours')::interval,
       CASE WHEN v = 2 THEN 'active' ELSE 'superseded' END
FROM generate_series(1, 40) g, generate_series(1, 2) v`, at)

	// Bulk non-matching content/file facts for realistic GIN + index selectivity.
	exec("repo filler facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'f-fill-' || g || '-v' || v || '-' || LPAD(k::text, 2, '0'),
       'git-repository-scope:repo-' || LPAD(g::text, 3, '0'), 'gen-r-' || g || '-v' || v,
       CASE WHEN k % 2 = 0 THEN 'content' ELSE 'file' END,
       'fill-' || g || '-' || k, 'git', 'fill-' || g || '-' || k,
       $1::timestamptz + ((g * 100 + k) || ' milliseconds')::interval, $1,
       jsonb_build_object('repo_id', 'repo-' || LPAD(g::text, 3, '0'), 'relative_path', 'src/file-' || k || '.go', 'content', repeat('z', 250))
FROM generate_series(1, 40) g, generate_series(1, 2) v, generate_series(1, 40) k`, at)

	// Extra edge scopes: repository_ref scope + GCP cloud account scope.
	exec("edge scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('git-repository-scope:repo-001@release', 'repository_ref', 'git', 'repo-001@release', 'git', 'p0', $1, $1, 'active', 'gen-ref-1'),
       ('gcp:project:proj-12019:relationship:global', 'account', 'gcp', 'proj-12019', 'gcp', 'p0', $1, $1, 'active', 'gen-gcp-1')`, at)
	exec("edge gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('gen-ref-1', 'git-repository-scope:repo-001@release', 'snapshot', $1, $1, 'active'),
       ('gen-gcp-1', 'gcp:project:proj-12019:relationship:global', 'snapshot', $1, $1, 'active')`, at)

	// Seed rich matching facts:
	// - active um_* (all 5 bits across multiple repos, >3 rows for multi-page)
	// - overlapping (both um_* and anchor payments-cutover-svc)
	// - anchor-only (Terraform, Helm, delta, GCP cloud relationship, >3 rows for multi-page)
	// - keyless ('{}')
	// - superseded um_* + anchor (must NOT be returned)
	// - tombstones matching um_* and anchor (must NOT be returned)
	// - repository_ref um_* fact (must be backfilled by Pass 2 and returned by both arms)
	exec("rich facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES
('f-um-kind', 'git-repository-scope:repo-001', 'gen-r-1-v2', 'content', 's1', 'git', 'k1', $1::timestamptz + interval '1 second', $1, FALSE, '{"repo_id":"repo-001","relative_path":"argo/app.yaml","content":"apiVersion: argoproj.io/v1alpha1\nkind: Application\nspec:\n  source:\n    repoURL: https://github.com/acme/payments-cutover-svc\n"}'),
('f-um-art', 'git-repository-scope:repo-002', 'gen-r-2-v2', 'content', 's2', 'git', 'k2', $1::timestamptz + interval '2 second', $1, FALSE, '{"repo_id":"repo-002","artifact_type":"argocd","relative_path":"argo/a2.yaml","content":"metadata:\n  name: app2\n"}'),
('f-um-apps', 'git-repository-scope:repo-003', 'gen-r-3-v2', 'file', 's3', 'git', 'k3', $1::timestamptz + interval '3 second', $1, FALSE, '{"repo_id":"repo-003","relative_path":"argo/apps.yaml","parsed_file_data":{"argocd_applications":[{"name":"app3","source_repo":"https://github.com/acme/other"}]}}'),
('f-um-appset', 'git-repository-scope:repo-004', 'gen-r-4-v2', 'file', 's4', 'git', 'k4', $1::timestamptz + interval '4 second', $1, FALSE, '{"repo_id":"repo-004","relative_path":"argo/set.yaml","parsed_file_data":{"argocd_applicationsets":[{"name":"set4","generator_source_repos":"repo-002"}]}}'),
('f-um-flux', 'git-repository-scope:repo-005', 'gen-r-5-v2', 'file', 's5', 'git', 'k5', $1::timestamptz + interval '5 second', $1, FALSE, '{"repo_id":"repo-005","relative_path":"flux/git.yaml","parsed_file_data":{"flux_git_repositories":[{"url":"https://github.com/acme/payments%2Dcutover%2Dsvc"}]}}'),
('f-um-ref', 'git-repository-scope:repo-001@release', 'gen-ref-1', 'content', 's6', 'git', 'k6', $1::timestamptz + interval '6 second', $1, FALSE, '{"repo_id":"repo-001","artifact_type":"argocd","relative_path":"argo/ref.yaml","content":"kind: Application"}'),
('f-anc-tf1', 'git-repository-scope:repo-006', 'gen-r-6-v2', 'content', 's7', 'git', 'k7', $1::timestamptz + interval '7 second', $1, FALSE, '{"repo_id":"repo-006","artifact_type":"terraform","relative_path":"main.tf","content":"module \"p\" { source = \"github.com/acme/payments-cutover-svc\" }"}'),
('f-anc-tf2', 'git-repository-scope:repo-007', 'gen-r-7-v2', 'content', 's8', 'git', 'k8', $1::timestamptz + interval '8 second', $1, FALSE, '{"repo_id":"repo-007","artifact_type":"terraform","relative_path":"svc.tf","content":"module \"p2\" { source = \"github.com/acme/payments-cutover-svc\" }"}'),
('f-anc-delta', 'git-repository-scope:repo-004', 'gen-r-4-v2', 'content', 's9', 'git', 'k9', $1::timestamptz + interval '9 second', $1, FALSE, '{"repo_id":"repo-004","artifact_type":"helm","relative_path":"values.yaml","content":"image: payments-cutover-svc\n"}'),
('f-anc-gcp', 'gcp:project:proj-12019:relationship:global', 'gen-gcp-1', 'gcp_cloud_relationship', 's10', 'gcp', 'k10', $1::timestamptz + interval '10 second', $1, FALSE, '{"target":"payments-cutover-svc"}'),
('f-keyless', 'git-repository-scope:repo-008', 'gen-r-8-v2', 'content', 's11', 'git', 'k11', $1::timestamptz + interval '11 second', $1, FALSE, '{}'),
('f-sup-um', 'git-repository-scope:repo-001', 'gen-r-1-v1', 'content', 's12', 'git', 'k12', $1::timestamptz + interval '12 second', $1, FALSE, '{"repo_id":"repo-001","artifact_type":"argocd","relative_path":"argo/old.yaml","content":"kind: Application"}'),
('f-tomb-um', 'git-repository-scope:repo-001', 'gen-r-1-v2', 'content', 's13', 'git', 'k13', $1::timestamptz + interval '13 second', $1, TRUE, '{"repo_id":"repo-001","artifact_type":"argocd","relative_path":"argo/tomb.yaml","content":"kind: Application"}'),
('f-tomb-anc', 'git-repository-scope:repo-006', 'gen-r-6-v2', 'content', 's14', 'git', 'k14', $1::timestamptz + interval '14 second', $1, TRUE, '{"repo_id":"repo-006","artifact_type":"terraform","relative_path":"tomb.tf","content":"module \"t\" { source = \"github.com/acme/payments-cutover-svc\" }"}'),
('f-repo-kind', 'git-repository-scope:repo-001', 'gen-r-1-v2', 'repository', 's15', 'git', 'k15', $1::timestamptz + interval '15 second', $1, FALSE, '{"repo_id":"repo-001","name":"repo-001"}')`, at)

	// Seed realistic upgrade sidecar state:
	// - ~2000 pre-existing v1 rows for filler facts (g <= 25), leaving g > 25 missing for Pass 2
	// - v0 rows: 2 live eligible, 1 tombstoned, 1 missing in fact_records, 1 ineligible kind ('repository')
	// - orphan v1 rows: 2 missing in fact_records
	exec("seed existing v1 filler sidecar rows", `
INSERT INTO relationship_reference_candidate_keys (fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version, fact_kind)
SELECT fact_id, scope_id, generation_id, '', '|z|', 1, fact_kind
FROM fact_records
WHERE fact_id LIKE 'f-fill-%' AND scope_id <= 'git-repository-scope:repo-025'`)
	exec("seed v0 and orphan sidecar rows", `
INSERT INTO relationship_reference_candidate_keys (fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version)
VALUES
('f-um-kind', 'git-repository-scope:repo-001', 'gen-r-1-v2', 'repo-001', '|legacy|', 0),
('f-um-art', 'git-repository-scope:repo-002', 'gen-r-2-v2', 'repo-002', '|legacy|', 0),
('f-tomb-um', 'git-repository-scope:repo-001', 'gen-r-1-v2', 'repo-001', '|tomb|', 0),
('f-v0-missing', 'git-repository-scope:repo-001', 'gen-r-1-v2', 'repo-001', '|gone|', 0),
('f-repo-kind', 'git-repository-scope:repo-001', 'gen-r-1-v2', 'repo-001', '|ineligible|', 0),
('f-orphan-v1-a', 'git-repository-scope:repo-001', 'gen-r-1-v2', 'repo-001', '|orphan|', 1),
('f-orphan-v1-b', 'git-repository-scope:repo-002', 'gen-r-2-v2', 'repo-002', '|orphan|', 1)`)
}

func TestRelationshipReferenceCandidateKeysCutoverParityAndExplainLive(t *testing.T) {
	ctx, db := open12019DisposableDB(t)
	seed12019Corpus(t, ctx, db)
	store := SQLDB{DB: db}

	// 1. Verify fail-closed readiness while v0 > 0 or orphans > 0 remain.
	ready, err := RelationshipReferenceCandidateKeysReady(ctx, store)
	if err != nil || ready {
		t.Fatalf("initial ready = (%v, %v), want (false, nil)", ready, err)
	}

	var state RelationshipReferenceCandidateKeyBackfillState
	// Single-batch small-page step stops in Pass 1 with v0 rows still remaining.
	rep1, err := RunRelationshipReferenceCandidateKeyBackfillPass(ctx, store, &state, 1, 2, time.Minute)
	if err != nil {
		t.Fatalf("partial pass 1: %v", err)
	}
	if rep1.Ready || rep1.MarkedReady || state.Pass1Done {
		t.Fatalf("partial pass 1 must stay fail-closed with v0 remaining: report=%+v state=%+v", rep1, state)
	}
	if ready, err := RelationshipReferenceCandidateKeysReady(ctx, store); err != nil || ready {
		t.Fatalf("ready after partial pass 1 = (%v, %v), want (false, nil)", ready, err)
	}

	// Verify Pass 1 EXPLAIN uses relationship_reference_candidate_keys_v0_idx while v0 rows exist.
	if _, err := db.ExecContext(ctx, `VACUUM ANALYZE`); err != nil {
		t.Fatalf("vacuum analyze before pass1 explain: %v", err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open explain conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	for _, mode := range []string{"auto", "force_generic_plan"} {
		p1Plan := explain12019Plan(t, ctx, conn, "p1_v0", RelationshipReferenceKeyBackfillPass1SelectV0SQL, mode, "text, int", "'', 500")
		t.Logf("Pass1 (%s):\n%s", mode, p1Plan)
		if !strings.Contains(p1Plan, "relationship_reference_candidate_keys_v0_idx") {
			t.Fatalf("Pass1 (%s) did not use relationship_reference_candidate_keys_v0_idx:\n%s", mode, p1Plan)
		}
	}

	// Drain remaining passes with bounded batches until ready marker stamps.
	var sawPreReadyOrphanStep bool
	for step := 0; step < 200; step++ {
		rep, passErr := RunRelationshipReferenceCandidateKeyBackfillPass(ctx, store, &state, 2, 100, time.Minute)
		if passErr != nil {
			t.Fatalf("backfill step %d: %v", step, passErr)
		}
		if rep.OrphansFound > 0 && !rep.Ready {
			sawPreReadyOrphanStep = true
			if r, _ := RelationshipReferenceCandidateKeysReady(ctx, store); r {
				t.Fatalf("ready marker stamped prematurely before orphan re-verification")
			}
		}
		if rep.Ready {
			if !rep.MarkedReady || rep.OrphansRemaining != 0 {
				t.Fatalf("final pass report = %+v, want MarkedReady=true OrphansRemaining=0", rep)
			}
			break
		}
	}
	if !sawPreReadyOrphanStep {
		t.Log("orphan cleanup + re-verification completed within bounded pass; verifying 0 orphans and 0 v0")
	}

	ready, err = RelationshipReferenceCandidateKeysReady(ctx, store)
	if err != nil || !ready {
		t.Fatalf("post-backfill ready = (%v, %v), want (true, nil)", ready, err)
	}
	// Verify 0 v0 rows, 0 orphans, and DeferredRelationshipKeyFallbackProbeSQL == 0 even with tombstones present!
	var v0Count, orphanCount, probeMissing int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM relationship_reference_candidate_keys WHERE keys_version = 0`).Scan(&v0Count); err != nil {
		t.Fatalf("count v0: %v", err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM relationship_reference_candidate_keys k
WHERE NOT EXISTS (
    SELECT 1 FROM fact_records f
    WHERE f.fact_id = k.fact_id AND f.scope_id = k.scope_id AND f.generation_id = k.generation_id
      AND f.is_tombstone = FALSE AND f.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
)`).Scan(&orphanCount); err != nil {
		t.Fatalf("count orphans: %v", err)
	}
	if err := db.QueryRowContext(ctx, backfill.DeferredRelationshipKeyFallbackProbeSQL, "git-repository-scope:repo-001", "gen-r-1-v2").Scan(&probeMissing); err != nil {
		t.Fatalf("fallback probe: %v", err)
	}
	if v0Count != 0 || orphanCount != 0 || probeMissing != 0 {
		t.Fatalf("post-backfill invariants: v0=%d orphans=%d probeMissing=%d, want 0/0/0", v0Count, orphanCount, probeMissing)
	}

	// 2. Symmetric EXCEPT ALL 0/0: (Query A UNION Query B(anchors)) vs Legacy(anchors + markers).
	anchorCatalog := []relationships.CatalogEntry{
		{
			RepoID:    "repo-payments",
			Aliases:   []string{"repo-payments", "payments-cutover-svc"},
			RemoteURL: "https://github.com/acme/payments-cutover-svc",
		},
	}
	fullCatalog := []relationships.CatalogEntry{
		anchorCatalog[0],
		{RepoID: "repo-001", Aliases: []string{"repo-001"}},
		{RepoID: "repo-002", Aliases: []string{"repo-002"}},
		{RepoID: "repo-004", Aliases: []string{"repo-004"}},
	}
	catalogAnchors := relationships.CatalogPayloadAnchors(anchorCatalog)
	var catalogLike, legacyLike []string
	for _, a := range catalogAnchors {
		catalogLike = append(catalogLike, "%"+strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(a), "_", `\_`), "%", `\%`)+"%")
	}
	legacyLike = append(append([]string(nil), catalogLike...), "%kind: application%", `%"artifact_type": "argocd"%`, `%"argocd_applications": [{%`, `%"argocd_applicationsets": [{%`, `%"flux_git_repositories": [{%`)

	keyedUnionSQL := "SELECT fact_id, scope_id, generation_id, fact_kind FROM (" +
		backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsQuery +
		") AS qa UNION SELECT fact_id, scope_id, generation_id, fact_kind FROM (" +
		backfill.ListOnboardedRepoScopedRelationshipFactRecordsQuery + ") AS qb"
	legacySQL := strings.ReplaceAll(
		"SELECT fact_id, scope_id, generation_id, fact_kind FROM ("+
			backfill.ListOnboardedRepoScopedRelationshipFactRecordsQuery+") AS ql",
		"$1", "$2",
	)
	var leftOnly, rightOnly int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM (("+keyedUnionSQL+") EXCEPT ALL ("+legacySQL+")) AS d",
		array.StringArray(catalogLike), array.StringArray(legacyLike)).Scan(&leftOnly); err != nil {
		t.Fatalf("EXCEPT ALL keyed-legacy: %v", err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM (("+legacySQL+") EXCEPT ALL ("+keyedUnionSQL+")) AS d",
		array.StringArray(catalogLike), array.StringArray(legacyLike)).Scan(&rightOnly); err != nil {
		t.Fatalf("EXCEPT ALL legacy-keyed: %v", err)
	}
	if leftOnly != 0 || rightOnly != 0 {
		t.Fatalf("EXCEPT ALL mismatch: keyed_only=%d legacy_only=%d, want 0/0", leftOnly, rightOnly)
	}

	// 3. Go-level identical []facts.Envelope and []EvidenceFact pre-marker vs post-marker
	// across multi-page (pageSize=2 forces >1 page on BOTH Query A and Query B).
	postEnvelopes, postStats, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(
		ctx, store, anchorCatalog, fullCatalog, backfill.RelationshipFactLoadBudget{}, 2,
	)
	if err != nil {
		t.Fatalf("post-marker LoadAnchorScopedRelationshipFactsBudgetPaged: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM relationship_reference_candidate_keys_backfill_markers`); err != nil {
		t.Fatalf("remove marker for pre-marker comparison: %v", err)
	}
	preEnvelopes, preStats, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(
		ctx, store, anchorCatalog, fullCatalog, backfill.RelationshipFactLoadBudget{}, 2,
	)
	if err != nil {
		t.Fatalf("pre-marker LoadAnchorScopedRelationshipFactsBudget: %v", err)
	}
	if err := MarkRelationshipReferenceCandidateKeysReady(ctx, store); err != nil {
		t.Fatalf("re-stamp ready marker: %v", err)
	}
	if len(postEnvelopes) < 10 {
		t.Fatalf("postEnvelopes len = %d, want >= 10 (all um_* + anchor + ref facts)", len(postEnvelopes))
	}
	for _, env := range postEnvelopes {
		if env.IsTombstone {
			t.Fatalf("tombstone leaked into post-marker envelopes: %s", env.FactID)
		}
	}
	if !reflect.DeepEqual(preEnvelopes, postEnvelopes) {
		t.Fatalf("pre-marker vs post-marker []facts.Envelope differ: pre=%d post=%d", len(preEnvelopes), len(postEnvelopes))
	}
	if preStats != postStats {
		t.Fatalf("stats differ: pre=%+v post=%+v", preStats, postStats)
	}
	preEvidence := relationships.DedupeEvidenceFacts(relationships.DiscoverEvidence(preEnvelopes, fullCatalog))
	postEvidence := relationships.DedupeEvidenceFacts(relationships.DiscoverEvidence(postEnvelopes, fullCatalog))
	if len(postEvidence) == 0 || !reflect.DeepEqual(preEvidence, postEvidence) {
		t.Fatalf("evidence mismatch: pre=%d post=%d", len(preEvidence), len(postEvidence))
	}

	// 4. EXPLAIN (ANALYZE, BUFFERS) under BOTH auto AND force_generic_plan.
	if _, err := db.ExecContext(ctx, `VACUUM ANALYZE`); err != nil {
		t.Fatalf("vacuum analyze before explains: %v", err)
	}
	cursorAtSQL := "'2026-12-01T00:00:00Z'::timestamptz, 'a'::text"
	for _, mode := range []string{"auto", "force_generic_plan"} {
		qaFirst := explain12019Plan(t, ctx, conn, "qa_first", backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsFirstPageQuery, mode, "int", "2")
		qaCursor := explain12019Plan(t, ctx, conn, "qa_cursor", backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsCursorPageQuery, mode, "timestamptz, text, int", cursorAtSQL+", 2")
		qbFirst := explain12019Plan(t, ctx, conn, "qb_first", backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery, mode, "text[], int", "ARRAY['%payments-cutover-svc%']::text[], 2")
		p2First := explain12019Plan(t, ctx, conn, "p2_first", RelationshipReferenceKeyBackfillPass2FirstPageSQL, mode, "text, text, int", "'git-repository-scope:repo-001', 'gen-r-1-v2', 500")
		p3First := explain12019Plan(t, ctx, conn, "p3_first", RelationshipReferenceKeyBackfillPass3FirstPageSQL, mode, "int", "500")
		p3Cursor := explain12019Plan(t, ctx, conn, "p3_cursor", RelationshipReferenceKeyBackfillPass3CursorPageSQL, mode, "text, text, text, int", "'', '', '', 500")
		t.Logf("=== EXPLAIN (%s) ===\nQueryA First:\n%s\nQueryA Cursor:\n%s\nQueryB First:\n%s\nPass2 First:\n%s\nPass3 First:\n%s\nPass3 Cursor:\n%s",
			mode, qaFirst, qaCursor, qbFirst, p2First, p3First, p3Cursor)

		for _, qa := range []string{qaFirst, qaCursor} {
			if !strings.Contains(qa, "Index Only Scan using relationship_reference_candidate_keys_unconditional_markers_idx") {
				t.Fatalf("QueryA (%s) missing Index Only Scan on _unconditional_markers_idx:\n%s", mode, qa)
			}
			if !strings.Contains(qa, "fact_records_pkey") || strings.Contains(qa, "Seq Scan on fact_records") {
				t.Fatalf("QueryA (%s) must probe fact_records_pkey with no Seq Scan:\n%s", mode, qa)
			}
		}
		if !strings.Contains(qbFirst, "fact_records_anchor_payload_trgm_idx") {
			t.Fatalf("QueryB (%s) missing fact_records_anchor_payload_trgm_idx:\n%s", mode, qbFirst)
		}
		if strings.Contains(p2First, "Seq Scan on fact_records") {
			t.Fatalf("Pass2 (%s) used Seq Scan on fact_records:\n%s", mode, p2First)
		}
		for _, p3 := range []string{p3First, p3Cursor} {
			if !strings.Contains(p3, "Index Only Scan using relationship_reference_candidate_keys_partition_idx") {
				t.Fatalf("Pass3 (%s) missing Index Only Scan on _partition_idx:\n%s", mode, p3)
			}
			if !strings.Contains(p3, "fact_records_pkey") || strings.Contains(p3, "Seq Scan on fact_records") {
				t.Fatalf("Pass3 (%s) must probe fact_records_pkey with no Seq Scan:\n%s", mode, p3)
			}
		}
	}
}

func TestRelationshipReferenceCandidateKeysBackfillConcurrentRetentionLive(t *testing.T) {
	ctx, db := open12019DisposableDB(t)
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

	for i := 1; i <= 20; i++ {
		scopeID, genID := fmt.Sprintf("git-repository-scope:ret-%02d", i), fmt.Sprintf("gen-ret-%02d", i)
		for _, stmt := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id) VALUES ($1, 'repository', 'git', $1, 'git', 'p0', $2, $2, 'active', $3)`, []any{scopeID, at, genID}},
			{`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status) VALUES ($1, $2, 'snapshot', $3, $3, 'active')`, []any{genID, scopeID, at}},
		} {
			if _, err := db.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
				t.Fatalf("seed ret %d: %v", i, err)
			}
		}
		for k := 1; k <= 10; k++ {
			factID := fmt.Sprintf("f-ret-%02d-%02d", i, k)
			if _, err := db.ExecContext(ctx, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload) VALUES ($1, $2, $3, 'content', $1, 'git', $1, $4, $4, FALSE, '{"repo_id":"ret","artifact_type":"argocd","content":"kind: Application"}')`,
				factID, scopeID, genID, at.Add(time.Duration(k)*time.Millisecond)); err != nil {
				t.Fatalf("seed fact %s: %v", factID, err)
			}
			if k <= 5 {
				if _, err := db.ExecContext(ctx, `INSERT INTO relationship_reference_candidate_keys (fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version) VALUES ($1, $2, $3, 'ret', '|x|', 0)`, factID, scopeID, genID); err != nil {
					t.Fatalf("seed v0 %s: %v", factID, err)
				}
			}
		}
	}

	store := SQLDB{DB: db}
	var wg sync.WaitGroup
	errCh := make(chan error, 2)

	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 1; i <= 20; i += 2 {
			scopeID, genID := fmt.Sprintf("git-repository-scope:ret-%02d", i), fmt.Sprintf("gen-ret-%02d", i)
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				errCh <- fmt.Errorf("begin retention %s: %w", scopeID, err)
				return
			}
			for _, delSQL := range []string{
				`DELETE FROM relationship_reference_candidate_keys WHERE scope_id = $1 AND generation_id = $2`,
				`DELETE FROM fact_records WHERE scope_id = $1 AND generation_id = $2`,
			} {
				if _, err := tx.ExecContext(ctx, delSQL, scopeID, genID); err != nil {
					_ = tx.Rollback()
					errCh <- fmt.Errorf("retention delete %s: %w", scopeID, err)
					return
				}
			}
			if err := tx.Commit(); err != nil {
				errCh <- fmt.Errorf("commit retention %s: %w", scopeID, err)
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	go func() {
		defer wg.Done()
		var state RelationshipReferenceCandidateKeyBackfillState
		for i := 0; i < 100; i++ {
			rep, err := RunRelationshipReferenceCandidateKeyBackfillPass(ctx, store, &state, 2, 10, time.Minute)
			if err != nil {
				errCh <- fmt.Errorf("backfill pass %d: %w", i, err)
				return
			}
			if rep.Ready {
				return
			}
		}
	}()

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent retention vs backfill error (deadlock/failure): %v", err)
	}

	// Ensure final backfill convergence and verify 0 resurrected orphans and 0 v0 rows.
	var finalState RelationshipReferenceCandidateKeyBackfillState
	for i := 0; i < 50; i++ {
		rep, err := RunRelationshipReferenceCandidateKeyBackfillPass(ctx, store, &finalState, 10, 50, time.Minute)
		if err != nil {
			t.Fatalf("final convergence pass %d: %v", i, err)
		}
		if rep.Ready {
			break
		}
	}
	var orphans int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM relationship_reference_candidate_keys k WHERE NOT EXISTS (SELECT 1 FROM fact_records f WHERE f.fact_id = k.fact_id AND f.scope_id = k.scope_id AND f.generation_id = k.generation_id AND f.is_tombstone = FALSE)`).Scan(&orphans); err != nil {
		t.Fatalf("count resurrected orphans: %v", err)
	}
	if orphans != 0 {
		t.Fatalf("resurrected orphans = %d, want 0", orphans)
	}
}
