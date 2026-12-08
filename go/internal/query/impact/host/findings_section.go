// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"context"
	"slices"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const hostActiveSecurityFindingsByUIDsCypher = `UNWIND $target_uids AS target_uid
MATCH (r:CloudResource {uid: target_uid})<-[:AFFECTS]-(f:CloudSecurityFinding)
WHERE f.record_state = 'ACTIVE'
RETURN f.uid AS uid,
       coalesce(f.source_service, '') AS source_service,
       coalesce(f.source_services, []) AS source_services,
       coalesce(f.finding_id, '') AS finding_id,
       coalesce(f.finding_type, '') AS finding_type,
       coalesce(f.severity_label, '') AS severity_label,
       coalesce(f.severity_rank, 0) AS severity_rank,
       coalesce(f.record_state, '') AS record_state,
       coalesce(f.category, '') AS category,
       coalesce(f.title, '') AS title,
       f.severity_score AS severity_score,
       coalesce(f.last_seen_at, '') AS last_seen_at,
       coalesce(f.console_url, '') AS console_url,
       coalesce(f.scope_id, '') AS scope_id,
       coalesce(f.scope_ids, []) AS scope_ids,
       r.uid AS matched_resource_uid,
       coalesce(r.arn, '') AS matched_resource_arn,
       coalesce(r.resource_id, '') AS matched_resource_id,
       coalesce(r.resource_type, '') AS matched_resource_type
ORDER BY coalesce(f.severity_rank, 0) DESC, coalesce(f.last_seen_at, '') DESC, f.uid ASC, r.uid ASC
LIMIT $limit`

const hostActiveSecurityFindingsByARNsCypher = `UNWIND $target_arns AS target_arn
MATCH (r:CloudResource {arn: target_arn})<-[:AFFECTS]-(f:CloudSecurityFinding)
WHERE f.record_state = 'ACTIVE'
RETURN f.uid AS uid,
       coalesce(f.source_service, '') AS source_service,
       coalesce(f.source_services, []) AS source_services,
       coalesce(f.finding_id, '') AS finding_id,
       coalesce(f.finding_type, '') AS finding_type,
       coalesce(f.severity_label, '') AS severity_label,
       coalesce(f.severity_rank, 0) AS severity_rank,
       coalesce(f.record_state, '') AS record_state,
       coalesce(f.category, '') AS category,
       coalesce(f.title, '') AS title,
       f.severity_score AS severity_score,
       coalesce(f.last_seen_at, '') AS last_seen_at,
       coalesce(f.console_url, '') AS console_url,
       coalesce(f.scope_id, '') AS scope_id,
       coalesce(f.scope_ids, []) AS scope_ids,
       r.uid AS matched_resource_uid,
       coalesce(r.arn, '') AS matched_resource_arn,
       coalesce(r.resource_id, '') AS matched_resource_id,
       coalesce(r.resource_type, '') AS matched_resource_type
ORDER BY coalesce(f.severity_rank, 0) DESC, coalesce(f.last_seen_at, '') DESC, f.uid ASC, r.uid ASC
LIMIT $limit`

const hostActiveSecurityFindingsByUIDsScopedCypher = `UNWIND $target_uids AS target_uid
MATCH (r:CloudResource {uid: target_uid})<-[:AFFECTS]-(f:CloudSecurityFinding)
WHERE f.record_state = 'ACTIVE'
  AND (f.scope_id IN $allowed_scope_ids
    OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids))
RETURN f.uid AS uid,
       coalesce(f.source_service, '') AS source_service,
       coalesce(f.source_services, []) AS source_services,
       coalesce(f.finding_id, '') AS finding_id,
       coalesce(f.finding_type, '') AS finding_type,
       coalesce(f.severity_label, '') AS severity_label,
       coalesce(f.severity_rank, 0) AS severity_rank,
       coalesce(f.record_state, '') AS record_state,
       coalesce(f.category, '') AS category,
       coalesce(f.title, '') AS title,
       f.severity_score AS severity_score,
       coalesce(f.last_seen_at, '') AS last_seen_at,
       coalesce(f.console_url, '') AS console_url,
       coalesce(f.scope_id, '') AS scope_id,
       coalesce(f.scope_ids, []) AS scope_ids,
       r.uid AS matched_resource_uid,
       coalesce(r.arn, '') AS matched_resource_arn,
       coalesce(r.resource_id, '') AS matched_resource_id,
       coalesce(r.resource_type, '') AS matched_resource_type
ORDER BY coalesce(f.severity_rank, 0) DESC, coalesce(f.last_seen_at, '') DESC, f.uid ASC, r.uid ASC
LIMIT $limit`

const hostActiveSecurityFindingsByARNsScopedCypher = `UNWIND $target_arns AS target_arn
MATCH (r:CloudResource {arn: target_arn})<-[:AFFECTS]-(f:CloudSecurityFinding)
WHERE f.record_state = 'ACTIVE'
  AND (f.scope_id IN $allowed_scope_ids
    OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids))
RETURN f.uid AS uid,
       coalesce(f.source_service, '') AS source_service,
       coalesce(f.source_services, []) AS source_services,
       coalesce(f.finding_id, '') AS finding_id,
       coalesce(f.finding_type, '') AS finding_type,
       coalesce(f.severity_label, '') AS severity_label,
       coalesce(f.severity_rank, 0) AS severity_rank,
       coalesce(f.record_state, '') AS record_state,
       coalesce(f.category, '') AS category,
       coalesce(f.title, '') AS title,
       f.severity_score AS severity_score,
       coalesce(f.last_seen_at, '') AS last_seen_at,
       coalesce(f.console_url, '') AS console_url,
       coalesce(f.scope_id, '') AS scope_id,
       coalesce(f.scope_ids, []) AS scope_ids,
       r.uid AS matched_resource_uid,
       coalesce(r.arn, '') AS matched_resource_arn,
       coalesce(r.resource_id, '') AS matched_resource_id,
       coalesce(r.resource_type, '') AS matched_resource_type
ORDER BY coalesce(f.severity_rank, 0) DESC, coalesce(f.last_seen_at, '') DESC, f.uid ASC, r.uid ASC
LIMIT $limit`

const hostActiveSecurityFindingsUngrantedByUIDsCypher = `UNWIND $target_uids AS target_uid
MATCH (r:CloudResource {uid: target_uid})<-[:AFFECTS]-(f:CloudSecurityFinding)
WHERE f.record_state = 'ACTIVE'
  AND NOT (f.scope_id IN $allowed_scope_ids
    OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids))
RETURN f.uid AS uid
LIMIT 1`

const hostActiveSecurityFindingsUngrantedByARNsCypher = `UNWIND $target_arns AS target_arn
MATCH (r:CloudResource {arn: target_arn})<-[:AFFECTS]-(f:CloudSecurityFinding)
WHERE f.record_state = 'ACTIVE'
  AND NOT (f.scope_id IN $allowed_scope_ids
    OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids))
RETURN f.uid AS uid
LIMIT 1`

const securityFindingScopedPresenceCypher = `MATCH (f:CloudSecurityFinding)
WHERE f.scope_id IN $allowed_scope_ids
   OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids)
RETURN f.uid AS uid
LIMIT 1`

const securityFindingAccountPresenceCypher = `MATCH (f:CloudSecurityFinding {account_id: $account_id})
RETURN f.uid AS uid
LIMIT 1`

func readHostActiveSecurityFindingsSection(
	ctx context.Context,
	deps Dependencies,
	cand *hostCandidate,
	iamSec IAMBlastRadiusSection,
	limit int,
	access querycontract.RepositoryAccessFilter,
	grantIDs []string,
) (ActiveSecurityFindingsSection, bool, bool, error) {
	sec := ActiveSecurityFindingsSection{
		Status:   statusNotObserved,
		Findings: []HostSecurityFinding{},
	}
	if deps.Neo4j == nil || cand == nil {
		return sec, false, false, nil
	}

	targetUIDs := collectFindingTargetUIDs(cand, iamSec)
	extraARNs := collectFallbackTargetARNs(cand, iamSec)
	fetchLimit := sectionFetchLimit(access.Scoped(), limit)
	var rawRows []map[string]any
	truncated := false

	if len(targetUIDs) > 0 {
		cypher := hostActiveSecurityFindingsByUIDsCypher
		params := map[string]any{
			"target_uids": targetUIDs,
			"limit":       fetchLimit,
		}
		if access.Scoped() {
			cypher = hostActiveSecurityFindingsByUIDsScopedCypher
			params["allowed_scope_ids"] = grantIDs
		}
		rows, err := deps.Neo4j.Run(ctx, cypher, params)
		if err != nil {
			return sec, false, false, err
		}
		if len(rows) >= fetchLimit {
			truncated = true
		}
		rawRows = append(rawRows, rows...)
	}

	if len(extraARNs) > 0 {
		cypher := hostActiveSecurityFindingsByARNsCypher
		params := map[string]any{
			"target_arns": extraARNs,
			"limit":       fetchLimit,
		}
		if access.Scoped() {
			cypher = hostActiveSecurityFindingsByARNsScopedCypher
			params["allowed_scope_ids"] = grantIDs
		}
		rows, err := deps.Neo4j.Run(ctx, cypher, params)
		if err != nil {
			return sec, false, false, err
		}
		if len(rows) >= fetchLimit {
			truncated = true
		}
		rawRows = append(rawRows, rows...)
	}

	withheld := false
	byUID := make(map[string]HostSecurityFinding, len(rawRows))
	for _, row := range rawRows {
		if access.Scoped() && !findingRowAllowedForGrant(row, grantIDs) {
			withheld = true
			continue
		}
		uid := strVal(row["uid"])
		if uid == "" {
			continue
		}
		if _, dup := byUID[uid]; dup {
			continue
		}
		sourceSvc := strVal(row["source_service"])
		sourceSvcs := strSliceVal(row["source_services"])
		if len(sourceSvcs) == 0 && sourceSvc != "" {
			sourceSvcs = []string{sourceSvc}
		}
		byUID[uid] = HostSecurityFinding{
			UID:                 uid,
			SourceService:       sourceSvc,
			SourceServices:      sourceSvcs,
			FindingID:           strVal(row["finding_id"]),
			FindingType:         strVal(row["finding_type"]),
			SeverityLabel:       strVal(row["severity_label"]),
			SeverityRank:        intVal(row["severity_rank"]),
			RecordState:         strVal(row["record_state"]),
			Category:            strVal(row["category"]),
			Title:               truncateString(strVal(row["title"]), maxSummaryLength),
			SeverityScore:       optFloatVal(row["severity_score"]),
			LastSeenAt:          strVal(row["last_seen_at"]),
			ConsoleURL:          strVal(row["console_url"]),
			MatchedResourceUID:  strVal(row["matched_resource_uid"]),
			MatchedResourceARN:  strVal(row["matched_resource_arn"]),
			MatchedResourceID:   strVal(row["matched_resource_id"]),
			MatchedResourceType: strVal(row["matched_resource_type"]),
		}
	}

	findings := make([]HostSecurityFinding, 0, len(byUID))
	for _, item := range byUID {
		findings = append(findings, item)
	}
	sort.Slice(findings, func(i, j int) bool {
		if findings[i].SeverityRank != findings[j].SeverityRank {
			return findings[i].SeverityRank > findings[j].SeverityRank
		}
		if findings[i].LastSeenAt != findings[j].LastSeenAt {
			return findings[i].LastSeenAt > findings[j].LastSeenAt
		}
		return findings[i].UID < findings[j].UID
	})

	var tFindings bool
	findings, tFindings = trimToLimit(findings, limit)
	truncated = truncated || tFindings
	sec.Findings = findings

	if len(sec.Findings) > 0 {
		sec.Status = statusObserved
		return sec, withheld, truncated, nil
	}

	if access.Scoped() && !withheld {
		hasUngranted, err := probeUngrantedHostSecurityFindings(ctx, deps, targetUIDs, extraARNs, grantIDs)
		if err != nil {
			return sec, withheld, truncated, err
		}
		withheld = hasUngranted
	}

	if !withheld {
		observed, err := probeSecurityFindingCollectorPresence(ctx, deps, cand, access, grantIDs)
		if err != nil {
			return sec, withheld, truncated, err
		}
		if observed {
			sec.Status = statusObserved
		}
	}
	return sec, withheld, truncated, nil
}

func probeUngrantedHostSecurityFindings(
	ctx context.Context,
	deps Dependencies,
	targetUIDs []string,
	extraARNs []string,
	grantIDs []string,
) (bool, error) {
	if len(targetUIDs) > 0 {
		rows, err := deps.Neo4j.Run(ctx, hostActiveSecurityFindingsUngrantedByUIDsCypher, map[string]any{
			"target_uids":       targetUIDs,
			"allowed_scope_ids": grantIDs,
		})
		if err != nil {
			return false, err
		}
		if len(rows) > 0 {
			return true, nil
		}
	}
	if len(extraARNs) > 0 {
		rows, err := deps.Neo4j.Run(ctx, hostActiveSecurityFindingsUngrantedByARNsCypher, map[string]any{
			"target_arns":       extraARNs,
			"allowed_scope_ids": grantIDs,
		})
		if err != nil {
			return false, err
		}
		if len(rows) > 0 {
			return true, nil
		}
	}
	return false, nil
}

func collectFindingTargetUIDs(cand *hostCandidate, iamSec IAMBlastRadiusSection) []string {
	seen := make(map[string]struct{}, 8)
	var out []string
	add := func(uid string) {
		if uid == "" {
			return
		}
		if _, dup := seen[uid]; dup {
			return
		}
		seen[uid] = struct{}{}
		out = append(out, uid)
	}
	if cand != nil {
		add(cand.Identity.UID)
	}
	if iamSec.InstanceProfile != nil {
		add(iamSec.InstanceProfile.UID)
	}
	for _, role := range iamSec.Roles {
		add(role.UID)
	}
	return out
}

func collectFallbackTargetARNs(cand *hostCandidate, iamSec IAMBlastRadiusSection) []string {
	if cand == nil || cand.Identity.InstanceProfileARN == "" {
		return nil
	}
	if iamSec.InstanceProfile != nil && iamSec.InstanceProfile.ARN == cand.Identity.InstanceProfileARN {
		return nil
	}
	return []string{cand.Identity.InstanceProfileARN}
}

func findingRowAllowedForGrant(row map[string]any, grantIDs []string) bool {
	if len(grantIDs) == 0 {
		return false
	}
	if sid := strVal(row["scope_id"]); sid != "" && slices.Contains(grantIDs, sid) {
		return true
	}
	for _, sid := range strSliceVal(row["scope_ids"]) {
		if slices.Contains(grantIDs, sid) {
			return true
		}
	}
	return false
}

func probeSecurityFindingCollectorPresence(
	ctx context.Context,
	deps Dependencies,
	cand *hostCandidate,
	access querycontract.RepositoryAccessFilter,
	grantIDs []string,
) (bool, error) {
	if access.Scoped() {
		if len(grantIDs) == 0 {
			return false, nil
		}
		rows, err := deps.Neo4j.Run(ctx, securityFindingScopedPresenceCypher, map[string]any{
			"allowed_scope_ids": grantIDs,
		})
		if err != nil {
			return false, err
		}
		return len(rows) > 0, nil
	}
	if cand.Identity.AccountID == "" {
		return false, nil
	}
	rows, err := deps.Neo4j.Run(ctx, securityFindingAccountPresenceCypher, map[string]any{
		"account_id": cand.Identity.AccountID,
	})
	if err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

func optFloatVal(raw any) *float64 {
	switch v := raw.(type) {
	case float64:
		c := v
		return &c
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
