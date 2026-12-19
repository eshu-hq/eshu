// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build integration

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/query/cloudcatalog"
)

// Live Postgres + Neo4j proof for #12360: the triple-grouped resource-type
// summary, the service_kind summary dimension, and the include_catalog
// merge-then-page contract against real backends.
//
//	ESHU_POSTGRES_TEST_DSN (or ESHU_POSTGRES_DSN)="postgresql://eshu:change-me@127.0.0.1:56432/eshu?sslmode=disable"
//	NEO4J_URI (or ESHU_NEO4J_URI)="bolt://127.0.0.1:57687" NEO4J_USERNAME=neo4j NEO4J_PASSWORD=change-me
//	ESHU_NEO4J_DATABASE=neo4j ESHU_GRAPH_BACKEND=neo4j
//	go test -tags integration ./internal/query -run 'TestCloudResourceTypesLive' -count=1 -v

func getenvFirst(keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return ""
}

// seedCloudResourceTypesLiveCorpus reuses the shared list corpus, then stamps
// service_kind plus a mix of catalog-listed and synthetic resource types so
// the merge can prove supported=true/false and zero-count rows. The oracle in
// Go mirrors these rules exactly instead of re-reading the store.
func seedCloudResourceTypesLiveCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	seedCloudResourceListLiveCorpus(t, ctx, db)
	// The shared corpus TEMP fact_records predates the domain_family column
	// the shipped liveness join predicates on; backfill it session-locally so
	// the legacy leg sees the same rows the summary builders join.
	if _, err := db.ExecContext(ctx, `ALTER TABLE fact_records ADD COLUMN IF NOT EXISTS domain_family text NOT NULL DEFAULT 'cloud_infra'`); err != nil {
		t.Fatalf("backfill domain_family: %v", err)
	}
	for i, statement := range []string{
		`UPDATE graph_node_owner SET winning_row = winning_row || '{"service_kind":"ec2","collector_kind":"aws"}'
		  WHERE substr(uid, 5)::int % 2 = 1`,
		`UPDATE graph_node_owner SET winning_row = winning_row || '{"service_kind":"s3","collector_kind":"aws"}'
		  WHERE substr(uid, 5)::int % 2 = 0`,
		`UPDATE graph_node_owner SET winning_row = winning_row ||
		  '{"collector_kind":"aws_cloud","resource_type":"aws_ec2_instance"}'
		  WHERE substr(uid, 5)::int % 20 = 1 AND substr(uid, 5)::int % 2 = 1 AND uid <> 'uid-000001'`,
		`UPDATE graph_node_owner SET winning_row = winning_row ||
		  '{"collector_kind":"cloudflare","service_kind":"dns","resource_type":"cloudflare_zone"}'
		  WHERE uid = 'uid-000001'`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("seed update %d: %v", i, err)
		}
	}
}

// oracleCloudResourceTypes12360 mirrors seedCloudResourceTypesLiveCorpus in
// Go: the expected (provider, service_kind, resource_type) -> count map for
// the seeded 1..20000 uid range.
func oracleCloudResourceTypes12360() map[cloudResourceTypeKey]int64 {
	out := map[cloudResourceTypeKey]int64{}
	add := func(provider, serviceKind, resourceType string) {
		out[cloudResourceTypeKey{Provider: provider, ServiceKind: serviceKind, ResourceType: resourceType}]++
	}
	for value := 1; value <= 20000; value++ {
		if value == 1 {
			add("cloudflare", "dns", "cloudflare_zone")
			continue
		}
		if value%2 == 1 {
			if value%20 == 1 {
				add("aws", "ec2", "aws_ec2_instance")
			} else {
				add("aws", "ec2", fmt.Sprintf("type-%02d", value%20))
			}
		} else {
			add("aws", "s3", fmt.Sprintf("type-%02d", value%20))
		}
	}
	return out
}

// TestCloudResourceTypesLivePostgres proves the triple-grouped summary, the
// service_kind summary dimension, and merge-then-page include_catalog
// correctness against live Postgres, plus an EXPLAIN plan on the
// service_kind grouping query.
func TestCloudResourceTypesLivePostgres(t *testing.T) {
	// Fresh disposable database with the migrated schema (empty backfill
	// state selects the legacy liveness leg). Requires ESHU_POSTGRES_DISPOSABLE=1.
	db, ctx := openCloudResourceDisposableQueryLiveDB(t)

	seedCloudResourceTypesLiveCorpus(t, ctx, db)
	store := NewPostgresCloudResourceListStore(db)
	oracle := oracleCloudResourceTypes12360()

	t.Run("triple groups match oracle", func(t *testing.T) {
		summary, err := store.SummarizeCloudResourceTypes(ctx, CloudResourceTypeSummaryFilter{AllScopes: true})
		if err != nil {
			t.Fatalf("SummarizeCloudResourceTypes: %v", err)
		}
		if len(summary.Groups) != len(oracle) {
			t.Fatalf("groups = %d, want oracle %d", len(summary.Groups), len(oracle))
		}
		var total int64
		for _, group := range summary.Groups {
			want, ok := oracle[cloudResourceTypeKey{Provider: group.Provider, ServiceKind: group.ServiceKind, ResourceType: group.ResourceType}]
			if !ok {
				t.Errorf("unexpected group %+v", group)
				continue
			}
			if group.Count != want {
				t.Errorf("group %+v count = %d, want %d", group, group.Count, want)
			}
			total += group.Count
		}
		if total != 20000 {
			t.Errorf("total = %d, want 20000", total)
		}
		if summary.Total != 20000 {
			t.Errorf("summary total = %d, want 20000", summary.Total)
		}
	})

	t.Run("service_kind summary matches oracle", func(t *testing.T) {
		summary, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
			GroupBy:   "service_kind",
			AllScopes: true,
			Limit:     100,
		})
		if err != nil {
			t.Fatalf("SummarizeCloudResources: %v", err)
		}
		want := map[string]int64{}
		for key, count := range oracle {
			want[key.ServiceKind] += count
		}
		if len(summary.Groups) != len(want) {
			t.Fatalf("service groups = %d, want %d (%v)", len(summary.Groups), len(want), summary.Groups)
		}
		for _, group := range summary.Groups {
			if group.Count != want[group.Key] {
				t.Errorf("service %q count = %d, want %d", group.Key, group.Count, want[group.Key])
			}
		}
	})

	t.Run("include_catalog merges then pages", func(t *testing.T) {
		// Full observed set first (internally capped), then merge, sort, page.
		full, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
			GroupBy:   "service_kind",
			AllScopes: true,
			Limit:     cloudResourceTypeSummaryMaxGroups + 1,
		})
		if err != nil {
			t.Fatalf("full summary: %v", err)
		}
		if full.Truncated {
			t.Fatal("corpus unexpectedly hit the internal cap; widen the cap before trusting total_groups")
		}
		merged := mergeCatalogIntoSummaryGroups(full.Groups, "service_kind", "", "")
		observedServices := map[string]bool{}
		for _, group := range full.Groups {
			observedServices[group.Key] = true
		}
		wantTotal := len(observedServices)
		for _, entry := range cloudcatalog.AllEntries() {
			if !observedServices[entry.ServiceKind] {
				observedServices[entry.ServiceKind] = true
				wantTotal++
			}
		}
		if len(merged) != wantTotal {
			t.Fatalf("merged groups = %d, want %d (observed + catalog zeros)", len(merged), wantTotal)
		}
		// The first page past every observed bucket must surface a catalog
		// zero-count row.
		const limit = 1
		offset := len(full.Groups)
		paged := merged[offset:]
		if len(paged) > limit {
			paged = paged[:limit]
		}
		if len(paged) != 1 || paged[0].Count != 0 {
			t.Fatalf("first zero page = %+v, want one catalog zero-count row", paged)
		}
	})

	t.Run("scoped totals unchanged", func(t *testing.T) {
		scoped := CloudResourceSummaryFilter{
			GroupBy:              "service_kind",
			AllScopes:            false,
			AllowedRepositoryIDs: []string{"repository:allowed"},
			AllowedScopeIDs:      []string{"scope:allowed"},
			Limit:                100,
		}
		plain, err := store.SummarizeCloudResources(ctx, scoped)
		if err != nil {
			t.Fatalf("scoped summary: %v", err)
		}
		if plain.Total != 10000 {
			t.Errorf("scoped total = %d, want 10000 (odd/allowed rows)", plain.Total)
		}
		merged := mergeCatalogIntoSummaryGroups(plain.Groups, "service_kind", "", "")
		var mergedTotal int64
		for _, group := range merged {
			mergedTotal += group.Count
		}
		if mergedTotal != plain.Total {
			t.Errorf("merged total = %d, want scoped total %d (zeros add nothing)", mergedTotal, plain.Total)
		}
	})

	t.Run("explain service_kind grouping", func(t *testing.T) {
		filter := CloudResourceTypeSummaryFilter{AllScopes: true, Provider: "aws", ServiceKind: "ec2"}
		stamped, originStamped, err := store.cloudResourceStampedPaths(ctx)
		if err != nil {
			t.Fatalf("stamp paths: %v", err)
		}
		query, args := buildCloudResourceTypeSummaryQuery(filter, stamped, originStamped)
		rows, err := db.QueryContext(ctx, "EXPLAIN "+query, args...)
		if err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		defer func() { _ = rows.Close() }()
		var plan strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan plan: %v", err)
			}
			plan.WriteString(line + "\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("read plan: %v", err)
		}
		t.Logf("service_kind grouping plan (stamped=%v originStamped=%v):\n%s", stamped, originStamped, plan.String())
		if !strings.Contains(plan.String(), "graph_node_owner") {
			t.Errorf("plan does not touch graph_node_owner:\n%s", plan.String())
		}
	})
}

// TestCloudResourceTypesLiveNeo4j proves the unscoped Neo4j fast path merges
// catalog zeros and pages after the full observed fetch, using a distinctive
// region so pre-existing graph residue cannot affect the assertions.
func TestCloudResourceTypesLiveNeo4j(t *testing.T) {
	uri := getenvFirst("ESHU_NEO4J_URI", "NEO4J_URI")
	if uri == "" {
		t.Skip("set ESHU_NEO4J_URI (or NEO4J_URI) to run the #12360 Neo4j proof")
	}
	user := getenvFirst("ESHU_NEO4J_USERNAME", "NEO4J_USERNAME")
	password := getenvFirst("ESHU_NEO4J_PASSWORD", "NEO4J_PASSWORD")
	database := getenvFirst("ESHU_NEO4J_DATABASE")
	if database == "" {
		database = "neo4j"
	}
	driver, err := neo4jdriver.NewDriverWithContext(uri, neo4jdriver.BasicAuth(user, password, ""))
	if err != nil {
		t.Fatalf("open driver: %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		t.Fatalf("verify connectivity: %v", err)
	}

	const region = "zz12360types"
	exec := func(cypher string, params map[string]any) {
		t.Helper()
		writeCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		session := driver.NewSession(writeCtx, neo4jdriver.SessionConfig{DatabaseName: database})
		defer func() { _ = session.Close(context.Background()) }()
		res, err := session.Run(writeCtx, cypher, params, neo4jdriver.WithTxTimeout(60*time.Second))
		if err != nil {
			t.Fatalf("exec %q: %v", cypher, err)
		}
		if _, err := res.Collect(writeCtx); err != nil {
			t.Fatalf("collect %q: %v", cypher, err)
		}
	}
	// Start clean so a crashed prior run cannot leak into the assertions.
	exec("MATCH (n:CloudResource {region: $region}) DETACH DELETE n", map[string]any{"region": region})
	t.Cleanup(func() {
		exec("MATCH (n:CloudResource {region: $region}) DETACH DELETE n", map[string]any{"region": region})
	})
	exec(`UNWIND $rows AS row CREATE (n:CloudResource) SET n = row`, map[string]any{"rows": []map[string]any{
		{"collector_kind": "aws", "service_kind": "ec2", "resource_type": "aws_ec2_instance", "region": region, "account_id": "a1"},
		{"collector_kind": "aws", "service_kind": "ec2", "resource_type": "aws_ec2_instance", "region": region, "account_id": "a1"},
		{"collector_kind": "aws", "service_kind": "ec2", "resource_type": "aws_ec2_instance", "region": region, "account_id": "a1"},
		{"collector_kind": "aws", "service_kind": "ec2", "resource_type": "aws_ec2_vpc", "region": region, "account_id": "a1"},
		{"collector_kind": "aws", "service_kind": "ec2", "resource_type": "aws_ec2_vpc", "region": region, "account_id": "a1"},
	}})

	mux := http.NewServeMux()
	handler := &InfraHandler{Neo4j: NewNeo4jReader(driver, database)}
	handler.Mount(mux)
	call := func(rawQuery string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, rawQuery, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body = %s", rawQuery, w.Code, w.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %s: %v", rawQuery, err)
		}
		return body
	}

	base := "/api/v0/cloud/resource-types?provider=aws&service_kind=ec2&region=" + region
	full := call(base + "&limit=500")
	if got, want := full["total"], float64(5); got != want {
		t.Fatalf("total = %v, want %v (3 instance + 2 vpc)", got, want)
	}
	wantTypes := map[string]float64{"aws_ec2_instance": 3, "aws_ec2_vpc": 2, "aws_ec2_ami": 0}
	seen := map[string]bool{}
	for _, item := range full["resource_types"].([]any) {
		row := item.(map[string]any)
		resource := row["resource_type"].(string)
		seen[resource] = true
		if want, ok := wantTypes[resource]; ok && row["count"] != want {
			t.Errorf("live %s count = %v, want %v", resource, row["count"], want)
		}
		if row["supported"] != true {
			t.Errorf("live %s supported = %v, want true (catalog-listed)", resource, row["supported"])
		}
	}
	for resource := range wantTypes {
		if !seen[resource] {
			t.Errorf("live merged set missing %s", resource)
		}
	}
	wantTotalTypes := 2 // instance + vpc observed
	for _, entry := range cloudcatalog.AllEntries() {
		if entry.Provider != "aws" || entry.ServiceKind != "ec2" {
			continue
		}
		if entry.ResourceType == "aws_ec2_instance" || entry.ResourceType == "aws_ec2_vpc" {
			continue
		}
		wantTotalTypes++
	}
	if got := full["total_types"]; got != float64(wantTotalTypes) {
		t.Errorf("total_types = %v, want %d (observed + catalog zeros)", got, wantTotalTypes)
	}

	// Narrow pages must stay stable: page 1 opens on the ami catalog zero,
	// and total_types does not move between pages.
	first := call(base + "&limit=1")
	if got := first["truncated"]; got != true {
		t.Fatalf("page 1 truncated = %v, want true (catalog zeros widen the set)", got)
	}
	cursor, ok := first["next_cursor"].(map[string]any)
	if !ok {
		t.Fatalf("page 1 next_cursor = %#v, want triple cursor", first["next_cursor"])
	}
	pageOne, ok := first["resource_types"].([]any)
	if !ok || len(pageOne) != 1 {
		t.Fatalf("page 1 resource_types = %#v, want one row", first["resource_types"])
	}
	if got := pageOne[0].(map[string]any)["count"]; got != float64(0) {
		t.Fatalf("page 1 count = %v, want catalog zero (ami sorts first)", got)
	}
	second := call(base + "&limit=1" +
		"&after_provider=" + cursor["after_provider"].(string) +
		"&after_service_kind=" + cursor["after_service_kind"].(string) +
		"&after_resource_type=" + cursor["after_resource_type"].(string))
	if first["total_types"] != second["total_types"] {
		t.Fatalf("total_types changed across pages: %v vs %v", first["total_types"], second["total_types"])
	}
	if first["total"] != second["total"] {
		t.Fatalf("total changed across pages: %v vs %v", first["total"], second["total"])
	}
}
