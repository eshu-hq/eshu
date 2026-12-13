// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"fmt"
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

// ssmHostInventoryRoute maps the SSM host inventory list and summary tools to
// their internal GET routes. It forwards only the bounded, non-sensitive
// filter parameters; the handler validates status/group_by against closed sets
// and gates the capabilities by runtime profile.
func ssmHostInventoryRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	switch toolName {
	case "list_ssm_host_inventory":
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/cloud/ssm-host-inventory",
			Query:  ssmHostInventoryQuery(args, false),
		}, true
	case "count_ssm_host_inventory":
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/cloud/ssm-host-inventory/summary",
			Query:  ssmHostInventoryQuery(args, true),
		}, true
	default:
		return nil, false
	}
}

func ssmHostInventoryQuery(args map[string]any, isSummary bool) map[string]string {
	query := map[string]string{}
	keys := []string{
		"instance_id",
		"account_id",
		"region",
		"status",
		"platform_name",
		"platform_version",
	}
	if isSummary {
		keys = append(keys, "group_by")
	} else {
		keys = append(keys, "cursor")
	}
	for _, key := range keys {
		if value := str(args, key); value != "" {
			query[key] = value
		}
	}
	if raw, ok := args["eol_only"]; ok && raw != nil {
		query["eol_only"] = formatRawQueryParam(raw)
	}
	if raw, ok := args["limit"]; ok && raw != nil {
		query["limit"] = formatRawQueryParam(raw)
	} else {
		defaultLimit := 10
		if isSummary {
			defaultLimit = 50
		}
		query["limit"] = strconv.Itoa(defaultLimit)
	}
	if isSummary {
		if raw, ok := args["offset"]; ok && raw != nil {
			query["offset"] = formatRawQueryParam(raw)
		}
	}
	return query
}

func formatRawQueryParam(raw any) string {
	switch v := raw.(type) {
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		if float64(int64(v)) == v {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprint(raw)
	}
}
