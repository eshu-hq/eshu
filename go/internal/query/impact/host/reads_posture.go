// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/eol"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func newEmptyCodeAndIaCSection() CodeAndIaCOwnershipSection {
	return CodeAndIaCOwnershipSection{
		Status:              statusNotObserved,
		TerraformHCLHandles: []TerraformHCLHandle{},
		DeploymentPipelines: []DeploymentPipelineRef{},
		Authoritative: AuthoritativeOwnership{
			Workloads:      []WorkloadOwnership{},
			TerraformState: []TerraformStateOwnership{},
			Repositories:   []RepositoryOwnership{},
		},
		HeuristicTagCandidates: []TagCorrelatedCandidate{},
	}
}

func collectOwnershipCheckNodes(wiRows, tfRows, tagRows []map[string]any, scoped bool) ([]string, []ownership.Node) {
	var tfUIDs []string
	var checkNodes []ownership.Node
	if scoped {
		for _, row := range wiRows {
			checkNodes = append(checkNodes, ownership.Node{
				ID:     strVal(row["instance_id"]),
				UID:    strVal(row["instance_uid"]),
				RepoID: strVal(row["repo_id"]),
				Labels: nonEmptyLabels(strSliceVal(row["wi_labels"]), "WorkloadInstance"),
			})
		}
	}
	for _, row := range tfRows {
		uid := strVal(row["tsr_uid"])
		if uid == "" {
			continue
		}
		tfUIDs = append(tfUIDs, uid)
		if scoped {
			checkNodes = append(checkNodes, ownership.Node{
				ID: uid, UID: uid, Labels: nonEmptyLabels(strSliceVal(row["tsr_labels"]), "TerraformStateResource"),
			})
		}
	}
	if scoped {
		for _, row := range tagRows {
			if uid := strVal(row["tsr_uid"]); uid != "" {
				checkNodes = append(checkNodes, ownership.Node{
					ID: uid, UID: uid, Labels: nonEmptyLabels(strSliceVal(row["tsr_labels"]), "TerraformStateResource"),
				})
			}
		}
	}
	return tfUIDs, checkNodes
}

func buildCodeAndIaCSection(
	wiRows, tfRows, tagRows, codeRows []map[string]any,
	access querycontract.RepositoryAccessFilter,
	verdict ownership.Verdict,
	grantIDs []string,
) (CodeAndIaCOwnershipSection, []string) {
	sec := newEmptyCodeAndIaCSection()
	repoMap := make(map[string]RepositoryOwnership)

	seenWorkloads := make(map[string]struct{}, len(wiRows))
	for _, row := range wiRows {
		instID := strVal(row["instance_id"])
		instUID := strVal(row["instance_uid"])
		dedupKey := instUID + "\x00" + instID
		if _, dup := seenWorkloads[dedupKey]; dup {
			continue
		}
		seenWorkloads[dedupKey] = struct{}{}
		repoID := strVal(row["repo_id"])
		defRepoID := strVal(row["def_repo_id"])
		scopeID := strVal(row["wi_scope_id"])
		node := ownership.Node{ID: instID, UID: instUID, RepoID: repoID, Labels: nonEmptyLabels(strSliceVal(row["wi_labels"]), "WorkloadInstance")}
		if access.Scoped() && !admittedDirectly(scopeID, repoID, defRepoID, access, grantIDs) && !verdict.Admits(node) {
			continue
		}
		sec.Authoritative.Workloads = append(sec.Authoritative.Workloads, WorkloadOwnership{
			InstanceID:   instID,
			InstanceUID:  instUID,
			WorkloadID:   strVal(row["workload_id"]),
			WorkloadName: strVal(row["workload_name"]),
			Environment:  strVal(row["environment"]),
			RepoID:       repoID,
		})
		if defRepoID != "" && (!access.Scoped() || access.AllowsRepositoryID(defRepoID)) {
			repoMap[defRepoID] = RepositoryOwnership{RepoID: defRepoID, Name: strVal(row["def_repo_name"]), LinkSource: "workload_uses"}
		} else if repoID != "" && (!access.Scoped() || access.AllowsRepositoryID(repoID)) {
			repoMap[repoID] = RepositoryOwnership{RepoID: repoID, LinkSource: "workload_uses"}
		}
	}

	tfCodeByTSR := make(map[string]map[string]any)
	for _, cr := range codeRows {
		uid := strVal(cr["tsr_uid"])
		if _, ok := tfCodeByTSR[uid]; !ok {
			tfCodeByTSR[uid] = cr
		}
		rid := strVal(cr["repo_id"])
		if rid != "" && (!access.Scoped() || access.AllowsRepositoryID(rid)) {
			repoMap[rid] = RepositoryOwnership{RepoID: rid, Name: strVal(cr["repo_name"]), LinkSource: "terraform_state"}
		}
	}

	for _, row := range tfRows {
		uid := strVal(row["tsr_uid"])
		scopeID := strVal(row["tsr_scope_id"])
		cr := tfCodeByTSR[uid]
		rid := strVal(cr["repo_id"])
		node := ownership.Node{ID: uid, UID: uid, Labels: nonEmptyLabels(strSliceVal(row["tsr_labels"]), "TerraformStateResource")}
		if access.Scoped() && !admittedDirectly(scopeID, rid, "", access, grantIDs) && !verdict.Admits(node) {
			continue
		}
		var filePath string
		if cr != nil && (!access.Scoped() || access.AllowsRepositoryID(rid)) {
			filePath = strVal(cr["file_path"])
		} else {
			rid = ""
		}
		sec.Authoritative.TerraformState = append(sec.Authoritative.TerraformState, TerraformStateOwnership{
			UID:          uid,
			Address:      strVal(row["address"]),
			ResourceType: strVal(row["resource_type"]),
			ModuleUID:    strVal(row["module_uid"]),
			ModuleSource: strVal(row["module_source"]),
			RepoID:       rid,
			FilePath:     filePath,
		})
	}

	for _, row := range tagRows {
		uid := strVal(row["tsr_uid"])
		scopeID := strVal(row["tsr_scope_id"])
		node := ownership.Node{ID: uid, UID: uid, Labels: nonEmptyLabels(strSliceVal(row["tsr_labels"]), "TerraformStateResource")}
		if access.Scoped() && !admittedDirectly(scopeID, "", "", access, grantIDs) && !verdict.Admits(node) {
			continue
		}
		tier := strVal(row["provenance_tier"])
		if tier == "" {
			tier = "tag_candidate"
		}
		sec.HeuristicTagCandidates = append(sec.HeuristicTagCandidates, TagCorrelatedCandidate{
			TerraformStateUID:      uid,
			Address:                strVal(row["address"]),
			ResourceType:           strVal(row["resource_type"]),
			ProvenanceTier:         tier,
			Confidence:             floatVal(row["confidence"]),
			MatchedTagKeys:         strSliceVal(row["matched_tag_keys"]),
			NormalizedTagSignature: strVal(row["normalized_tag_signature"]),
			ResolutionMode:         strVal(row["resolution_mode"]),
		})
	}

	repoIDs := make([]string, 0, len(repoMap))
	for rid := range repoMap {
		repoIDs = append(repoIDs, rid)
	}
	sort.Strings(repoIDs)
	for _, rid := range repoIDs {
		sec.Authoritative.Repositories = append(sec.Authoritative.Repositories, repoMap[rid])
	}

	if len(sec.Authoritative.Workloads) > 0 || len(sec.Authoritative.TerraformState) > 0 || len(sec.Authoritative.Repositories) > 0 || len(sec.HeuristicTagCandidates) > 0 {
		sec.Status = statusObserved
	}
	return sec, repoIDs
}

const repoAdvisoriesCypher = `UNWIND $repo_ids AS requested_repo_id
MATCH (repo:Repository {id: requested_repo_id})-[aff:AFFECTED_BY]->(ag:AdvisoryGroup)
RETURN repo.id AS repo_id,
       coalesce(ag.id, '') AS advisory_group_id,
       coalesce(ag.cve_ids, []) AS cve_ids,
       coalesce(ag.advisory_ids, []) AS advisory_ids,
       coalesce(aff.ecosystem, '') AS ecosystem,
       coalesce(aff.purl, '') AS purl
ORDER BY advisory_group_id ASC
LIMIT $limit`

const repoDeclaredRuntimesCypher = `UNWIND $repo_ids AS requested_repo_id
MATCH (repo:Repository {id: requested_repo_id})-[:DECLARES_RUNTIME]->(rd:RuntimeDeclaration)
RETURN repo.id AS repo_id,
       coalesce(rd.runtime, '') AS runtime,
       coalesce(rd.raw_spec, '') AS raw_spec,
       coalesce(rd.spec_kind, '') AS spec_kind,
       rd.version_major AS version_major,
       rd.version_minor AS version_minor,
       coalesce(rd.distribution, '') AS distribution
ORDER BY repo_id ASC, runtime ASC
LIMIT $limit`

func readHostPostureSection(
	ctx context.Context,
	deps Dependencies,
	cand *hostCandidate,
	repoIDs []string,
	limit int,
	access querycontract.RepositoryAccessFilter,
	grantIDs []string,
) (HostPostureSection, bool, bool, bool, error) {
	sec := HostPostureSection{
		Status:                 statusNotObserved,
		IMDSv2Required:         cand.IMDSv2Required,
		IMDSHTTPEndpoint:       cand.IMDSHTTPEndpoint,
		IMDSPutHopLimit:        cand.IMDSPutHopLimit,
		InstanceProfileARN:     cand.InstanceProfileARN,
		Applications:           []SSMApplication{},
		EOLFindings:            []EOLFinding{},
		Advisories:             []AdvisoryFinding{},
		RunningContainerImages: []RunningContainerImage{},
		ToxicCombinations:      []ToxicFindingRef{},
	}
	truncated := false
	withheldToxic := false

	if cand.Identity.ResourceID != "" {
		platRows, err := deps.Neo4j.Run(ctx, ssmPlatformCypher, map[string]any{"instance_id": cand.Identity.ResourceID})
		if err != nil {
			return sec, false, false, false, err
		}
		for _, row := range platRows {
			if matchesHostScope(cand.Identity.AccountID, cand.Identity.Region, strVal(row["account_id"]), strVal(row["region"])) {
				sec.Platform = &SSMPlatform{
					PlatformType:    strVal(row["platform_type"]),
					PlatformName:    strVal(row["platform_name"]),
					PlatformVersion: strVal(row["platform_version"]),
					SourceFactID:    strVal(row["source_fact_id"]),
				}
				break
			}
		}

		appRows, err := deps.Neo4j.Run(ctx, ssmAppsCypher, map[string]any{"instance_id": cand.Identity.ResourceID, "limit": limit + 1})
		if err != nil {
			return sec, false, false, false, err
		}
		for _, row := range appRows {
			if matchesHostScope(cand.Identity.AccountID, cand.Identity.Region, strVal(row["account_id"]), strVal(row["region"])) {
				sec.Applications = append(sec.Applications, SSMApplication{
					Name:         strVal(row["name"]),
					Version:      strVal(row["version"]),
					Release:      strVal(row["release"]),
					Architecture: strVal(row["architecture"]),
					SourceFactID: strVal(row["source_fact_id"]),
				})
			}
		}
		var tApps bool
		sec.Applications, tApps = trimToLimit(sec.Applications, limit)
		truncated = truncated || tApps || len(appRows) > limit
	}

	toxicLimit := sectionFetchLimit(access.Scoped(), limit)
	toxicRows, err := deps.Neo4j.Run(ctx, toxicFindingsForHostCypher, map[string]any{"uid": cand.Identity.UID, "limit": toxicLimit})
	if err != nil {
		return sec, false, false, false, err
	}
	if access.Scoped() && len(toxicRows) >= toxicLimit {
		truncated = true
	}
	for _, row := range toxicRows {
		scopeID := strVal(row["scope_id"])
		if access.Scoped() && (scopeID == "" || !slices.Contains(grantIDs, scopeID)) {
			withheldToxic = true
			continue
		}
		sec.ToxicCombinations = append(sec.ToxicCombinations, ToxicFindingRef{
			UID:               strVal(row["uid"]),
			RuleID:            strVal(row["rule_id"]),
			Title:             truncateString(strVal(row["title"]), maxSummaryLength),
			Severity:          strVal(row["severity"]),
			RiskScore:         intVal(row["risk_score"]),
			FactorCount:       intVal(row["factor_count"]),
			OmittedCollectors: strSliceVal(row["omitted_collectors"]),
		})
	}
	var tToxic bool
	sec.ToxicCombinations, tToxic = trimToLimit(sec.ToxicCombinations, limit)
	truncated = truncated || tToxic

	var runtimeRows []map[string]any
	if len(repoIDs) > 0 {
		advRows, err := deps.Neo4j.Run(ctx, repoAdvisoriesCypher, map[string]any{"repo_ids": repoIDs, "limit": limit + 1})
		if err != nil {
			return sec, false, false, false, err
		}
		advRows, tAdv := trimToLimit(advRows, limit)
		truncated = truncated || tAdv
		for _, row := range advRows {
			sec.Advisories = append(sec.Advisories, AdvisoryFinding{
				RepoID:          strVal(row["repo_id"]),
				AdvisoryGroupID: strVal(row["advisory_group_id"]),
				CVEIDs:          strSliceVal(row["cve_ids"]),
				AdvisoryIDs:     strSliceVal(row["advisory_ids"]),
				Ecosystem:       strVal(row["ecosystem"]),
				PURL:            strVal(row["purl"]),
			})
		}
		runtimeRows, err = deps.Neo4j.Run(ctx, repoDeclaredRuntimesCypher, map[string]any{"repo_ids": repoIDs, "limit": limit + 1})
		if err != nil {
			return sec, false, false, false, err
		}
		var tRT bool
		runtimeRows, tRT = trimToLimit(runtimeRows, limit)
		truncated = truncated || tRT
	}

	var eolTruncated bool
	sec.EOLFindings, eolTruncated = evaluateHostEOL(sec.Platform, sec.Applications, runtimeRows, limit, time.Now().UTC())
	truncated = truncated || eolTruncated

	runningImages, withheldImgCVEs, tImages, err := readHostRunningContainerImages(ctx, deps, cand.Identity.UID, limit, access, grantIDs)
	if err != nil {
		return sec, false, false, false, err
	}
	sec.RunningContainerImages = runningImages
	truncated = truncated || tImages

	if sec.IMDSv2Required != nil || sec.IMDSHTTPEndpoint != "" || sec.InstanceProfileARN != "" ||
		sec.Platform != nil || len(sec.Applications) > 0 || len(sec.EOLFindings) > 0 ||
		len(sec.Advisories) > 0 || len(sec.RunningContainerImages) > 0 || len(sec.ToxicCombinations) > 0 {
		sec.Status = statusObserved
	}
	return sec, withheldToxic, withheldImgCVEs, truncated, nil
}

func evaluateHostEOL(plat *SSMPlatform, apps []SSMApplication, runtimeRows []map[string]any, limit int, now time.Time) ([]EOLFinding, bool) {
	out := []EOLFinding{}
	seen := make(map[string]struct{})
	eolTruncated := false
	addAnswer := func(subject, source, repoID string, ans eol.Answer) {
		if ans.Status != eol.StatusEOL && ans.Status != eol.StatusSupportEnding {
			return
		}
		key := source + "|" + subject + "|" + ans.Cycle
		if _, dup := seen[key]; dup {
			return
		}
		if len(out) >= limit {
			eolTruncated = true
			return
		}
		seen[key] = struct{}{}
		out = append(out, EOLFinding{
			Subject:           subject,
			Source:            source,
			Product:           ans.Product,
			Cycle:             ans.Cycle,
			Status:            ans.Status,
			EOLDate:           ans.EOLDate,
			SupportDate:       ans.SupportDate,
			MaintenanceStatus: ans.MaintenanceStatus,
			RepoID:            repoID,
		})
	}

	if plat != nil && plat.PlatformName != "" && plat.PlatformVersion != "" {
		ans := eol.ResolveProduct(plat.PlatformName, "", plat.PlatformVersion, now)
		addAnswer(plat.PlatformName+" "+plat.PlatformVersion, "ssm_platform", "", ans)
	}
	for _, app := range apps {
		if eolTruncated {
			break
		}
		if app.Name == "" || app.Version == "" {
			continue
		}
		normName := eol.NormalizeSSMProduct(app.Name)
		ans := eol.ResolveProduct(normName, "", app.Version, now)
		if ans.Status == eol.StatusEOL || ans.Status == eol.StatusSupportEnding {
			addAnswer(app.Name+" "+app.Version, "ssm_application", "", ans)
			continue
		}
		if maj, minVal, hasMinor, ok := parseMajorMinorVersion(app.Version); ok {
			fans := eol.ResolveFrameworkEOL(normName, maj, minVal, hasMinor, now)
			if fans.Status == eol.StatusEOL || fans.Status == eol.StatusSupportEnding {
				addAnswer(app.Name+" "+app.Version, "ssm_application", "", eol.Answer{
					Status:      fans.Status,
					Product:     fans.Framework,
					Cycle:       fans.Cycle,
					EOLDate:     fans.EOLDate,
					SupportDate: fans.SupportDate,
				})
			}
		}
	}
	for _, row := range runtimeRows {
		if eolTruncated {
			break
		}
		rt := strVal(row["runtime"])
		raw := strVal(row["raw_spec"])
		dist := strVal(row["distribution"])
		repoID := strVal(row["repo_id"])
		ans := eol.ResolveProduct(rt, dist, raw, now)
		if ans.Status == eol.StatusUnknown {
			if maj := optIntVal(row["version_major"]); maj != nil && *maj > 0 {
				var mn int
				hasMinor := false
				if minPtr := optIntVal(row["version_minor"]); minPtr != nil && *minPtr >= 0 {
					mn = *minPtr
					hasMinor = true
				}
				ans = eol.ResolveDefault(rt, *maj, mn, hasMinor, now)
				if ans.Status == eol.StatusUnknown {
					fans := eol.ResolveFrameworkEOL(rt, *maj, mn, hasMinor, now)
					if fans.Status == eol.StatusEOL || fans.Status == eol.StatusSupportEnding {
						ans = eol.Answer{Status: fans.Status, Product: fans.Framework, Cycle: fans.Cycle, EOLDate: fans.EOLDate, SupportDate: fans.SupportDate}
					}
				}
			}
		}
		addAnswer(strings.TrimSpace(rt+" "+raw), "declared_runtime", repoID, ans)
	}
	return out, eolTruncated
}

func matchesHostScope(hostAcct, hostRegion, rowAcct, rowRegion string) bool {
	if hostAcct != "" && rowAcct != "" && hostAcct != rowAcct {
		return false
	}
	if hostRegion != "" && rowRegion != "" && hostRegion != rowRegion {
		return false
	}
	return true
}

func nonEmptyLabels(labels []string, fallback string) []string {
	if len(labels) > 0 {
		return labels
	}
	return []string{fallback}
}

func parseMajorMinorVersion(raw string) (major, minor int, hasMinor, ok bool) {
	cleaned := strings.TrimSpace(strings.TrimLeft(raw, "vV=^~>< "))
	if cleaned == "" {
		return 0, 0, false, false
	}
	parts := strings.Split(cleaned, ".")
	majPart := parts[0]
	if idx := strings.IndexAny(majPart, "-+ "); idx >= 0 {
		majPart = majPart[:idx]
	}
	m, err := strconv.Atoi(majPart)
	if err != nil || m <= 0 {
		return 0, 0, false, false
	}
	if len(parts) > 1 {
		minPart := parts[1]
		if idx := strings.IndexAny(minPart, "-+ "); idx >= 0 {
			minPart = minPart[:idx]
		}
		if n, err := strconv.Atoi(minPart); err == nil && n >= 0 {
			return m, n, true, true
		}
	}
	return m, 0, false, true
}
