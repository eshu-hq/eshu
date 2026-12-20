// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	resultshape "github.com/eshu-hq/eshu/go/internal/mcp/result/shape"
	"github.com/eshu-hq/eshu/go/internal/query"
)

func TestCloudAndIaCResourceToolsRegisteredAndRouted(t *testing.T) {
	t.Parallel()

	t.Run("list_cloud_resources routes with all filters and keyset cursor", func(t *testing.T) {
		t.Parallel()
		_ = requireToolDefinition(t, "list_cloud_resources")
		route, err := resolveRoute("list_cloud_resources", map[string]any{
			"provider":            "aws",
			"resource_type":       "aws_ec2_instance",
			"region":              "us-east-1",
			"account_id":          "123456789012",
			"service_kind":        "ec2",
			"state":               "running",
			"management_origin":   "declared",
			"owning_repo_id":      "repository:infra",
			"q":                   "web",
			"limit":               25,
			"after_resource_type": "aws_ec2_instance",
			"after_id":            "uid-1",
		})
		if err != nil {
			t.Fatalf("resolveRoute(list_cloud_resources) error = %v", err)
		}
		if route.Method != "GET" || route.Path != "/api/v0/cloud/resources" {
			t.Fatalf("route = %s %s, want GET /api/v0/cloud/resources", route.Method, route.Path)
		}
		for k, want := range map[string]string{
			"provider":            "aws",
			"resource_type":       "aws_ec2_instance",
			"region":              "us-east-1",
			"account_id":          "123456789012",
			"service_kind":        "ec2",
			"state":               "running",
			"management_origin":   "declared",
			"owning_repo_id":      "repository:infra",
			"q":                   "web",
			"limit":               "25",
			"after_resource_type": "aws_ec2_instance",
			"after_id":            "uid-1",
		} {
			if got := route.Query[k]; got != want {
				t.Fatalf("query[%q] = %q, want %q", k, got, want)
			}
		}
	})

	t.Run("count_cloud_resources routes to summary with group_by and filters", func(t *testing.T) {
		t.Parallel()
		_ = requireToolDefinition(t, "count_cloud_resources")
		route, err := resolveRoute("count_cloud_resources", map[string]any{
			"group_by":          "management_origin",
			"provider":          "aws",
			"region":            "us-east-1",
			"management_origin": "observed",
			"limit":             50,
			"offset":            25,
		})
		if err != nil {
			t.Fatalf("resolveRoute(count_cloud_resources) error = %v", err)
		}
		if route.Method != "GET" || route.Path != "/api/v0/cloud/resources/summary" {
			t.Fatalf("route = %s %s, want GET /api/v0/cloud/resources/summary", route.Method, route.Path)
		}
		if route.Query["group_by"] != "management_origin" || route.Query["provider"] != "aws" ||
			route.Query["region"] != "us-east-1" || route.Query["management_origin"] != "observed" ||
			route.Query["limit"] != "50" || route.Query["offset"] != "25" {
			t.Fatalf("unexpected summary query: %#v", route.Query)
		}
	})

	t.Run("list_cloud_resource_relationships routes with escaped ARN and filters", func(t *testing.T) {
		t.Parallel()
		_ = requireToolDefinition(t, "list_cloud_resource_relationships")
		route, err := resolveRoute("list_cloud_resource_relationships", map[string]any{
			"id":                "arn:aws:iam::123456789012:role/app-role",
			"direction":         "outbound",
			"relationship_type": "CAN_PERFORM",
			"target_type":       "aws_s3_bucket",
			"account_id":        "123456789012",
			"limit":             25,
			"cursor":            "opaque-token",
		})
		if err != nil {
			t.Fatalf("resolveRoute(list_cloud_resource_relationships) error = %v", err)
		}
		wantPath := "/api/v0/cloud/resources/arn:aws:iam::123456789012:role%2Fapp-role/relationships"
		if route.Method != "GET" || route.Path != wantPath {
			t.Fatalf("route = %s %s, want GET %s", route.Method, route.Path, wantPath)
		}
		for k, want := range map[string]string{
			"direction":         "outbound",
			"relationship_type": "CAN_PERFORM",
			"target_type":       "aws_s3_bucket",
			"account_id":        "123456789012",
			"limit":             "25",
			"cursor":            "opaque-token",
		} {
			if got := route.Query[k]; got != want {
				t.Fatalf("query[%q] = %q, want %q", k, got, want)
			}
		}
	})

	t.Run("count_ssm_host_inventory forwards offset", func(t *testing.T) {
		t.Parallel()
		_ = requireToolDefinition(t, "count_ssm_host_inventory")
		route, err := resolveRoute("count_ssm_host_inventory", map[string]any{
			"group_by": "platform_name",
			"limit":    20,
			"offset":   10,
		})
		if err != nil {
			t.Fatalf("resolveRoute(count_ssm_host_inventory) error = %v", err)
		}
		if route.Method != "GET" || route.Path != "/api/v0/cloud/ssm-host-inventory/summary" ||
			route.Query["group_by"] != "platform_name" || route.Query["limit"] != "20" || route.Query["offset"] != "10" {
			t.Fatalf("unexpected ssm summary route: %+v", route)
		}
	})

	t.Run("list_iac_resources routes with kind state-resource and include_facets", func(t *testing.T) {
		t.Parallel()
		_ = requireToolDefinition(t, "list_iac_resources")
		route, err := resolveRoute("list_iac_resources", map[string]any{
			"kind":           "state-resource",
			"q":              "bucket",
			"type":           "aws_s3_bucket",
			"provider":       "aws",
			"module":         "storage",
			"repository":     "repository:infra",
			"include_facets": true,
			"limit":          20,
			"after_name":     "aws_s3_bucket.a",
			"after_id":       "tsr-1",
		})
		if err != nil {
			t.Fatalf("resolveRoute(list_iac_resources) error = %v", err)
		}
		if route.Method != "GET" || route.Path != "/api/v0/iac/resources" {
			t.Fatalf("route = %s %s, want GET /api/v0/iac/resources", route.Method, route.Path)
		}
		if route.Query["kind"] != "state-resource" || route.Query["include_facets"] != "true" ||
			route.Query["limit"] != "20" || route.Query["after_name"] != "aws_s3_bucket.a" ||
			route.Query["after_id"] != "tsr-1" {
			t.Fatalf("unexpected iac query: %#v", route.Query)
		}
	})

	t.Run("trace_repo_to_infrastructure routes with all filters and forwards wrong-typed args verbatim", func(t *testing.T) {
		t.Parallel()
		_ = requireToolDefinition(t, "trace_repo_to_infrastructure")
		route, err := resolveRoute("trace_repo_to_infrastructure", map[string]any{
			"repo_id":       "repo-payments",
			"provider":      "aws",
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"resource_type": "aws_lb",
			"environment":   "prod",
			"include_dns":   false,
			"limit":         25,
			"cursor":        "opaque-1",
		})
		if err != nil {
			t.Fatalf("resolveRoute(trace_repo_to_infrastructure) error = %v", err)
		}
		if route.Method != "GET" || route.Path != "/api/v0/repositories/repo-payments/deployed-infrastructure" {
			t.Fatalf("route = %s %s, want GET /api/v0/repositories/repo-payments/deployed-infrastructure", route.Method, route.Path)
		}
		for k, want := range map[string]string{
			"provider":      "aws",
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"resource_type": "aws_lb",
			"environment":   "prod",
			"include_dns":   "false",
			"limit":         "25",
			"cursor":        "opaque-1",
		} {
			if got := route.Query[k]; got != want {
				t.Fatalf("query[%q] = %q, want %q", k, got, want)
			}
		}

		// Built at runtime rather than a literal map so TestValidatorAcceptsEveryDispatchedArgumentMap
		// does not treat this negative type-forwarding proof as a valid catalog call.
		badArgs := map[string]any{
			"repo_id": "repo-payments",
			"cursor":  "",
		}
		badArgs["limit"] = 12.5
		badArgs["include_dns"] = "not-a-bool"
		badRoute, err := resolveRoute("trace_repo_to_infrastructure", badArgs)
		if err != nil {
			t.Fatalf("resolveRoute(bad args) error = %v", err)
		}
		if badRoute.Query["limit"] != "12.5" || badRoute.Query["include_dns"] != "not-a-bool" {
			t.Fatalf("expected verbatim wrong-typed query forwarding, got %#v", badRoute.Query)
		}
		if _, hasCursor := badRoute.Query["cursor"]; !hasCursor {
			t.Fatalf("expected explicit empty cursor to remain forwarded for 400 validation, got %#v", badRoute.Query)
		}
	})
}

// TestCloudResourceTypesToolRegisteredAndRouted proves the #12360 catalog
// tool resolves to GET /api/v0/cloud/resource-types with its bounded filters
// and triple keyset cursor, and that count_cloud_resources forwards
// include_catalog to the summary route.
func TestCloudResourceTypesToolRegisteredAndRouted(t *testing.T) {
	t.Parallel()

	t.Run("list_cloud_resource_types routes with filters and triple cursor", func(t *testing.T) {
		t.Parallel()
		_ = requireToolDefinition(t, "list_cloud_resource_types")
		route, err := resolveRoute("list_cloud_resource_types", map[string]any{
			"provider":            "aws",
			"service_kind":        "ec2",
			"region":              "us-east-1",
			"account_id":          "123456789012",
			"management_origin":   "observed",
			"include_catalog":     true,
			"limit":               25,
			"after_provider":      "aws",
			"after_service_kind":  "ec2",
			"after_resource_type": "aws_ec2_instance",
		})
		if err != nil {
			t.Fatalf("resolveRoute(list_cloud_resource_types) error = %v", err)
		}
		if route.Method != "GET" || route.Path != "/api/v0/cloud/resource-types" {
			t.Fatalf("route = %s %s, want GET /api/v0/cloud/resource-types", route.Method, route.Path)
		}
		for k, want := range map[string]string{
			"provider":            "aws",
			"service_kind":        "ec2",
			"region":              "us-east-1",
			"account_id":          "123456789012",
			"management_origin":   "observed",
			"include_catalog":     "true",
			"limit":               "25",
			"after_provider":      "aws",
			"after_service_kind":  "ec2",
			"after_resource_type": "aws_ec2_instance",
		} {
			if got := route.Query[k]; got != want {
				t.Fatalf("query[%q] = %q, want %q", k, got, want)
			}
		}
	})

	t.Run("count_cloud_resources forwards include_catalog", func(t *testing.T) {
		t.Parallel()
		_ = requireToolDefinition(t, "count_cloud_resources")
		route, err := resolveRoute("count_cloud_resources", map[string]any{
			"group_by":        "service_kind",
			"include_catalog": true,
			"limit":           10,
		})
		if err != nil {
			t.Fatalf("resolveRoute(count_cloud_resources) error = %v", err)
		}
		if route.Method != "GET" || route.Path != "/api/v0/cloud/resources/summary" {
			t.Fatalf("route = %s %s, want GET /api/v0/cloud/resources/summary", route.Method, route.Path)
		}
		if route.Query["group_by"] != "service_kind" || route.Query["include_catalog"] != "true" || route.Query["limit"] != "10" {
			t.Fatalf("unexpected summary query: %#v", route.Query)
		}
	})
}

// stubTypesGraphQuery serves canned triple-grouped observed counts so the
// parity test exercises the real HTTP handler behind the MCP dispatch.
type stubTypesGraphQuery struct {
	rows []map[string]any
}

func (s *stubTypesGraphQuery) Run(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
	return append([]map[string]any(nil), s.rows...), nil
}

func (s *stubTypesGraphQuery) RunSingle(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	return map[string]any{}, nil
}

// TestCloudResourceTypesHTTPMCPParity proves the MCP tool and the HTTP route
// serve the same merged payload: the tool call through the MCP server must
// return the same resource_types data as a direct GET on the handler the
// dispatch targets.
func TestCloudResourceTypesHTTPMCPParity(t *testing.T) {
	t.Parallel()

	graph := &stubTypesGraphQuery{rows: []map[string]any{
		{"provider": "aws", "service_kind": "ec2", "resource_type": "aws_ec2_instance", "count": 3},
	}}
	handler := &query.InfraHandler{Neo4j: graph}
	mux := http.NewServeMux()
	handler.Mount(mux)
	s := newRouterTestServer(t, mux)

	ctx := resultshape.WithOverride(context.Background(), resultshape.Structured)
	raw := toolCall(t, s, ctx, "list_cloud_resource_types", map[string]any{"provider": "aws", "service_kind": "ec2", "limit": 3})
	var result mcpToolResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	requireOneTextAndStructured(t, result)
	structured, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	var toolEnvelope query.ResponseEnvelope
	if err := json.Unmarshal(structured, &toolEnvelope); err != nil {
		t.Fatalf("structured content is not a response envelope: %v", err)
	}
	if toolEnvelope.Error != nil {
		t.Fatalf("tool error = %#v", toolEnvelope.Error)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resource-types?provider=aws&service_kind=ec2&limit=3", nil)
	req.Header.Set("Accept", "application/eshu.envelope+json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("direct GET status = %d, body = %s", w.Code, w.Body.String())
	}
	var httpEnvelope query.ResponseEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &httpEnvelope); err != nil {
		t.Fatalf("decode direct body: %v", err)
	}
	// The MCP layer adds response_hints (fields guidance) on top of the
	// handler payload; parity covers the handler-owned fields.
	toolDataMap, ok := toolEnvelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("tool data = %T, want object", toolEnvelope.Data)
	}
	delete(toolDataMap, "response_hints")
	toolData, err := json.Marshal(toolDataMap)
	if err != nil {
		t.Fatal(err)
	}
	httpData, err := json.Marshal(httpEnvelope.Data)
	if err != nil {
		t.Fatal(err)
	}
	if string(toolData) != string(httpData) {
		t.Fatalf("MCP data differs from HTTP data:\ntool=%s\nhttp=%s", toolData, httpData)
	}
}
