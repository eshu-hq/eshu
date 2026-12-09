// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"context"
	"sort"
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	maxSecurityFindingsPerResource   = 5
	maxToxicFindingsPerResource      = 5
	maxSecurityBatchRowsPerResource  = 20
	maxSecurityBatchRowsCap          = 2000
	securityFindingsReadFailedReason = "security_findings_read_failed"
)

// RepoPageCloudSecurityFindingsCypher batch-fetches active :CloudSecurityFinding
// summaries for a paginated slice of :CloudResource UIDs. Anchors on
// CloudResource(uid) uniqueness constraint (NodeUniqueIndexSeek) and traverses
// incoming :AFFECTS edges only for the returned page.
const RepoPageCloudSecurityFindingsCypher = `UNWIND $resource_uids AS target_uid
MATCH (r:CloudResource {uid: target_uid})<-[:AFFECTS]-(f:CloudSecurityFinding)
WHERE f.record_state = 'ACTIVE'
  AND ($scoped = false OR f.scope_id IN $allowed_scope_ids OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids))
RETURN target_uid AS resource_uid,
       f.uid AS uid,
       coalesce(f.source_service, '') AS source_service,
       coalesce(f.severity_label, 'UNKNOWN') AS severity_label,
       coalesce(f.severity_rank, 0) AS severity_rank,
       coalesce(f.finding_type, '') AS finding_type,
       coalesce(f.title, '') AS title,
       coalesce(f.cve_id, '') AS cve_id
ORDER BY target_uid ASC, severity_rank DESC, f.uid ASC
LIMIT $max_rows`

// RepoPageToxicCombinationsCypher batch-fetches active :ToxicCombinationFinding
// summaries for a paginated slice of :CloudResource UIDs using the indexed
// toxic_combination_finding_host_uid seek.
const RepoPageToxicCombinationsCypher = `UNWIND $resource_uids AS target_uid
MATCH (t:ToxicCombinationFinding {host_uid: target_uid})
WHERE ($scoped = false OR t.scope_id IN $allowed_scope_ids)
RETURN target_uid AS resource_uid,
       t.uid AS uid,
       coalesce(t.rule_id, '') AS rule_id,
       coalesce(t.title, '') AS title,
       coalesce(t.severity, 'unknown') AS severity,
       coalesce(t.risk_score, 0) AS risk_score,
       coalesce(t.factor_count, 0) AS factor_count
ORDER BY target_uid ASC, risk_score DESC, t.uid ASC
LIMIT $max_rows`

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
// returned page of items, batch-fetching bounded active :CloudSecurityFinding
// and :ToxicCombinationFinding summaries for every CloudResource on the page.
// Returns an omission detail and partial reason when enrichment fails non-fatally.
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

	maxRows := min(len(resourceUIDs)*maxSecurityBatchRowsPerResource, maxSecurityBatchRowsCap)
	grantIDs := ownership.GrantIDs(access)
	if grantIDs == nil {
		grantIDs = []string{}
	}
	params := map[string]any{
		"resource_uids":     resourceUIDs,
		"scoped":            access.Scoped(),
		"allowed_scope_ids": grantIDs,
		"max_rows":          maxRows,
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
		findingRows, findingErr = graph.Run(ctx, RepoPageCloudSecurityFindingsCypher, params)
	}()
	go func() {
		defer wg.Done()
		toxicRows, toxicErr = graph.Run(ctx, RepoPageToxicCombinationsCypher, params)
	}()
	wg.Wait()

	if findingErr != nil || toxicErr != nil {
		return securityFindingsReadFailedReason, &querycontract.TruthOmission{
			Section: "security_findings",
			Detail:  "security findings enrichment read failed; deployed infrastructure items returned without security findings",
		}
	}

	byUID := make(map[string]*resourceSecuritySummary, len(resourceUIDs))
	for _, uid := range resourceUIDs {
		byUID[uid] = newResourceSecuritySummary()
	}

	for _, row := range findingRows {
		ruid := strings.TrimSpace(querycontract.StringVal(row, "resource_uid"))
		sum, ok := byUID[ruid]
		if !ok {
			continue
		}
		sum.totalCount++
		sev := strings.TrimSpace(querycontract.StringVal(row, "severity_label"))
		if sev == "" {
			sev = "UNKNOWN"
		}
		sum.bySeverity[sev]++
		if len(sum.topFindings) < maxSecurityFindingsPerResource {
			handle := map[string]any{
				"uid":            querycontract.StringVal(row, "uid"),
				"source_service": querycontract.StringVal(row, "source_service"),
				"severity_label": sev,
				"finding_type":   querycontract.StringVal(row, "finding_type"),
				"title":          querycontract.StringVal(row, "title"),
			}
			if cve := strings.TrimSpace(querycontract.StringVal(row, "cve_id")); cve != "" {
				handle["cve_id"] = cve
			}
			sum.topFindings = append(sum.topFindings, handle)
		} else {
			sum.truncated = true
		}
	}

	for _, row := range toxicRows {
		ruid := strings.TrimSpace(querycontract.StringVal(row, "resource_uid"))
		sum, ok := byUID[ruid]
		if !ok {
			continue
		}
		sum.toxicCount++
		if len(sum.toxicFindings) < maxToxicFindingsPerResource {
			sum.toxicFindings = append(sum.toxicFindings, map[string]any{
				"uid":          querycontract.StringVal(row, "uid"),
				"rule_id":      querycontract.StringVal(row, "rule_id"),
				"title":        querycontract.StringVal(row, "title"),
				"severity":     querycontract.StringVal(row, "severity"),
				"risk_score":   intFromRow(row["risk_score"]),
				"factor_count": intFromRow(row["factor_count"]),
			})
		} else {
			sum.truncated = true
		}
	}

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
