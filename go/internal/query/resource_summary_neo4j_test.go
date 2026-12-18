// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestSummarizeCloudResourcesRoutesUnscopedToNeo4j(t *testing.T) {
	t.Parallel()

	t.Run("group_by_account_id_returns_exact_total_sorted_and_truncated", func(t *testing.T) {
		t.Parallel()
		graph := &stubCloudGraphQuery{
			rows: []map[string]any{
				{"key": "222233334444", "count": int64(5)},
				{"key": "111122223333", "count": int64(5)},
				{"key": "333344445555", "count": int64(12)},
				{"key": "unknown", "count": int64(2)},
			},
		}
		store := &stubEnrichedCloudResourceStore{}
		mux := newPagedCloudHandler(graph, store)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?group_by=account_id&limit=2", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if store.summaryCalls != 0 {
			t.Fatalf("Postgres summaryCalls = %d, want 0 when Neo4j serves unscoped summary", store.summaryCalls)
		}
		if !strings.Contains(graph.lastCypher, "MATCH (n:CloudResource)") || !strings.Contains(graph.lastCypher, "n.account_id") {
			t.Fatalf("expected Neo4j CloudResource account_id aggregation query, got:\n%s", graph.lastCypher)
		}
		const wantAppSyncExclusion = "coalesce(n.resource_type, '') <> 'aws_appsync_api_key' AND coalesce(n.data_type, '') <> 'aws_appsync_api_key'"
		if !strings.Contains(graph.lastCypher, wantAppSyncExclusion) {
			t.Fatalf("expected Neo4j summary query to exclude legacy AppSync API keys on both resource_type and data_type (%q), got:\n%s", wantAppSyncExclusion, graph.lastCypher)
		}
		var body struct {
			GroupBy   string                      `json:"group_by"`
			Total     int64                       `json:"total"`
			Groups    []CloudResourceSummaryGroup `json:"groups"`
			Count     int                         `json:"count"`
			Limit     int                         `json:"limit"`
			Truncated bool                        `json:"truncated"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if body.Total != 24 {
			t.Fatalf("total = %d, want 24 (exact sum across all buckets even when truncated)", body.Total)
		}
		if !body.Truncated || body.Count != 2 || len(body.Groups) != 2 {
			t.Fatalf("got truncated=%v count=%d groups=%+v, want truncated=true count=2", body.Truncated, body.Count, body.Groups)
		}
		if body.Groups[0].Key != "333344445555" || body.Groups[0].Count != 12 ||
			body.Groups[1].Key != "111122223333" || body.Groups[1].Count != 5 {
			t.Fatalf("groups = %+v, want sorted by count DESC, key ASC", body.Groups)
		}
	})

	for _, tc := range []struct {
		name      string
		url       string
		wantMatch []string
		wantParam map[string]any
	}{
		{
			name:      "group_by_provider",
			url:       "/api/v0/cloud/resources/summary?group_by=provider&limit=10",
			wantMatch: []string{"MATCH (n:CloudResource)", "n.collector_kind", "CASE WHEN"},
		},
		{
			name:      "group_by_resource_type_with_service_kind_and_state_filters",
			url:       "/api/v0/cloud/resources/summary?group_by=resource_type&provider=aws&resource_type=aws_ec2_instance&region=us-east-1&account_id=111122223333&service_kind=ec2&state=running&limit=10",
			wantMatch: []string{"MATCH (n:CloudResource)", "n.collector_kind IN $provider_collector_kinds", "n.resource_type = $resource_type", "n.region = $region", "n.account_id = $account_id", "n.service_kind = $service_kind", "n.state = $state"},
			wantParam: map[string]any{
				"resource_type": "aws_ec2_instance",
				"region":        "us-east-1",
				"account_id":    "111122223333",
				"service_kind":  "ec2",
				"state":         "running",
			},
		},
		{
			name:      "group_by_region",
			url:       "/api/v0/cloud/resources/summary?group_by=region&service_kind=rds&state=available&limit=10",
			wantMatch: []string{"MATCH (n:CloudResource)", "n.region", "n.service_kind = $service_kind", "n.state = $state"},
			wantParam: map[string]any{
				"service_kind": "rds",
				"state":        "available",
			},
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			graph := &stubCloudGraphQuery{
				rows: []map[string]any{{"key": "aws", "count": int64(3)}},
			}
			store := &stubEnrichedCloudResourceStore{}
			mux := newPagedCloudHandler(graph, store)

			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			if got, want := w.Code, http.StatusOK; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
			}
			if store.summaryCalls != 0 {
				t.Fatalf("Postgres summaryCalls = %d, want 0", store.summaryCalls)
			}
			for _, sub := range tc.wantMatch {
				if !strings.Contains(graph.lastCypher, sub) {
					t.Fatalf("Neo4j cypher missing %q:\n%s", sub, graph.lastCypher)
				}
			}
			for k, wantVal := range tc.wantParam {
				if gotVal := graph.lastParams[k]; gotVal != wantVal {
					t.Fatalf("param[%q] = %#v, want %#v", k, gotVal, wantVal)
				}
			}
		})
	}

	t.Run("neo4j_error_returns_graph_failure", func(t *testing.T) {
		t.Parallel()
		graph := &stubCloudGraphQuery{err: errors.New("neo4j unavailable")}
		store := &stubEnrichedCloudResourceStore{}
		mux := newPagedCloudHandler(graph, store)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?group_by=account_id&limit=10", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500 on Neo4j error; body = %s", w.Code, w.Body.String())
		}
		if store.summaryCalls != 0 {
			t.Fatalf("Postgres summaryCalls = %d, want 0", store.summaryCalls)
		}
	})
}

func TestSummarizeCloudResourcesFailClosedToPostgres(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		url    string
		scoped bool
	}{
		{
			name:   "scoped_caller_group_by_account_id",
			url:    "/api/v0/cloud/resources/summary?group_by=account_id&limit=10",
			scoped: true,
		},
		{
			name: "unscoped_group_by_management_origin",
			url:  "/api/v0/cloud/resources/summary?group_by=management_origin&limit=10",
		},
		{
			name: "unscoped_management_origin_filter",
			url:  "/api/v0/cloud/resources/summary?group_by=resource_type&management_origin=applied&limit=10",
		},
		{
			name: "unscoped_owning_repo_id_filter",
			url:  "/api/v0/cloud/resources/summary?group_by=resource_type&owning_repo_id=repository:infra&limit=10",
		},
		{
			name: "unscoped_query_filter",
			url:  "/api/v0/cloud/resources/summary?group_by=resource_type&q=prod&limit=10",
		},
		{
			name: "unscoped_attributes_filter",
			url:  `/api/v0/cloud/resources/summary?group_by=resource_type&attributes=%7B%22runtime%22%3A%22nodejs26.x%22%7D&limit=10`,
		},
		{
			name: "unscoped_attribute_prefix_filter",
			url:  `/api/v0/cloud/resources/summary?group_by=resource_type&attribute_prefix=%7B%22runtime%22%3A%22nodejs26%22%7D&limit=10`,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			graph := &stubCloudGraphQuery{}
			store := &stubEnrichedCloudResourceStore{
				summary: CloudResourceSummary{
					Total:  4,
					Groups: []CloudResourceSummaryGroup{{Key: "k", Count: 4}},
				},
			}
			mux := newPagedCloudHandler(graph, store)

			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			if tc.scoped {
				req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
					Mode:                 AuthModeScoped,
					TenantID:             "tenant-a",
					AllowedRepositoryIDs: []string{"repository:allowed"},
					AllowedScopeIDs:      []string{"scope:allowed"},
				}))
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			if got, want := w.Code, http.StatusOK; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
			}
			if store.summaryCalls != 1 {
				t.Fatalf("Postgres summaryCalls = %d, want 1", store.summaryCalls)
			}
			if strings.Contains(graph.lastCypher, "count(n)") {
				t.Fatalf("Neo4j summary query must NOT run for %s, got:\n%s", tc.name, graph.lastCypher)
			}
		})
	}
}

func TestSummarizeCloudResourcesRecordsSourceSpanAttribute(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	origTracer := queryHandlerTracer
	queryHandlerTracer = tp.Tracer("test")
	t.Cleanup(func() {
		queryHandlerTracer = origTracer
		_ = tp.Shutdown(context.Background())
	})

	graph := &stubCloudGraphQuery{rows: []map[string]any{{"key": "aws", "count": int64(2)}}}
	store := &stubEnrichedCloudResourceStore{
		summary: CloudResourceSummary{Total: 2, Groups: []CloudResourceSummaryGroup{{Key: "applied", Count: 2}}},
	}
	mux := newPagedCloudHandler(graph, store)

	// 1. Neo4j-routed unscoped summary
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?group_by=provider&limit=10", nil)
	req1.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	mux.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK {
		t.Fatalf("neo4j status = %d, want 200", w1.Code)
	}
	var env1 struct {
		Truth querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(w1.Body.Bytes(), &env1); err != nil {
		t.Fatalf("unmarshal neo4j envelope: %v", err)
	}
	if env1.Truth.Reason != cloudResourceSummaryNeo4jReason {
		t.Fatalf("neo4j truth.reason = %q, want %q", env1.Truth.Reason, cloudResourceSummaryNeo4jReason)
	}

	// 2. Postgres-routed management_origin summary
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?group_by=management_origin&limit=10", nil)
	req2.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	mux.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("postgres status = %d, want 200", w2.Code)
	}
	var env2 struct {
		Truth querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &env2); err != nil {
		t.Fatalf("unmarshal postgres envelope: %v", err)
	}
	if env2.Truth.Reason != cloudResourceSummaryPostgresReason {
		t.Fatalf("postgres truth.reason = %q, want %q", env2.Truth.Reason, cloudResourceSummaryPostgresReason)
	}
	if env1.Truth.Reason == env2.Truth.Reason {
		t.Fatalf("expected distinct truth.reason between Neo4j and Postgres summary routes, both were %q", env1.Truth.Reason)
	}

	var sources []string
	for _, sp := range recorder.Ended() {
		for _, attr := range sp.Attributes() {
			if string(attr.Key) == "eshu.cloud_resource_summary.source" {
				sources = append(sources, attr.Value.AsString())
			}
		}
	}
	if len(sources) != 2 || sources[0] != "neo4j" || sources[1] != "postgres" {
		t.Fatalf("eshu.cloud_resource_summary.source attrs = %v, want [neo4j postgres]", sources)
	}
}

type cloudSummaryParityRow struct {
	UID           string
	CollectorKind string
	Provider      string
	AccountID     string
	Region        string
	ResourceType  string
	DataType      string
	ServiceKind   string
	State         string
}

type cloudSummaryParityCase struct {
	name   string
	path   string
	filter CloudResourceSummaryFilter
}

func cloudSummaryParityCases() []cloudSummaryParityCase {
	return []cloudSummaryParityCase{
		{
			name:   "group_by_provider",
			path:   "/api/v0/cloud/resources/summary?group_by=provider&limit=10",
			filter: CloudResourceSummaryFilter{GroupBy: "provider", Limit: 10, AllScopes: true},
		},
		{
			name:   "group_by_account_id",
			path:   "/api/v0/cloud/resources/summary?group_by=account_id&limit=10",
			filter: CloudResourceSummaryFilter{GroupBy: "account_id", Limit: 10, AllScopes: true},
		},
		{
			name:   "group_by_account_id_truncated",
			path:   "/api/v0/cloud/resources/summary?group_by=account_id&limit=2",
			filter: CloudResourceSummaryFilter{GroupBy: "account_id", Limit: 2, AllScopes: true},
		},
		{
			name:   "group_by_region",
			path:   "/api/v0/cloud/resources/summary?group_by=region&limit=10",
			filter: CloudResourceSummaryFilter{GroupBy: "region", Limit: 10, AllScopes: true},
		},
		{
			name:   "group_by_resource_type",
			path:   "/api/v0/cloud/resources/summary?group_by=resource_type&limit=10",
			filter: CloudResourceSummaryFilter{GroupBy: "resource_type", Limit: 10, AllScopes: true},
		},
		{
			name:   "filter_provider_aws",
			path:   "/api/v0/cloud/resources/summary?group_by=resource_type&provider=aws&limit=10",
			filter: CloudResourceSummaryFilter{GroupBy: "resource_type", Provider: "aws", Limit: 10, AllScopes: true},
		},
		{
			name:   "filter_account_id",
			path:   "/api/v0/cloud/resources/summary?group_by=resource_type&account_id=111122223333&limit=10",
			filter: CloudResourceSummaryFilter{GroupBy: "resource_type", AccountID: "111122223333", Limit: 10, AllScopes: true},
		},
		{
			name:   "filter_provider_service_kind_state",
			path:   "/api/v0/cloud/resources/summary?group_by=region&provider=aws&service_kind=ec2&state=running&limit=10",
			filter: CloudResourceSummaryFilter{GroupBy: "region", Provider: "aws", ServiceKind: "ec2", State: "running", Limit: 10, AllScopes: true},
		},
	}
}

func buildCloudSummaryParityCorpus(prefix string) []cloudSummaryParityRow {
	templates := []struct {
		collectorKind, provider, accountID, region, resourceType, serviceKind, state string
	}{
		{"aws", "aws", "111122223333", "us-east-1", "aws_ec2_instance", "ec2", "running"},
		{"aws_cloud", "aws", "111122223333", "us-west-2", "aws_ec2_instance", "ec2", "running"},
		{"aws", "aws", "222233334444", "us-east-1", "aws_s3_bucket", "s3", "active"},
		{"aws_cloud", "aws", "222233334444", "eu-west-1", "aws_rds_instance", "rds", "available"},
		{"aws", "aws", "333344445555", "us-west-2", "aws_lambda_function", "lambda", "active"},
		{"gcp", "gcp", "gcp-proj-alpha", "us-central1", "gcp_compute_instance", "compute", "running"},
		{"gcp_cloud", "gcp", "gcp-proj-alpha", "us-central1", "gcp_storage_bucket", "storage", "active"},
		{"azure", "azure", "sub-az-01", "eu-west-1", "azure_storage_account", "storage", "active"},
		{"cloudflare", "cloudflare", "cf-acct-01", "global", "cloudflare_dns_record", "dns", "active"},
		{"aws", "aws", "111122223333", "eu-west-1", "aws_s3_bucket", "s3", "active"},
	}
	const visibleCount = 600
	rows := make([]cloudSummaryParityRow, 0, visibleCount+3)
	for i := range visibleCount {
		tpl := templates[i%len(templates)]
		rows = append(rows, cloudSummaryParityRow{
			UID:           fmt.Sprintf("%s:res:%04d", prefix, i),
			CollectorKind: tpl.collectorKind,
			Provider:      tpl.provider,
			AccountID:     tpl.accountID,
			Region:        tpl.region,
			ResourceType:  tpl.resourceType,
			ServiceKind:   tpl.serviceKind,
			State:         tpl.state,
		})
	}
	// Legacy AppSync API keys that must be excluded on both resource_type and data_type.
	rows = append(rows,
		cloudSummaryParityRow{
			UID: prefix + ":appsync:rt", CollectorKind: "aws", Provider: "aws",
			AccountID: "111122223333", Region: "us-east-1", ResourceType: "aws_appsync_api_key", ServiceKind: "appsync", State: "active",
		},
		cloudSummaryParityRow{
			UID: prefix + ":appsync:both", CollectorKind: "aws_cloud", Provider: "aws",
			AccountID: "111122223333", Region: "us-east-1", ResourceType: "aws_appsync_api_key", DataType: "aws_appsync_api_key", ServiceKind: "appsync", State: "active",
		},
		cloudSummaryParityRow{
			UID: prefix + ":appsync:dt", CollectorKind: "aws", Provider: "aws",
			AccountID: "222233334444", Region: "us-west-2", ResourceType: "aws_lambda_function", DataType: "aws_appsync_api_key", ServiceKind: "lambda", State: "active",
		},
	)
	return rows
}

func expectedCloudSummaryFromCorpus(rows []cloudSummaryParityRow, filter CloudResourceSummaryFilter) CloudResourceSummary {
	counts := map[string]int64{}
	var total int64
	for _, r := range rows {
		if r.ResourceType == "aws_appsync_api_key" || r.DataType == "aws_appsync_api_key" {
			continue
		}
		if filter.Provider != "" && r.Provider != filter.Provider {
			continue
		}
		if filter.ResourceType != "" && r.ResourceType != filter.ResourceType {
			continue
		}
		if filter.Region != "" && r.Region != filter.Region {
			continue
		}
		if filter.AccountID != "" && r.AccountID != filter.AccountID {
			continue
		}
		if filter.ServiceKind != "" && r.ServiceKind != filter.ServiceKind {
			continue
		}
		if filter.State != "" && r.State != filter.State {
			continue
		}
		var key string
		switch filter.GroupBy {
		case "provider":
			key = r.Provider
		case "account_id":
			key = r.AccountID
		case "region":
			key = r.Region
		default:
			key = r.ResourceType
		}
		if key == "" {
			key = "unknown"
		}
		counts[key]++
		total++
	}
	groups := make([]CloudResourceSummaryGroup, 0, len(counts))
	for k, c := range counts {
		groups = append(groups, CloudResourceSummaryGroup{Key: k, Count: c})
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Count != groups[j].Count {
			return groups[i].Count > groups[j].Count
		}
		return groups[i].Key < groups[j].Key
	})
	truncated := filter.Limit > 0 && len(groups) > filter.Limit
	if truncated {
		groups = groups[:filter.Limit]
	}
	return CloudResourceSummary{Total: total, Groups: groups, Truncated: truncated}
}
