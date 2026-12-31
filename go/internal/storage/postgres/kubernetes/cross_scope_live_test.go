// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes_test

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

func seedAWSResourceFact(ctx context.Context, t *testing.T, db *sql.DB, factID, scopeID, genID, payload string, tombstone bool, at time.Time) {
	t.Helper()
	mustExecK8sSQL(ctx, t, db, "insert aws_resource "+factID, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, 'aws_resource', fact_domain_family('aws_resource'), $1, 'aws', $1, $4, $4, $5, $6::jsonb)`,
		factID, scopeID, genID, at, tombstone, payload)
}

func seedDNSRecord(ctx context.Context, t *testing.T, db *sql.DB, uid, scopeID, genID, name, recordType, alias string, targets []string) {
	t.Helper()
	mustExecK8sSQL(ctx, t, db, "insert dns record "+uid, `
INSERT INTO dns_records_current (record_uid, provider, scope_id, generation_id, account_id, record_name, normalized_record_name, record_type, alias_target_dns_name, targets)
VALUES ($1, 'aws', $2, $3, '111111111111', $4, lower($4), $5, $6, $7::text[])`,
		uid, scopeID, genID, name, recordType, alias, "{"+strings.Join(targets, ",")+"}")
}

func seedGitOpsApplicationFact(ctx context.Context, t *testing.T, db *sql.DB, factID, scopeID, genID, name string, tombstone bool, at time.Time) {
	t.Helper()
	mustExecK8sSQL(ctx, t, db, "insert gitops_application "+factID, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, 'kubernetes_live.gitops_application', fact_domain_family('kubernetes_live.gitops_application'), $1, 'kubernetes', $1, $4, $4, $5, jsonb_build_object('name', $6::text, 'namespace', 'argocd', 'kind', 'Application'))`,
		factID, scopeID, genID, at, tombstone, name)
}

func explainUses(ctx context.Context, t *testing.T, db *sql.DB, query, index string, args ...any) string {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin explain tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	// The proof fixture is tiny, so a sequential scan is cheapest; disabling
	// it proves the predicate shape can use the index at all.
	if _, err := tx.ExecContext(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
		t.Fatalf("disable seqscan: %v", err)
	}
	rows, err := tx.QueryContext(ctx, "EXPLAIN "+query, args...)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan = append(plan, line)
	}
	text := strings.Join(plan, "\n")
	if !strings.Contains(text, index) {
		t.Errorf("plan does not use %s:\n%s", index, text)
	}
	return text
}

// TestCrossScopeStoreLiveReadsOnlyActiveGenerations proves on live Postgres
// that the bridge lookups return only active-generation, non-tombstoned rows
// of the requested types, match aws_resource facts by arn, resource_id, and
// correlation anchor, match DNS records by name and by normalized alias
// target, and that both predicates can use their indexes.
func TestCrossScopeStoreLiveReadsOnlyActiveGenerations(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	seedClusterScope(ctx, t, db, "aws:active", "aws-g2", "aws-g2", now)
	seedClusterScope(ctx, t, db, "aws:old", "aws-old-g1", "aws-old-g1", now)
	// aws:active has a superseded prior generation; aws:old has a newer
	// generation recorded but not yet active.
	mustExecK8sSQL(ctx, t, db, "inactive generations", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ('aws-g1', 'aws:active', 'sync', $1, $1, 'superseded', '{}'::jsonb),
       ('aws-old-g2', 'aws:old', 'sync', $1, $1, 'pending', '{}'::jsonb)`, now)

	seedAWSResourceFact(ctx, t, db, "f-ec2", "aws:active", "aws-g2",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_ec2_instance","resource_id":"i-0abc","arn":"arn:aws:ec2:us-east-1:111111111111:instance/i-0abc"}`, false, now)
	seedAWSResourceFact(ctx, t, db, "f-lb", "aws:active", "aws-g2",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_elbv2_load_balancer","resource_id":"arn:lb","correlation_anchors":["arn:lb","web","web-1.elb.amazonaws.com"]}`, false, now)
	// The ELB scanners keep the AWS DNSName's case.
	seedAWSResourceFact(ctx, t, db, "f-lb-mixed", "aws:active", "aws-g2",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_elbv2_load_balancer","resource_id":"arn:alb","correlation_anchors":["arn:alb","MyApp-ALB","MyApp-ALB-12345.us-east-1.elb.amazonaws.com"]}`, false, now)
	seedAWSResourceFact(ctx, t, db, "f-clb-mixed", "aws:active", "aws-g2",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_elb_load_balancer","resource_id":"arn:clb","correlation_anchors":["arn:clb","Legacy-CLB-678.us-east-1.elb.amazonaws.com"]}`, false, now)
	seedAWSResourceFact(ctx, t, db, "f-lb-stale-gen", "aws:active", "aws-g1",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_elbv2_load_balancer","resource_id":"arn:alb","correlation_anchors":["MyApp-ALB-12345.us-east-1.elb.amazonaws.com"]}`, false, now)
	seedAWSResourceFact(ctx, t, db, "f-lb-tomb", "aws:active", "aws-g2",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_elbv2_load_balancer","resource_id":"arn:gone","correlation_anchors":["MyApp-ALB-12345.us-east-1.elb.amazonaws.com"]}`, true, now)
	// Same DNS-shaped anchor on a non-balancer type must not match.
	seedAWSResourceFact(ctx, t, db, "f-not-lb", "aws:active", "aws-g2",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_ec2_instance","resource_id":"i-0lb","correlation_anchors":["MyApp-ALB-12345.us-east-1.elb.amazonaws.com"]}`, false, now)
	seedAWSResourceFact(ctx, t, db, "f-ec2-stale-gen", "aws:active", "aws-g1",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_ec2_instance","resource_id":"i-0abc"}`, false, now)
	seedAWSResourceFact(ctx, t, db, "f-ec2-tomb", "aws:active", "aws-g2",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_ec2_instance","resource_id":"i-0dead"}`, true, now)
	seedAWSResourceFact(ctx, t, db, "f-ec2-pending", "aws:old", "aws-old-g2",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_ec2_instance","resource_id":"i-0abc"}`, false, now)

	store := pgkubernetes.NewCrossScopeStore(postgres.SQLDB{DB: db})
	got, err := store.LookupAWSResources(ctx, []string{"i-0abc", "i-0dead", "web-1.elb.amazonaws.com"}, []string{"aws_ec2_instance"})
	if err != nil {
		t.Fatalf("LookupAWSResources: %v", err)
	}
	var ids []string
	for _, env := range got {
		ids = append(ids, env.FactID)
	}
	if !slices.Equal(ids, []string{"f-ec2"}) {
		t.Fatalf("ec2 lookup = %v, want [f-ec2]: stale, tombstoned, pending, and other-type facts must not match", ids)
	}
	got, err = store.LookupAWSResources(ctx, []string{"web-1.elb.amazonaws.com"}, []string{"aws_elbv2_load_balancer"})
	if err != nil || len(got) != 1 || got[0].FactID != "f-lb" {
		t.Fatalf("lb anchor lookup = %v err=%v, want [f-lb]", got, err)
	}
	// #12231: the exact-key lookup is case-sensitive, so the load balancer
	// lookup folds both sides. Lowercase, dualstack., and trailing-dot
	// Kubernetes hosts all reach the mixed-case ALB and CLB, and only on the
	// active generation, untombstoned, of a balancer type.
	got, err = store.LookupAWSLoadBalancers(ctx, []string{
		"dualstack.myapp-alb-12345.us-east-1.elb.amazonaws.com.",
		"legacy-clb-678.us-east-1.elb.amazonaws.com",
		"Web-1.ELB.amazonaws.com.",
	})
	if err != nil {
		t.Fatalf("LookupAWSLoadBalancers: %v", err)
	}
	ids = ids[:0]
	for _, env := range got {
		ids = append(ids, env.FactID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"f-clb-mixed", "f-lb", "f-lb-mixed"}) {
		t.Fatalf("load balancer lookup = %v, want [f-clb-mixed f-lb f-lb-mixed]", ids)
	}
	// The SQL pre-filter must fold anchors exactly like the Go normalizer, or
	// it could drop a balancer the Go check would keep.
	for _, raw := range []string{
		"MyApp-ALB-12345.us-east-1.elb.amazonaws.com", "dualstack.X.elb.amazonaws.com.", " Mixed.Example. ",
		"\tTab.elb.amazonaws.com\n", "DUALSTACK.dualstack.y.", "a..", "",
	} {
		var folded string
		if err := db.QueryRowContext(ctx, `SELECT regexp_replace(
                regexp_replace(lower(regexp_replace($1::text, '^\s+|\s+$', '', 'g')), '\.$', ''),
                '^dualstack\.', '')`, raw).Scan(&folded); err != nil {
			t.Fatalf("fold %q: %v", raw, err)
		}
		if want := pgkubernetes.NormalizeLoadBalancerHost(raw); folded != want {
			t.Errorf("SQL fold(%q) = %q, Go NormalizeLoadBalancerHost = %q", raw, folded, want)
		}
	}
	if !strings.Contains(pgkubernetes.ActiveAWSLoadBalancersByHostSQLForTest, `regexp_replace(
                regexp_replace(lower(regexp_replace(anchor.value, '^\s+|\s+$', '', 'g')), '\.$', ''),
                '^dualstack\.', '')`) {
		t.Fatal("parity check does not fold anchors the way the shipped lookup does")
	}
	// A realistic population: at five rows any btree on fact_kind is cheaper
	// than the GIN probe, which says nothing about the production plan.
	mustExecK8sSQL(ctx, t, db, "bulk aws_resource facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'f-bulk-' || i, 'aws:active', 'aws-g2', 'aws_resource', fact_domain_family('aws_resource'), 'bulk-' || i, 'aws', 'bulk-' || i, $1, $1,
       jsonb_build_object('resource_type', 'aws_ec2_instance', 'resource_id', 'i-bulk-' || i,
                          'arn', 'arn:aws:ec2:us-east-1:111111111111:instance/i-bulk-' || i)
FROM generate_series(1, 20000) AS i`, now)
	mustExecK8sSQL(ctx, t, db, "analyze fact_records", "ANALYZE fact_records")
	plan := explainUses(ctx, t, db, pgkubernetes.ActiveAWSResourcesByTargetKeySQLForTest,
		"fact_records_aws_resource_target_keys_v1_idx", "{i-0abc}", "{aws_ec2_instance}")
	t.Logf("aws plan:\n%s", plan)
	plan = explainUses(ctx, t, db, pgkubernetes.ActiveAWSLoadBalancersByHostSQLForTest,
		"fact_records_cloud_infra_scope_id_generation_id_fact_kind_o_idx", "{myapp-alb-12345.us-east-1.elb.amazonaws.com}")
	if strings.Contains(plan, "fact_records_code") || strings.Contains(plan, "fact_records_reducer_derived") {
		t.Errorf("aws load balancer plan failed to prune non-cloud_infra partitions:\n%s", plan)
	}
	t.Logf("aws load balancer plan:\n%s", plan)
	// Measured, not gated: the scope-first read walks every active
	// aws_resource row of a scope, here the 20,000-row bulk seed.
	started := time.Now()
	got, err = store.LookupAWSLoadBalancers(ctx, []string{"myapp-alb-12345.us-east-1.elb.amazonaws.com"})
	if err != nil || len(got) != 1 {
		t.Fatalf("bulk load balancer lookup = %v err=%v, want the one ALB", got, err)
	}
	t.Logf("aws load balancer lookup over 20,000 active aws_resource rows: %s", time.Since(started))

	seedClusterScope(ctx, t, db, "dns:active", "dns-g1", "dns-g1", now)
	seedDNSRecord(ctx, t, db, "rec-a", "dns:active", "dns-g1", "app.example.com", "A", "", []string{"10.0.0.1"})
	seedDNSRecord(ctx, t, db, "rec-alias", "dns:active", "dns-g1", "www.example.com", "A", "Web-1.ELB.amazonaws.com.", nil)
	seedDNSRecord(ctx, t, db, "rec-txt", "dns:active", "dns-g1", "app.example.com", "TXT", "", []string{"v=spf1"})
	seedDNSRecord(ctx, t, db, "rec-stale", "dns:active", "dns-g0", "app.example.com", "A", "", nil)
	records, err := store.LookupDNSRecords(ctx, []string{"app.example.com"}, []string{"web-1.elb.amazonaws.com"}, []string{"A", "AAAA", "CNAME"})
	if err != nil {
		t.Fatalf("LookupDNSRecords: %v", err)
	}
	var uids []string
	for _, record := range records {
		uids = append(uids, record.RecordUID)
		if record.RecordUID == "rec-alias" && record.AliasTarget != "web-1.elb.amazonaws.com" {
			t.Errorf("alias target = %q, want the normalized form", record.AliasTarget)
		}
	}
	if !slices.Equal(uids, []string{"rec-a", "rec-alias"}) {
		t.Fatalf("dns lookup = %v, want [rec-a rec-alias]: TXT and stale-generation records must not match", uids)
	}
	plan = explainUses(ctx, t, db, pgkubernetes.ActiveDNSRecordsByNameOrAliasSQLForTest,
		"dns_records_current_alias_target_dns_name_idx", "{app.example.com}", "{web-1.elb.amazonaws.com}", "{A}")
	if !strings.Contains(plan, "dns_records_current_keyset_idx") {
		t.Errorf("dns plan does not use dns_records_current_keyset_idx for the name arm:\n%s", plan)
	}
	t.Logf("dns plan:\n%s", plan)

	// #13458: LookupGitOpsApplications returns only the active-generation,
	// non-tombstoned hub Application fact named in the query. Superseded and
	// pending generations, tombstones, and other names must not match.
	seedClusterScope(ctx, t, db, "k8s:hub", "hub-g2", "hub-g2", now)
	seedClusterScope(ctx, t, db, "k8s:old", "k8s-old-g1", "k8s-old-g1", now)
	mustExecK8sSQL(ctx, t, db, "gitops inactive generations", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ('hub-g1', 'k8s:hub', 'sync', $1, $1, 'superseded', '{}'::jsonb),
       ('k8s-old-g2', 'k8s:old', 'sync', $1, $1, 'pending', '{}'::jsonb)`, now)
	seedGitOpsApplicationFact(ctx, t, db, "f-gitops-active", "k8s:hub", "hub-g2", "shop-app", false, now)
	seedGitOpsApplicationFact(ctx, t, db, "f-gitops-stale-gen", "k8s:hub", "hub-g1", "shop-app", false, now)
	seedGitOpsApplicationFact(ctx, t, db, "f-gitops-tomb", "k8s:hub", "hub-g2", "shop-app", true, now)
	seedGitOpsApplicationFact(ctx, t, db, "f-gitops-pending", "k8s:old", "k8s-old-g2", "shop-app", false, now)
	seedGitOpsApplicationFact(ctx, t, db, "f-gitops-other", "k8s:hub", "hub-g2", "other-app", false, now)

	got, err = store.LookupGitOpsApplications(ctx, []string{"shop-app"})
	if err != nil {
		t.Fatalf("LookupGitOpsApplications: %v", err)
	}
	ids = ids[:0]
	for _, env := range got {
		ids = append(ids, env.FactID)
	}
	if !slices.Equal(ids, []string{"f-gitops-active"}) {
		t.Fatalf("gitops lookup = %v, want [f-gitops-active]: superseded, pending, tombstoned, and other-name facts must not match", ids)
	}
	got, err = store.LookupGitOpsApplications(ctx, nil)
	if err != nil || got != nil {
		t.Fatalf("empty gitops lookup = %v err=%v, want nil without a query", got, err)
	}
	// The plan proof for this lookup lives in
	// TestLookupGitOpsApplicationsLivePopulatedUnforcedPlan: a forced
	// enable_seqscan=off plan on five rows proves nothing about the
	// production planner choice.
}

// explainAnalyzeUnforced runs EXPLAIN (ANALYZE, BUFFERS) with planner
// defaults untouched: no enable_seqscan override, no transaction-local GUCs.
func explainAnalyzeUnforced(ctx context.Context, t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("explain analyze: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan = append(plan, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate plan: %v", err)
	}
	return strings.Join(plan, "\n")
}

// TestLookupGitOpsApplicationsLivePopulatedUnforcedPlan proves on live
// Postgres, over a populated fixture (200 active scopes, 30,000 pod_template
// facts in the kubernetes_runtime leaf, a handful of gitops_application
// facts), that the unforced planner serves LookupGitOpsApplications from the
// kubernetes_runtime scope/generation leaf index with no sequential scan of
// the leaf and no probe of any other partition.
func TestLookupGitOpsApplicationsLivePopulatedUnforcedPlan(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	seedClusterScope(ctx, t, db, "k8s:hub", "hub-g2", "hub-g2", now)
	mustExecK8sSQL(ctx, t, db, "bulk active scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'bulk-scope-' || i, 'cluster', 'kubernetes', 'bulk-scope-' || i, 'kubernetes_live', 'bulk-scope-' || i, $1, $1, 'active', 'bulk-gen-' || i, '{}'::jsonb
FROM generate_series(1, 200) AS i`, now)
	mustExecK8sSQL(ctx, t, db, "bulk active generations", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
SELECT 'bulk-gen-' || i, 'bulk-scope-' || i, 'sync', $1, $1, $1, 'active', '{}'::jsonb
FROM generate_series(1, 200) AS i`, now)
	mustExecK8sSQL(ctx, t, db, "bulk pod facts on hub scope", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'f-hub-pod-' || i, 'k8s:hub', 'hub-g2', 'kubernetes_live.pod_template', fact_domain_family('kubernetes_live.pod_template'), 'hub-pod-' || i, 'kubernetes', 'hub-pod-' || i, $1, $1,
       jsonb_build_object('name', 'pod-' || i, 'namespace', 'payments')
FROM generate_series(1, 20000) AS i`, now)
	mustExecK8sSQL(ctx, t, db, "bulk pod facts across bulk scopes", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'f-bulk-pod-' || s || '-' || i, 'bulk-scope-' || s, 'bulk-gen-' || s, 'kubernetes_live.pod_template', fact_domain_family('kubernetes_live.pod_template'), 'bulk-pod-' || s || '-' || i, 'kubernetes', 'bulk-pod-' || s || '-' || i, $1, $1,
       jsonb_build_object('name', 'pod-' || i, 'namespace', 'payments')
FROM generate_series(1, 200) AS s CROSS JOIN generate_series(1, 50) AS i`, now)
	seedGitOpsApplicationFact(ctx, t, db, "f-gitops-active", "k8s:hub", "hub-g2", "shop-app", false, now)
	seedGitOpsApplicationFact(ctx, t, db, "f-gitops-other", "k8s:hub", "hub-g2", "other-app", false, now)
	seedGitOpsApplicationFact(ctx, t, db, "f-gitops-tomb", "k8s:hub", "hub-g2", "shop-app", true, now)
	mustExecK8sSQL(ctx, t, db, "analyze fact_records", "ANALYZE fact_records")
	mustExecK8sSQL(ctx, t, db, "analyze scopes", "ANALYZE ingestion_scopes")
	mustExecK8sSQL(ctx, t, db, "analyze generations", "ANALYZE scope_generations")

	indexRows, err := db.QueryContext(ctx, `SELECT indexname || ' := ' || indexdef FROM pg_indexes WHERE tablename = 'fact_records_kubernetes_runtime' AND indexname LIKE 'fact_records_kubernetes_runti_scope_id_generation_id%' ORDER BY indexname`)
	if err != nil {
		t.Fatalf("list leaf indexes: %v", err)
	}
	var indexDefs []string
	for indexRows.Next() {
		var def string
		if err := indexRows.Scan(&def); err != nil {
			t.Fatalf("scan leaf index: %v", err)
		}
		indexDefs = append(indexDefs, def)
	}
	_ = indexRows.Close()
	t.Logf("fact_records_kubernetes_runtime indexes:\n%s", strings.Join(indexDefs, "\n"))

	store := pgkubernetes.NewCrossScopeStore(postgres.SQLDB{DB: db})
	started := time.Now()
	got, err := store.LookupGitOpsApplications(ctx, []string{"shop-app"})
	if err != nil {
		t.Fatalf("LookupGitOpsApplications: %v", err)
	}
	t.Logf("gitops lookup over populated fixture: %s", time.Since(started))
	if len(got) != 1 || got[0].FactID != "f-gitops-active" {
		t.Fatalf("gitops lookup = %v, want [f-gitops-active]", got)
	}

	plan := explainAnalyzeUnforced(ctx, t, db, pgkubernetes.ActiveGitOpsApplicationsByNameSQLForTest, "{shop-app}")
	t.Logf("gitops unforced EXPLAIN (ANALYZE, BUFFERS):\n%s", plan)
	// Verified on PG 18.7 over this fixture: the planner seeks either the
	// scope/generation leaf btree or migration 013's active fact_kind leaf
	// btree on the pruned kubernetes_runtime partition without a Seq Scan.
	const (
		leafIndex           = "fact_records_kubernetes_runti_scope_id_generation_id_fact_k_idx"
		activeFactKindIndex = "fact_records_kubernetes_runtime_active_fact_kind_idx"
	)
	if !strings.Contains(plan, leafIndex) && !strings.Contains(plan, activeFactKindIndex) {
		t.Errorf("unforced plan does not use %s or %s:\n%s", leafIndex, activeFactKindIndex, plan)
	}
	if strings.Contains(plan, "Seq Scan on fact_records_kubernetes_runtime") {
		t.Errorf("unforced plan sequentially scans the kubernetes_runtime leaf:\n%s", plan)
	}
	for _, other := range []string{"fact_records_cloud_infra", "fact_records_code", "fact_records_reducer_derived"} {
		if strings.Contains(plan, other) {
			t.Errorf("gitops plan failed to prune %s:\n%s", other, plan)
		}
	}

	mustExecK8sSQL(ctx, t, db, "seed external server gitops app with destination_name", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES
  ('f-gitops-srv-hit', 'k8s:hub', 'hub-g2', 'kubernetes_live.gitops_application', fact_domain_family('kubernetes_live.gitops_application'), 'srv-hit', 'kubernetes', 'srv-hit', $1, $1, FALSE, '{"name":"api-svc","destination_server":"https://11111.EKS.EXAMPLE.COM/","destination_name":"spoke-a-dev"}'::jsonb),
  ('f-gitops-srv-nodest', 'k8s:hub', 'hub-g2', 'kubernetes_live.gitops_application', fact_domain_family('kubernetes_live.gitops_application'), 'srv-nodest', 'kubernetes', 'srv-nodest', $1, $1, FALSE, '{"name":"shared-svc","destination_server":"https://11111.eks.example.com"}'::jsonb)`, now)
	srvGot, err := store.LookupGitOpsApplicationsByDestinationServers(ctx, []string{"https://11111.eks.example.com"})
	if err != nil {
		t.Fatalf("LookupGitOpsApplicationsByDestinationServers: %v", err)
	}
	if len(srvGot) != 1 || srvGot[0].FactID != "f-gitops-srv-hit" {
		t.Fatalf("gitops server lookup = %v, want [f-gitops-srv-hit]", srvGot)
	}
	srvPlan := explainAnalyzeUnforced(ctx, t, db, pgkubernetes.ActiveGitOpsApplicationsByDestinationServerSQLForTest, "{https://11111.eks.example.com}")
	if (!strings.Contains(srvPlan, leafIndex) && !strings.Contains(srvPlan, activeFactKindIndex)) || strings.Contains(srvPlan, "Seq Scan on fact_records_kubernetes_runtime") {
		t.Errorf("unforced destination-server plan did not use %s or %s:\n%s", leafIndex, activeFactKindIndex, srvPlan)
	}
}

// TestCrossScopeStoreLiveLookupByARN proves on live Postgres that
// LookupAWSResourcesByARN (#13461) returns only active-generation,
// non-tombstoned aws_resource facts whose exact payload ARN matches (an
// anchor-only or resource_id-only hit does not count), across resource
// types, and that the shipped statement probes
// fact_records_aws_resource_target_keys_v1_idx with cloud_infra partition
// pruning instead of scanning other fact_records partitions.
func TestCrossScopeStoreLiveLookupByARN(t *testing.T) {
	ctx, db := openKubernetesObjectsProofDB(t)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	const (
		targetARN = "arn:aws:rds:us-east-1:111111111111:db:main"
		otherARN  = "arn:aws:s3:::other-bucket"
	)
	seedClusterScope(ctx, t, db, "arn:active", "arn-g2", "arn-g2", now)
	mustExecK8sSQL(ctx, t, db, "superseded arn generation", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ('arn-g1', 'arn:active', 'sync', $1, $1, 'superseded', '{}'::jsonb)`, now)

	seedAWSResourceFact(ctx, t, db, "f-arn-hit", "arn:active", "arn-g2",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_rds_instance","resource_id":"db-main","arn":"`+targetARN+`"}`, false, now)
	// A second active hit of a different resource type proves the read is
	// type-agnostic.
	seedAWSResourceFact(ctx, t, db, "f-arn-hit2", "arn:active", "arn-g2",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_s3_bucket","resource_id":"bucket","arn":"`+otherARN+`"}`, false, now)
	seedAWSResourceFact(ctx, t, db, "f-arn-tomb", "arn:active", "arn-g2",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_rds_instance","resource_id":"db-main","arn":"`+targetARN+`"}`, true, now)
	seedAWSResourceFact(ctx, t, db, "f-arn-stale-gen", "arn:active", "arn-g1",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_rds_instance","resource_id":"db-main","arn":"`+targetARN+`"}`, false, now)
	// The target ARN appears only as a correlation anchor here: the GIN
	// probe reaches this row, but exact-ARN equality must reject it.
	seedAWSResourceFact(ctx, t, db, "f-arn-anchor-only", "arn:active", "arn-g2",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_rds_instance","resource_id":"db-other","arn":"arn:aws:rds:us-east-1:111111111111:db:other","correlation_anchors":["`+targetARN+`"]}`, false, now)
	seedAWSResourceFact(ctx, t, db, "f-arn-miss", "arn:active", "arn-g2",
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_ec2_instance","resource_id":"i-0xyz","arn":"arn:aws:ec2:us-east-1:111111111111:instance/i-0xyz"}`, false, now)

	store := pgkubernetes.NewCrossScopeStore(postgres.SQLDB{DB: db})
	got, err := store.LookupAWSResourcesByARN(ctx, []string{targetARN, otherARN, "arn:aws:rds:us-east-1:111111111111:db:absent"})
	if err != nil {
		t.Fatalf("LookupAWSResourcesByARN: %v", err)
	}
	var ids []string
	for _, env := range got {
		ids = append(ids, env.FactID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"f-arn-hit", "f-arn-hit2"}) {
		t.Fatalf("arn lookup = %v, want [f-arn-hit f-arn-hit2]: tombstoned, stale-generation, anchor-only, and non-matching facts must not match", ids)
	}

	// Same realistic-population guard as the target-key proof: seed enough
	// active aws_resource rows that the GIN probe, not a fact_kind btree,
	// is the plan under test.
	mustExecK8sSQL(ctx, t, db, "bulk arn aws_resource facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'f-arn-bulk-' || i, 'arn:active', 'arn-g2', 'aws_resource', fact_domain_family('aws_resource'), 'arn-bulk-' || i, 'aws', 'arn-bulk-' || i, $1, $1,
       jsonb_build_object('resource_type', 'aws_ec2_instance', 'resource_id', 'i-arn-bulk-' || i,
                          'arn', 'arn:aws:ec2:us-east-1:111111111111:instance/i-arn-bulk-' || i)
FROM generate_series(1, 20000) AS i`, now)
	mustExecK8sSQL(ctx, t, db, "analyze fact_records for arn plan", "ANALYZE fact_records")
	plan := explainUses(ctx, t, db, pgkubernetes.ActiveAWSResourcesByARNSQLForTest,
		"fact_records_aws_resource_target_keys_v1_idx", "{"+targetARN+"}")
	if !strings.Contains(plan, "fact_records_cloud_infra") {
		t.Errorf("arn plan does not scan the cloud_infra partition:\n%s", plan)
	}
	if strings.Contains(plan, "fact_records_code") || strings.Contains(plan, "fact_records_reducer_derived") {
		t.Errorf("arn plan failed to prune non-cloud_infra partitions:\n%s", plan)
	}
	t.Logf("arn plan:\n%s", plan)
}
