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
		})
		if err != nil {
			t.Fatalf("resolveRoute(count_cloud_resources) error = %v", err)
		}
		if route.Method != "GET" || route.Path != "/api/v0/cloud/resources/summary" {
			t.Fatalf("route = %s %s, want GET /api/v0/cloud/resources/summary", route.Method, route.Path)
		}
		if route.Query["group_by"] != "management_origin" || route.Query["provider"] != "aws" ||
			route.Query["region"] != "us-east-1" || route.Query["management_origin"] != "observed" ||
			route.Query["limit"] != "50" {
			t.Fatalf("unexpected summary query: %#v", route.Query)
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
}
