// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisor

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

func parseCheckQuery(r *http.Request, isSummary bool) (cloudposture.TrustedAdvisorCheckFilter, CheckFilterSummary, string, int, int, error) {
	q := r.URL.Query()
	trimMax := func(key string) (string, error) {
		v := strings.TrimSpace(q.Get(key))
		if len(v) > 128 {
			return "", fmt.Errorf("%s exceeds maximum length of 128", key)
		}
		return v, nil
	}
	accountID, err := trimMax("account_id")
	if err != nil {
		return cloudposture.TrustedAdvisorCheckFilter{}, CheckFilterSummary{}, "", 0, 0, err
	}
	checkID, err := trimMax("check_id")
	if err != nil {
		return cloudposture.TrustedAdvisorCheckFilter{}, CheckFilterSummary{}, "", 0, 0, err
	}
	status := strings.ToUpper(strings.TrimSpace(q.Get("status")))
	if status != "" {
		if _, ok := validStatuses[status]; !ok {
			return cloudposture.TrustedAdvisorCheckFilter{}, CheckFilterSummary{}, "", 0, 0, fmt.Errorf("status must be one of ERROR, WARNING, or OK")
		}
	}
	source := strings.ToLower(strings.TrimSpace(q.Get("source")))
	if source != "" {
		if _, ok := validSources[source]; !ok {
			return cloudposture.TrustedAdvisorCheckFilter{}, CheckFilterSummary{}, "", 0, 0, fmt.Errorf("source must be one of ta_check, security_hub, rds, well_architected, compute_optimizer, cost_optimization_hub, or other")
		}
	}
	awsService, err := trimMax("aws_service")
	if err != nil {
		return cloudposture.TrustedAdvisorCheckFilter{}, CheckFilterSummary{}, "", 0, 0, err
	}
	category, err := trimMax("category")
	if err != nil {
		return cloudposture.TrustedAdvisorCheckFilter{}, CheckFilterSummary{}, "", 0, 0, err
	}

	groupBy := ""
	if isSummary {
		groupBy = strings.ToLower(strings.TrimSpace(q.Get("group_by")))
		if groupBy != "" {
			if _, ok := validGroupBy[groupBy]; !ok {
				return cloudposture.TrustedAdvisorCheckFilter{}, CheckFilterSummary{}, "", 0, 0, fmt.Errorf("group_by must be one of status, source, account_id, aws_service, or category")
			}
		}
	}
	defaultLim, maxLim := DefaultListLimit, MaxListLimit
	if isSummary {
		defaultLim, maxLim = DefaultSummaryLimit, MaxSummaryLimit
	}
	limit := defaultLim
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, perr := strconv.Atoi(raw)
		if perr != nil || parsed < 1 || parsed > maxLim {
			return cloudposture.TrustedAdvisorCheckFilter{}, CheckFilterSummary{}, "", 0, 0, fmt.Errorf("limit must be an integer between 1 and %d", maxLim)
		}
		limit = parsed
	}
	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		parsed, perr := strconv.Atoi(raw)
		if perr != nil || parsed < 0 || parsed > MaxOffset {
			return cloudposture.TrustedAdvisorCheckFilter{}, CheckFilterSummary{}, "", 0, 0, fmt.Errorf("offset must be an integer between 0 and %d", MaxOffset)
		}
		offset = parsed
	}

	f := cloudposture.TrustedAdvisorCheckFilter{
		AccountID:  accountID,
		CheckID:    checkID,
		Status:     status,
		Source:     source,
		AWSService: awsService,
		Category:   category,
		Offset:     offset,
	}
	s := CheckFilterSummary{
		AccountID:  accountID,
		CheckID:    checkID,
		Status:     status,
		Source:     source,
		AWSService: awsService,
		Category:   category,
		GroupBy:    groupBy,
	}
	return f, s, groupBy, limit, offset, nil
}

func parseResourceQuery(r *http.Request) (cloudposture.TrustedAdvisorResourceFilter, ResourceFilterSummary, int, int, error) {
	q := r.URL.Query()
	trimMax := func(key string, maxLen int) (string, error) {
		v := strings.TrimSpace(q.Get(key))
		if len(v) > maxLen {
			return "", fmt.Errorf("%s exceeds maximum length of %d", key, maxLen)
		}
		return v, nil
	}
	accountID, err := trimMax("account_id", 128)
	if err != nil {
		return cloudposture.TrustedAdvisorResourceFilter{}, ResourceFilterSummary{}, 0, 0, err
	}
	checkID, err := trimMax("check_id", 128)
	if err != nil {
		return cloudposture.TrustedAdvisorResourceFilter{}, ResourceFilterSummary{}, 0, 0, err
	}
	status := strings.ToUpper(strings.TrimSpace(q.Get("status")))
	if status != "" {
		if _, ok := validStatuses[status]; !ok {
			return cloudposture.TrustedAdvisorResourceFilter{}, ResourceFilterSummary{}, 0, 0, fmt.Errorf("status must be one of ERROR, WARNING, or OK")
		}
	}
	targetID, err := trimMax("target_resource_id", 256)
	if err != nil {
		return cloudposture.TrustedAdvisorResourceFilter{}, ResourceFilterSummary{}, 0, 0, err
	}
	resourceARN, err := trimMax("resource_arn", 512)
	if err != nil {
		return cloudposture.TrustedAdvisorResourceFilter{}, ResourceFilterSummary{}, 0, 0, err
	}
	includeExcluded := false
	if raw := strings.TrimSpace(q.Get("include_excluded")); raw != "" {
		parsed, perr := strconv.ParseBool(raw)
		if perr != nil {
			return cloudposture.TrustedAdvisorResourceFilter{}, ResourceFilterSummary{}, 0, 0, fmt.Errorf("include_excluded must be a boolean (true or false)")
		}
		includeExcluded = parsed
	}
	limit := DefaultListLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, perr := strconv.Atoi(raw)
		if perr != nil || parsed < 1 || parsed > MaxListLimit {
			return cloudposture.TrustedAdvisorResourceFilter{}, ResourceFilterSummary{}, 0, 0, fmt.Errorf("limit must be an integer between 1 and %d", MaxListLimit)
		}
		limit = parsed
	}
	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		parsed, perr := strconv.Atoi(raw)
		if perr != nil || parsed < 0 || parsed > MaxOffset {
			return cloudposture.TrustedAdvisorResourceFilter{}, ResourceFilterSummary{}, 0, 0, fmt.Errorf("offset must be an integer between 0 and %d", MaxOffset)
		}
		offset = parsed
	}

	f := cloudposture.TrustedAdvisorResourceFilter{
		AccountID:        accountID,
		CheckID:          checkID,
		Status:           status,
		TargetResourceID: targetID,
		ResourceARN:      resourceARN,
		IncludeExcluded:  includeExcluded,
	}
	s := ResourceFilterSummary{
		AccountID:        accountID,
		CheckID:          checkID,
		Status:           status,
		TargetResourceID: targetID,
		ResourceARN:      resourceARN,
		IncludeExcluded:  includeExcluded,
	}
	return f, s, limit, offset, nil
}

func grantedScopeIDs(access querycontract.RepositoryAccessFilter) []string {
	if !access.Scoped() {
		return nil
	}
	seen := make(map[string]struct{})
	for _, s := range access.RepositorySearchIDs() {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			seen[trimmed] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// mcpResourceFramingReserve leaves headroom for the enclosing MCP
// mcpToolResult wrapper (bounded text summary + resource URI/mimeType framing)
// when budgeting the JSON-string-escaped ResourceOnly payload.
const mcpResourceFramingReserve = 2048

func fitChecksBudget(resp CheckListResponse, truth *querycontract.TruthEnvelope) (CheckListResponse, *querycontract.TruthEnvelope) {
	budget := MaxResponseBytes - mcpResourceFramingReserve
	if len(resp.Checks) == 0 || estimatedMCPResourceBytes(resp, truth) < budget {
		return resp, truth
	}
	origChecks := resp.Checks
	orig := len(origChecks)
	wasExact := resp.Pagination.TotalCountAccuracy == pagination.AccuracyExact
	knownTotal := resp.Pagination.TotalCount

	var trimmedTruth *querycontract.TruthEnvelope
	if truth != nil {
		cp := *truth
		cp.Truncated = true
		cp.Omissions = append(append([]querycontract.TruthOmission(nil), truth.Omissions...), querycontract.TruthOmission{
			Section: "checks",
			Detail:  "response_byte_budget",
			Total:   orig,
		})
		trimmedTruth = &cp
	}
	buildCandidate := func(n int) CheckListResponse {
		c := resp
		c.Checks = origChecks[:n]
		c.Count = n
		c.Truncated = true
		if wasExact {
			c.Pagination = pagination.OffsetExact(n, c.Limit, c.Offset, knownTotal, true, SuggestedRollupTool)
		} else {
			c.Pagination = pagination.OffsetLowerBound(n, c.Limit, c.Offset, true, SuggestedRollupTool).WithMinTotalCount(knownTotal)
		}
		return c
	}

	lo, hi, best := 0, orig, 0
	for lo <= hi {
		mid := lo + (hi-lo)/2
		if estimatedMCPResourceBytes(buildCandidate(mid), trimmedTruth) < budget {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return buildCandidate(best), trimmedTruth
}

func fitResourcesBudget(resp ResourceListResponse, truth *querycontract.TruthEnvelope) (ResourceListResponse, *querycontract.TruthEnvelope) {
	budget := MaxResponseBytes - mcpResourceFramingReserve
	if len(resp.Resources) == 0 || estimatedMCPResourceBytes(resp, truth) < budget {
		return resp, truth
	}
	origResources := resp.Resources
	orig := len(origResources)
	wasExact := resp.Pagination.TotalCountAccuracy == pagination.AccuracyExact
	knownTotal := resp.Pagination.TotalCount

	var trimmedTruth *querycontract.TruthEnvelope
	if truth != nil {
		cp := *truth
		cp.Truncated = true
		cp.Omissions = append(append([]querycontract.TruthOmission(nil), truth.Omissions...), querycontract.TruthOmission{
			Section: "resources",
			Detail:  "response_byte_budget",
			Total:   orig,
		})
		trimmedTruth = &cp
	}
	buildCandidate := func(n int) ResourceListResponse {
		c := resp
		c.Resources = origResources[:n]
		c.Count = n
		c.Truncated = true
		if wasExact {
			c.Pagination = pagination.OffsetExact(n, c.Limit, c.Offset, knownTotal, true, SuggestedRollupTool)
		} else {
			c.Pagination = pagination.OffsetLowerBound(n, c.Limit, c.Offset, true, SuggestedRollupTool).WithMinTotalCount(knownTotal)
		}
		return c
	}

	lo, hi, best := 0, orig, 0
	for lo <= hi {
		mid := lo + (hi-lo)/2
		if estimatedMCPResourceBytes(buildCandidate(mid), trimmedTruth) < budget {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return buildCandidate(best), trimmedTruth
}

func fitCheckSummaryBudget(resp CheckSummaryResponse, truth *querycontract.TruthEnvelope) (CheckSummaryResponse, *querycontract.TruthEnvelope) {
	if len(resp.Groups) == 0 || estimatedBytes(resp, truth) < MaxSummaryResponseBytes {
		return resp, truth
	}
	origGroups := resp.Groups
	orig := len(origGroups)
	var trimmedTruth *querycontract.TruthEnvelope
	if truth != nil {
		cp := *truth
		cp.Truncated = true
		cp.Omissions = append(append([]querycontract.TruthOmission(nil), truth.Omissions...), querycontract.TruthOmission{
			Section: "groups",
			Detail:  "response_byte_budget",
			Total:   orig,
		})
		trimmedTruth = &cp
	}
	buildSummaryCandidate := func(n int) CheckSummaryResponse {
		c := resp
		c.Groups = origGroups[:n]
		c.Truncated = true
		c.NextOffset = nextAdvisorOffset(c.Offset, n, true)
		c.Pagination = pagination.OffsetLowerBound(n, c.Limit, c.Offset, true, "").WithMinTotalCount(c.Offset + orig)
		if c.NextOffset == nil {
			c.Pagination.NextArgs = nil
		}
		return c
	}
	lo, hi, best := 0, orig, 0
	for lo <= hi {
		mid := lo + (hi-lo)/2
		if estimatedBytes(buildSummaryCandidate(mid), trimmedTruth) < MaxSummaryResponseBytes {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return buildSummaryCandidate(best), trimmedTruth
}

func estimatedBytes(data any, truth *querycontract.TruthEnvelope) int {
	b, err := json.Marshal(querycontract.ResponseEnvelope{Data: data, Truth: truth})
	if err != nil {
		return MaxResponseBytes
	}
	return len(b)
}

// estimatedMCPResourceBytes measures the JSON-string-escaped byte size of the
// canonical ResponseEnvelope as embedded in MCP's ResourceOnly
// content[].resource.text field so responses fit inside the 256 KiB MCP budget.
func estimatedMCPResourceBytes(data any, truth *querycontract.TruthEnvelope) int {
	compact, err := json.Marshal(querycontract.ResponseEnvelope{Data: data, Truth: truth})
	if err != nil {
		return MaxResponseBytes
	}
	escaped, err := json.Marshal(string(compact))
	if err != nil {
		return MaxResponseBytes
	}
	return len(escaped)
}
