// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securitytools

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	routecontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

var filterQueryKeys = []string{
	"account",
	"environment",
	"min_factors",
	"severity",
	"limit",
	"offset",
}

// Route maps list_toxic_exposure_combinations to
// GET /api/v0/security/toxic-combinations, forwarding every present non-nil
// filter argument verbatim so invalid types/bounds fail loudly at HTTP.
func Route(toolName string, args routecontract.Arguments) (routecontract.Request, bool) {
	if toolName != ToolName {
		return routecontract.Request{}, false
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
		Path:   "/api/v0/security/toxic-combinations",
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
		if !math.IsNaN(v) && !math.IsInf(v, 0) && v == math.Trunc(v) {
			return strconv.FormatInt(int64(v), 10)
		}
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
