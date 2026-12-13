// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// supplyChainAdvisoryEvidenceOperation names the log.Operation attribute on
// every stage event this route emits (query_timing.go).
const supplyChainAdvisoryEvidenceOperation = "supply_chain_advisory_evidence_read"

// advisoryEvidenceReadFailedMessage is this route's fixed failure body (#7674); the
// response never carries err.Error().
const advisoryEvidenceReadFailedMessage = "advisory evidence read failed"

func (h *Handler) listAdvisoryEvidence(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryAdvisoryEvidence,
		"GET /api/v0/supply-chain/advisories/evidence",
		advisory.EvidenceCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), advisory.EvidenceCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"advisory evidence requires the Postgres vulnerability source fact read model",
			querycontract.ErrorCodeUnsupportedCapability,
			advisory.EvidenceCapability,
			h.profile(),
			querycontract.RequiredProfile(advisory.EvidenceCapability),
		)
		return
	}
	limit, ok := requiredAdvisoryEvidenceLimit(w, r)
	if !ok {
		return
	}
	detail, ok := advisory.ParseEvidenceDetail(querycontract.QueryParam(r, "detail"))
	if !ok {
		querycontract.WriteErrorEnvelope(w, r, http.StatusBadRequest, &querycontract.ErrorEnvelope{
			Code:       querycontract.ErrorCodeInvalidArgument,
			Message:    advisory.EvidenceDetailInvalidMessage,
			Capability: advisory.EvidenceCapability,
		})
		return
	}
	// Advisory evidence facts are global CVE/advisory data with no repository
	// of their own, so the bare cve_id/advisory_id/package_id path is public.
	// The repository-anchored path resolves under scoped grants: an out-of-grant
	// repository selector fails as not-found, and the grant set is intersected
	// with the impact findings that derive advisory anchors so a scoped caller
	// only learns advisories affecting its own repositories.
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	repositoryID, ok := selector.ResolveForRequestWithAccess(w, r, h.Neo4j, h.Content, querycontract.QueryParam(r, "repository_id"), access, advisory.EvidenceCapability)
	if !ok {
		return
	}
	filter := advisory.NormalizeEvidenceFilter(advisory.EvidenceFilter{
		CVEID:                      querycontract.QueryParam(r, "cve_id"),
		ID:                         querycontract.QueryParam(r, "advisory_id"),
		PackageID:                  querycontract.QueryParam(r, "package_id"),
		RepositoryID:               repositoryID,
		ServiceID:                  querycontract.QueryParam(r, "service_id"),
		WorkloadID:                 querycontract.QueryParam(r, "workload_id"),
		Source:                     querycontract.QueryParam(r, "source"),
		AfterKey:                   querycontract.QueryParam(r, "after_advisory_key"),
		Limit:                      limit + 1,
		AllowedSourceRepositoryIDs: access.RepositorySearchIDs(),
	})
	if !filter.HasScope() {
		querycontract.WriteError(w, http.StatusBadRequest, "cve_id, advisory_id, package_id, repository_id, service_id, or workload_id is required")
		return
	}
	if h.AdvisoryEvidence == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"advisory evidence requires the Postgres vulnerability source fact read model",
			querycontract.ErrorCodeBackendUnavailable,
			advisory.EvidenceCapability,
			h.profile(),
			querycontract.RequiredProfile(advisory.EvidenceCapability),
		)
		return
	}
	evidenceTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainAdvisoryEvidenceOperation, repositoryID, "advisory_evidence_query")
	rows, err := h.AdvisoryEvidence.ListAdvisoryEvidence(r.Context(), filter)
	evidenceTimer.Done(r.Context(), slog.Bool("error", err != nil))
	if err != nil {
		// #7549: a stale or timed-out guarded PostgreSQL reader answers the
		// retryable 503 envelope. The mapped verdict is not a handler-owned
		// 500, so it returns before writeStageFailure.
		if querycontract.WriteGraphReadError(w, r, err, advisory.EvidenceCapability) {
			return
		}
		if errors.Is(err, advisory.ErrEvidenceSupportsUnavailable) {
			h.writeAdvisoryEvidenceSupportsUnavailable(w, r)
			return
		}
		writeStageFailure(w, r, evidenceTimer, err, advisoryEvidenceReadFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	hasCursor := filter.AfterKey != ""
	var nextArgs map[string]any
	projected, omissions := advisory.ProjectEvidenceRows(rows, detail)
	body := map[string]any{
		"advisories": projected,
		"count":      len(rows),
		"detail":     detail,
		"limit":      limit,
		"scope":      advisoryEvidenceResponseScope(filter),
		"truncated":  truncated,
	}
	if detail != advisory.EvidenceDetailFull && len(omissions) > 0 {
		body["detail_drilldown"] = advisory.EvidenceDetailDrilldown()
	}
	if truncated && len(rows) > 0 {
		lastKey := rows[len(rows)-1].Key
		body["next_cursor"] = map[string]string{"after_advisory_key": lastKey}
		nextArgs = map[string]any{"after_advisory_key": lastKey}
	}
	body["pagination"] = pagination.CursorLowerBound(len(rows), limit, hasCursor, truncated, nextArgs, "")
	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		advisory.EvidenceCapability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from active vulnerability source facts; repository, service, and workload scopes use reducer-owned impact findings only as bounded advisory anchors and do not imply additional package, image, workload, or deployment impact",
	)
	if len(omissions) > 0 {
		truth.Omissions = omissions
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, truth)
}

func advisoryEvidenceResponseScope(filter advisory.EvidenceFilter) map[string]string {
	filter = advisory.NormalizeEvidenceFilter(filter)
	scope := make(map[string]string, 6)
	if filter.CVEID != "" {
		scope["cve_id"] = filter.CVEID
	}
	if filter.ID != "" {
		scope["advisory_id"] = filter.ID
	}
	if filter.PackageID != "" {
		scope["package_id"] = filter.PackageID
	}
	if filter.RepositoryID != "" {
		scope["repository_id"] = filter.RepositoryID
	}
	if filter.ServiceID != "" {
		scope["service_id"] = filter.ServiceID
	}
	if filter.WorkloadID != "" {
		scope["workload_id"] = filter.WorkloadID
	}
	return scope
}

func requiredAdvisoryEvidenceLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "limit is required")
		return 0, false
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > advisory.EvidenceMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", advisory.EvidenceMaxLimit))
		return 0, false
	}
	return limit, true
}
