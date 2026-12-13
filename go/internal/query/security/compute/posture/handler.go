// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package posture

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/security/exposure"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

var handlerTracer = tracing.HandlerTracer()

var validGroupBy = map[string]struct{}{
	"platform":      {},
	"account_id":    {},
	"env":           {},
	"resource_type": {},
	"exposure_tier": {},
	"eol_status":    {},
}

var validScanStatuses = map[string]struct{}{
	"ACTIVE":      {},
	"INACTIVE":    {},
	"UNSUPPORTED": {},
	"SUSPENDED":   {},
	"TRUNCATED":   {},
	"UNKNOWN":     {},
}

// Handler serves fleet compute vulnerability posture list and summary routes.
type Handler struct {
	Posture       PostureStore
	Accounts      AccountMetadataStore
	ECRReferences ECRRuntimeReferenceReader
	Profile       querycontract.QueryProfile
	Instruments   *telemetry.Instruments
	Logger        *slog.Logger
}

// Mount registers GET /api/v0/security/compute-posture and
// GET /api/v0/security/compute-posture/summary on mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/security/compute-posture", h.listComputePosture)
	mux.HandleFunc("GET /api/v0/security/compute-posture/summary", h.summarizeComputePosture)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil {
		return querycontract.ProfileProduction
	}
	return querycontract.NormalizeQueryProfile(string(h.Profile))
}

func (h *Handler) listComputePosture(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(handlerTracer, r, telemetry.SpanQuerySecurityComputePostureList, routeComputePostureList, CapabilityComputePostureList)
	defer span.End()

	finishErr := func(outcome string) {
		recordListDuration(r.Context(), start, outcome)
		recordListError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilityComputePostureList) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(w, r, http.StatusNotImplemented, "compute posture requires cloud posture read models", querycontract.ErrorCodeUnsupportedCapability, CapabilityComputePostureList, h.profile(), querycontract.RequiredProfile(CapabilityComputePostureList))
		return
	}
	pq, err := parseQuery(r, false)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	scopeIDs := grantedScopeIDs(access)
	if access.Empty() || (access.Scoped() && len(scopeIDs) == 0) {
		recordListDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := ListResponse{
			Items:      []ResourceItem{},
			Count:      0,
			Limit:      pq.Limit,
			Offset:     pq.Offset,
			Pagination: pagination.OffsetExact(0, pq.Limit, pq.Offset, 0, false, SuggestedRollupTool),
			Filters:    pq.Summary,
			Scoped:     true,
		}
		truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilityComputePostureList, querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}
	if h == nil || h.Posture == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "compute posture read store is unavailable")
		return
	}

	filter := pq.Filter
	filter.ScopeIDs = scopeIDs
	filter.Limit = pq.Limit + 1
	filter.Offset = pq.Offset

	rows, err := h.Posture.List(r.Context(), filter)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilityComputePostureList) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "compute posture query failed")
		return
	}
	truncated := len(rows) > pq.Limit
	if truncated {
		rows = rows[:pq.Limit]
	}

	exactTotal, hasExactTotal := 0, false
	if !truncated && (pq.Offset == 0 || len(rows) > 0) {
		exactTotal = pq.Offset + len(rows)
		hasExactTotal = true
	} else {
		countFilter := filter
		countFilter.Limit = 0
		countFilter.Offset = 0
		if totals, cerr := h.Posture.Count(r.Context(), countFilter); cerr == nil {
			exactTotal = int(totals.TotalResources)
			hasExactTotal = true
		} else if h.Logger != nil {
			h.Logger.WarnContext(r.Context(), "compute posture count failed; degrading pagination to lower_bound", "error", cerr)
		}
	}

	items, omissions := h.enrichItems(r.Context(), filter.ScopeIDs, filter.AccountID, rows)
	var pageMeta pagination.Metadata
	if hasExactTotal {
		pageMeta = pagination.OffsetExact(len(items), pq.Limit, pq.Offset, exactTotal, truncated, SuggestedRollupTool)
	} else {
		pageMeta = pagination.OffsetLowerBound(len(items), pq.Limit, pq.Offset, truncated, SuggestedRollupTool).WithMinTotalCount(pq.Offset + len(items))
	}

	resp := ListResponse{
		Items:      items,
		Count:      len(items),
		Limit:      pq.Limit,
		Offset:     pq.Offset,
		Truncated:  truncated,
		Pagination: pageMeta,
		Filters:    pq.Summary,
		Scoped:     access.Scoped(),
	}
	truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilityComputePostureList, querycontract.TruthBasisSemanticFacts, "served from indexed cloud_vulnerability_posture_current read model")
	truth.Omissions = omissions
	resp, truth = fitListBudget(resp, truth)

	recordListDuration(r.Context(), start, "ok")
	span.SetAttributes(attribute.String("eshu.outcome", "ok"), attribute.Int("eshu.result_count", resp.Count), attribute.Bool("eshu.truncated", resp.Truncated))
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func (h *Handler) summarizeComputePosture(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(handlerTracer, r, telemetry.SpanQuerySecurityComputePostureSummary, routeComputePostureSummary, CapabilityComputePostureSummary)
	defer span.End()

	finishErr := func(outcome string) {
		recordSummaryDuration(r.Context(), start, outcome)
		recordSummaryError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilityComputePostureSummary) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(w, r, http.StatusNotImplemented, "compute posture summary requires cloud posture read models", querycontract.ErrorCodeUnsupportedCapability, CapabilityComputePostureSummary, h.profile(), querycontract.RequiredProfile(CapabilityComputePostureSummary))
		return
	}
	pq, err := parseQuery(r, true)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	scopeIDs := grantedScopeIDs(access)
	if access.Empty() || (access.Scoped() && len(scopeIDs) == 0) {
		recordSummaryDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := SummaryResponse{
			GroupBy:    pq.GroupBy,
			Groups:     []cloudposture.PostureRollupGroup{},
			Limit:      pq.Limit,
			Offset:     pq.Offset,
			Pagination: pagination.OffsetExact(0, pq.Limit, pq.Offset, 0, false, ""),
			Filters:    pq.Summary,
			Scoped:     true,
		}
		truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilityComputePostureSummary, querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}
	if h == nil || h.Posture == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "compute posture read store is unavailable")
		return
	}

	filter := pq.Filter
	filter.ScopeIDs = scopeIDs
	totals, err := h.Posture.Count(r.Context(), filter)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilityComputePostureSummary) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "compute posture summary count failed")
		return
	}

	groups := []cloudposture.PostureRollupGroup{}
	truncated := false
	if pq.GroupBy != "" {
		rawGroups, rerr := h.Posture.Rollup(r.Context(), filter, pq.GroupBy, pq.Limit+1)
		if rerr != nil {
			finishErr("query_error")
			if tracing.WriteGraphReadError(w, r, rerr, CapabilityComputePostureSummary) {
				return
			}
			tracing.WriteServerFailure(w, r, rerr, http.StatusInternalServerError, "compute posture summary rollup failed")
			return
		}
		if len(rawGroups) > pq.Limit {
			truncated = true
			rawGroups = rawGroups[:pq.Limit]
		}
		if rawGroups != nil {
			groups = rawGroups
		}
	}

	nextOff := nextPostureOffset(pq.Offset, len(groups), truncated)
	var pageMeta pagination.Metadata
	if pq.GroupBy == "" {
		pageMeta = pagination.OffsetExact(0, pq.Limit, pq.Offset, 0, false, "")
	} else {
		pageMeta = pagination.OffsetLowerBound(len(groups), pq.Limit, pq.Offset, truncated, "")
		if nextOff == nil {
			pageMeta.NextArgs = nil
		}
	}
	resp := SummaryResponse{
		Totals:     totals,
		GroupBy:    pq.GroupBy,
		Groups:     groups,
		Limit:      pq.Limit,
		Offset:     pq.Offset,
		NextOffset: nextOff,
		Truncated:  truncated,
		Pagination: pageMeta,
		Filters:    pq.Summary,
		Scoped:     access.Scoped(),
	}
	truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilityComputePostureSummary, querycontract.TruthBasisSemanticFacts, "aggregated from indexed cloud_vulnerability_posture_current read model")
	if truncated {
		truth.Omissions = append(truth.Omissions, querycontract.TruthOmission{
			Section: "groups",
			Detail:  "group_limit_reached",
			Total:   len(groups),
		})
	}
	resp, truth = fitSummaryBudget(resp, truth)

	recordSummaryDuration(r.Context(), start, "ok")
	span.SetAttributes(attribute.String("eshu.outcome", "ok"), attribute.Int("eshu.result_count", len(resp.Groups)), attribute.Bool("eshu.truncated", resp.Truncated))
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func accountMetadataWins(candidate, existing cloudposture.AccountMetadataRow) bool {
	if candidate.FencingToken != existing.FencingToken {
		return candidate.FencingToken > existing.FencingToken
	}
	if !candidate.ObservedAt.Equal(existing.ObservedAt) {
		return candidate.ObservedAt.After(existing.ObservedAt)
	}
	return candidate.ScopeID < existing.ScopeID
}

func (h *Handler) enrichItems(ctx context.Context, scopeIDs []string, accountID string, rows []cloudposture.PostureRow) ([]ResourceItem, []querycontract.TruthOmission) {
	items := make([]ResourceItem, 0, len(rows))
	var omissions []querycontract.TruthOmission
	acctByKey := map[string]cloudposture.AccountMetadataRow{}
	if h.Accounts != nil && len(rows) > 0 {
		if accts, err := h.Accounts.List(ctx, cloudposture.AccountMetadataFilter{
			ScopeIDs:  scopeIDs,
			AccountID: accountID,
			Limit:     cloudposture.MaxQueryLimit,
		}); err == nil {
			if len(accts) >= cloudposture.MaxQueryLimit {
				omissions = append(omissions, querycontract.TruthOmission{
					Section: "account_metadata",
					Detail:  "account_metadata_limit_reached",
					Total:   len(accts),
				})
			}
			for _, a := range accts {
				key := a.Provider + "|" + a.AccountID
				if prev, exists := acctByKey[key]; !exists || accountMetadataWins(a, prev) {
					acctByKey[key] = a
				}
			}
		} else {
			omissions = append(omissions, querycontract.TruthOmission{Section: "account_metadata", Detail: "unavailable", Total: len(rows)})
		}
	}

	var digestsNeedingExposure []string
	seenDigest := map[string]struct{}{}
	for _, r := range rows {
		if r.ExposureTier == "" && strings.TrimSpace(r.ImageDigest) != "" {
			if norm, ok := exposure.NormalizeSHA256Digest(r.ImageDigest); ok {
				if _, exists := seenDigest[norm]; !exists {
					seenDigest[norm] = struct{}{}
					digestsNeedingExposure = append(digestsNeedingExposure, norm)
				}
			}
		}
	}

	var ecrRefs map[string][]exposure.ECRRuntimeReference
	if len(digestsNeedingExposure) > 0 {
		if h.ECRReferences == nil {
			omissions = append(omissions, querycontract.TruthOmission{Section: "ecr_runtime_exposure", Detail: "enrichment_unconfigured", Total: len(digestsNeedingExposure)})
		} else if loaded, err := h.ECRReferences.ListECRRuntimeReferences(ctx, scopeIDs, digestsNeedingExposure); err == nil {
			ecrRefs = loaded
		} else {
			omissions = append(omissions, querycontract.TruthOmission{Section: "ecr_runtime_exposure", Detail: "unavailable", Total: len(digestsNeedingExposure)})
		}
	}
	var ecrInputs []exposure.ECRImageExposureInput
	if ecrRefs != nil {
		for _, r := range rows {
			if r.ExposureTier == "" {
				if norm, ok := exposure.NormalizeSHA256Digest(r.ImageDigest); ok {
					ecrInputs = append(ecrInputs, exposure.ECRImageExposureInput{
						ImageUID:    r.ResourceID,
						ImageDigest: norm,
						References:  ecrRefs[norm],
					})
				}
			}
		}
	}
	ecrAssessments := exposure.DeriveECRImageExposures(ecrInputs)
	ambiguousECRCount := 0
	for _, assessment := range ecrAssessments {
		if assessment.Ambiguous {
			ambiguousECRCount++
		}
	}
	if ambiguousECRCount > 0 {
		omissions = append(omissions, querycontract.TruthOmission{Section: "ecr_runtime_exposure", Detail: "runtime_reference_exposure_unknown", Total: ambiguousECRCount})
	}

	incompleteScanCount := 0
	for _, r := range rows {
		if r.ScanStatus != "ACTIVE" || r.Truncated {
			incompleteScanCount++
		}
		item := ResourceItem{
			Provider:                       r.Provider,
			SourceService:                  r.SourceService,
			AccountID:                      r.AccountID,
			Region:                         r.Region,
			ResourceType:                   r.ResourceType,
			ResourceID:                     r.ResourceID,
			ResourceARN:                    r.ResourceARN,
			ImageDigest:                    r.ImageDigest,
			ImageTags:                      r.ImageTags,
			RepositoryName:                 r.RepositoryName,
			Platform:                       r.Platform,
			EOLStatus:                      r.EOLStatus,
			ExposureTier:                   r.ExposureTier,
			OpenInternetPorts:              r.OpenInternetPorts,
			ScanStatus:                     r.ScanStatus,
			ScanStatusReason:               r.ScanStatusReason,
			Truncated:                      r.Truncated,
			CriticalCount:                  r.CriticalCount,
			HighCount:                      r.HighCount,
			MediumCount:                    r.MediumCount,
			LowCount:                       r.LowCount,
			InformationalCount:             r.InformationalCount,
			TotalFindingsCount:             r.TotalFindingsCount,
			PublicExploitCount:             r.PublicExploitCount,
			CriticalWithExploitAndFixCount: r.CriticalWithExploitAndFixCount,
			FixOSUpdate:                    r.FixOSUpdate,
			FixKernelReboot:                r.FixKernelReboot,
			FixAppDep:                      r.FixAppDep,
			NoFixYet:                       r.NoFixYet,
			LastScannedAt:                  r.LastScannedAt,
			ObservedAt:                     r.ObservedAt,
		}
		if acct, ok := acctByKey[r.Provider+"|"+r.AccountID]; ok {
			item.AccountAlias = acct.Alias
			item.Environment = acct.Environment
		}
		if item.ExposureTier == "" && len(ecrAssessments) > 0 {
			key := strings.TrimSpace(r.ResourceID)
			if key == "" {
				if norm, ok := exposure.NormalizeSHA256Digest(r.ImageDigest); ok {
					key = norm
				}
			}
			if assessment, ok := ecrAssessments[key]; ok && !assessment.Ambiguous && assessment.Tier != "" {
				item.ExposureTier = string(assessment.Tier)
				item.ExposureSource = assessment.Reason
				if len(item.OpenInternetPorts) == 0 && len(assessment.OpenInternetPorts) > 0 {
					ports := make([]int32, 0, len(assessment.OpenInternetPorts))
					for _, p := range assessment.OpenInternetPorts {
						if p >= 0 && p <= 65535 {
							ports = append(ports, int32(p))
						}
					}
					item.OpenInternetPorts = ports
				}
			}
		}
		items = append(items, item)
	}
	if incompleteScanCount > 0 {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "scan_coverage",
			Detail:  "incomplete_or_inactive_resources",
			Total:   incompleteScanCount,
		})
	}
	return items, omissions
}
