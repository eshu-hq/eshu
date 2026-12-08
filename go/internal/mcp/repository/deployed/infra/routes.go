// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"

	routecontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

var filterQueryKeys = []string{
	"provider",
	"account_id",
	"region",
	"resource_type",
	"environment",
	"include_dns",
	"limit",
	"cursor",
}

// Route maps trace_repo_to_infrastructure to
// GET /api/v0/repositories/{repo_id}/deployed-infrastructure, forwarding every
// present filter argument verbatim so invalid types/bounds fail loudly at the
// HTTP handler rather than being silently dropped.
func Route(toolName string, args routecontract.Arguments) (routecontract.Request, bool) {
	if toolName != ToolName {
		return routecontract.Request{}, false
	}
	var repoID string
	if rawRepoID, present := args["repo_id"]; present && rawRepoID != nil {
		repoID = formatArgVerbatim(rawRepoID)
	}
	query := make(map[string]string, len(filterQueryKeys))
	for _, key := range filterQueryKeys {
		raw, present := args[key]
		if !present || raw == nil {
			continue
		}
		query[key] = formatArgVerbatim(raw)
	}
	return routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/repositories/" + url.PathEscape(repoID) + "/deployed-infrastructure",
		Query:  query,
	}, true
}

func formatArgVerbatim(raw any) string {
	switch v := raw.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32)
	default:
		if encoded, err := json.Marshal(v); err == nil {
			return string(encoded)
		}
		return fmt.Sprint(v)
	}
}
