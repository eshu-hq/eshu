// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"context"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const hostRunningContainerImagesCypher = `MATCH (task:CloudResource)-[:RUNS_ON]->(h:CloudResource {uid: $uid})
WHERE task.resource_type IN ['aws_ecs_task', 'ecs.task']
MATCH (task)-[:RUNS_IMAGE]->(img:ContainerImage)
RETURN task.uid AS task_uid,
       coalesce(task.arn, '') AS task_arn,
       coalesce(task.resource_id, '') AS task_id,
       coalesce(task.name, '') AS task_name,
       img.uid AS image_uid,
       coalesce(img.digest, '') AS image_digest,
       coalesce(img.source_tag, img.name, '') AS image_ref,
       coalesce(img.repository_id, '') AS repository
ORDER BY img.digest ASC, task.uid ASC, img.uid ASC
LIMIT $limit`

const hostContainerImageCVEsCypher = `UNWIND $image_uids AS img_uid
MATCH (img:ContainerImage {uid: img_uid})<-[:AFFECTS]-(f:CloudSecurityFinding)
WHERE f.record_state = 'ACTIVE'
  AND (coalesce(f.cve_id, '') <> '' OR toLower(coalesce(f.category, '')) = 'vulnerability')
WITH DISTINCT img.uid AS image_uid, f
ORDER BY image_uid ASC, coalesce(f.severity_rank, 0) DESC, coalesce(f.epss_score, 0.0) DESC, f.uid ASC
WITH image_uid,
     count(f) AS cve_count,
     sum(CASE WHEN toUpper(coalesce(f.severity_label, '')) = 'CRITICAL' THEN 1 ELSE 0 END) AS critical_count,
     sum(CASE WHEN toUpper(coalesce(f.severity_label, '')) = 'HIGH' THEN 1 ELSE 0 END) AS high_count,
     collect({
       uid: f.uid,
       cve_id: coalesce(f.cve_id, ''),
       source_service: coalesce(f.source_service, ''),
       finding_id: coalesce(f.finding_id, ''),
       finding_type: coalesce(f.finding_type, ''),
       severity_label: coalesce(f.severity_label, ''),
       severity_rank: coalesce(f.severity_rank, 0),
       title: coalesce(f.title, ''),
       package_name: coalesce(f.package_name, ''),
       installed_version: coalesce(f.installed_version, ''),
       fixed_version: coalesce(f.fixed_version, ''),
       fix_available: f.fix_available,
       exploit_available: f.exploit_available,
       epss_score: f.epss_score,
       last_seen_at: coalesce(f.last_seen_at, ''),
       scope_id: coalesce(f.scope_id, ''),
       scope_ids: coalesce(f.scope_ids, [])
     })[0..$per_image_limit] AS cves
RETURN image_uid, cve_count, critical_count, high_count, cves
ORDER BY image_uid ASC
LIMIT $image_limit`

const hostContainerImageCVEsScopedCypher = `UNWIND $image_uids AS img_uid
MATCH (img:ContainerImage {uid: img_uid})<-[:AFFECTS]-(f:CloudSecurityFinding)
WHERE f.record_state = 'ACTIVE'
  AND (coalesce(f.cve_id, '') <> '' OR toLower(coalesce(f.category, '')) = 'vulnerability')
  AND (f.scope_id IN $allowed_scope_ids
    OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids))
WITH DISTINCT img.uid AS image_uid, f
ORDER BY image_uid ASC, coalesce(f.severity_rank, 0) DESC, coalesce(f.epss_score, 0.0) DESC, f.uid ASC
WITH image_uid,
     count(f) AS cve_count,
     sum(CASE WHEN toUpper(coalesce(f.severity_label, '')) = 'CRITICAL' THEN 1 ELSE 0 END) AS critical_count,
     sum(CASE WHEN toUpper(coalesce(f.severity_label, '')) = 'HIGH' THEN 1 ELSE 0 END) AS high_count,
     collect({
       uid: f.uid,
       cve_id: coalesce(f.cve_id, ''),
       source_service: coalesce(f.source_service, ''),
       finding_id: coalesce(f.finding_id, ''),
       finding_type: coalesce(f.finding_type, ''),
       severity_label: coalesce(f.severity_label, ''),
       severity_rank: coalesce(f.severity_rank, 0),
       title: coalesce(f.title, ''),
       package_name: coalesce(f.package_name, ''),
       installed_version: coalesce(f.installed_version, ''),
       fixed_version: coalesce(f.fixed_version, ''),
       fix_available: f.fix_available,
       exploit_available: f.exploit_available,
       epss_score: f.epss_score,
       last_seen_at: coalesce(f.last_seen_at, ''),
       scope_id: coalesce(f.scope_id, ''),
       scope_ids: coalesce(f.scope_ids, [])
     })[0..$per_image_limit] AS cves
RETURN image_uid, cve_count, critical_count, high_count, cves
ORDER BY image_uid ASC
LIMIT $image_limit`

const hostContainerImageCVEsUngrantedCypher = `UNWIND $image_uids AS img_uid
MATCH (img:ContainerImage {uid: img_uid})<-[:AFFECTS]-(f:CloudSecurityFinding)
WHERE f.record_state = 'ACTIVE'
  AND (coalesce(f.cve_id, '') <> '' OR toLower(coalesce(f.category, '')) = 'vulnerability')
  AND NOT (f.scope_id IN $allowed_scope_ids
    OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids))
RETURN f.uid AS uid
LIMIT 1`

type imageCVEStats struct {
	cves           []ContainerImageCVE
	cveCount       int
	criticalCount  int
	highCount      int
	hasExactCounts bool
}

func readHostRunningContainerImages(
	ctx context.Context,
	deps Dependencies,
	hostUID string,
	limit int,
	access querycontract.RepositoryAccessFilter,
	grantIDs []string,
) ([]RunningContainerImage, bool, bool, error) {
	if deps.Neo4j == nil || hostUID == "" {
		return []RunningContainerImage{}, false, false, nil
	}
	imgRows, err := deps.Neo4j.Run(ctx, hostRunningContainerImagesCypher, map[string]any{
		"uid":   hostUID,
		"limit": limit + 1,
	})
	if err != nil {
		return nil, false, false, err
	}
	imgRows, truncated := trimToLimit(imgRows, limit)
	if len(imgRows) == 0 {
		return []RunningContainerImage{}, false, truncated, nil
	}

	out := make([]RunningContainerImage, 0, len(imgRows))
	seenPair := make(map[string]struct{}, len(imgRows))
	imageUIDSet := make(map[string]struct{}, len(imgRows))
	var imageUIDs []string

	for _, row := range imgRows {
		taskUID := strVal(row["task_uid"])
		imgUID := strVal(row["image_uid"])
		if taskUID == "" || imgUID == "" {
			continue
		}
		pairKey := taskUID + "|" + imgUID
		if _, dup := seenPair[pairKey]; dup {
			continue
		}
		seenPair[pairKey] = struct{}{}
		out = append(out, RunningContainerImage{
			TaskUID:     taskUID,
			TaskARN:     strVal(row["task_arn"]),
			TaskID:      strVal(row["task_id"]),
			TaskName:    strVal(row["task_name"]),
			ImageUID:    imgUID,
			ImageDigest: strVal(row["image_digest"]),
			ImageRef:    strVal(row["image_ref"]),
			Repository:  strVal(row["repository"]),
			CVEs:        []ContainerImageCVE{},
		})
		if _, dup := imageUIDSet[imgUID]; !dup {
			imageUIDSet[imgUID] = struct{}{}
			imageUIDs = append(imageUIDs, imgUID)
		}
	}
	if len(imageUIDs) == 0 {
		return out, false, truncated, nil
	}
	sort.Strings(imageUIDs)
	perImageLimit := perImageCVECap(limit)
	statsByImage, withheld, cveTruncated, err := fetchContainerImageCVEs(ctx, deps, imageUIDs, perImageLimit, access, grantIDs)
	if err != nil {
		return nil, false, false, err
	}
	truncated = truncated || cveTruncated

	for i := range out {
		stats := statsByImage[out[i].ImageUID]
		cves := stats.cves
		sortContainerImageCVEs(cves)
		if stats.hasExactCounts {
			out[i].CVECount = stats.cveCount
			out[i].CriticalCount = stats.criticalCount
			out[i].HighCount = stats.highCount
		} else {
			out[i].CVECount = len(cves)
			for _, cve := range cves {
				switch strings.ToUpper(cve.SeverityLabel) {
				case "CRITICAL":
					out[i].CriticalCount++
				case "HIGH":
					out[i].HighCount++
				}
			}
		}
		var tCVE bool
		cves, tCVE = trimToLimit(cves, perImageLimit)
		truncated = truncated || tCVE || out[i].CVECount > len(cves)
		if cves == nil {
			cves = []ContainerImageCVE{}
		}
		out[i].CVEs = cves
	}
	return out, withheld, truncated, nil
}

func perImageCVECap(limit int) int {
	if limit <= 0 || limit > maxPerImageCVELimit {
		return maxPerImageCVELimit
	}
	return limit
}

func sortContainerImageCVEs(cves []ContainerImageCVE) {
	sort.Slice(cves, func(a, b int) bool {
		if cves[a].SeverityRank != cves[b].SeverityRank {
			return cves[a].SeverityRank > cves[b].SeverityRank
		}
		epssA, epssB := float64(0), float64(0)
		if cves[a].EPSSScore != nil {
			epssA = *cves[a].EPSSScore
		}
		if cves[b].EPSSScore != nil {
			epssB = *cves[b].EPSSScore
		}
		if epssA != epssB {
			return epssA > epssB
		}
		return cves[a].UID < cves[b].UID
	})
}

func fetchContainerImageCVEs(
	ctx context.Context,
	deps Dependencies,
	imageUIDs []string,
	perImageLimit int,
	access querycontract.RepositoryAccessFilter,
	grantIDs []string,
) (map[string]imageCVEStats, bool, bool, error) {
	cveCypher := hostContainerImageCVEsCypher
	cveParams := map[string]any{
		"image_uids":      imageUIDs,
		"per_image_limit": perImageLimit + 1,
		"image_limit":     len(imageUIDs),
	}
	if access.Scoped() {
		cveCypher = hostContainerImageCVEsScopedCypher
		cveParams["allowed_scope_ids"] = grantIDs
	}
	aggRows, err := deps.Neo4j.Run(ctx, cveCypher, cveParams)
	if err != nil {
		return nil, false, false, err
	}
	truncated := false
	withheld := false
	statsByImage := make(map[string]imageCVEStats, len(imageUIDs))
	for _, row := range aggRows {
		imgUID := strVal(row["image_uid"])
		if imgUID == "" {
			continue
		}
		rawItems := extractNestedMaps(row["cves"])
		seen := make(map[string]struct{}, len(rawItems))
		cves := make([]ContainerImageCVE, 0, len(rawItems))
		droppedByGrant := false
		for _, item := range rawItems {
			if access.Scoped() && !findingRowAllowedForGrant(item, grantIDs) {
				withheld = true
				droppedByGrant = true
				continue
			}
			findingUID := strVal(item["uid"])
			if findingUID == "" {
				continue
			}
			if _, dup := seen[findingUID]; dup {
				continue
			}
			seen[findingUID] = struct{}{}
			cves = append(cves, decodeContainerImageCVE(findingUID, item))
		}
		exactCount := intVal(row["cve_count"])
		hasExact := !droppedByGrant && exactCount >= len(cves)
		if hasExact && exactCount > perImageLimit {
			truncated = true
		}
		statsByImage[imgUID] = imageCVEStats{
			cves:           cves,
			cveCount:       exactCount,
			criticalCount:  intVal(row["critical_count"]),
			highCount:      intVal(row["high_count"]),
			hasExactCounts: hasExact,
		}
	}
	if access.Scoped() && !withheld {
		ungrantedRows, err := deps.Neo4j.Run(ctx, hostContainerImageCVEsUngrantedCypher, map[string]any{
			"image_uids":        imageUIDs,
			"allowed_scope_ids": grantIDs,
		})
		if err != nil {
			return nil, false, false, err
		}
		if len(ungrantedRows) > 0 {
			withheld = true
		}
	}
	return statsByImage, withheld, truncated, nil
}

func extractNestedMaps(raw any) []map[string]any {
	switch typed := raw.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, elem := range typed {
			if m, ok := elem.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}

func decodeContainerImageCVE(findingUID string, row map[string]any) ContainerImageCVE {
	return ContainerImageCVE{
		UID:              findingUID,
		CVEID:            strVal(row["cve_id"]),
		SourceService:    strVal(row["source_service"]),
		FindingID:        strVal(row["finding_id"]),
		FindingType:      strVal(row["finding_type"]),
		SeverityLabel:    strVal(row["severity_label"]),
		SeverityRank:     intVal(row["severity_rank"]),
		Title:            truncateString(strVal(row["title"]), maxSummaryLength),
		PackageName:      strVal(row["package_name"]),
		InstalledVersion: strVal(row["installed_version"]),
		FixedVersion:     strVal(row["fixed_version"]),
		FixAvailable:     optBoolVal(row["fix_available"]),
		ExploitAvailable: optBoolVal(row["exploit_available"]),
		EPSSScore:        optFloatVal(row["epss_score"]),
		LastSeenAt:       strVal(row["last_seen_at"]),
	}
}
