// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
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
	case "list_cloud_resource_types":
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/cloud/resource-types",
			Query:  cloudResourceTypesQuery(args),
		}, true
	case "list_cloud_resource_relationships":
		id := str(args, "id")
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/cloud/resources/" + url.PathEscape(id) + "/relationships",
			Query:  cloudResourceRelationshipsQuery(args),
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
		"project_id",
		"subscription_id",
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
	for _, key := range []string{"attributes", "attribute_prefix"} {
		if encoded := encodeJSONObjectQueryParam(args, key); encoded != "" {
			query[key] = encoded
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
		"project_id",
		"subscription_id",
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
	for _, key := range []string{"attributes", "attribute_prefix"} {
		if encoded := encodeJSONObjectQueryParam(args, key); encoded != "" {
			query[key] = encoded
		}
	}
	if raw, ok := args["include_catalog"]; ok && raw != nil {
		query["include_catalog"] = formatRawQueryParam(raw)
	}
	if limit := intOr(args, "limit", 100); limit > 0 {
		query["limit"] = strconv.Itoa(limit)
	}
	if raw, ok := args["offset"]; ok && raw != nil {
		query["offset"] = formatRawQueryParam(raw)
	}
	return query
}

// cloudResourceTypesQuery forwards the bounded, non-sensitive supported-type
// catalog filters to GET /api/v0/cloud/resource-types.
func cloudResourceTypesQuery(args map[string]any) map[string]string {
	query := map[string]string{}
	for _, key := range []string{
		"provider",
		"service_kind",
		"region",
		"account_id",
		"project_id",
		"subscription_id",
		"management_origin",
		"after_provider",
		"after_service_kind",
		"after_resource_type",
	} {
		if value := str(args, key); value != "" {
			query[key] = value
		}
	}
	if raw, ok := args["include_catalog"]; ok && raw != nil {
		query["include_catalog"] = formatRawQueryParam(raw)
	}
	if limit := intOr(args, "limit", 100); limit > 0 {
		query["limit"] = strconv.Itoa(limit)
	}
	return query
}

func cloudResourceRelationshipsQuery(args map[string]any) map[string]string {
	query := map[string]string{}
	for _, key := range []string{
		"direction",
		"relationship_type",
		"target_type",
		"account_id",
		"cursor",
	} {
		if value := str(args, key); value != "" {
			query[key] = value
		}
	}
	if raw, ok := args["limit"]; ok && raw != nil {
		query["limit"] = formatRawQueryParam(raw)
	} else {
		query["limit"] = "50"
	}
	return query
}

func encodeJSONObjectQueryParam(args map[string]any, key string) string {
	raw, present := args[key]
	if !present || raw == nil {
		return ""
	}
	if s, ok := raw.(string); ok {
		return s
	}
	if m, ok := raw.(map[string]any); ok && len(m) == 0 {
		return ""
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return ""
	}
	return string(encoded)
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
		"resource_type",
		"region",
		"q",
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
// GET /api/v0/cloud/dns-records, failing closed on wrong-typed optional filters
// or non-integer/out-of-range limits instead of silently dropping them.
func cloudDNSRecordsRoute(toolName string, args map[string]any) (*routecontract.Request, bool, error) {
	if toolName != "list_dns_records" {
		return nil, false, nil
	}
	query, err := cloudDNSRecordsQuery(args)
	if err != nil {
		return nil, true, err
	}
	return &routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/cloud/dns-records",
		Query:  query,
	}, true, nil
}

func cloudDNSRecordsQuery(args map[string]any) (map[string]string, error) {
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
		raw, present := args[key]
		if !present {
			continue
		}
		value, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%s must be a string", key)
		}
		if value != "" {
			query[key] = value
		}
	}
	if rawLimit, present := args["limit"]; present {
		limit, err := parseBoundedIntArg(rawLimit, "limit", 1, 200)
		if err != nil {
			return nil, err
		}
		query["limit"] = strconv.Itoa(limit)
	} else {
		query["limit"] = "50"
	}
	return query, nil
}

func parseBoundedIntArg(raw any, name string, minVal, maxVal int) (int, error) {
	var parsed int
	switch v := raw.(type) {
	case int:
		parsed = v
	case int64:
		parsed = int(v)
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) {
			return 0, fmt.Errorf("%s must be an integer between %d and %d", name, minVal, maxVal)
		}
		if v < float64(minVal) || v > float64(maxVal) {
			return 0, fmt.Errorf("%s must be an integer between %d and %d", name, minVal, maxVal)
		}
		parsed = int(v)
	default:
		return 0, fmt.Errorf("%s must be an integer between %d and %d", name, minVal, maxVal)
	}
	if parsed < minVal || parsed > maxVal {
		return 0, fmt.Errorf("%s must be an integer between %d and %d", name, minVal, maxVal)
	}
	return parsed, nil
}
