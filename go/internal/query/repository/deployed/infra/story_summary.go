// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"context"
	"fmt"
	"net/url"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const storySampleLimit = 10

// HasSummaryItems reports whether a BuildStorySummary payload observed at least
// one live CloudResource, TerraformStateResource, or DNSRecord.
func HasSummaryItems(summary map[string]any) bool {
	return querycontract.IntVal(summary, "total_items") > 0
}

// StorySection renders a single bounded narrative section for get_repo_story and
// get_service_story when the deployed-infrastructure summary holds at least one item.
func StorySection(summary map[string]any) map[string]any {
	if !HasSummaryItems(summary) {
		return nil
	}
	return map[string]any{
		"title": "deployed_infrastructure",
		"summary": fmt.Sprintf(
			"%d deployed infrastructure item(s) (%d cloud resource(s), %d terraform state resource(s), %d DNS record(s))",
			querycontract.IntVal(summary, "total_items"),
			querycontract.IntVal(summary, "cloud_resource_count"),
			querycontract.IntVal(summary, "terraform_state_resource_count"),
			querycontract.IntVal(summary, "dns_record_count"),
		),
	}
}

// BuildStorySummary computes a bounded deployed-infrastructure summary handle
// payload for story surfaces (`get_repo_story` and `get_service_story`), strictly
// respecting the caller's scoped grants.
func BuildStorySummary(
	ctx context.Context,
	graph querycontract.GraphQuery,
	repo RepoRef,
	access querycontract.RepositoryAccessFilter,
) (map[string]any, error) {
	if graph == nil || repo.ID == "" || access.Empty() || !access.AllowsRepositoryID(repo.ID) {
		return nil, nil
	}
	result, err := collectDeployedInfrastructure(ctx, graph, repo, Filter{
		IncludeDNS: true,
		Limit:      MaxLimit,
	}, access)
	if err != nil {
		return nil, err
	}

	cloudHandles := make([]map[string]any, 0, storySampleLimit)
	tfStateHandles := make([]map[string]any, 0, storySampleLimit)
	dnsHandles := make([]map[string]any, 0, storySampleLimit)
	for _, item := range result.Items {
		handle := map[string]any{
			"kind":            querycontract.StringVal(item, "kind"),
			"uid":             querycontract.StringVal(item, "uid"),
			"name":            querycontract.StringVal(item, "name"),
			"resource_type":   querycontract.StringVal(item, "resource_type"),
			"provider":        querycontract.StringVal(item, "provider"),
			"account_id":      querycontract.StringVal(item, "account_id"),
			"region":          querycontract.StringVal(item, "region"),
			"environment":     querycontract.StringVal(item, "environment"),
			"provenance_hops": querycontract.StringSliceMapValue(item, "provenance_hops"),
		}
		switch querycontract.StringVal(item, "kind") {
		case KindCloudResource:
			if len(cloudHandles) < storySampleLimit {
				cloudHandles = append(cloudHandles, handle)
			}
		case KindTerraformStateResource:
			if len(tfStateHandles) < storySampleLimit {
				handle["address"] = querycontract.StringVal(item, "address")
				tfStateHandles = append(tfStateHandles, handle)
			}
		case KindDNSRecord:
			if len(dnsHandles) < storySampleLimit {
				handle["record_name"] = querycontract.StringVal(item, "record_name")
				handle["record_type"] = querycontract.StringVal(item, "record_type")
				dnsHandles = append(dnsHandles, handle)
			}
		}
	}

	out := querycontract.CopyMap(result.Summary)
	if out == nil {
		out = map[string]any{}
	}
	out["repository_id"] = repo.ID
	out["drilldown_path"] = "/api/v0/repositories/" + url.PathEscape(repo.ID) + "/deployed-infrastructure"
	out["drilldown_tool"] = "trace_repo_to_infrastructure"
	if len(cloudHandles) > 0 {
		out["cloud_resources"] = cloudHandles
	}
	if len(tfStateHandles) > 0 {
		out["terraform_state_resources"] = tfStateHandles
	}
	if len(dnsHandles) > 0 {
		out["dns_records"] = dnsHandles
	}
	return out, nil
}
