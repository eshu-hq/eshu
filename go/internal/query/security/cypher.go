// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

var validSeverities = map[string]struct{}{
	"critical": {},
	"high":     {},
	"medium":   {},
	"low":      {},
}

var allSeveritiesOrdered = []string{"critical", "high", "medium", "low"}

type parsedQuery struct {
	Filters Filters
	Limit   int
	Offset  int
}

func parseQueryParams(r *http.Request) (parsedQuery, error) {
	q := r.URL.Query()
	out := parsedQuery{
		Limit:  DefaultLimit,
		Offset: 0,
	}

	account := strings.TrimSpace(q.Get("account"))
	if err := validateTextFilter("account", account); err != nil {
		return parsedQuery{}, err
	}
	out.Filters.Account = account

	environment := strings.TrimSpace(q.Get("environment"))
	if err := validateTextFilter("environment", environment); err != nil {
		return parsedQuery{}, err
	}
	out.Filters.Environment = environment

	if q.Has("severity") {
		sev := strings.ToLower(strings.TrimSpace(q.Get("severity")))
		if _, ok := validSeverities[sev]; !ok {
			return parsedQuery{}, fmt.Errorf("severity must be one of: critical, high, medium, low")
		}
		out.Filters.Severity = sev
	}

	if q.Has("min_factors") {
		raw := strings.TrimSpace(q.Get("min_factors"))
		val, err := strconv.Atoi(raw)
		if err != nil || val < MinFactorsMin || val > MinFactorsMax {
			return parsedQuery{}, fmt.Errorf("min_factors must be an integer between %d and %d", MinFactorsMin, MinFactorsMax)
		}
		out.Filters.MinFactors = &val
	}

	if q.Has("limit") {
		raw := strings.TrimSpace(q.Get("limit"))
		val, err := strconv.Atoi(raw)
		if err != nil || val < 1 || val > MaxLimit {
			return parsedQuery{}, fmt.Errorf("limit must be an integer between 1 and %d", MaxLimit)
		}
		out.Limit = val
	}

	if q.Has("offset") {
		raw := strings.TrimSpace(q.Get("offset"))
		val, err := strconv.Atoi(raw)
		if err != nil || val < 0 || val > maxOffset {
			return parsedQuery{}, fmt.Errorf("offset must be an integer between 0 and %d", maxOffset)
		}
		out.Offset = val
	}

	if q.Has("group_by_host") {
		raw := strings.ToLower(strings.TrimSpace(q.Get("group_by_host")))
		if raw != "true" && raw != "false" {
			return parsedQuery{}, fmt.Errorf("group_by_host must be true or false")
		}
		out.Filters.GroupByHost = raw == "true"
	}

	return out, nil
}

func validateTextFilter(name, value string) error {
	if len(value) > maxFilterValueLength {
		return fmt.Errorf("%s must not exceed %d characters", name, maxFilterValueLength)
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] == 0x7f {
			return fmt.Errorf("%s contains invalid control characters", name)
		}
	}
	return nil
}

// buildToxicCombinationPredicates selects a strictly indexed
// :ToxicCombinationFinding anchor in priority order:
//  1. f.scope_id IN $allowed_scope_ids when access.Scoped()
//  2. f.account_id = $account when filtering by account
//  3. f.severity IN $severities across the closed severity vocabulary
func buildToxicCombinationPredicates(access querycontract.RepositoryAccessFilter, pq parsedQuery) ([]string, map[string]any) {
	params := map[string]any{}

	var predicates []string
	switch {
	case access.Scoped():
		grantIDs := ownership.GrantIDs(access)
		if grantIDs == nil {
			grantIDs = []string{}
		}
		params["allowed_scope_ids"] = grantIDs
		predicates = append(predicates, "f.scope_id IN $allowed_scope_ids")
		if pq.Filters.Account != "" {
			params["account"] = pq.Filters.Account
			predicates = append(predicates, "f.account_id = $account")
		}
		if pq.Filters.Severity != "" {
			params["severity"] = pq.Filters.Severity
			predicates = append(predicates, "f.severity = $severity")
		}
	case pq.Filters.Account != "":
		params["account"] = pq.Filters.Account
		predicates = append(predicates, "f.account_id = $account")
		if pq.Filters.Severity != "" {
			params["severity"] = pq.Filters.Severity
			predicates = append(predicates, "f.severity = $severity")
		}
	default:
		sevs := allSeveritiesOrdered
		if pq.Filters.Severity != "" {
			sevs = []string{pq.Filters.Severity}
		}
		params["severities"] = sevs
		predicates = append(predicates, "f.severity IN $severities")
	}

	if pq.Filters.Environment != "" {
		params["environment"] = pq.Filters.Environment
		predicates = append(predicates, "f.environment = $environment")
	}
	if pq.Filters.MinFactors != nil {
		params["min_factors"] = *pq.Filters.MinFactors
		predicates = append(predicates, "f.factor_count >= $min_factors")
	}
	return predicates, params
}

// buildToxicCombinationsQuery builds the bounded page query for
// :ToxicCombinationFinding nodes using buildToxicCombinationPredicates.
func buildToxicCombinationsQuery(access querycontract.RepositoryAccessFilter, pq parsedQuery) (string, map[string]any) {
	predicates, params := buildToxicCombinationPredicates(access, pq)
	params["offset"] = pq.Offset
	params["limit_plus_one"] = pq.Limit + 1

	cypher := `MATCH (f:ToxicCombinationFinding)
WHERE ` + strings.Join(predicates, "\n  AND ") + `
RETURN f.uid AS uid,
       f.rule_id AS rule_id,
       f.title AS title,
       f.severity AS severity,
       f.risk_score AS risk_score,
       f.factor_count AS factor_count,
       f.factors_json AS factors_json,
       f.evidence_ids AS evidence_ids,
       f.omitted_collectors AS omitted_collectors,
       f.host_uid AS host_uid,
       f.host_arn AS host_arn,
       f.host_resource_id AS host_resource_id,
       f.host_name AS host_name,
       f.account_id AS account_id,
       f.region AS region,
       f.environment AS environment
ORDER BY f.risk_score DESC, f.factor_count DESC, f.uid ASC
SKIP $offset
LIMIT $limit_plus_one`

	return cypher, params
}

// buildToxicCombinationsCountQuery counts every matching
// :ToxicCombinationFinding node using the exact same indexed predicates as
// buildToxicCombinationsQuery.
func buildToxicCombinationsCountQuery(access querycontract.RepositoryAccessFilter, pq parsedQuery) (string, map[string]any) {
	predicates, params := buildToxicCombinationPredicates(access, pq)
	cypher := "MATCH (f:ToxicCombinationFinding)\nWHERE " +
		strings.Join(predicates, "\n  AND ") +
		"\nRETURN count(f) AS total"
	return cypher, params
}

func extractCypherCount(rows []map[string]any) (int, bool) {
	if len(rows) == 0 {
		return 0, false
	}
	raw, ok := rows[0]["total"]
	if !ok || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case int32:
		return int(v), true
	case float64:
		return int(v), true
	case float32:
		return int(v), true
	default:
		return 0, false
	}
}

func decodeFindingRow(row map[string]any) Finding {
	evidence := capStringSlice(stringSliceValue(row["evidence_ids"]), maxEvidenceIDsShown)
	omitted := stringSliceValue(row["omitted_collectors"])
	factors := decodeFactorsJSON(stringValue(row["factors_json"]))

	return Finding{
		UID:               stringValue(row["uid"]),
		RuleID:            stringValue(row["rule_id"]),
		Title:             truncateText(stringValue(row["title"]), maxSummaryBytes),
		Severity:          stringValue(row["severity"]),
		RiskScore:         intValue(row["risk_score"]),
		FactorCount:       intValue(row["factor_count"]),
		Factors:           factors,
		EvidenceIDs:       evidence,
		OmittedCollectors: omitted,
		Host: HostSummary{
			UID:         stringValue(row["host_uid"]),
			ARN:         stringValue(row["host_arn"]),
			ResourceID:  stringValue(row["host_resource_id"]),
			Name:        stringValue(row["host_name"]),
			AccountID:   stringValue(row["account_id"]),
			Region:      stringValue(row["region"]),
			Environment: stringValue(row["environment"]),
		},
	}
}

type rawFactorJSON struct {
	FactorID    string   `json:"factor_id"`
	ID          string   `json:"id"`
	Category    string   `json:"category"`
	Label       string   `json:"label"`
	Weight      int      `json:"weight"`
	Summary     string   `json:"summary"`
	EvidenceIDs []string `json:"evidence_ids"`
	Provenance  string   `json:"provenance"`
}

func decodeFactorsJSON(raw string) []ToxicFactor {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return []ToxicFactor{}
	}
	var decoded []rawFactorJSON
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return []ToxicFactor{}
	}
	if len(decoded) > maxFactorsPerFinding {
		decoded = decoded[:maxFactorsPerFinding]
	}
	out := make([]ToxicFactor, 0, len(decoded))
	for _, f := range decoded {
		factorID := strings.TrimSpace(f.FactorID)
		if factorID == "" {
			factorID = strings.TrimSpace(f.ID)
		}
		category := strings.TrimSpace(f.Category)
		if category == "" {
			category = strings.TrimSpace(f.Label)
		}
		evIDs := capStringSlice(cleanNonEmptyStrings(f.EvidenceIDs), maxEvidenceIDsShown)
		out = append(out, ToxicFactor{
			FactorID:    factorID,
			Category:    category,
			Weight:      f.Weight,
			Summary:     truncateText(f.Summary, maxSummaryBytes),
			EvidenceIDs: evIDs,
			Provenance:  strings.TrimSpace(f.Provenance),
		})
	}
	return out
}

func buildOmissionsFromFindings(findings []Finding) []querycontract.TruthOmission {
	counts := make(map[string]int)
	for _, f := range findings {
		seenInFinding := make(map[string]struct{}, len(f.OmittedCollectors))
		for _, c := range f.OmittedCollectors {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			if _, dup := seenInFinding[c]; dup {
				continue
			}
			seenInFinding[c] = struct{}{}
			counts[c]++
		}
	}
	if len(counts) == 0 {
		return nil
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	omissions := make([]querycontract.TruthOmission, 0, len(keys))
	for _, k := range keys {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "collector:" + k,
			Detail:  omittedCollectorDetail(k),
			Total:   counts[k],
		})
	}
	return omissions
}

func omittedCollectorDetail(collector string) string {
	switch collector {
	case "ssm":
		return "omitted: optional SSM host telemetry absent for host"
	case "code_or_iac":
		return "omitted: optional code/IaC repository linkage absent for host"
	case "wafv2_or_cloudflare":
		return "omitted: optional WAFv2/Cloudflare edge telemetry absent for exposure entry point"
	default:
		return "omitted: optional collector signal absent"
	}
}

func truncateText(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return strings.TrimSpace(s[:maxLen-3]) + "..."
}

func stringValue(raw any) string {
	s, ok := raw.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func intValue(raw any) int {
	switch v := raw.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case int32:
		return int(v)
	case float64:
		return int(v)
	case float32:
		return int(v)
	default:
		return 0
	}
}

func stringSliceValue(raw any) []string {
	switch items := raw.(type) {
	case []string:
		return cleanNonEmptyStrings(items)
	case []any:
		out := make([]string, 0, len(items))
		for _, item := range items {
			if s, ok := item.(string); ok {
				s = strings.TrimSpace(s)
				if s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	default:
		return []string{}
	}
}

func cleanNonEmptyStrings(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(items))
	for _, s := range items {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func capStringSlice(items []string, limit int) []string {
	if len(items) <= limit {
		return items
	}
	return items[:limit]
}

func floatPtrValue(raw any) *float64 {
	switch v := raw.(type) {
	case float64:
		return &v
	case float32:
		c := float64(v)
		return &c
	case int64:
		c := float64(v)
		return &c
	case int:
		c := float64(v)
		return &c
	default:
		return nil
	}
}

func int64PtrValue(raw any) *int64 {
	switch v := raw.(type) {
	case int64:
		return &v
	case int:
		c := int64(v)
		return &c
	case float64:
		c := int64(v)
		return &c
	default:
		return nil
	}
}
