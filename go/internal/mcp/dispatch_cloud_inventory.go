// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

// cloudInventoryRoute maps the canonical cloud inventory readback tool to its
// internal GET route. It forwards only the bounded, non-sensitive filter
// parameters; the handler validates provider and management_origin against
// closed sets and gates the capability by runtime profile.
func cloudInventoryRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	switch toolName {
	case "list_cloud_resource_inventory":
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/cloud/inventory",
			Query:  cloudInventoryQuery(args),
		}, true
	case "list_cloud_resources":
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/cloud/resources",
			Query:  cloudResourcesQuery(args),
		}, true
	case "count_cloud_resources":
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/cloud/resources/summary",
			Query:  cloudResourcesSummaryQuery(args),
		}, true
	default:
		return nil, false
	}
}

func cloudResourcesQuery(args map[string]any) map[string]string {
	query := map[string]string{}
	for _, key := range []string{
		"provider",
		"resource_type",
		"region",
		"account_id",
		"service_kind",
		"state",
		"management_origin",
		"owning_repo_id",
		"q",
		"after_resource_type",
		"after_id",
	} {
		if value := str(args, key); value != "" {
			query[key] = value
		}
	}
	if limit := intOr(args, "limit", 50); limit > 0 {
		query["limit"] = strconv.Itoa(limit)
	}
	return query
}

func cloudResourcesSummaryQuery(args map[string]any) map[string]string {
	query := map[string]string{}
	if groupBy := str(args, "group_by"); groupBy != "" {
		query["group_by"] = groupBy
	} else {
		query["group_by"] = "resource_type"
	}
	for _, key := range []string{
		"provider",
		"resource_type",
		"region",
		"account_id",
		"service_kind",
		"state",
		"management_origin",
		"owning_repo_id",
		"q",
	} {
		if value := str(args, key); value != "" {
			query[key] = value
		}
	}
	if limit := intOr(args, "limit", 100); limit > 0 {
		query["limit"] = strconv.Itoa(limit)
	}
	return query
}

func cloudInventoryQuery(args map[string]any) map[string]string {
	query := map[string]string{}
	for _, key := range []string{
		"provider",
		"scope_id",
		"account_id",
		"project_id",
		"subscription_id",
		"management_origin",
		"cursor",
	} {
		if value := str(args, key); value != "" {
			query[key] = value
		}
	}
	if limit := intOr(args, "limit", 50); limit > 0 {
		query["limit"] = strconv.Itoa(limit)
	}
	return query
}

// cloudDNSRecordsRoute maps the multi-cloud DNS record readback tool to
// GET /api/v0/cloud/dns-records.
func cloudDNSRecordsRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	if toolName != "list_dns_records" {
		return nil, false
	}
	return &routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/cloud/dns-records",
		Query:  cloudDNSRecordsQuery(args),
	}, true
}

func cloudDNSRecordsQuery(args map[string]any) map[string]string {
	query := map[string]string{}
	for _, key := range []string{
		"provider",
		"account_id",
		"hosted_zone_id",
		"hosted_zone_name",
		"record_name",
		"record_type",
		"target",
		"owning_repo_id",
		"cursor",
	} {
		if value := str(args, key); value != "" {
			query[key] = value
		}
	}
	if limit := intOr(args, "limit", 50); limit > 0 {
		query["limit"] = strconv.Itoa(limit)
	}
	return query
}
