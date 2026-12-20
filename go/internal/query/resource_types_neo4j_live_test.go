// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package query

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	cloudcatalog "github.com/eshu-hq/eshu/go/internal/query/cloud/catalog"
)

// Live Neo4j proof for #12360: the unscoped Neo4j resource-type fast path
// groups observed :CloudResource nodes with a bounded plan (PROFILE must
// carry the LIMIT bound — Neo4j fuses ORDER BY + LIMIT into a Top
// operator), merges catalog zeros, and pages after the full
// observed fetch. Seeded nodes use a distinctive region so pre-existing
// graph residue cannot affect the assertions, and are deleted afterwards.
//
//	ESHU_NEO4J_URI="bolt://127.0.0.1:57687" ESHU_NEO4J_USERNAME=neo4j ESHU_NEO4J_PASSWORD=change-me
//	ESHU_NEO4J_DATABASE=neo4j ESHU_GRAPH_BACKEND=neo4j ESHU_LIVE_GRAPH_BACKEND=neo4j
//	go test -tags live_nornicdb_answer_truth ./internal/query -run 'TestCloudResourceTypesLiveNeo4j' -count=1 -v

func getenvFirst(keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return ""
}

// cloudResourceTypesPlanText renders one PROFILE plan tree as indented
// operator lines so the captured plan can be logged and asserted on.
func cloudResourceTypesPlanText(plan neo4jdriver.ProfiledPlan, depth int, out *strings.Builder) {
	operator, _, _ := strings.Cut(plan.Operator(), "@")
	fmt.Fprintf(out, "%s%s rows=%d dbHits=%d\n", strings.Repeat("  ", depth), operator, plan.Records(), plan.DbHits())
	for _, child := range plan.Children() {
		cloudResourceTypesPlanText(child, depth+1, out)
	}
}

func cloudResourceTypesPlanOperators(plan neo4jdriver.ProfiledPlan) []string {
	operator, _, _ := strings.Cut(plan.Operator(), "@")
	operators := []string{operator}
	for _, child := range plan.Children() {
		operators = append(operators, cloudResourceTypesPlanOperators(child)...)
	}
	sort.Strings(operators)
	return operators
}

// TestCloudResourceTypesLiveNeo4j proves the unscoped Neo4j fast path merges
// catalog zeros and pages after the full observed fetch, and that the
// shipped Cypher builder stays bounded by its LIMIT under PROFILE.
func TestCloudResourceTypesLiveNeo4j(t *testing.T) {
	if backend := getenvFirst("ESHU_LIVE_GRAPH_BACKEND", "ESHU_GRAPH_BACKEND"); backend != "neo4j" {
		t.Fatalf("live graph backend = %q, want neo4j from the isolated live-backend runner", backend)
	}
	uri := getenvFirst("ESHU_NEO4J_URI", "NEO4J_URI")
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required from the live-backend runner")
	}
	user := getenvFirst("ESHU_NEO4J_USERNAME", "NEO4J_USERNAME")
	password := getenvFirst("ESHU_NEO4J_PASSWORD", "NEO4J_PASSWORD")
	database := getenvFirst("ESHU_NEO4J_DATABASE")
	if database == "" {
		database = "neo4j"
	}
	auth := neo4jdriver.NoAuth()
	if user != "" {
		auth = neo4jdriver.BasicAuth(user, password, "")
	}
	driver, err := neo4jdriver.NewDriverWithContext(uri, auth)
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

	// Execute the shipped builder directly and PROFILE it: the grouped
	// fetch behind the endpoint must stay bounded by its LIMIT clause,
	// which Neo4j plans as a Limit or fused Top operator.
	t.Run("profile carries limit bound", func(t *testing.T) {
		cypher, params := buildCloudResourceTypesNeo4jQuery(cloudResourceListFilter{
			Provider:    "aws",
			ServiceKind: "ec2",
			Region:      region,
		})
		session := driver.NewSession(ctx, neo4jdriver.SessionConfig{DatabaseName: database})
		defer func() { _ = session.Close(context.Background()) }()
		result, err := session.Run(ctx, cypher, params, neo4jdriver.WithTxTimeout(60*time.Second))
		if err != nil {
			t.Fatalf("run resource-types cypher: %v", err)
		}
		records, err := result.Collect(ctx)
		if err != nil {
			t.Fatalf("collect resource-types cypher: %v", err)
		}
		got := map[string]int64{}
		for _, record := range records {
			values := record.AsMap()
			got[values["resource_type"].(string)] = values["count"].(int64)
		}
		if got["aws_ec2_instance"] != 3 || got["aws_ec2_vpc"] != 2 || len(got) != 2 {
			t.Fatalf("grouped counts = %v, want {aws_ec2_instance:3 aws_ec2_vpc:2}", got)
		}

		profiled, err := session.Run(ctx, "PROFILE "+cypher, params, neo4jdriver.WithTxTimeout(60*time.Second))
		if err != nil {
			t.Fatalf("PROFILE resource-types cypher: %v", err)
		}
		summary, err := profiled.Consume(ctx)
		if err != nil {
			t.Fatalf("consume PROFILE: %v", err)
		}
		plan := summary.Profile()
		if plan == nil {
			t.Fatal("PROFILE returned no plan")
		}
		var text strings.Builder
		cloudResourceTypesPlanText(plan, 0, &text)
		t.Logf("resource-types PROFILE plan:\n%soperators=%s", text.String(), strings.Join(cloudResourceTypesPlanOperators(plan), ","))
		if !strings.Contains(cypher, "LIMIT") {
			t.Fatalf("shipped cypher has no LIMIT clause:\n%s", cypher)
		}
		hasLimit := false
		for _, operator := range cloudResourceTypesPlanOperators(plan) {
			// ORDER BY + LIMIT plans as Top (sort fused with the limit);
			// a bare LIMIT plans as Limit. Either proves the bound reached
			// the planner.
			if strings.EqualFold(operator, "Limit") || strings.EqualFold(operator, "Top") {
				hasLimit = true
			}
		}
		if !hasLimit {
			t.Fatalf("PROFILE plan has no Limit/Top operator:\n%s", text.String())
		}
	})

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
