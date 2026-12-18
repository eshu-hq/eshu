// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build integration

package query

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const cloudResourceListInteractiveSLO = 2 * time.Second

func TestCloudResourceListProductionVariantsLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live cloud resource page proof")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	seedCloudResourceListLiveCorpus(t, ctx, db)
	store := NewPostgresCloudResourceListStore(db)

	var maxDuration time.Duration
	for _, access := range cloudResourceListLiveAccessVariants() {
		for mask := 0; mask < 32; mask++ {
			filter := cloudResourceListLiveFilter(access.filter, mask)
			query, args := buildCloudResourceIdentityListQuery(filter)
			plan := explainCloudResourceListLiveQuery(t, ctx, db, query, args)
			if !strings.Contains(plan, "graph_node_owner_cloud_resource") {
				t.Errorf("%s/%02d owner page plan is not index-backed: %s", access.name, mask, plan)
			}

			start := time.Now()
			rows, err := store.ListCloudResourceIdentities(ctx, filter)
			duration := time.Since(start)
			if err != nil {
				t.Fatalf("%s/%02d list identities: %v", access.name, mask, err)
			}
			if duration > maxDuration {
				maxDuration = duration
			}
			if duration > cloudResourceListInteractiveSLO {
				t.Errorf("%s/%02d duration = %s, want <= %s", access.name, mask, duration, cloudResourceListInteractiveSLO)
			}
			assertCloudResourceListLiveRows(t, access, mask, filter, rows)
		}
	}
	assertCloudResourceListLivePaging(t, ctx, store)
	t.Logf("20,000-row production-variant max duration = %s (SLO %s)", maxDuration, cloudResourceListInteractiveSLO)
}

func TestCloudResourceRuntimeDigestProductionVariantLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live runtime-digest proof")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	seedCloudResourceListLiveCorpus(t, ctx, db)
	store := NewPostgresCloudResourceListStore(db)
	digests := []string{cloudResourceListLiveDigest(1), cloudResourceListLiveDigest(2)}

	query, args := buildCloudResourceRuntimeDigestQuery(
		digests,
		false,
		[]string{"repository:allowed"},
		[]string{"scope:allowed"},
	)
	plan := explainCloudResourceListLiveQuery(t, ctx, db, query, args)
	if !strings.Contains(plan, "graph_node_owner_cloud_resource_runtime_digest_idx") {
		t.Fatalf("runtime-digest plan is not index-backed: %s", plan)
	}

	got, err := store.CurrentAuthorizedCloudResourcesByDigest(
		ctx,
		digests,
		false,
		[]string{"repository:allowed"},
		[]string{"scope:allowed"},
	)
	if err != nil {
		t.Fatalf("scoped runtime-digest read: %v", err)
	}
	want := []CloudResourceRuntimeDigestMatch{{
		UID:    "uid-000001",
		Digest: cloudResourceListLiveDigest(1),
		ARN:    "arn:example:compute:::resource/000001",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scoped runtime-digest rows = %#v, want %#v", got, want)
	}

	if _, err := db.ExecContext(ctx, `UPDATE fact_records SET is_tombstone = true WHERE fact_id = 'fact-000001'`); err != nil {
		t.Fatalf("tombstone active fact: %v", err)
	}
	got, err = store.CurrentAuthorizedCloudResourcesByDigest(ctx, digests, true, nil, nil)
	if err != nil {
		t.Fatalf("all-scopes runtime-digest read after tombstone: %v", err)
	}
	want = []CloudResourceRuntimeDigestMatch{{
		UID:    "uid-000002",
		Digest: cloudResourceListLiveDigest(2),
		ARN:    "arn:example:compute:::resource/000002",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("fresh runtime-digest rows = %#v, want %#v", got, want)
	}
}

func TestCloudResourceRuntimeDigestHotCandidateSetStaysBoundedLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live runtime-digest bound proof")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	seedCloudResourceListLiveCorpus(t, ctx, db)
	const digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := db.ExecContext(ctx, `
UPDATE graph_node_owner
SET winning_row = jsonb_set(winning_row, '{running_image_digest}', to_jsonb($1::text))
WHERE uid BETWEEN 'uid-000001' AND 'uid-001000'
`, digest); err != nil {
		t.Fatalf("seed hot runtime digest: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE fact_records
SET is_tombstone = TRUE
WHERE fact_id BETWEEN 'fact-000101' AND 'fact-000150'
`); err != nil {
		t.Fatalf("seed stale hot runtime facts: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
ANALYZE graph_node_owner;
ANALYZE fact_records;
`); err != nil {
		t.Fatalf("analyze hot runtime-digest candidate set: %v", err)
	}

	query, args := buildCloudResourceRuntimeDigestQuery(
		[]string{digest},
		false,
		[]string{"repository:allowed"},
		[]string{"scope:allowed"},
	)
	plan := explainCloudResourceListLiveQuery(t, ctx, db, query, args)
	for _, want := range []string{
		"graph_node_owner_cloud_resource_runtime_digest_idx",
		"CTE Scan",
		`"Actual Rows": 200`,
	} {
		if !strings.Contains(plan, want) {
			t.Fatalf("hot runtime-digest plan missing %q: %s", want, plan)
		}
	}

	store := NewPostgresCloudResourceListStore(db)
	start := time.Now()
	got, err := store.CurrentAuthorizedCloudResourcesByDigest(
		ctx,
		[]string{digest},
		false,
		[]string{"repository:allowed"},
		[]string{"scope:allowed"},
	)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("scoped hot runtime-digest read: %v", err)
	}
	if elapsed > cloudResourceListInteractiveSLO {
		t.Fatalf("scoped hot runtime-digest duration = %s, want <= %s", elapsed, cloudResourceListInteractiveSLO)
	}
	// The bound counts ELIGIBLE rows since #5789, not candidates. It used to
	// take the first 200 rows and then filter, so a scoped caller kept only the
	// ~75 survivors -- and a caller whose grants sorted late kept none at all,
	// which is the wrong answer the per-digest work exists to remove. The scoped
	// caller now receives a full budget of rows it can actually see.
	//
	// Single digest, so the shared budget gives this page the whole
	// supplyChainCloudRuntimeProbeMaxResults, exactly as before.
	want := make([]CloudResourceRuntimeDigestMatch, 0, supplyChainCloudRuntimeProbeMaxResults)
	for value := 1; len(want) < supplyChainCloudRuntimeProbeMaxResults; value += 2 {
		if value >= 101 && value <= 150 {
			continue
		}
		want = append(want, CloudResourceRuntimeDigestMatch{
			UID:    fmt.Sprintf("uid-%06d", value),
			Digest: digest,
			ARN:    fmt.Sprintf("arn:example:compute:::resource/%06d", value),
		})
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scoped hot runtime-digest rows = %#v, want %d eligible bounded rows %#v",
			got, supplyChainCloudRuntimeProbeMaxResults, want)
	}
	t.Logf("20,000-row hot runtime-digest duration = %s; eligible-bounded=%d", elapsed, len(got))
}

func cloudResourceListLiveDigest(value int) string {
	return fmt.Sprintf("sha256:%064x", value)
}

func assertCloudResourceListLivePaging(
	t *testing.T,
	ctx context.Context,
	store *PostgresCloudResourceListStore,
) {
	t.Helper()
	const pageSize = 137
	seen := make(map[string]struct{}, 20000)
	var previous CloudResourceListIdentity
	filter := CloudResourceListPageFilter{AllScopes: true, Limit: pageSize + 1}
	for {
		rows, err := store.ListCloudResourceIdentities(ctx, filter)
		if err != nil {
			t.Fatalf("page after %#v: %v", previous, err)
		}
		truncated := len(rows) > pageSize
		if truncated {
			rows = rows[:pageSize]
		}
		for _, row := range rows {
			if _, duplicate := seen[row.UID]; duplicate {
				t.Fatalf("duplicate page identity %q", row.UID)
			}
			if previous.UID != "" && (previous.ResourceType > row.ResourceType ||
				(previous.ResourceType == row.ResourceType && previous.UID >= row.UID)) {
				t.Fatalf("page boundary is not strictly ordered: %#v then %#v", previous, row)
			}
			seen[row.UID] = struct{}{}
			previous = row
		}
		if !truncated {
			break
		}
		filter.AfterResourceType = previous.ResourceType
		filter.AfterID = previous.UID
	}
	if got, want := len(seen), 20000; got != want {
		t.Fatalf("paged identities = %d, want %d with no gaps", got, want)
	}
}

type cloudResourceListLiveAccess struct {
	name     string
	filter   CloudResourceListPageFilter
	allowsID func(int) bool
}

func cloudResourceListLiveAccessVariants() []cloudResourceListLiveAccess {
	return []cloudResourceListLiveAccess{
		{
			name:     "all",
			filter:   CloudResourceListPageFilter{AllScopes: true},
			allowsID: func(int) bool { return true },
		},
		{name: "scoped", filter: CloudResourceListPageFilter{
			AllowedRepositoryIDs: []string{"repository:allowed"},
			AllowedScopeIDs:      []string{"scope:allowed"},
		}, allowsID: func(value int) bool { return value%2 == 1 }},
		{name: "scoped-no-match", filter: CloudResourceListPageFilter{
			AllowedRepositoryIDs: []string{"repository:missing"},
			AllowedScopeIDs:      []string{"scope:missing"},
		}, allowsID: func(int) bool { return false }},
	}
}

func cloudResourceListLiveFilter(base CloudResourceListPageFilter, mask int) CloudResourceListPageFilter {
	filter := base
	filter.Limit = 51
	if mask&1 != 0 {
		filter.Provider = "provider-01"
	}
	if mask&2 != 0 {
		filter.ResourceType = "type-10"
	}
	if mask&4 != 0 {
		filter.Region = "region-01"
	}
	if mask&8 != 0 {
		filter.AccountID = "account-01"
	}
	if mask&16 != 0 {
		filter.AfterResourceType = "type-05"
		filter.AfterID = "uid-010000"
	}
	return filter
}

func assertCloudResourceListLiveRows(
	t *testing.T,
	access cloudResourceListLiveAccess,
	mask int,
	filter CloudResourceListPageFilter,
	rows []CloudResourceListIdentity,
) {
	t.Helper()
	want := cloudResourceListLiveExpectedRows(access, filter)
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("%s/%02d rows differ\n got: %#v\nwant: %#v", access.name, mask, rows, want)
	}
	seen := make(map[string]struct{}, len(rows))
	for i, row := range rows {
		if _, duplicate := seen[row.UID]; duplicate {
			t.Errorf("%s/%02d duplicate uid %q", access.name, mask, row.UID)
		}
		seen[row.UID] = struct{}{}
		if i == 0 {
			continue
		}
		previous := rows[i-1]
		if previous.ResourceType > row.ResourceType ||
			(previous.ResourceType == row.ResourceType && previous.UID >= row.UID) {
			t.Errorf("%s/%02d rows are not strictly ordered at %d: %#v then %#v", access.name, mask, i, previous, row)
		}
	}
}

func cloudResourceListLiveExpectedRows(
	access cloudResourceListLiveAccess,
	filter CloudResourceListPageFilter,
) []CloudResourceListIdentity {
	rows := make([]CloudResourceListIdentity, 0, 20000)
	for value := 1; value <= 20000; value++ {
		if !access.allowsID(value) {
			continue
		}
		uid := fmt.Sprintf("uid-%06d", value)
		resourceType := fmt.Sprintf("type-%02d", value%20)
		if filter.Provider != "" && filter.Provider != fmt.Sprintf("provider-%02d", value%4) {
			continue
		}
		if filter.ResourceType != "" && filter.ResourceType != resourceType {
			continue
		}
		if filter.Region != "" && filter.Region != fmt.Sprintf("region-%02d", value%8) {
			continue
		}
		if filter.AccountID != "" && filter.AccountID != fmt.Sprintf("account-%02d", value%16) {
			continue
		}
		if filter.AfterID != "" && (resourceType < filter.AfterResourceType ||
			(resourceType == filter.AfterResourceType && uid <= filter.AfterID)) {
			continue
		}
		rows = append(rows, CloudResourceListIdentity{UID: uid, ResourceType: resourceType})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].ResourceType != rows[j].ResourceType {
			return rows[i].ResourceType < rows[j].ResourceType
		}
		return rows[i].UID < rows[j].UID
	})
	if len(rows) > filter.Limit {
		rows = rows[:filter.Limit]
	}
	return rows
}

func explainCloudResourceListLiveQuery(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	query string,
	args []any,
) string {
	t.Helper()
	var plan string
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&plan); err != nil {
		t.Fatalf("EXPLAIN cloud resource page: %v", err)
	}
	return plan
}

func TestCloudResourceAttributesFilterLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live cloud resource attributes filter proof")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, `CREATE EXTENSION IF NOT EXISTS pg_trgm`); err != nil {
		t.Fatalf("create pg_trgm: %v", err)
	}
	schema := fmt.Sprintf("eshu_attrs_filter_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schema+", public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE ingestion_scopes (scope_id TEXT PRIMARY KEY, scope_kind TEXT NOT NULL, source_key TEXT NOT NULL, active_generation_id TEXT)`,
		`CREATE TABLE scope_generations (generation_id TEXT PRIMARY KEY, scope_id TEXT NOT NULL, status TEXT NOT NULL)`,
		`CREATE TABLE fact_records (fact_id TEXT PRIMARY KEY, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL, fact_kind TEXT NOT NULL, is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL, domain_family TEXT NOT NULL DEFAULT 'cloud_infra')`,
		`CREATE TABLE graph_node_owner (uid TEXT PRIMARY KEY, source_order_key TEXT NOT NULL, winning_row JSONB NOT NULL, updated_at TIMESTAMPTZ NOT NULL)`,
		`CREATE TABLE graph_node_owner_backfill_state (backfill_key TEXT PRIMARY KEY, completed_at TIMESTAMPTZ NOT NULL)`,
		`CREATE INDEX graph_node_owner_cloud_resource_search_trgm_idx ON graph_node_owner USING gin (lower(COALESCE(winning_row->>'name','') || ' ' || uid || ' ' || COALESCE(winning_row->>'arn','') || ' ' || COALESCE(winning_row->>'resource_type','') || ' ' || COALESCE(winning_row->>'service_name','') || ' ' || COALESCE(winning_row->>'service_kind','') || ' ' || COALESCE(winning_row->>'region','') || ' ' || COALESCE(winning_row->>'account_id','') || ' ' || COALESCE(winning_row->>'state','')) gin_trgm_ops) WHERE winning_row->>'resource_type' IS NOT NULL`,
		`CREATE INDEX graph_node_owner_cloud_resource_attrs_gin_idx ON graph_node_owner USING gin ((winning_row->'attributes') jsonb_path_ops) WHERE winning_row->>'resource_type' IS NOT NULL AND winning_row ? 'attributes'`,
		`CREATE INDEX graph_node_owner_cloud_resource_attrs_trgm_idx ON graph_node_owner USING gin (lower(winning_row->>'attributes') gin_trgm_ops) WHERE winning_row->>'resource_type' IS NOT NULL AND winning_row ? 'attributes'`,
		`INSERT INTO ingestion_scopes VALUES ('scope:aws:750829603544', 'cloud', '750829603544', 'gen-1')`,
		`INSERT INTO scope_generations VALUES ('gen-1', 'scope:aws:750829603544', 'active')`,
		`INSERT INTO fact_records SELECT 'fact-' || i, 'scope:aws:750829603544', 'gen-1', 'aws_resource', FALSE, jsonb_build_object('resource_type', 'aws_lambda_function'), 'cloud_infra' FROM generate_series(1, 5000) AS i`,
		`INSERT INTO graph_node_owner SELECT 'uid-' || lpad(i::text, 5, '0'), '2026-12-18|fact-' || i, jsonb_build_object('uid', 'uid-' || lpad(i::text, 5, '0'), 'name', 'fn-' || i, 'resource_type', 'aws_lambda_function', 'service_kind', 'lambda', 'account_id', '750829603544', 'collector_kind', 'aws', 'source_fact_id', 'fact-' || i, 'scope_id', 'scope:aws:750829603544', 'generation_id', 'gen-1', 'source_is_tombstone', false, 'source_payload_appsync_key', false, 'attributes', jsonb_build_object('runtime', CASE WHEN i <= 12 THEN 'nodejs26.x' WHEN i <= 2500 THEN 'nodejs22.x' ELSE 'python3.12' END, 'package_type', 'Zip')), now() FROM generate_series(1, 5000) AS i`,
		`ANALYZE graph_node_owner`, `ANALYZE fact_records`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("setup %q: %v", stmt[:min(len(stmt), 60)], err)
		}
	}

	store := NewPostgresCloudResourceListStore(db)
	for _, tc := range []struct {
		name      string
		filter    CloudResourceListPageFilter
		wantIndex string
		wantCount int
	}{
		{"exact attributes", CloudResourceListPageFilter{AccountID: "750829603544", ServiceKind: "lambda", Attributes: map[string]any{"runtime": "nodejs26.x"}, Limit: 50, AllScopes: true}, "graph_node_owner_cloud_resource_attrs_gin_idx", 12},
		{"attribute_prefix", CloudResourceListPageFilter{AccountID: "750829603544", ServiceKind: "lambda", AttributePrefix: map[string]string{"runtime": "nodejs26"}, Limit: 50, AllScopes: true}, "graph_node_owner_cloud_resource_attrs_trgm_idx", 12},
		{"q matches allowlisted runtime", CloudResourceListPageFilter{AccountID: "750829603544", ServiceKind: "lambda", Query: "nodejs26", Limit: 50, AllScopes: true}, "graph_node_owner_cloud_resource_attrs_trgm_idx", 12},
	} {
		q, args := buildCloudResourceIdentityListQuery(tc.filter)
		plan := explainCloudResourceListLiveQuery(t, ctx, db, q, args)
		t.Logf("%s EXPLAIN:\n%s", tc.name, plan)
		if !strings.Contains(plan, tc.wantIndex) {
			t.Errorf("%s plan missing %s:\n%s", tc.name, tc.wantIndex, plan)
		}
		rows, err := store.ListCloudResourceIdentities(ctx, tc.filter)
		if err != nil {
			t.Fatalf("%s list error: %v", tc.name, err)
		}
		if len(rows) != tc.wantCount {
			t.Fatalf("%s list count = %d, want %d", tc.name, len(rows), tc.wantCount)
		}
		sum, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
			GroupBy: "resource_type", AccountID: tc.filter.AccountID, ServiceKind: tc.filter.ServiceKind,
			Attributes: tc.filter.Attributes, AttributePrefix: tc.filter.AttributePrefix, Query: tc.filter.Query,
			Limit: 100, AllScopes: true,
		})
		if err != nil {
			t.Fatalf("%s summary error: %v", tc.name, err)
		}
		if sum.Total != int64(tc.wantCount) {
			t.Fatalf("%s summary total = %d, want %d", tc.name, sum.Total, tc.wantCount)
		}
	}
}
