// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// leafPKProbePattern matches a primary-key probe on one partitioned leaf
// (fact_records_<family>_pkey). Since the 522 cutover the monolithic
// fact_records_pkey never appears in a plan: PK probes render per leaf.
var leafPKProbePattern = regexp.MustCompile(`using fact_records_[a-z_]+_pkey on fact_records_`)

// planSeqScanRowsPattern extracts the actual per-loop average row count
// from one EXPLAIN (ANALYZE) plan line. It anchors on the trailing loops=
// so the cost estimate's rows= earlier on the line never matches.
var planSeqScanRowsPattern = regexp.MustCompile(`rows=([0-9]+(?:\.[0-9]+)?) loops=`)

// planSeqScanRelationPattern extracts the scanned relation name from one
// EXPLAIN sequential-scan node line.
var planSeqScanRelationPattern = regexp.MustCompile(`Seq Scan on (\S+)`)

// planSeqScansOwnedLeafOrRowReturningSibling reports whether any EXPLAIN
// (ANALYZE, BUFFERS) node sequentially scans an owning fact_records leaf
// (any executed scan of a leaf in ownedLeaves is a plan regression: the
// leaf holding the answer must be index-served) or sequentially scans any
// other fact_records leaf while returning a row or more per loop.
// Zero-row probes of leaves the query cannot prune are expected
// post-cutover — the planner correctly seq-scans a one-row leaf instead
// of probing its PK — so only a scan returning rows counts there.
func planSeqScansOwnedLeafOrRowReturningSibling(plan string, ownedLeaves ...string) bool {
	owned := make(map[string]bool, len(ownedLeaves))
	for _, leaf := range ownedLeaves {
		owned[leaf] = true
	}
	for line := range strings.Lines(plan) {
		if !strings.Contains(line, "Seq Scan on fact_records") {
			continue
		}
		if strings.Contains(line, "never executed") {
			continue
		}
		if match := planSeqScanRelationPattern.FindStringSubmatch(line); len(match) == 2 && owned[match[1]] {
			return true
		}
		match := planSeqScanRowsPattern.FindStringSubmatch(line)
		if len(match) != 2 {
			return true
		}
		rows, err := strconv.ParseFloat(match[1], 64)
		if err != nil || rows > 0 {
			return true
		}
	}
	return false
}

func open12019DisposableDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run #12019 live proofs")
	}
	optIn := reducerFairnessProofOptIn(t, dsn)
	adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget #12019 proof DSN: %v", err)
	}
	return postgresproof.OpenDisposableBootstrapDatabase(t, adminDSN, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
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

type explain12019Summary struct {
	ExecMS     float64
	SharedHit  int64
	SharedRead int64
}

var (
	reExplainExecTime   = regexp.MustCompile(`Execution Time:\s+([0-9.]+)\s+ms`)
	reExplainSharedHit  = regexp.MustCompile(`shared hit=(\d+)`)
	reExplainSharedRead = regexp.MustCompile(`read=(\d+)`)
)

func parseExplain12019Summary(plan string) explain12019Summary {
	var out explain12019Summary
	if m := reExplainExecTime.FindStringSubmatch(plan); len(m) == 2 {
		out.ExecMS, _ = strconv.ParseFloat(m[1], 64)
	}
	// Root plan node Buffers line is the cumulative total for the query; find the first Buffers line.
	for _, line := range strings.Split(plan, "\n") {
		if strings.Contains(line, "Buffers:") {
			if m := reExplainSharedHit.FindStringSubmatch(line); len(m) == 2 {
				out.SharedHit, _ = strconv.ParseInt(m[1], 10, 64)
			}
			if m := reExplainSharedRead.FindStringSubmatch(line); len(m) == 2 {
				out.SharedRead, _ = strconv.ParseInt(m[1], 10, 64)
			}
			break
		}
	}
	return out
}

// populate12019CandidateKeys derives v3 relationship_reference_candidate_keys
// rows through the production writer for every active, non-tombstone
// relationship-eligible fact currently in fact_records.
func populate12019CandidateKeys(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
WHERE fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
  AND fact.is_tombstone = FALSE
  AND NOT EXISTS (
      SELECT 1 FROM relationship_reference_candidate_keys AS k
      WHERE k.fact_id = fact.fact_id AND k.keys_version >= 3
  )
ORDER BY fact.fact_id ASC`)
	if err != nil {
		t.Fatalf("load facts for candidate key population: %v", err)
	}
	var batch []facts.Envelope
	for rows.Next() {
		env, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			_ = rows.Close()
			t.Fatalf("scan fact for candidate key population: %v", scanErr)
		}
		batch = append(batch, env)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		t.Fatalf("iterate facts for candidate key population: %v", err)
	}
	_ = rows.Close()

	store := SQLDB{DB: db}
	const chunkSize = 500
	for start := 0; start < len(batch); start += chunkSize {
		end := min(start+chunkSize, len(batch))
		if err := refreshRelationshipReferenceCandidateKeys(ctx, store, batch[start:end]); err != nil {
			t.Fatalf("refreshRelationshipReferenceCandidateKeys[%d:%d]: %v", start, end, err)
		}
	}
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

	exec("vuln scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'vuln:' || g, 'vulnerability_intelligence', 'vulnerability_intelligence', 'cve-' || g, 'vulnerability_intelligence', 'p0', $1, $1, 'active', 'vgen-' || g
FROM generate_series(1, 300) g`, at)
	exec("vuln gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'vgen-' || g, 'vuln:' || g, 'snapshot', $1, $1, 'active'
FROM generate_series(1, 300) g`, at)
	exec("vuln facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'vf-' || g || '-' || k, 'vuln:' || g, 'vgen-' || g, 'vulnerability.cve', 'v-' || g || '-' || k, 'vulnerability_intelligence', 'v-' || g || '-' || k, $1, $1,
       jsonb_build_object('cve_id', 'CVE-2026-' || g, 'pad', repeat('v', 200)), fact_domain_family('vulnerability.cve')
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

	exec("repo filler facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'f-fill-' || g || '-v' || v || '-' || LPAD(k::text, 2, '0'),
       'git-repository-scope:repo-' || LPAD(g::text, 3, '0'), 'gen-r-' || g || '-v' || v,
       CASE WHEN k % 2 = 0 THEN 'content' ELSE 'file' END,
       'fill-' || g || '-' || k, 'git', 'fill-' || g || '-' || k,
       $1::timestamptz + ((g * 100 + k) || ' milliseconds')::interval, $1,
       jsonb_build_object('repo_id', 'repo-' || LPAD(g::text, 3, '0'), 'relative_path', 'src/file-' || k || '.go', 'content', repeat('z', 250)),
       fact_domain_family(CASE WHEN k % 2 = 0 THEN 'content' ELSE 'file' END)
FROM generate_series(1, 40) g, generate_series(1, 2) v, generate_series(1, 40) k`, at)

	exec("edge scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('git-repository-scope:repo-001@release', 'repository_ref', 'git', 'repo-001@release', 'git', 'p0', $1, $1, 'active', 'gen-ref-1'),
       ('gcp:project:proj-12019:relationship:global', 'account', 'gcp', 'proj-12019', 'gcp', 'p0', $1, $1, 'active', 'gen-gcp-1')`, at)
	exec("edge gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('gen-ref-1', 'git-repository-scope:repo-001@release', 'snapshot', $1, $1, 'active'),
       ('gen-gcp-1', 'gcp:project:proj-12019:relationship:global', 'snapshot', $1, $1, 'active')`, at)

	// Decoy cloud_infra rows keep fact_records_cloud_infra multi-page (like
	// production) so QueryB probes f-anc-gcp via fact_records_cloud_infra_pkey
	// instead of a 1-page sequential scan. Non-relationship fact_kind keeps
	// candidate-key and EXCEPT ALL parity unchanged.
	exec("cloud_infra decoy facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'f-cloud-fill-' || LPAD(k::text, 4, '0'),
       'gcp:project:proj-12019:relationship:global', 'gen-gcp-1',
       'gcp_cloud_resource', 'cf-' || k, 'gcp', 'cf-' || k,
       $1, $1, jsonb_build_object('pad', repeat('c', 300)),
       fact_domain_family('gcp_cloud_resource')
FROM generate_series(1, 600) k`, at)

	exec("rich facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES
('f-um-kind', 'git-repository-scope:repo-001', 'gen-r-1-v2', 'content', 's1', 'git', 'k1', $1::timestamptz + interval '1 second', $1, FALSE, '{"repo_id":"repo-001","relative_path":"argo/app.yaml","content":"apiVersion: argoproj.io/v1alpha1\nkind: Application\nspec:\n  source:\n    repoURL: https://github.com/acme/payments-cutover-svc\n"}', fact_domain_family('content')),
('f-um-art', 'git-repository-scope:repo-002', 'gen-r-2-v2', 'content', 's2', 'git', 'k2', $1::timestamptz + interval '2 second', $1, FALSE, '{"repo_id":"repo-002","artifact_type":"argocd","relative_path":"argo/a2.yaml","content":"metadata:\n  name: app2\n"}', fact_domain_family('content')),
('f-um-apps', 'git-repository-scope:repo-003', 'gen-r-3-v2', 'file', 's3', 'git', 'k3', $1::timestamptz + interval '3 second', $1, FALSE, '{"repo_id":"repo-003","relative_path":"argo/apps.yaml","parsed_file_data":{"argocd_applications":[{"name":"app3","source_repo":"https://github.com/acme/other"}]}}', fact_domain_family('file')),
('f-um-appset', 'git-repository-scope:repo-004', 'gen-r-4-v2', 'file', 's4', 'git', 'k4', $1::timestamptz + interval '4 second', $1, FALSE, '{"repo_id":"repo-004","relative_path":"argo/set.yaml","parsed_file_data":{"argocd_applicationsets":[{"name":"set4","generator_source_repos":"repo-002"}]}}', fact_domain_family('file')),
('f-um-flux', 'git-repository-scope:repo-005', 'gen-r-5-v2', 'file', 's5', 'git', 'k5', $1::timestamptz + interval '5 second', $1, FALSE, '{"repo_id":"repo-005","relative_path":"flux/git.yaml","parsed_file_data":{"flux_git_repositories":[{"url":"https://github.com/acme/payments%2Dcutover%2Dsvc"}]}}', fact_domain_family('file')),
('f-um-ref', 'git-repository-scope:repo-001@release', 'gen-ref-1', 'content', 's6', 'git', 'k6', $1::timestamptz + interval '6 second', $1, FALSE, '{"repo_id":"repo-001","artifact_type":"argocd","relative_path":"argo/ref.yaml","content":"kind: Application"}', fact_domain_family('content')),
('f-anc-tf1', 'git-repository-scope:repo-006', 'gen-r-6-v2', 'content', 's7', 'git', 'k7', $1::timestamptz + interval '7 second', $1, FALSE, '{"repo_id":"repo-006","artifact_type":"terraform","relative_path":"main.tf","content":"module \"p\" { source = \"github.com/acme/payments-cutover-svc\" }"}', fact_domain_family('content')),
('f-anc-tf2', 'git-repository-scope:repo-007', 'gen-r-7-v2', 'content', 's8', 'git', 'k8', $1::timestamptz + interval '8 second', $1, FALSE, '{"repo_id":"repo-007","artifact_type":"terraform","relative_path":"svc.tf","content":"module \"p2\" { source = \"github.com/acme/payments-cutover-svc\" }"}', fact_domain_family('content')),
('f-anc-delta', 'git-repository-scope:repo-004', 'gen-r-4-v2', 'content', 's9', 'git', 'k9', $1::timestamptz + interval '9 second', $1, FALSE, '{"repo_id":"repo-004","artifact_type":"helm","relative_path":"values.yaml","content":"image: payments-cutover-svc\n"}', fact_domain_family('content')),
('f-anc-nl', 'git-repository-scope:repo-007', 'gen-r-7-v2', 'content', 's9b', 'git', 'k9b', $1::timestamptz + interval '9.5 second', $1, FALSE, '{"repo_id":"repo-007","artifact_type":"terraform","relative_path":"nl.tf","content":"# ref:\npayments-cutover-svc\n"}', fact_domain_family('content')),
('f-anc-gcp', 'gcp:project:proj-12019:relationship:global', 'gen-gcp-1', 'gcp_cloud_relationship', 's10', 'gcp', 'k10', $1::timestamptz + interval '10 second', $1, FALSE, '{"target":"payments-cutover-svc"}', fact_domain_family('gcp_cloud_relationship')),
('f-keyless', 'git-repository-scope:repo-008', 'gen-r-8-v2', 'content', 's11', 'git', 'k11', $1::timestamptz + interval '11 second', $1, FALSE, '{}', fact_domain_family('content')),
('f-sup-um', 'git-repository-scope:repo-001', 'gen-r-1-v1', 'content', 's12', 'git', 'k12', $1::timestamptz + interval '12 second', $1, FALSE, '{"repo_id":"repo-001","artifact_type":"argocd","relative_path":"argo/old.yaml","content":"kind: Application"}', fact_domain_family('content')),
('f-tomb-um', 'git-repository-scope:repo-001', 'gen-r-1-v2', 'content', 's13', 'git', 'k13', $1::timestamptz + interval '13 second', $1, TRUE, '{"repo_id":"repo-001","artifact_type":"argocd","relative_path":"argo/tomb.yaml","content":"kind: Application"}', fact_domain_family('content')),
('f-tomb-anc', 'git-repository-scope:repo-006', 'gen-r-6-v2', 'content', 's14', 'git', 'k14', $1::timestamptz + interval '14 second', $1, TRUE, '{"repo_id":"repo-006","artifact_type":"terraform","relative_path":"tomb.tf","content":"module \"t\" { source = \"github.com/acme/payments-cutover-svc\" }"}', fact_domain_family('content')),
('f-repo-kind', 'git-repository-scope:repo-001', 'gen-r-1-v2', 'repository', 's15', 'git', 'k15', $1::timestamptz + interval '15 second', $1, FALSE, '{"repo_id":"repo-001","name":"repo-001"}', fact_domain_family('repository'))`, at)
}

// seed12019ScaledCorpus builds a 25,000-row active content/file corpus across
// 50 repositories (~1.4 KB payloads containing common YAML/JSON substrings that
// trigger trigram index postings on legacy unconditional markers) plus 75
// (~0.3%) um_* rows and 10 anchor-matching rows for scaled before/after proof.
func seed12019ScaledCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	exec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed scaled %s: %v", label, err)
		}
	}

	exec("scaled repo scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'git-repository-scope:srepo-' || LPAD(g::text, 3, '0'), 'repository', 'git', 'srepo-' || LPAD(g::text, 3, '0'), 'git', 'p0', $1, $1, 'active', 'sgen-' || g
FROM generate_series(1, 50) g`, at)
	exec("scaled repo gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'sgen-' || g, 'git-repository-scope:srepo-' || LPAD(g::text, 3, '0'), 'snapshot', $1, $1, 'active'
FROM generate_series(1, 50) g`, at)

	// 25,000 active non-tombstone content/file rows (50 repos x 500 files, ~1.4 KB each).
	// Include realistic YAML/Kubernetes/metadata terms ("kind: Deployment", "artifact_type": "kubernetes",
	// "applications": [], "git_repositories": []) that share trigrams with the legacy unconditional
	// markers so the legacy GIN LIKE ANY query pays the real trigram recheck + detoast cost.
	exec("scaled filler facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'sf-' || LPAD(g::text, 2, '0') || '-' || LPAD(k::text, 4, '0'),
       'git-repository-scope:srepo-' || LPAD(g::text, 3, '0'), 'sgen-' || g,
       CASE WHEN k % 2 = 0 THEN 'content' ELSE 'file' END,
       'sfk-' || g || '-' || k, 'git', 'sfk-' || g || '-' || k,
       $1::timestamptz + ((g * 1000 + k) || ' milliseconds')::interval, $1, FALSE,
       jsonb_build_object(
           'repo_id', 'srepo-' || LPAD(g::text, 3, '0'),
           'artifact_type', CASE WHEN k % 3 = 0 THEN 'kubernetes' ELSE 'source' END,
           'relative_path', 'services/pkg-' || k || '/manifest.yaml',
           'parsed_file_data', jsonb_build_object('applications', '[]'::jsonb, 'git_repositories', '[]'::jsonb),
           'content', 'apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: application-worker-' || g || '-' || k || '\n  labels:\n    artifact: deployment\n    app: service-' || k || '\n' || repeat('spec_template_container_env_config_line_' || (k % 17) || E'\n', 30)
       ),
       fact_domain_family(CASE WHEN k % 2 = 0 THEN 'content' ELSE 'file' END)
FROM generate_series(1, 50) g, generate_series(1, 500) k`, at)

	// Pre-populate v3 filler sidecar rows for the 25,000 filler rows (all um_* = FALSE, distinct tokens).
	exec("scaled filler sidecar rows", `
INSERT INTO relationship_reference_candidate_keys (fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version, fact_kind, reference_tokens)
SELECT fact_id, scope_id, generation_id, '', '|filler|', 3, fact_kind, ARRAY['filler', 'deployment', 'kubernetes']::text[]
FROM fact_records
WHERE fact_id LIKE 'sf-%'`)

	// 75 (~0.3%) active um_* marker rows across all 5 unconditional marker bits.
	exec("scaled um marker facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'sum-' || LPAD(m::text, 3, '0'),
       'git-repository-scope:srepo-' || LPAD(((m - 1) % 50 + 1)::text, 3, '0'), 'sgen-' || ((m - 1) % 50 + 1),
       CASE WHEN m % 5 IN (0, 1) THEN 'content' ELSE 'file' END,
       'sumk-' || m, 'git', 'sumk-' || m,
       $1::timestamptz + ((100000 + m) || ' milliseconds')::interval, $1, FALSE,
       CASE m % 5
           WHEN 0 THEN jsonb_build_object('repo_id', 'srepo-' || LPAD(((m - 1) % 50 + 1)::text, 3, '0'), 'relative_path', 'argo/app-' || m || '.yaml', 'content', E'apiVersion: argoproj.io/v1alpha1\nkind: Application\nspec:\n  source:\n    repoURL: https://github.com/acme/svc-' || m)
           WHEN 1 THEN jsonb_build_object('repo_id', 'srepo-' || LPAD(((m - 1) % 50 + 1)::text, 3, '0'), 'artifact_type', 'argocd', 'relative_path', 'argo/art-' || m || '.yaml', 'content', 'metadata:\n  name: argo-' || m)
           WHEN 2 THEN jsonb_build_object('repo_id', 'srepo-' || LPAD(((m - 1) % 50 + 1)::text, 3, '0'), 'relative_path', 'argo/apps-' || m || '.yaml', 'parsed_file_data', jsonb_build_object('argocd_applications', jsonb_build_array(jsonb_build_object('name', 'app-' || m))))
           WHEN 3 THEN jsonb_build_object('repo_id', 'srepo-' || LPAD(((m - 1) % 50 + 1)::text, 3, '0'), 'relative_path', 'argo/set-' || m || '.yaml', 'parsed_file_data', jsonb_build_object('argocd_applicationsets', jsonb_build_array(jsonb_build_object('name', 'set-' || m))))
           ELSE jsonb_build_object('repo_id', 'srepo-' || LPAD(((m - 1) % 50 + 1)::text, 3, '0'), 'relative_path', 'flux/git-' || m || '.yaml', 'parsed_file_data', jsonb_build_object('flux_git_repositories', jsonb_build_array(jsonb_build_object('url', 'https://github.com/acme/flux-' || m))))
       END,
       fact_domain_family(CASE WHEN m % 5 IN (0, 1) THEN 'content' ELSE 'file' END)
FROM generate_series(1, 75) m`, at)

	// 10 active anchor-matching rows targeting scaled-payments-svc (distinct from um_*).
	exec("scaled anchor facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'sanc-' || LPAD(a::text, 2, '0'),
       'git-repository-scope:srepo-' || LPAD(a::text, 3, '0'), 'sgen-' || a,
       'content', 'sanck-' || a, 'git', 'sanck-' || a,
       $1::timestamptz + ((200000 + a) || ' milliseconds')::interval, $1, FALSE,
       jsonb_build_object('repo_id', 'srepo-' || LPAD(a::text, 3, '0'), 'artifact_type', 'terraform', 'relative_path', 'infra/main-' || a || '.tf', 'content', 'module "pay" { source = "github.com/acme/scaled-payments-svc" }'),
       fact_domain_family('content')
FROM generate_series(1, 10) a`, at)
}

func assert12019ScaledBudgets(
	t *testing.T,
	beforeExecMS, afterExecMS float64,
	beforeBuf, afterBuf int64,
) {
	t.Helper()
	if beforeExecMS <= 0 || afterExecMS <= 0 || beforeBuf <= 0 || afterBuf <= 0 {
		t.Fatalf("invalid scaled timings/buffers: beforeExec=%.3f afterExec=%.3f beforeBuf=%d afterBuf=%d",
			beforeExecMS, afterExecMS, beforeBuf, afterBuf)
	}
	if afterExecMS > beforeExecMS/10.0 {
		t.Fatalf("scaled EXPLAIN execution time regressed: after=%.3f ms > before/10 (%.3f ms; speedup=%.2fx, want >= 10.0x)",
			afterExecMS, beforeExecMS/10.0, beforeExecMS/afterExecMS)
	}
	if float64(afterBuf) > float64(beforeBuf)/4.0 {
		t.Fatalf("scaled EXPLAIN buffer budget regressed: after=%d > before/4 (%.1f; reduction=%.2fx, want >= 4.0x)",
			afterBuf, float64(beforeBuf)/4.0, float64(beforeBuf)/float64(afterBuf))
	}
}

// run12533V3OversizedTokenLiveProof proves on live PostgreSQL 18 that a 4 KiB
// contiguous hex blob inserts into the fastupdate=off GIN index without
// SQLSTATE 54000 while keeping neighboring tokens searchable via keyed v3.
func run12533V3OversizedTokenLiveProof(t *testing.T) {
	t.Helper()
	ctx, db := open12019DisposableDB(t)
	store := SQLDB{DB: db}
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

	oversizedHex := strings.Repeat("ab", 2048)
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		VALUES ('git-repository-scope:v3-proof', 'repository', 'git', 'v3-proof', 'git', 'p0', $1, $1, 'active', 'gen-v3-1')`, at); err != nil {
		t.Fatalf("seed scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		VALUES ('gen-v3-1', 'git-repository-scope:v3-proof', 'snapshot', $1, $1, 'active')`, at); err != nil {
		t.Fatalf("seed gen: %v", err)
	}
	oversizedEnv := facts.Envelope{
		FactID: "f-oversized-blob", ScopeID: "git-repository-scope:v3-proof", GenerationID: "gen-v3-1",
		FactKind: "content", ObservedAt: at,
		Payload: map[string]any{"repo_id": "v3-proof", "content": "blob=" + oversizedHex + " oversized-neighbor-svc"},
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		VALUES ('f-oversized-blob', 'git-repository-scope:v3-proof', 'gen-v3-1', 'content', 's-ov', 'git', 's-ov', $1, $1, FALSE, $2::jsonb, fact_domain_family('content'))`,
		at, fmt.Sprintf(`{"repo_id":"v3-proof","content":"blob=%s oversized-neighbor-svc"}`, oversizedHex)); err != nil {
		t.Fatalf("seed oversized fact: %v", err)
	}
	if err := refreshRelationshipReferenceCandidateKeys(ctx, store, []facts.Envelope{oversizedEnv}); err != nil {
		t.Fatalf("direct upsert with 4KB hex blob must succeed on PG18 GIN: %v", err)
	}
	neighborCat := []relationships.CatalogEntry{{RepoID: "repository:r_nbr", Aliases: []string{"oversized-neighbor-svc"}}}
	found, _, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(ctx, store, neighborCat, neighborCat, backfill.RelationshipFactLoadBudget{}, 50)
	if err != nil || len(found) != 1 || found[0].FactID != "f-oversized-blob" {
		t.Fatalf("keyed Query B neighbor lookup = (%d, %v), want [f-oversized-blob]", len(found), err)
	}
}
