// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"testing"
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
