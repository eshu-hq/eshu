// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package posture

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

type parsedQuery struct {
	Filter  cloudposture.PostureFilter
	Summary FilterSummary
	GroupBy string
	Limit   int
	Offset  int
}

func parseQuery(r *http.Request, isSummary bool) (parsedQuery, error) {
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
		return parsedQuery{}, err
	}
	envRaw, err := trimMax("env")
	if err != nil {
		return parsedQuery{}, err
	}
	env := ""
	if envRaw != "" {
		switch strings.ToUpper(envRaw) {
		case "PROD", "PRODUCTION":
			env = cloudposture.AccountEnvProd
		case "NON-PROD", "NONPROD", "NON_PROD":
			env = cloudposture.AccountEnvNonProd
		case "UNKNOWN":
			env = cloudposture.AccountEnvUnknown
		default:
			return parsedQuery{}, fmt.Errorf("env must be one of PROD, NON-PROD, or UNKNOWN")
		}
	}
	region, err := trimMax("region")
	if err != nil {
		return parsedQuery{}, err
	}
	resourceType, err := trimMax("resource_type")
	if err != nil {
		return parsedQuery{}, err
	}
	platform, err := trimMax("platform")
	if err != nil {
		return parsedQuery{}, err
	}
	exposureTier, err := trimMax("exposure_tier")
	if err != nil {
		return parsedQuery{}, err
	}
	imageDigest, err := trimMax("image_digest")
	if err != nil {
		return parsedQuery{}, err
	}
	scanStatus := strings.ToUpper(strings.TrimSpace(q.Get("scan_status")))
	if scanStatus != "" {
		if _, ok := validScanStatuses[scanStatus]; !ok {
			return parsedQuery{}, fmt.Errorf("scan_status must be one of ACTIVE, INACTIVE, UNSUPPORTED, SUSPENDED, TRUNCATED, or UNKNOWN")
		}
	}
	eolOnly, err := parseOptionalBool(q.Get("eol_only"), "eol_only")
	if err != nil {
		return parsedQuery{}, err
	}
	hasExploit, err := parseOptionalBool(q.Get("has_public_exploit"), "has_public_exploit")
	if err != nil {
		return parsedQuery{}, err
	}
	fixAvail, err := parseOptionalBool(q.Get("fix_available"), "fix_available")
	if err != nil {
		return parsedQuery{}, err
	}

	groupBy := ""
	if isSummary {
		groupBy = strings.ToLower(strings.TrimSpace(q.Get("group_by")))
		if groupBy != "" {
			if _, ok := validGroupBy[groupBy]; !ok {
				return parsedQuery{}, fmt.Errorf("group_by must be one of platform, account_id, env, resource_type, exposure_tier, or eol_status")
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
			return parsedQuery{}, fmt.Errorf("limit must be an integer between 1 and %d", maxLim)
		}
		limit = parsed
	}
	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		parsed, perr := strconv.Atoi(raw)
		if perr != nil || parsed < 0 || parsed > MaxOffset {
			return parsedQuery{}, fmt.Errorf("offset must be an integer between 0 and %d", MaxOffset)
		}
		offset = parsed
	}

	eolOnlyVal := eolOnly != nil && *eolOnly
	filter := cloudposture.PostureFilter{
		AccountID:        accountID,
		Environment:      env,
		Region:           region,
		ResourceType:     resourceType,
		Platform:         platform,
		EOLOnly:          eolOnlyVal,
		ImageDigest:      imageDigest,
		ExposureTier:     exposureTier,
		HasPublicExploit: hasExploit,
		FixAvailable:     fixAvail,
		ScanStatus:       scanStatus,
		Limit:            limit,
		Offset:           offset,
	}
	return parsedQuery{
		Filter:  filter,
		GroupBy: groupBy,
		Limit:   limit,
		Offset:  offset,
		Summary: FilterSummary{
			AccountID:        accountID,
			Environment:      env,
			Region:           region,
			ResourceType:     resourceType,
			Platform:         platform,
			EOLOnly:          eolOnlyVal,
			ExposureTier:     exposureTier,
			HasPublicExploit: hasExploit,
			FixAvailable:     fixAvail,
			ImageDigest:      imageDigest,
			ScanStatus:       scanStatus,
			GroupBy:          groupBy,
		},
	}, nil
}

func parseOptionalBool(raw, name string) (*bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	val, err := strconv.ParseBool(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%s must be a boolean (true or false)", name)
	}
	return &val, nil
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

func fitListBudget(resp ListResponse, truth *querycontract.TruthEnvelope) (ListResponse, *querycontract.TruthEnvelope) {
	budget := MaxResponseBytes - mcpResourceFramingReserve
	if len(resp.Items) == 0 || estimatedMCPResourceBytes(resp, truth) < budget {
		return resp, truth
	}
	origItems := resp.Items
	origCount := len(origItems)
	wasExact := resp.Pagination.TotalCountAccuracy == pagination.AccuracyExact
	knownTotal := resp.Pagination.TotalCount

	var trimmedTruth *querycontract.TruthEnvelope
	if truth != nil {
		cp := *truth
		cp.Truncated = true
		cp.Omissions = append(append([]querycontract.TruthOmission(nil), truth.Omissions...), querycontract.TruthOmission{
			Section: "items",
			Detail:  "response_byte_budget",
			Total:   origCount,
		})
		trimmedTruth = &cp
	}
	buildCandidate := func(n int) ListResponse {
		c := resp
		c.Items = origItems[:n]
		c.Count = n
		c.Truncated = true
		if wasExact {
			c.Pagination = pagination.OffsetExact(n, c.Limit, c.Offset, knownTotal, true, SuggestedRollupTool)
		} else {
			c.Pagination = pagination.OffsetLowerBound(n, c.Limit, c.Offset, true, SuggestedRollupTool).WithMinTotalCount(knownTotal)
		}
		return c
	}

	lo, hi, best := 0, origCount, 0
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

func fitSummaryBudget(resp SummaryResponse, truth *querycontract.TruthEnvelope) (SummaryResponse, *querycontract.TruthEnvelope) {
	if len(resp.Groups) == 0 || estimatedBytes(resp, truth) < MaxSummaryResponseBytes {
		return resp, truth
	}
	origGroups := resp.Groups
	origCount := len(origGroups)
	var trimmedTruth *querycontract.TruthEnvelope
	if truth != nil {
		cp := *truth
		cp.Truncated = true
		cp.Omissions = append(append([]querycontract.TruthOmission(nil), truth.Omissions...), querycontract.TruthOmission{
			Section: "groups",
			Detail:  "response_byte_budget",
			Total:   origCount,
		})
		trimmedTruth = &cp
	}
	buildSummaryCandidate := func(n int) SummaryResponse {
		c := resp
		c.Groups = origGroups[:n]
		c.Truncated = true
		c.NextOffset = nextPostureOffset(c.Offset, n, true)
		c.Pagination = pagination.OffsetLowerBound(n, c.Limit, c.Offset, true, "").WithMinTotalCount(c.Offset + origCount)
		if c.NextOffset == nil {
			c.Pagination.NextArgs = nil
		}
		return c
	}
	lo, hi, best := 0, origCount, 0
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
