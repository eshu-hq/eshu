// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraformtools

import (
	"strconv"
	"strings"

	routecontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

// Route selects the internal HTTP request for list_terraform_providers and
// list_terraform_modules without executing it.
func Route(toolName string, args routecontract.Arguments) (routecontract.Request, bool) {
	switch toolName {
	case ProvidersToolName:
		q := make(map[string]string)
		setQueryString(q, "provider_source", args.String("provider_source"))
		setQueryString(q, "repo_id", args.String("repo_id"))
		setQueryString(q, "source_kind", args.String("source_kind"))
		setQueryString(q, "version_below", args.String("version_below"))
		setQueryOptionalInt(q, "major_below", args)
		setQueryString(q, "group_by", args.String("group_by"))
		setQueryOptionalInt(q, "limit", args)
		setQueryString(q, "cursor", args.String("cursor"))
		return routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/terraform/providers",
			Query:  q,
		}, true
	case ModulesToolName:
		q := make(map[string]string)
		setQueryString(q, "source", args.String("source"))
		setQueryString(q, "source_kind", args.String("source_kind"))
		setQueryString(q, "version_below", args.String("version_below"))
		setQueryString(q, "repo_id", args.String("repo_id"))
		setQueryString(q, "group_by", args.String("group_by"))
		setQueryOptionalInt(q, "limit", args)
		setQueryString(q, "cursor", args.String("cursor"))
		return routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/terraform/modules",
			Query:  q,
		}, true
	default:
		return routecontract.Request{}, false
	}
}

func setQueryString(q map[string]string, key, value string) {
	if trimmed := strings.TrimSpace(value); trimmed != "" {
		q[key] = trimmed
	}
}

func setQueryOptionalInt(q map[string]string, key string, args routecontract.Arguments) {
	if _, present := args[key]; !present {
		return
	}
	if v, ok := args.OptionalFloat(key); ok {
		q[key] = strconv.Itoa(int(v))
	}
}
