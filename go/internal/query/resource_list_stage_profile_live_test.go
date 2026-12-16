// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// cloudResourceStageProfileSkip names the opt-in for the #12489 stage profile.
const cloudResourceStageProfileSkip = "set ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN with ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE=1 (or the DOCUMENTATION_INDEX pair, or ESHU_POSTGRES_TEST_DSN with ESHU_POSTGRES_DISPOSABLE=1) to run the #12489 cloud resource stage profile"

// cloudResourceStageProfileResources is the CloudResource owner-row count of
// the #12489 profile corpus (the issue asks for a 50k+ dataset).
const cloudResourceStageProfileResources = 60000

// cloudResourceStageProfileScopes is the number of active AWS collector scopes
// the corpus spreads facts across, so scope-driven joins pay per-scope cost.
const cloudResourceStageProfileScopes = 50

// openCloudResourceStageProfileDB resolves the disposable_query group's admin
// DSN in the same order as openCloudResourceDisposableQueryLiveDB, but keeps
// a longer deadline because the corpus seed writes about 370,000 facts.
func openCloudResourceStageProfileDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	var dsn, optIn string
	for _, pair := range [][2]string{
		{"ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN", "ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE"},
		{"ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DSN", "ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DISPOSABLE"},
		{"ESHU_POSTGRES_TEST_DSN", "ESHU_POSTGRES_DISPOSABLE"},
	} {
		if dsn = strings.TrimSpace(os.Getenv(pair[0])); dsn != "" {
			optIn = strings.TrimSpace(os.Getenv(pair[1]))
			break
		}
	}
	if dsn == "" {
		t.Skip(cloudResourceStageProfileSkip)
	}
	adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive admin DSN: %v", err)
	}
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(t, adminDSN, optIn, 15*time.Minute, func(ctx context.Context, db *sql.DB) error {
		return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
	})
	seedCloudResourceStageProfileCorpus(t, ctx, database)
	return ctx, database
}

// cloudResourceStageProfileSeed is the corpus SQL. $1 is the scope count and
// $2 the resource count; cr_type and cr_arn are seed-only helper functions.
var cloudResourceStageProfileSeed = []string{
	`CREATE OR REPLACE FUNCTION cr_type(v int) RETURNS text LANGUAGE sql IMMUTABLE AS $$
	   SELECT CASE WHEN v % 2 = 0 THEN 'aws_ec2_instance' ELSE 'aws_type_' || lpad((v % 19)::text, 2, '0') END $$`,
	`CREATE OR REPLACE FUNCTION cr_arn(v int) RETURNS text LANGUAGE sql IMMUTABLE AS $$
	   SELECT 'arn:aws:ec2:region-' || (v % 8) || ':000000000' || lpad((v % 50)::text, 3, '0') || ':instance/i-' || lpad(v::text, 8, '0') $$`,
	`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
	   partition_key, observed_at, ingested_at, status, active_generation_id)
	 SELECT 'aws:account-' || lpad(s::text, 3, '0'), 'aws_account', 'aws', 'account-' || lpad(s::text, 3, '0'),
	        'aws', 'p', now(), now(), 'active', 'gen:aws:' || s
	 FROM generate_series(0, $1 - 1) AS s`,
	`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
	   partition_key, observed_at, ingested_at, status, active_generation_id)
	 VALUES ('repo:allowed', 'repository', 'git', 'repository:allowed', 'git', 'p', now(), now(), 'active', 'gen:repo:allowed')`,
	`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
	 SELECT active_generation_id, scope_id, 'snapshot', now(), now(), 'active' FROM ingestion_scopes
	 WHERE scope_id LIKE 'aws:account-%' OR scope_id = 'repo:allowed'`,
	`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
	   source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
	 SELECT 'src-' || v, 'aws:account-' || lpad((v % $1)::text, 3, '0'), 'gen:aws:' || (v % $1), 'aws_resource',
	        'src-' || v, 'aws', 'src-' || v, now(), now(), false,
	        jsonb_build_object('resource_type', cr_type(v), 'arn', cr_arn(v),
	          'attributes', jsonb_build_object('instance_type', 't3.micro', 'state', 'running')), fact_domain_family('aws_resource')
	 FROM generate_series(1, $2) AS v`,
	`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
	   source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
	 SELECT 'idn-' || v, 'aws:account-' || lpad((v % $1)::text, 3, '0'), 'gen:aws:' || (v % $1),
	        'reducer_cloud_resource_identity', 'idn-' || v, 'reducer', 'idn-' || v, now(), now(), false,
	        jsonb_build_object('cloud_resource_uid', 'uid-' || lpad(v::text, 6, '0'), 'raw_identity', cr_arn(v),
	          'management_origin', (ARRAY['applied','declared','unmanaged'])[1 + v % 3]), fact_domain_family('reducer_cloud_resource_identity')
	 FROM generate_series(1, $2) AS v`,
	`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
	   source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
	 SELECT 'dra-' || v, 'aws:account-' || lpad((v % $1)::text, 3, '0'), 'gen:aws:' || (v % $1),
	        'reducer_aws_cloud_runtime_drift_finding', 'dra-' || v, 'reducer', 'dra-' || v, now(), now(), false,
	        jsonb_build_object('arn', cr_arn(v), 'finding_kind', 'orphaned_cloud_resource',
	          'evidence', jsonb_build_array(jsonb_build_object('evidence_type', 'cloud_resource'))), fact_domain_family('reducer_aws_cloud_runtime_drift_finding')
	 FROM generate_series(1, $2) AS v WHERE v % 2 = 0`,
	`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
	   source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
	 SELECT 'drm-' || v, 'aws:account-' || lpad((v % $1)::text, 3, '0'), 'gen:aws:' || (v % $1),
	        'reducer_multi_cloud_runtime_drift_finding', 'drm-' || v, 'reducer', 'drm-' || v, now(), now(), false,
	        jsonb_build_object('cloud_resource_uid', 'uid-' || lpad(v::text, 6, '0'), 'finding_kind', 'unmanaged_cloud_resource'), fact_domain_family('reducer_multi_cloud_runtime_drift_finding')
	 FROM generate_series(1, $2) AS v WHERE v % 2 = 1`,
	`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
	   source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
	 SELECT 'tfs-' || v, 'aws:account-' || lpad((v % $1)::text, 3, '0'), 'gen:aws:' || (v % $1),
	        'terraform_state_resource', 'tfs-' || v, 'terraform', 'tfs-' || v, now(), now(), false,
	        jsonb_build_object('address', 'module.m.aws_instance.r' || v, 'mode', 'managed',
	          'config_repo_id', 'repository:allowed', 'attributes', jsonb_build_object('arn', cr_arn(v))), fact_domain_family('terraform_state_resource')
	 FROM generate_series(1, $2) AS v WHERE v % 6 = 0`,
	`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
	   source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
	 SELECT 'noise-' || v, 'aws:account-' || lpad((v % $1)::text, 3, '0'), 'gen:aws:' || (v % $1),
	        'aws_relationship', 'noise-' || v, 'aws', 'noise-' || v, now(), now(), false,
	        jsonb_build_object('arn', cr_arn(v), 'kind', 'uses'), fact_domain_family('aws_relationship')
	 FROM generate_series(1, $2 * 3) AS v`,
	`INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
	 SELECT 'uid-' || lpad(v::text, 6, '0'), 'k', jsonb_build_object(
	          'source_fact_id', 'src-' || v, 'resource_type', cr_type(v),
	          'collector_kind', CASE WHEN v % 5 = 0 THEN 'aws_cloud' ELSE 'aws' END,
	          'region', 'region-' || (v % 8), 'account_id', 'account-' || lpad((v % $1)::text, 3, '0'),
	          'arn', cr_arn(v), 'name', 'resource-' || v), now()
	 FROM generate_series(1, $2) AS v`,
	`ANALYZE ingestion_scopes`, `ANALYZE scope_generations`, `ANALYZE fact_records`, `ANALYZE graph_node_owner`,
}

// seedCloudResourceStageProfileCorpus writes a production-shaped corpus on
// the real bootstrapped schema: 60k owner rows (half one resource type, real
// aws/aws_cloud collector kinds), one aws_resource source fact and one
// reducer identity fact per resource, AWS and multi-cloud drift findings for
// half the resources each, Terraform state for a sixth of them, and 180k
// unrelated facts, all in active generations across 50 scopes.
func seedCloudResourceStageProfileCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for i, statement := range cloudResourceStageProfileSeed {
		var args []any
		switch {
		case strings.Contains(statement, "$2"):
			args = []any{cloudResourceStageProfileScopes, cloudResourceStageProfileResources}
		case strings.Contains(statement, "$1 ") || strings.Contains(statement, "$1)"):
			args = []any{cloudResourceStageProfileScopes}
		}
		if strings.HasPrefix(statement, "CREATE") {
			args = nil
		}
		if _, err := db.ExecContext(ctx, statement, args...); err != nil {
			t.Fatalf("profile seed %d: %v\n%s", i, err, statement)
		}
	}
}

// medianStageDuration runs fn n times and returns the median wall time.
func medianStageDuration(t *testing.T, n int, fn func() error) time.Duration {
	t.Helper()
	samples := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		start := time.Now()
		if err := fn(); err != nil {
			t.Fatalf("stage run: %v", err)
		}
		samples = append(samples, time.Since(start))
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	return samples[len(samples)/2]
}

// explainStageProfilePlan returns EXPLAIN (ANALYZE, BUFFERS) text for one
// stage statement and saves it when ESHU_CLOUD_RESOURCE_STAGE_PROFILE_OUT
// names a directory.
func explainStageProfilePlan(t *testing.T, ctx context.Context, db *sql.DB, name, query string, args []any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN %s: %v", name, err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN %s: %v", name, err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN %s: %v", name, err)
	}
	plan := strings.Join(lines, "\n")
	if dir := strings.TrimSpace(os.Getenv("ESHU_CLOUD_RESOURCE_STAGE_PROFILE_OUT")); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, name+".txt"), []byte(plan+"\n"), 0o600); err != nil {
			t.Fatalf("write plan %s: %v", name, err)
		}
	}
	return plan
}

// Plan bounds for the #12489 corpus. Before the fix, provider pages probed
// every provider row (30,000-60,000 SubPlan loops, 160k-423k root buffers)
// and enrichment drove every keyed CTE from every scope (238k root buffers,
// fact_records_scope_generation_idx in six CTEs, ~80 ms of JIT). After it,
// pages stay within 1,001 loops and 8,236 buffers (the scoped caller sees one
// granted scope in 16) and enrichment within ~3.3k buffers with no JIT.
const (
	cloudResourceStageProfileMaxPageLoops   = 5000
	cloudResourceStageProfileMaxRootBuffers = 20000
)

var (
	stageProfileLoopsRe   = regexp.MustCompile(`loops=([0-9]+)`)
	stageProfileBuffersRe = regexp.MustCompile(`^\s*Buffers: shared hit=([0-9]+)(?: read=([0-9]+))?`)
)

// stageProfileRootBuffers returns the root node's shared hit+read blocks.
func stageProfileRootBuffers(t *testing.T, plan string) int {
	t.Helper()
	lines := strings.Split(plan, "\n")
	if len(lines) < 2 {
		t.Fatalf("plan too short:\n%s", plan)
	}
	m := stageProfileBuffersRe.FindStringSubmatch(lines[1])
	if m == nil {
		t.Fatalf("plan root has no buffer line:\n%s", plan)
	}
	hit, _ := strconv.Atoi(m[1])
	read, _ := strconv.Atoi(m[2])
	return hit + read
}

// stageProfileMaxLoops returns the largest node loop count in the plan.
func stageProfileMaxLoops(plan string) int {
	maxLoops := 0
	for _, m := range stageProfileLoopsRe.FindAllStringSubmatch(plan, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > maxLoops {
			maxLoops = n
		}
	}
	return maxLoops
}

// assertCloudResourceStageProfilePlans fails when a stage plan regresses to
// the pre-#12489 corpus-proportional shapes.
func assertCloudResourceStageProfilePlans(t *testing.T, name, pagePlan, enrichPlan string) {
	t.Helper()
	if loops := stageProfileMaxLoops(pagePlan); loops > cloudResourceStageProfileMaxPageLoops {
		t.Errorf("%s page plan ran %d probe loops (> %d): the provider page scanned the provider instead of the page index order:\n%s",
			name, loops, cloudResourceStageProfileMaxPageLoops, pagePlan)
	}
	if buffers := stageProfileRootBuffers(t, pagePlan); buffers > cloudResourceStageProfileMaxRootBuffers {
		t.Errorf("%s page plan read %d buffers (> %d):\n%s", name, buffers, cloudResourceStageProfileMaxRootBuffers, pagePlan)
	}
	if buffers := stageProfileRootBuffers(t, enrichPlan); buffers > cloudResourceStageProfileMaxRootBuffers {
		t.Errorf("%s enrichment plan read %d buffers (> %d):\n%s", name, buffers, cloudResourceStageProfileMaxRootBuffers, enrichPlan)
	}
	// The only legitimate scope-generation index use is the Terraform state
	// snapshot lookup keyed by (scope_id, generation_id) inside state_matches.
	if uses := strings.Count(enrichPlan, "fact_records_scope_generation_idx"); uses > 1 {
		t.Errorf("%s enrichment plan drives %d CTEs from active scopes (want only the state snapshot lookup):\n%s", name, uses, enrichPlan)
	}
	if strings.Contains(enrichPlan, "\nJIT:") {
		t.Errorf("%s enrichment plan paid JIT compilation (inflated key estimates):\n%s", name, enrichPlan)
	}
}

// cloudResourceStageProfileVariants are the page requests the profile runs:
// the console's default page, provider and provider+type filters, and a
// scoped caller.
func cloudResourceStageProfileVariants() []struct {
	name   string
	filter CloudResourceListPageFilter
} {
	return []struct {
		name   string
		filter CloudResourceListPageFilter
	}{
		{"unfiltered", CloudResourceListPageFilter{Limit: 101, AllScopes: true}},
		{"provider_aws", CloudResourceListPageFilter{Provider: "aws", Limit: 101, AllScopes: true}},
		{"provider_aws_type", CloudResourceListPageFilter{Provider: "aws", ResourceType: "aws_ec2_instance", Limit: 101, AllScopes: true}},
		{"scoped_provider_aws_type", CloudResourceListPageFilter{
			Provider: "aws", ResourceType: "aws_ec2_instance", Limit: 101,
			AllowedRepositoryIDs: []string{"repository:allowed"},
			AllowedScopeIDs:      []string{"aws:account-000", "aws:account-002", "aws:account-004"},
		}},
	}
}

// TestCloudResourceStageProfileLive times and plans the Postgres stages of
// GET /api/v0/cloud/resources (page selection and enrichment) on the #12489
// 60k corpus for unscoped and scoped callers.
func TestCloudResourceStageProfileLive(t *testing.T) {
	ctx, db := openCloudResourceStageProfileDB(t)
	store := NewPostgresCloudResourceListStore(db)

	for _, variant := range cloudResourceStageProfileVariants() {
		filter := variant.filter
		var page CloudResourceListPageResult
		pageTime := medianStageDuration(t, 5, func() error {
			var err error
			page, err = store.ListCloudResourceIdentityPage(ctx, filter)
			return err
		})
		pageQuery, pageArgs := buildCloudResourceIdentityListQuery(filter)
		pagePlan := explainStageProfilePlan(t, ctx, db, variant.name+"_stage1_page", pageQuery, pageArgs)
		identities := page.Identities
		if len(identities) > 100 {
			identities = identities[:100]
		}
		if len(identities) == 0 {
			t.Fatalf("%s: page selected no identities", variant.name)
		}
		enrichTime := medianStageDuration(t, 5, func() error {
			_, err := store.EnrichCloudResources(ctx, identities, filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs)
			return err
		})
		uids := make([]string, 0, len(identities))
		for _, identity := range identities {
			uids = append(uids, identity.UID)
		}
		_, sourceFactIDs, arns, err := loadCloudResourceEnrichmentTargets(ctx, storagepostgres.NewSQLReadStore(db), uids)
		if err != nil {
			t.Fatalf("%s: load targets: %v", variant.name, err)
		}
		enrichQuery, enrichArgs := buildCloudResourceEnrichmentFactsQuery(uids, sourceFactIDs, arns, filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs)
		enrichPlan := explainStageProfilePlan(t, ctx, db, variant.name+"_stage3_enrich", enrichQuery, enrichArgs)
		assertCloudResourceStageProfilePlans(t, variant.name, pagePlan, enrichPlan)
		t.Logf("%s: stage1 page=%s (rows=%d) stage3 enrich=%s", variant.name, pageTime, len(page.Identities), enrichTime)
	}
}
