// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func investigationPacketRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	switch toolName {
	case "export_supply_chain_impact_packet":
		q := investigationPacketQuery(args,
			"finding_id", "advisory_id", "cve_id", "package_id", "repository_id",
			"subject_digest", "image_ref", "workload_id", "service_id")
		if raw, ok := args["offset"]; ok && raw != nil {
			q["offset"] = formatRawQueryParam(raw)
		}
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/investigations/supply-chain/impact/packet",
			Query:  q,
		}, true
	case "export_deployable_unit_packet":
		q := investigationPacketQuery(args, "scope_id", "generation_id", "repository_id", "repo_id")
		if raw, ok := args["limit"]; ok && raw != nil {
			q["limit"] = strconv.Itoa(intOr(args, "limit", 0))
		}
		if raw, ok := args["offset"]; ok && raw != nil {
			q["offset"] = strconv.Itoa(intOr(args, "offset", 0))
		}
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/investigations/deployable-unit/packet",
			Query:  q,
		}, true
	case "export_cloud_runtime_drift_packet":
		q := investigationPacketQuery(args,
			"scope_id", "account_id", "project_id", "subscription_id",
			"provider", "cloud_resource_uid")
		if raw, ok := args["limit"]; ok && raw != nil {
			q["limit"] = formatRawQueryParam(raw)
		}
		if raw, ok := args["offset"]; ok && raw != nil {
			q["offset"] = formatRawQueryParam(raw)
		}
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/investigations/drift/packet",
			Query:  q,
		}, true
	default:
		return nil, false
	}
}

func applyGraphSummaryOffset(toolName string, args map[string]any, route *routecontract.Request) {
	if toolName != "get_graph_summary_packet" || route == nil {
		return
	}
	raw, ok := args["offset"]
	if !ok || raw == nil {
		return
	}
	body, ok := route.Body.(map[string]any)
	if !ok {
		return
	}
	if v, isFloat := raw.(float64); isFloat && float64(int(v)) == v {
		body["offset"] = int(v)
		return
	}
	body["offset"] = raw
}

func investigationPacketQuery(args map[string]any, stringKeys ...string) map[string]string {
	q := make(map[string]string, len(stringKeys)+1)
	for _, key := range stringKeys {
		q[key] = str(args, key)
	}
	if raw, ok := args["max_source_facts"]; ok && raw != nil {
		q["max_source_facts"] = strconv.Itoa(intOr(args, "max_source_facts", 0))
	}
	return q
}
