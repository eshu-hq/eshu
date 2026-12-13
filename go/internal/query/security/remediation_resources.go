// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func (h *Handler) listRemediationResources(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer,
		r,
		telemetry.SpanQuerySecurityRemediationResources,
		routeSecurityRemediationResources,
		CapabilitySecurityRemediationResources,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordRemResourcesDuration(r.Context(), start, outcome)
		recordRemResourcesError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilitySecurityRemediationResources) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented,
			"per-resource remediation rollups require authoritative graph truth",
			querycontract.ErrorCodeUnsupportedCapability,
			CapabilitySecurityRemediationResources,
			h.profile(),
			querycontract.RequiredProfile(CapabilitySecurityRemediationResources),
		)
		return
	}

	pq, err := parseRemediationResourcesParams(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordRemResourcesDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := RemediationResourcesResponse{
			Resources:  []RemediationResourceItem{},
			Count:      0,
			Limit:      pq.Limit,
			Offset:     pq.Offset,
			Pagination: pagination.OffsetExact(0, pq.Limit, pq.Offset, 0, false, ""),
			Filters:    pq.Filters,
			Scoped:     true,
		}
		truth := querycontract.BuildTruthEnvelope(
			h.profile(),
			CapabilitySecurityRemediationResources,
			querycontract.TruthBasisNoBackendRead,
			querycontract.ReasonEmptyGrantNoBackendRead,
		)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}

	if h == nil || h.Neo4j == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "graph backend is unavailable")
		return
	}

	cypher, params := buildRemediationResourcesRollupQuery(access, pq)
	rows, err := h.Neo4j.Run(r.Context(), cypher, params)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityRemediationResources) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "per-resource remediation rollup query failed")
		return
	}

	truncated := false
	if len(rows) > pq.Limit {
		truncated = true
		rows = rows[:pq.Limit]
	}

	items, resourceUIDs, accountIDs := decodeRemediationResourceRows(rows, access)

	capCypher, capParams := buildCollectorCapProbeQuery(access, pq.Filters.AccountID)
	capRows, capErr := h.Neo4j.Run(r.Context(), capCypher, capParams)
	if capErr != nil {
		h.warnEnrichmentErr(r.Context(), routeSecurityRemediationResources, "collector_cap_probe", capErr)
	}
	cappedAccountSet, cappedAccounts := decodeCappedAccountFeeds(capRows, &accountIDs)

	var enrichOmissions []querycontract.TruthOmission
	if len(resourceUIDs) > 0 {
		enrichOmissions = h.enrichRemediationResources(r.Context(), access, items, resourceUIDs)
	}
	h.applyRemediationAccountMetadata(r.Context(), access, items, cappedAccounts, cappedAccountSet, accountIDs)

	anyCapReached := len(cappedAccounts) > 0
	nextOff := nextSecurityOffset(pq.Offset, len(items), truncated, maxOffset)
	pg := pagination.OffsetLowerBound(len(items), pq.Limit, pq.Offset, truncated, "")
	if nextOff == nil {
		pg.NextArgs = nil
	}
	resp := RemediationResourcesResponse{
		Resources:           items,
		Count:               len(items),
		Limit:               pq.Limit,
		Offset:              pq.Offset,
		NextOffset:          nextOff,
		Truncated:           truncated,
		Pagination:          pg,
		CollectorCapReached: anyCapReached,
		CappedAccounts:      cappedAccounts,
		Filters:             pq.Filters,
		Scoped:              access.Scoped(),
	}
	truth := buildRemediationResourcesTruth(h.profile(), resp, capErr, enrichOmissions)

	recordRemResourcesDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.result_count", resp.Count),
		attribute.Bool("eshu.collector_cap_reached", anyCapReached),
	)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func decodeRemediationResourceRows(
	rows []map[string]any,
	access querycontract.RepositoryAccessFilter,
) ([]RemediationResourceItem, []string, []string) {
	items := make([]RemediationResourceItem, 0, len(rows))
	resourceUIDs := make([]string, 0, len(rows))
	accountIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		item := decodeRemediationResourceRow(row, access)
		items = append(items, item)
		if item.ResourceUID != "" {
			resourceUIDs = append(resourceUIDs, item.ResourceUID)
		}
		if item.AccountID != "" {
			accountIDs = append(accountIDs, item.AccountID)
		}
	}
	return items, resourceUIDs, accountIDs
}

func decodeCappedAccountFeeds(
	capRows []map[string]any,
	accountIDs *[]string,
) (map[string]struct{}, []CappedAccountFeed) {
	cappedAccountSet := make(map[string]struct{}, len(capRows))
	cappedAccounts := make([]CappedAccountFeed, 0, len(capRows))
	for _, row := range capRows {
		acctID := stringValue(row["account_id"])
		svc := stringValue(row["source_service"])
		cnt := intValue(row["observed_count"])
		if acctID == "" || cnt < collectorFindingCap {
			continue
		}
		cappedAccountSet[acctID] = struct{}{}
		*accountIDs = append(*accountIDs, acctID)
		cappedAccounts = append(cappedAccounts, CappedAccountFeed{
			AccountID:     acctID,
			SourceService: svc,
			ObservedCount: cnt,
		})
	}
	return cappedAccountSet, cappedAccounts
}

func (h *Handler) applyRemediationAccountMetadata(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	items []RemediationResourceItem,
	cappedAccounts []CappedAccountFeed,
	cappedAccountSet map[string]struct{},
	accountIDs []string,
) {
	accountNames := h.hydrateAccountNames(ctx, access, routeSecurityRemediationResources, accountIDs)
	for i := range items {
		if items[i].AccountName == "" && items[i].AccountID != "" {
			items[i].AccountName = accountNames[items[i].AccountID]
		}
		if _, capped := cappedAccountSet[items[i].AccountID]; capped {
			items[i].CollectorCapReached = true
		}
	}
	for i := range cappedAccounts {
		if name := accountNames[cappedAccounts[i].AccountID]; name != "" {
			cappedAccounts[i].AccountName = name
		}
	}
}

func buildRemediationResourcesTruth(
	profile querycontract.QueryProfile,
	resp RemediationResourcesResponse,
	capErr error,
	enrichOmissions []querycontract.TruthOmission,
) *querycontract.TruthEnvelope {
	truth := querycontract.BuildTruthEnvelope(
		profile,
		CapabilitySecurityRemediationResources,
		querycontract.TruthBasisAuthoritativeGraph,
		"aggregated per CloudResource across active CloudSecurityFinding, TerraformStateResource, Repository/CODEOWNERS, and ToxicCombinationFinding nodes in Neo4j",
	)
	truth.Truncated = resp.Truncated
	var omissions []querycontract.TruthOmission
	if len(resp.Resources) == 0 && !resp.Truncated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "resources",
			Detail:  "NOT_OBSERVED: no cloud resources with active security findings matched query filters",
			Total:   0,
		})
	}
	if resp.CollectorCapReached {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "collector_cap",
			Detail:  fmt.Sprintf("one or more account security feeds reached the %d-finding collector cap; per-resource finding counts may represent a lower bound", collectorFindingCap),
			Total:   len(resp.CappedAccounts),
		})
	}
	if capErr != nil {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "collector_cap_probe",
			Detail:  "collector cap probe query failed; collector_cap_reached could not be verified",
		})
	}
	omissions = append(omissions, enrichOmissions...)
	truth.Omissions = omissions
	return truth
}

func decodeRemediationResourceRow(row map[string]any, access querycontract.RepositoryAccessFilter) RemediationResourceItem {
	total := intValue(row["total_findings"])
	insp := intValue(row["inspector2_count"])
	gd := intValue(row["guardduty_count"])
	sh := intValue(row["securityhub_count"])
	other := total - (insp + gd + sh)
	if other < 0 {
		other = 0
	}
	bySev := make(map[string]int, 5)
	for _, pair := range []struct {
		key string
		col string
	}{
		{"CRITICAL", "critical_count"},
		{"HIGH", "high_count"},
		{"MEDIUM", "medium_count"},
		{"LOW", "low_count"},
		{"INFORMATIONAL", "informational_count"},
	} {
		if n := intValue(row[pair.col]); n > 0 {
			bySev[pair.key] = n
		}
	}

	repoID := stringValue(row["owning_repo_id"])
	if repoID != "" && access.Scoped() && !access.AllowsRepositoryID(repoID) {
		repoID = ""
	}

	return RemediationResourceItem{
		ResourceUID:           stringValue(row["resource_uid"]),
		ResourceARN:           stringValue(row["resource_arn"]),
		ResourceID:            stringValue(row["resource_id"]),
		ResourceType:          stringValue(row["resource_type"]),
		ResourceName:          stringValue(row["resource_name"]),
		AccountID:             stringValue(row["account_id"]),
		Region:                stringValue(row["region"]),
		TotalFindings:         total,
		Inspector2Count:       insp,
		GuardDutyCount:        gd,
		SecurityHubCount:      sh,
		OtherFindingsCount:    other,
		BySeverity:            bySev,
		ExploitAvailableCount: intValue(row["exploit_available_count"]),
		FixAvailableCount:     intValue(row["fix_available_count"]),
		RepoID:                repoID,
	}
}

func (h *Handler) enrichRemediationResources(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	items []RemediationResourceItem,
	resourceUIDs []string,
) []querycontract.TruthOmission {
	var omissions []querycontract.TruthOmission
	recordOmission := func(stage string, err error) {
		h.warnEnrichmentErr(ctx, routeSecurityRemediationResources, stage, err)
		omissions = append(omissions, querycontract.TruthOmission{
			Section: stage,
			Detail:  fmt.Sprintf("%s enrichment query failed; affected resource fields may be incomplete", stage),
		})
	}

	// 1. Terraform state address hydration.
	tfCypher, tfParams := buildRemediationResourceTFStateQuery(access, resourceUIDs)
	if tfRows, err := h.Neo4j.Run(ctx, tfCypher, tfParams); err != nil {
		recordOmission("terraform_state", err)
	} else {
		tfByUID := make(map[string]string, len(tfRows))
		for _, row := range tfRows {
			uid := stringValue(row["resource_uid"])
			addr := stringValue(row["terraform_state_address"])
			if uid != "" && addr != "" {
				if _, exists := tfByUID[uid]; !exists {
					tfByUID[uid] = addr
				}
			}
		}
		for i := range items {
			if addr := tfByUID[items[i].ResourceUID]; addr != "" {
				items[i].TerraformStateAddress = addr
			}
		}
	}

	// 2. Fallback owning repo resolution from Terraform HCL declarations for resources missing r.owning_repo_id.
	missingRepoUIDs := make([]string, 0, len(items))
	for _, it := range items {
		if it.RepoID == "" && it.ResourceUID != "" {
			missingRepoUIDs = append(missingRepoUIDs, it.ResourceUID)
		}
	}
	if len(missingRepoUIDs) > 0 {
		if tfRepoRows, err := h.Neo4j.Run(ctx, remediationResourceTFRepoCypher, map[string]any{"resource_uids": missingRepoUIDs}); err != nil {
			recordOmission("terraform_repo", err)
		} else {
			repoByUID := make(map[string]string, len(tfRepoRows))
			for _, row := range tfRepoRows {
				uid := stringValue(row["resource_uid"])
				rid := stringValue(row["repo_id"])
				if uid == "" || rid == "" {
					continue
				}
				if access.Scoped() && !access.AllowsRepositoryID(rid) {
					continue
				}
				if _, exists := repoByUID[uid]; !exists {
					repoByUID[uid] = rid
				}
			}
			for i := range items {
				if items[i].RepoID == "" {
					items[i].RepoID = repoByUID[items[i].ResourceUID]
				}
			}
		}
	}

	// 3. Repository slug and effective_owner hydration.
	repoIDSet := make(map[string]struct{}, len(items))
	for _, it := range items {
		if it.RepoID != "" {
			repoIDSet[it.RepoID] = struct{}{}
		}
	}
	if len(repoIDSet) > 0 {
		repoIDs := make([]string, 0, len(repoIDSet))
		for rid := range repoIDSet {
			repoIDs = append(repoIDs, rid)
		}
		sort.Strings(repoIDs)

		if repoRows, err := h.Neo4j.Run(ctx, remediationResourceReposCypher, map[string]any{"repo_ids": repoIDs}); err != nil {
			recordOmission("repository_slug", err)
		} else {
			slugByRepo := make(map[string]string, len(repoRows))
			for _, row := range repoRows {
				rid := stringValue(row["repo_id"])
				slug := stringValue(row["repo_slug"])
				if slug == "" {
					slug = deriveRepoSlugFromRemoteURL(stringValue(row["remote_url"]))
				}
				if rid != "" && slug != "" {
					slugByRepo[rid] = slug
				}
			}
			for i := range items {
				if items[i].RepoID != "" {
					items[i].RepoSlug = slugByRepo[items[i].RepoID]
				}
			}
		}

		if ownerRows, err := h.Neo4j.Run(ctx, remediationResourceCodeownersCypher, map[string]any{"repo_ids": repoIDs}); err != nil {
			recordOmission("effective_owner", err)
		} else {
			ownerByRepo := make(map[string]string, len(ownerRows))
			for _, row := range ownerRows {
				rid := stringValue(row["repo_id"])
				ref := stringValue(row["owner_ref"])
				if rid != "" && ref != "" {
					if _, exists := ownerByRepo[rid]; !exists {
						ownerByRepo[rid] = ref
					}
				}
			}
			for i := range items {
				if items[i].RepoID != "" {
					items[i].EffectiveOwner = ownerByRepo[items[i].RepoID]
				}
			}
		}
	}

	// 4. Toxic combination peak risk score hydration.
	toxicCypher, toxicParams := buildRemediationResourceToxicScoreQuery(access, resourceUIDs)
	if toxicRows, err := h.Neo4j.Run(ctx, toxicCypher, toxicParams); err != nil {
		recordOmission("toxic_risk_score", err)
	} else {
		scoreByUID := make(map[string]int, len(toxicRows))
		for _, row := range toxicRows {
			uid := stringValue(row["resource_uid"])
			if uid != "" {
				scoreByUID[uid] = intValue(row["toxic_risk_score"])
			}
		}
		for i := range items {
			if score, ok := scoreByUID[items[i].ResourceUID]; ok {
				items[i].ToxicRiskScore = score
			}
		}
	}
	return omissions
}

func (h *Handler) warnEnrichmentErr(ctx context.Context, route, stage string, err error) {
	trace.SpanFromContext(ctx).RecordError(err)
	if h != nil && h.Logger != nil {
		h.Logger.WarnContext(ctx, "security enrichment query failed; continuing with partial fields",
			"route", route,
			"stage", stage,
			"error", truncateText(err.Error(), 256),
		)
	}
}

func deriveRepoSlugFromRemoteURL(remoteURL string) string {
	s := strings.TrimSpace(remoteURL)
	s = strings.TrimSuffix(s, ".git")
	if s == "" {
		return ""
	}
	if idx := strings.Index(s, "://"); idx >= 0 {
		s = s[idx+3:]
		if slash := strings.Index(s, "/"); slash >= 0 {
			return strings.Trim(s[slash+1:], "/")
		}
		return ""
	}
	if colon := strings.Index(s, ":"); colon >= 0 && !strings.Contains(s[:colon], "/") {
		return strings.Trim(s[colon+1:], "/")
	}
	return strings.Trim(s, "/")
}
