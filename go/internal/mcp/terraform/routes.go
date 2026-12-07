// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraformtools

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	routecontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

// Route selects the internal HTTP request for list_terraform_providers and
// list_terraform_modules without executing it. Present non-empty argument values
// are forwarded verbatim so wrong-typed or non-integral filters fail loudly
// with HTTP 400 instead of being silently dropped or truncated.
func Route(toolName string, args routecontract.Arguments) (routecontract.Request, bool) {
	switch toolName {
	case ProvidersToolName:
		q := make(map[string]string)
		for _, key := range []string{
			"provider_source",
			"repo_id",
			"source_kind",
			"version_below",
			"major_below",
			"group_by",
			"limit",
			"cursor",
		} {
			setQueryArg(q, key, args)
		}
		return routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/terraform/providers",
			Query:  q,
		}, true
	case ModulesToolName:
		q := make(map[string]string)
		for _, key := range []string{
			"source",
			"source_kind",
			"version_below",
			"repo_id",
			"group_by",
			"limit",
			"cursor",
		} {
			setQueryArg(q, key, args)
		}
		return routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/terraform/modules",
			Query:  q,
		}, true
	default:
		return routecontract.Request{}, false
	}
}

func setQueryArg(q map[string]string, key string, args routecontract.Arguments) {
	raw, present := args[key]
	if !present || raw == nil {
		return
	}
	switch v := raw.(type) {
	case string:
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			q[key] = trimmed
		}
	case int:
		q[key] = strconv.Itoa(v)
	case int64:
		q[key] = strconv.FormatInt(v, 10)
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			q[key] = fmt.Sprint(v)
			return
		}
		q[key] = strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			q[key] = fmt.Sprint(v)
			return
		}
		q[key] = strconv.FormatFloat(f, 'f', -1, 32)
	default:
		if s := strings.TrimSpace(fmt.Sprint(raw)); s != "" {
			q[key] = s
		}
	}
}
