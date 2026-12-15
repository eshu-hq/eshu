// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	pgseccov "github.com/eshu-hq/eshu/go/internal/storage/postgres/security/coverage"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// DefaultFindingsCoverageLimit is the default page size for GET /api/v0/security/findings/coverage.
	DefaultFindingsCoverageLimit = 50
	// MaxFindingsCoverageLimit is the maximum allowed page size for coverage matrix reads.
	MaxFindingsCoverageLimit = 200
	// MaxFindingsCoverageOffset is the maximum allowed zero-based offset for coverage matrix reads.
	MaxFindingsCoverageOffset = 10000
	maxCoverageRegionLength   = 64
)

// SecurityFindingsCoverageFilters echoes validated query parameters for
// GET /api/v0/security/findings/coverage.
type SecurityFindingsCoverageFilters struct {
	AccountID     string `json:"account_id,omitempty"`
	Region        string `json:"region,omitempty"`
	SourceService string `json:"source_service,omitempty"`
	Status        string `json:"status,omitempty"`
}

// SecurityFindingsCoverageResponse is the data payload returned by
// GET /api/v0/security/findings/coverage.
type SecurityFindingsCoverageResponse struct {
	Rows       []pgseccov.MatrixRow            `json:"rows"`
	Summary    pgseccov.MatrixSummary          `json:"summary"`
	Count      int                             `json:"count"`
	TotalCount int                             `json:"total_count"`
	Limit      int                             `json:"limit"`
	Offset     int                             `json:"offset"`
	NextOffset *int                            `json:"next_offset"`
	HasMore    bool                            `json:"has_more"`
	Truncated  bool                            `json:"truncated"`
	Pagination pagination.Metadata             `json:"pagination"`
	Filters    SecurityFindingsCoverageFilters `json:"filters"`
	Scoped     bool                            `json:"scoped,omitempty"`
}

type parsedFindingsCoverageQuery struct {
	Filters SecurityFindingsCoverageFilters
	Limit   int
	Offset  int
}

func parseFindingsCoverageQueryParams(r *http.Request) (parsedFindingsCoverageQuery, error) {
	q := r.URL.Query()
	out := parsedFindingsCoverageQuery{
		Limit:  DefaultFindingsCoverageLimit,
		Offset: 0,
	}

	if v := strings.TrimSpace(q.Get("account_id")); v != "" {
		if len(v) > maxFilterValueLength {
			return parsedFindingsCoverageQuery{}, fmt.Errorf("account_id exceeds maximum length of %d", maxFilterValueLength)
		}
		out.Filters.AccountID = v
	}
	if v := strings.TrimSpace(q.Get("region")); v != "" {
		if len(v) > maxCoverageRegionLength {
			return parsedFindingsCoverageQuery{}, fmt.Errorf("region exceeds maximum length of %d", maxCoverageRegionLength)
		}
		out.Filters.Region = v
	}
	if rawSvc := strings.TrimSpace(q.Get("source_service")); rawSvc != "" {
		svc, ok := parseFindingsCoverageSourceService(rawSvc)
		if !ok {
			return parsedFindingsCoverageQuery{}, fmt.Errorf("invalid source_service %q; must be one of guardduty, securityhub, inspector2, config", rawSvc)
		}
		out.Filters.SourceService = svc
	}
	if rawStatus := strings.TrimSpace(q.Get("status")); rawStatus != "" {
		state, ok := pgseccov.CanonicalCoverageState(rawStatus)
		if !ok {
			return parsedFindingsCoverageQuery{}, fmt.Errorf("invalid status %q; must be one of covered, unread, capped, not_subscribed, failed", rawStatus)
		}
		out.Filters.Status = string(state)
	}
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n < 1 || n > MaxFindingsCoverageLimit {
			return parsedFindingsCoverageQuery{}, fmt.Errorf("limit must be an integer between 1 and %d", MaxFindingsCoverageLimit)
		}
		out.Limit = n
	}
	if rawOffset := strings.TrimSpace(q.Get("offset")); rawOffset != "" {
		n, err := strconv.Atoi(rawOffset)
		if err != nil || n < 0 || n > MaxFindingsCoverageOffset {
			return parsedFindingsCoverageQuery{}, fmt.Errorf("offset must be an integer between 0 and %d", MaxFindingsCoverageOffset)
		}
		out.Offset = n
	}
	return out, nil
}

func parseFindingsCoverageSourceService(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "guardduty":
		return "guardduty", true
	case "securityhub":
		return "securityhub", true
	case "inspector2":
		return "inspector2", true
	case "config":
		return "config", true
	default:
		return "", false
	}
}

func (h *Handler) getCloudSecurityFindingsCoverage(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer,
		r,
		telemetry.SpanQuerySecurityFindingsCoverage,
		routeSecurityFindingsCoverage,
		CapabilitySecurityFindingsCoverage,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordFindingsCoverageDuration(r.Context(), start, outcome)
		recordFindingsCoverageError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilitySecurityFindingsCoverage) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"cloud security findings coverage matrix requires authoritative PostgreSQL fact reads",
			querycontract.ErrorCodeUnsupportedCapability,
			CapabilitySecurityFindingsCoverage,
			h.profile(),
			querycontract.RequiredProfile(CapabilitySecurityFindingsCoverage),
		)
		return
	}

	pq, err := parseFindingsCoverageQueryParams(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	var grantedScopeIDs []string
	if access.Scoped() {
		grantedScopeIDs = ownership.GrantIDs(access)
	}
	if access.Empty() || (access.Scoped() && len(grantedScopeIDs) == 0) {
		recordFindingsCoverageDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := SecurityFindingsCoverageResponse{
			Rows:       []pgseccov.MatrixRow{},
			Summary:    pgseccov.EmptyMatrixSummary(),
			Count:      0,
			TotalCount: 0,
			Limit:      pq.Limit,
			Offset:     pq.Offset,
			NextOffset: nil,
			HasMore:    false,
			Truncated:  false,
			Pagination: pagination.OffsetExact(0, pq.Limit, pq.Offset, 0, false, ""),
			Filters:    pq.Filters,
			Scoped:     true,
		}
		truth := querycontract.BuildTruthEnvelope(
			h.profile(),
			CapabilitySecurityFindingsCoverage,
			querycontract.TruthBasisNoBackendRead,
			querycontract.ReasonEmptyGrantNoBackendRead,
		)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}

	if h.FindingsCoverage == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "security findings coverage reader is unavailable")
		return
	}

	matrix, err := h.FindingsCoverage.ReadCoverageMatrix(r.Context(), FindingsCoverageMatrixFilter{
		Scoped:          access.Scoped(),
		AllowedScopeIDs: grantedScopeIDs,
		AccountID:       pq.Filters.AccountID,
		Region:          pq.Filters.Region,
		SourceService:   pq.Filters.SourceService,
		Status:          pq.Filters.Status,
	})
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityFindingsCoverage) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "security findings coverage matrix query failed")
		return
	}

	totalCount := len(matrix.Rows)
	pageRows := sliceCoverageMatrixPage(matrix.Rows, pq.Offset, pq.Limit)
	h.hydrateCoverageMatrixAccountNames(r, access, pageRows)

	hasMore := pq.Offset+len(pageRows) < totalCount
	readTruncated := matrix.ScopesTruncated || matrix.AttemptsTruncated || matrix.WarningsTruncated
	nextOff := nextSecurityOffset(pq.Offset, len(pageRows), hasMore, MaxFindingsCoverageOffset)
	pageMeta := buildCoverageMatrixPagination(len(pageRows), pq.Limit, pq.Offset, totalCount, hasMore, readTruncated, nextOff)

	resp := SecurityFindingsCoverageResponse{
		Rows:       pageRows,
		Summary:    normalizeCoverageMatrixSummary(matrix.Summary),
		Count:      len(pageRows),
		TotalCount: totalCount,
		Limit:      pq.Limit,
		Offset:     pq.Offset,
		NextOffset: nextOff,
		HasMore:    hasMore,
		Truncated:  hasMore || readTruncated,
		Pagination: pageMeta,
		Filters:    pq.Filters,
		Scoped:     access.Scoped(),
	}

	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		CapabilitySecurityFindingsCoverage,
		querycontract.TruthBasisSemanticFacts,
		"derived from active-generation aws_service_attempt and aws_warning facts in PostgreSQL",
	)
	resp, truth = fitFindingsCoverageResponseBudget(resp, truth, matrix)

	recordFindingsCoverageDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.result_count", resp.Count),
		attribute.Int("eshu.total_count", resp.TotalCount),
		attribute.Bool("eshu.truncated", resp.Truncated),
	)
	if h.Logger != nil {
		h.Logger.DebugContext(r.Context(), "served cloud security findings coverage matrix",
			"count", resp.Count,
			"total_count", resp.TotalCount,
			"truncated", resp.Truncated,
			"scoped", access.Scoped(),
		)
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func sliceCoverageMatrixPage(all []pgseccov.MatrixRow, offset, limit int) []pgseccov.MatrixRow {
	if offset >= len(all) || limit <= 0 {
		return []pgseccov.MatrixRow{}
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	out := make([]pgseccov.MatrixRow, end-offset)
	copy(out, all[offset:end])
	return out
}

func (h *Handler) hydrateCoverageMatrixAccountNames(
	r *http.Request,
	access querycontract.RepositoryAccessFilter,
	rows []pgseccov.MatrixRow,
) {
	if len(rows) == 0 || h == nil || h.Neo4j == nil {
		return
	}
	missing := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.AccountName == "" && row.AccountID != "" {
			missing = append(missing, row.AccountID)
		}
	}
	if len(missing) == 0 {
		return
	}
	names := h.hydrateAccountNames(r.Context(), access, routeSecurityFindingsCoverage, missing)
	if len(names) == 0 {
		return
	}
	for i := range rows {
		if rows[i].AccountName == "" && rows[i].AccountID != "" {
			rows[i].AccountName = names[rows[i].AccountID]
		}
	}
}

func normalizeCoverageMatrixSummary(s pgseccov.MatrixSummary) pgseccov.MatrixSummary {
	base := pgseccov.EmptyMatrixSummary()
	base.AccountsObserved = s.AccountsObserved
	base.RegionsObserved = s.RegionsObserved
	for k, v := range s.CountsByState {
		base.CountsByState[k] = v
	}
	for k, v := range s.CountsByService {
		base.CountsByService[k] = v
	}
	return base
}

func buildCoverageMatrixPagination(
	returned, limit, offset, totalCount int,
	hasMore, readTruncated bool,
	nextOff *int,
) pagination.Metadata {
	var pg pagination.Metadata
	if readTruncated {
		pg = pagination.OffsetLowerBound(returned, limit, offset, hasMore, "").WithMinTotalCount(totalCount)
		pg.TotalCountAccuracy = pagination.AccuracyLowerBound
	} else {
		pg = pagination.OffsetExact(returned, limit, offset, totalCount, hasMore, "")
	}
	if nextOff == nil {
		pg.NextArgs = nil
	}
	return pg
}

func fitFindingsCoverageResponseBudget(
	resp SecurityFindingsCoverageResponse,
	truth *querycontract.TruthEnvelope,
	matrix FindingsCoverageMatrix,
) (SecurityFindingsCoverageResponse, *querycontract.TruthEnvelope) {
	readTruncated := matrix.ScopesTruncated || matrix.AttemptsTruncated || matrix.WarningsTruncated
	syncTruth := func() {
		resp.HasMore = resp.Offset+resp.Count < resp.TotalCount
		resp.Truncated = resp.HasMore || readTruncated
		resp.NextOffset = nextSecurityOffset(resp.Offset, resp.Count, resp.HasMore, MaxFindingsCoverageOffset)
		resp.Pagination = buildCoverageMatrixPagination(
			resp.Count, resp.Limit, resp.Offset, resp.TotalCount, resp.HasMore, readTruncated, resp.NextOffset,
		)
		truth.Truncated = resp.Truncated
		truth.Omissions = buildFindingsCoverageMatrixOmissions(resp, matrix)
	}
	syncTruth()
	if estimatedFindingsCoverageEnvelopeBytes(resp, truth) < MaxResponseBytes-2048 {
		return resp, truth
	}
	for len(resp.Rows) > 0 && estimatedFindingsCoverageEnvelopeBytes(resp, truth) >= MaxResponseBytes-2048 {
		resp.Rows = resp.Rows[:len(resp.Rows)-1]
		resp.Count = len(resp.Rows)
		syncTruth()
	}
	return resp, truth
}

func buildFindingsCoverageMatrixOmissions(
	resp SecurityFindingsCoverageResponse,
	matrix FindingsCoverageMatrix,
) []querycontract.TruthOmission {
	var omissions []querycontract.TruthOmission
	if resp.TotalCount == 0 && !matrix.ObservedData && !matrix.ScopesTruncated && !matrix.AttemptsTruncated && !matrix.WarningsTruncated {
		detail := "NOT_OBSERVED: no active-generation AWS service attempts or warnings observed"
		if resp.Filters.Status != "" || resp.Filters.SourceService != "" {
			detail = "NOT_OBSERVED: no active-generation AWS service attempts or warnings observed; status/source_service filters matched zero rows"
		}
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "coverage",
			Detail:  detail,
			Total:   0,
		})
	}
	if resp.HasMore {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "rows",
			Detail:  "AWS scan coverage matrix rows truncated to bounded page limit or 256 KiB response budget",
			Total:   resp.TotalCount,
		})
	}
	if matrix.ScopesTruncated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "coverage.scopes_truncated",
			Detail: fmt.Sprintf(
				"active AWS scope coverage inspection reached the %d-scope cap; additional scopes may exist",
				pgseccov.MaxScopes,
			),
		})
	}
	if matrix.AttemptsTruncated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "coverage.attempts_truncated",
			Detail: fmt.Sprintf(
				"per-scope active AWS service attempt inspection reached the %d-attempt cap; additional service attempts may exist",
				pgseccov.MaxAttemptsPerScope,
			),
		})
	}
	if matrix.WarningsTruncated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "coverage.warnings_truncated",
			Detail: fmt.Sprintf(
				"per-scope active AWS coverage warning inspection reached the %d-warning cap; additional warnings may exist",
				pgseccov.MaxWarningsPerScope,
			),
		})
	}
	return omissions
}

func estimatedFindingsCoverageEnvelopeBytes(resp SecurityFindingsCoverageResponse, truth *querycontract.TruthEnvelope) int {
	b, err := json.Marshal(querycontract.ResponseEnvelope{Data: resp, Truth: truth})
	if err != nil {
		return MaxResponseBytes
	}
	return len(b)
}
