// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"context"
	"sort"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	maxSecurityFindingsPerResource   = 5
	maxToxicFindingsPerResource      = 5
	securityFindingsReadFailedReason = "security_findings_read_failed"
)

// RepoPageCloudSecurityFindingsCypher batch-aggregates active
// :CloudSecurityFinding summaries per :CloudResource UID on the returned page.
// Anchors on CloudResource(uid) uniqueness constraint (NodeUniqueIndexSeek),
// aggregates exact total and per-severity counts independently per resource,
// and fetches top-N findings per resource without cross-resource starvation.
const RepoPageCloudSecurityFindingsCypher = `UNWIND $resource_uids AS target_uid
MATCH (r:CloudResource {uid: target_uid})
CALL (r) {
  MATCH (r)<-[:AFFECTS]-(f:CloudSecurityFinding)
  WHERE f.record_state = 'ACTIVE'
    AND ($scoped = false OR f.scope_id IN $allowed_scope_ids OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids))
  RETURN count(f) AS total_count,
         sum(CASE WHEN coalesce(f.severity_label, 'UNKNOWN') = 'CRITICAL' THEN 1 ELSE 0 END) AS critical_count,
         sum(CASE WHEN coalesce(f.severity_label, 'UNKNOWN') = 'HIGH' THEN 1 ELSE 0 END) AS high_count,
         sum(CASE WHEN coalesce(f.severity_label, 'UNKNOWN') = 'MEDIUM' THEN 1 ELSE 0 END) AS medium_count,
         sum(CASE WHEN coalesce(f.severity_label, 'UNKNOWN') = 'LOW' THEN 1 ELSE 0 END) AS low_count,
         sum(CASE WHEN coalesce(f.severity_label, 'UNKNOWN') = 'INFORMATIONAL' THEN 1 ELSE 0 END) AS informational_count,
         sum(CASE WHEN NOT coalesce(f.severity_label, 'UNKNOWN') IN ['CRITICAL', 'HIGH', 'MEDIUM', 'LOW', 'INFORMATIONAL'] THEN 1 ELSE 0 END) AS unknown_count
}
WITH target_uid, r, total_count, critical_count, high_count, medium_count, low_count, informational_count, unknown_count
WHERE total_count > 0
CALL (r) {
  MATCH (r)<-[:AFFECTS]-(f:CloudSecurityFinding)
  WHERE f.record_state = 'ACTIVE'
    AND ($scoped = false OR f.scope_id IN $allowed_scope_ids OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids))
  WITH f
  ORDER BY coalesce(f.severity_rank, 0) DESC, f.uid ASC
  LIMIT $top_limit
  RETURN collect({
    uid: f.uid,
    source_service: coalesce(f.source_service, ''),
    severity_label: coalesce(f.severity_label, 'UNKNOWN'),
    finding_type: coalesce(f.finding_type, ''),
    title: coalesce(f.title, ''),
    cve_id: coalesce(f.cve_id, '')
  }) AS top_findings
}
RETURN target_uid AS resource_uid,
       total_count,
       critical_count,
       high_count,
       medium_count,
       low_count,
       informational_count,
       unknown_count,
       top_findings
ORDER BY target_uid ASC`

// RepoPageToxicCombinationsCypher batch-aggregates active
// :ToxicCombinationFinding summaries per :CloudResource UID using the indexed
// toxic_combination_finding_host_uid seek without cross-resource starvation.
const RepoPageToxicCombinationsCypher = `UNWIND $resource_uids AS target_uid
CALL (target_uid) {
  MATCH (t:ToxicCombinationFinding {host_uid: target_uid})
  WHERE ($scoped = false OR t.scope_id IN $allowed_scope_ids)
  RETURN count(t) AS total_count
}
WITH target_uid, total_count
WHERE total_count > 0
CALL (target_uid) {
  MATCH (t:ToxicCombinationFinding {host_uid: target_uid})
  WHERE ($scoped = false OR t.scope_id IN $allowed_scope_ids)
  WITH t
  ORDER BY coalesce(t.risk_score, 0) DESC, t.uid ASC
  LIMIT $top_limit
  RETURN collect({
    uid: t.uid,
    rule_id: coalesce(t.rule_id, ''),
    title: coalesce(t.title, ''),
    severity: coalesce(t.severity, 'unknown'),
    risk_score: coalesce(t.risk_score, 0),
    factor_count: coalesce(t.factor_count, 0)
  }) AS toxic_combinations
}
RETURN target_uid AS resource_uid,
       total_count,
       toxic_combinations
ORDER BY target_uid ASC`

type resourceSecuritySummary struct {
	totalCount    int
	bySeverity    map[string]int
	topFindings   []map[string]any
	toxicCount    int
	toxicFindings []map[string]any
	truncated     bool
}

func newResourceSecuritySummary() *resourceSecuritySummary {
	return &resourceSecuritySummary{
		bySeverity:    map[string]int{},
		topFindings:   []map[string]any{},
		toxicFindings: []map[string]any{},
	}
}

func (s *resourceSecuritySummary) toMap() map[string]any {
	out := map[string]any{
		"total_count":              s.totalCount,
		"by_severity":              s.bySeverity,
		"top_findings":             s.topFindings,
		"toxic_combinations_count": s.toxicCount,
		"toxic_combinations":       s.toxicFindings,
	}
	if s.truncated {
		out["truncated"] = true
	}
	return out
}

// enrichPageWithSecurityFindings runs strictly post-pagination over the
// returned page of items, batch-aggregating exact per-resource counts and
// bounded top-N active :CloudSecurityFinding and :ToxicCombinationFinding
// summaries for every CloudResource on the page.
func enrichPageWithSecurityFindings(
	ctx context.Context,
	graph querycontract.GraphQuery,
	items []map[string]any,
	access querycontract.RepositoryAccessFilter,
) (string, *querycontract.TruthOmission) {
	if graph == nil {
		return securityFindingsReadFailedReason, &querycontract.TruthOmission{
			Section: "security_findings",
			Detail:  "security findings enrichment skipped: graph backend is unavailable",
		}
	}

	uidSet := make(map[string]struct{}, len(items))
	for _, item := range items {
		if querycontract.StringVal(item, "kind") != KindCloudResource {
			continue
		}
		if uid := strings.TrimSpace(querycontract.StringVal(item, "uid")); uid != "" {
			uidSet[uid] = struct{}{}
		}
	}
	if len(uidSet) == 0 {
		return "", nil
	}

	resourceUIDs := make([]string, 0, len(uidSet))
	for uid := range uidSet {
		resourceUIDs = append(resourceUIDs, uid)
	}
	sort.Strings(resourceUIDs)

	grantIDs := ownership.GrantIDs(access)
	if grantIDs == nil {
		grantIDs = []string{}
	}
	findingParams := map[string]any{
		"resource_uids":     resourceUIDs,
		"scoped":            access.Scoped(),
		"allowed_scope_ids": grantIDs,
		"top_limit":         maxSecurityFindingsPerResource,
	}
	toxicParams := map[string]any{
		"resource_uids":     resourceUIDs,
		"scoped":            access.Scoped(),
		"allowed_scope_ids": grantIDs,
		"top_limit":         maxToxicFindingsPerResource,
	}

	var (
		wg          sync.WaitGroup
		findingRows []map[string]any
		toxicRows   []map[string]any
		findingErr  error
		toxicErr    error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		findingRows, findingErr = graph.Run(ctx, RepoPageCloudSecurityFindingsCypher, findingParams)
	}()
	go func() {
		defer wg.Done()
		toxicRows, toxicErr = graph.Run(ctx, RepoPageToxicCombinationsCypher, toxicParams)
	}()
	wg.Wait()

	if findingErr != nil || toxicErr != nil {
		span := trace.SpanFromContext(ctx)
		if findingErr != nil {
			span.RecordError(findingErr)
		}
		if toxicErr != nil {
			span.RecordError(toxicErr)
		}
		return securityFindingsReadFailedReason, &querycontract.TruthOmission{
			Section: "security_findings",
			Detail:  "security findings enrichment read failed; deployed infrastructure items returned without security findings",
		}
	}

	byUID := make(map[string]*resourceSecuritySummary, len(resourceUIDs))
	for _, uid := range resourceUIDs {
		byUID[uid] = newResourceSecuritySummary()
	}

	applyFindingAggregates(byUID, findingRows)
	applyToxicAggregates(byUID, toxicRows)

	for _, item := range items {
		if querycontract.StringVal(item, "kind") != KindCloudResource {
			continue
		}
		uid := strings.TrimSpace(querycontract.StringVal(item, "uid"))
		if sum, ok := byUID[uid]; ok {
			item["security_findings"] = sum.toMap()
		}
	}
	return "", nil
}

func applyFindingAggregates(byUID map[string]*resourceSecuritySummary, rows []map[string]any) {
	sevCols := []struct {
		col   string
		label string
	}{
		{"critical_count", "CRITICAL"},
		{"high_count", "HIGH"},
		{"medium_count", "MEDIUM"},
		{"low_count", "LOW"},
		{"informational_count", "INFORMATIONAL"},
		{"unknown_count", "UNKNOWN"},
	}
	for _, row := range rows {
		ruid := strings.TrimSpace(querycontract.StringVal(row, "resource_uid"))
		sum, ok := byUID[ruid]
		if !ok {
			continue
		}
		sum.totalCount = intFromRow(row["total_count"])
		for _, sc := range sevCols {
			if n := intFromRow(row[sc.col]); n > 0 {
				sum.bySeverity[sc.label] = n
			}
		}
		for _, entry := range mapSliceFromRow(row["top_findings"]) {
			if len(sum.topFindings) >= maxSecurityFindingsPerResource {
				break
			}
			sev := strings.TrimSpace(querycontract.StringVal(entry, "severity_label"))
			if sev == "" {
				sev = "UNKNOWN"
			}
			handle := map[string]any{
				"uid":            querycontract.StringVal(entry, "uid"),
				"source_service": querycontract.StringVal(entry, "source_service"),
				"severity_label": sev,
				"finding_type":   querycontract.StringVal(entry, "finding_type"),
				"title":          querycontract.StringVal(entry, "title"),
			}
			if cve := strings.TrimSpace(querycontract.StringVal(entry, "cve_id")); cve != "" {
				handle["cve_id"] = cve
			}
			sum.topFindings = append(sum.topFindings, handle)
		}
		if sum.totalCount > len(sum.topFindings) {
			sum.truncated = true
		}
	}
}

func applyToxicAggregates(byUID map[string]*resourceSecuritySummary, rows []map[string]any) {
	for _, row := range rows {
		ruid := strings.TrimSpace(querycontract.StringVal(row, "resource_uid"))
		sum, ok := byUID[ruid]
		if !ok {
			continue
		}
		sum.toxicCount = intFromRow(row["total_count"])
		for _, entry := range mapSliceFromRow(row["toxic_combinations"]) {
			if len(sum.toxicFindings) >= maxToxicFindingsPerResource {
				break
			}
			sum.toxicFindings = append(sum.toxicFindings, map[string]any{
				"uid":          querycontract.StringVal(entry, "uid"),
				"rule_id":      querycontract.StringVal(entry, "rule_id"),
				"title":        querycontract.StringVal(entry, "title"),
				"severity":     querycontract.StringVal(entry, "severity"),
				"risk_score":   intFromRow(entry["risk_score"]),
				"factor_count": intFromRow(entry["factor_count"]),
			})
		}
		if sum.toxicCount > len(sum.toxicFindings) {
			sum.truncated = true
		}
	}
}

func mapSliceFromRow(raw any) []map[string]any {
	switch v := raw.(type) {
	case []map[string]any:
		return v
	case []any:
		out := make([]map[string]any, 0, len(v))
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}

func intFromRow(raw any) int {
	switch v := raw.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}
