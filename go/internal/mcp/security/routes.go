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

var (
	filterQueryKeys = []string{
		"account",
		"environment",
		"min_factors",
		"severity",
		"limit",
		"offset",
	}
	computePostureSummaryKeys = []string{
		"account_id", "env", "region", "resource_type", "platform",
		"eol_only", "exposure_tier", "has_public_exploit", "fix_available",
		"image_digest", "scan_status", "group_by", "limit", "offset",
	}
	computePostureListKeys = []string{
		"account_id", "env", "region", "resource_type", "platform",
		"eol_only", "exposure_tier", "has_public_exploit", "fix_available",
		"image_digest", "scan_status", "limit", "offset",
	}
	remediationProgressKeys = []string{
		"account_id", "region", "resource_type", "cve_id", "project_key",
		"baseline_date", "baseline_window_days", "current_date",
		"limit", "max_deltas", "max_tickets", "section", "offset",
	}
	trustedAdvisorSummaryKeys = []string{
		"account_id", "check_id", "status", "source", "aws_service",
		"category", "group_by", "limit", "offset",
	}
	trustedAdvisorChecksKeys = []string{
		"account_id", "check_id", "status", "source", "aws_service",
		"category", "limit", "offset",
	}
	sgRulesKeys = []string{
		"account_id", "region", "vpc_id", "security_group_id", "security_group_name",
		"direction", "protocol", "port", "peer_kind", "public_only", "is_public",
		"exposure_class", "cidr_scope", "limit", "offset", "cursor",
	}
	trustedAdvisorResourcesKeys = []string{
		"account_id", "check_id", "status", "target_resource_id",
		"resource_arn", "include_excluded", "limit", "offset",
	}
)

type routeSpec struct {
	path string
	keys []string
}

var securityRoutes = map[string]routeSpec{
	ToolName:                        {path: "/api/v0/security/toxic-combinations", keys: filterQueryKeys},
	ToolCountComputePosture:         {path: "/api/v0/security/compute-posture/summary", keys: computePostureSummaryKeys},
	ToolListComputePosture:          {path: "/api/v0/security/compute-posture", keys: computePostureListKeys},
	ToolGetRemediationProgress:      {path: "/api/v0/security/remediation/progress", keys: remediationProgressKeys},
	ToolCountTrustedAdvisorChecks:   {path: "/api/v0/security/trusted-advisor/checks/summary", keys: trustedAdvisorSummaryKeys},
	ToolListTrustedAdvisorChecks:    {path: "/api/v0/security/trusted-advisor/checks", keys: trustedAdvisorChecksKeys},
	ToolListTrustedAdvisorResources: {path: "/api/v0/security/trusted-advisor/resources", keys: trustedAdvisorResourcesKeys},
	ToolListSecurityGroupRules:      {path: "/api/v0/cloud/security-groups/rules", keys: sgRulesKeys},
}

// Route maps security MCP tools to their internal GET routes, forwarding every
// present non-nil filter argument verbatim so invalid types/bounds fail loudly
// at HTTP.
func Route(toolName string, args routecontract.Arguments) (routecontract.Request, bool) {
	spec, ok := securityRoutes[toolName]
	if !ok {
		return routecontract.Request{}, false
	}
	query := make(map[string]string, len(spec.keys))
	for _, key := range spec.keys {
		raw, present := args[key]
		if !present || raw == nil {
			continue
		}
		query[key] = formatArgVerbatim(raw)
	}
	return routecontract.Request{
		Method: "GET",
		Path:   spec.path,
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
