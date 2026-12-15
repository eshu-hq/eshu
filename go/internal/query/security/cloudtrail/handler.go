// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgct "github.com/eshu-hq/eshu/go/internal/storage/postgres/security/cloudtrail"
)

const (
	// CapabilitySecurityCloudTrailActivity identifies GET /api/v0/security/cloudtrail/activity.
	CapabilitySecurityCloudTrailActivity = "security.cloudtrail.activity.list"

	// StatusObserved reports that active-generation CloudTrail activity
	// summaries were found for the query.
	StatusObserved = "observed"
	// StatusNotObserved reports that no active-generation CloudTrail activity
	// summaries were observed for the query.
	StatusNotObserved = "NOT_OBSERVED"

	// ReasonPermissionDenied indicates an active aws_warning recorded
	// warning_kind=permission_denied for operation=LookupEvents.
	ReasonPermissionDenied = "permission_denied"
	// ReasonUncollected indicates no active-generation summaries or
	// permission_denied warnings exist for the query.
	ReasonUncollected = "uncollected"

	defaultLimit = 25
	maxLimit     = 100
	maxOffset    = 10000
)

var (
	truthDerived       = querycontract.TruthLevelDerived
	queryHandlerTracer = tracing.HandlerTracer()
)

func init() {
	querycontract.RegisterCapabilities(querycontract.CapabilityRegistration{
		Capability: CapabilitySecurityCloudTrailActivity,
		Support: querycontract.CapabilitySupport{
			LocalLightweightMax:   nil,
			LocalAuthoritativeMax: &truthDerived,
			LocalFullStackMax:     &truthDerived,
			ProductionMax:         &truthDerived,
			RequiredProfile:       querycontract.ProfileLocalAuthoritative,
		},
	})
}

// Store reads active-generation CloudTrail activity summaries and
// LookupEvents permission-denied signals from PostgreSQL.
type Store interface {
	ListActiveSummaries(context.Context, pgct.Filter) (pgct.ActiveSummaryPage, error)
	HasLookupPermissionDenied(context.Context, pgct.Filter) (bool, error)
}

// NewPostgresStoreWithReadStore builds a bounded active-generation CloudTrail
// activity reader over reader. Returns nil when reader is nil.
func NewPostgresStoreWithReadStore(reader db.Queryer) Store {
	store := pgct.NewStore(reader)
	if store == nil {
		return nil
	}
	return store
}

// Deps carries the runtime ports required to serve HandleList.
type Deps struct {
	Store   Store
	Profile querycontract.QueryProfile
	Logger  *slog.Logger
}

// Filters echoes the validated query parameters applied to a request.
type Filters struct {
	FindingUID  string `json:"finding_uid,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
	Region      string `json:"region,omitempty"`
	AnchorKind  string `json:"anchor_kind,omitempty"`
	AnchorValue string `json:"anchor_value,omitempty"`
}

// ActivitySummaryItem is one active-generation CloudTrail activity summary
// served by GET /api/v0/security/cloudtrail/activity.
type ActivitySummaryItem struct {
	ScopeID                string                          `json:"scope_id"`
	GenerationID           string                          `json:"generation_id"`
	FactID                 string                          `json:"fact_id"`
	ObservedAt             string                          `json:"observed_at"`
	AccountID              string                          `json:"account_id"`
	Region                 string                          `json:"region"`
	AnchorFindingUID       string                          `json:"anchor_finding_uid"`
	AnchorFindingUpdatedAt string                          `json:"anchor_finding_updated_at"`
	AnchorKind             string                          `json:"anchor_kind"`
	AnchorValue            string                          `json:"anchor_value"`
	WindowStart            string                          `json:"window_start"`
	WindowEnd              string                          `json:"window_end"`
	Events                 []awsv1.CloudTrailActivityEvent `json:"events"`
	EventCount             int                             `json:"event_count"`
	Truncated              bool                            `json:"truncated"`
	SourceService          string                          `json:"source_service,omitempty"`
}

// ListResponse is the data payload for GET /api/v0/security/cloudtrail/activity.
type ListResponse struct {
	Status     string                `json:"status"`
	Reason     string                `json:"reason,omitempty"`
	Summaries  []ActivitySummaryItem `json:"summaries"`
	Count      int                   `json:"count"`
	Limit      int                   `json:"limit"`
	Offset     int                   `json:"offset"`
	Truncated  bool                  `json:"truncated"`
	Pagination pagination.Metadata   `json:"pagination"`
	Filters    Filters               `json:"filters"`
	Scoped     bool                  `json:"scoped"`
}

type parsedQuery struct {
	Filters Filters
	Limit   int
	Offset  int
}

// HandleList serves GET /api/v0/security/cloudtrail/activity.
func HandleList(w http.ResponseWriter, r *http.Request, deps Deps) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer,
		r,
		spanCloudTrailActivity,
		routeCloudTrailActivity,
		CapabilitySecurityCloudTrailActivity,
	)
	defer span.End()

	profile := querycontract.NormalizeQueryProfile(string(deps.Profile))
	finishErr := func(outcome string) {
		recordQueryDuration(r.Context(), start, outcome)
		recordQueryError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(profile, CapabilitySecurityCloudTrailActivity) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented,
			"cloudtrail activity requires authoritative storage truth",
			querycontract.ErrorCodeUnsupportedCapability,
			CapabilitySecurityCloudTrailActivity,
			profile,
			querycontract.RequiredProfile(CapabilitySecurityCloudTrailActivity),
		)
		return
	}

	pq, err := parseQueryParams(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordQueryDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := ListResponse{
			Status:     StatusNotObserved,
			Reason:     ReasonUncollected,
			Summaries:  []ActivitySummaryItem{},
			Count:      0,
			Limit:      pq.Limit,
			Offset:     pq.Offset,
			Truncated:  false,
			Pagination: pagination.OffsetExact(0, pq.Limit, pq.Offset, 0, false, ""),
			Filters:    pq.Filters,
			Scoped:     true,
		}
		truth := querycontract.BuildTruthEnvelope(
			profile,
			CapabilitySecurityCloudTrailActivity,
			querycontract.TruthBasisNoBackendRead,
			querycontract.ReasonEmptyGrantNoBackendRead,
		)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}

	if deps.Store == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "cloudtrail activity store is unavailable")
		return
	}

	filter := pgct.Filter{
		Scoped:      access.Scoped(),
		FindingUID:  pq.Filters.FindingUID,
		AccountID:   pq.Filters.AccountID,
		Region:      pq.Filters.Region,
		AnchorKind:  pq.Filters.AnchorKind,
		AnchorValue: pq.Filters.AnchorValue,
	}
	if access.Scoped() {
		filter.AllowedScopeIDs = ownership.GrantIDs(access)
	}

	page, err := deps.Store.ListActiveSummaries(r.Context(), filter)
	if err != nil {
		finishErr("query_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "cloudtrail activity query failed")
		return
	}

	items := decodeAndFilterSummaries(page.Rows, pq.Filters, deps.Logger, r.Context())
	resp, truth := buildListResponse(r.Context(), deps, profile, access, pq, filter, page, items)

	recordQueryDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.result_count", resp.Count),
		attribute.String("eshu.observation_status", resp.Status),
	)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func buildListResponse(
	ctx context.Context,
	deps Deps,
	profile querycontract.QueryProfile,
	access querycontract.RepositoryAccessFilter,
	pq parsedQuery,
	filter pgct.Filter,
	page pgct.ActiveSummaryPage,
	items []ActivitySummaryItem,
) (ListResponse, *querycontract.TruthEnvelope) {
	total := len(items)
	paged, truncated := slicePage(items, pq.Offset, pq.Limit)
	if page.ScopesTruncated || page.RowsTruncated {
		truncated = true
	}

	status := StatusObserved
	reason := ""
	var omissions []querycontract.TruthOmission
	if total == 0 {
		status = StatusNotObserved
		reason, omissions = resolveNotObservedState(ctx, deps, filter)
	}
	if page.ScopesTruncated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "cloudtrail_activity.scopes_truncated",
			Detail:  fmt.Sprintf("active AWS scope inspection reached the %d-scope cap", pgct.MaxScopes),
		})
	}
	if page.RowsTruncated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "cloudtrail_activity.rows_truncated",
			Detail:  fmt.Sprintf("per-scope active CloudTrail activity summary inspection reached the %d-row cap", pgct.MaxRowsPerScope),
		})
	}

	var paginationMeta pagination.Metadata
	if page.ScopesTruncated || page.RowsTruncated {
		paginationMeta = pagination.OffsetLowerBound(len(paged), pq.Limit, pq.Offset, truncated, "").WithMinTotalCount(total)
	} else {
		paginationMeta = pagination.OffsetExact(len(paged), pq.Limit, pq.Offset, total, truncated, "")
	}

	resp := ListResponse{
		Status:     status,
		Reason:     reason,
		Summaries:  paged,
		Count:      len(paged),
		Limit:      pq.Limit,
		Offset:     pq.Offset,
		Truncated:  truncated,
		Pagination: paginationMeta,
		Filters:    pq.Filters,
		Scoped:     access.Scoped(),
	}
	truth := querycontract.BuildTruthEnvelope(
		profile,
		CapabilitySecurityCloudTrailActivity,
		querycontract.TruthBasisSemanticFacts,
		"served from active-generation aws_cloudtrail_activity_summary facts in PostgreSQL",
	)
	if len(omissions) > 0 {
		truth.Omissions = omissions
	}
	return resp, truth
}

func resolveNotObservedState(
	ctx context.Context,
	deps Deps,
	filter pgct.Filter,
) (string, []querycontract.TruthOmission) {
	denied, denyErr := deps.Store.HasLookupPermissionDenied(ctx, filter)
	if denyErr != nil {
		if deps.Logger != nil {
			deps.Logger.WarnContext(ctx, "cloudtrail lookup permission_denied probe failed", "error", denyErr)
		}
		return ReasonUncollected, []querycontract.TruthOmission{{
			Section: "cloudtrail_activity",
			Detail:  "NOT_OBSERVED: reason=uncollected (permission_denied warning probe failed)",
		}}
	}
	if denied {
		return ReasonPermissionDenied, []querycontract.TruthOmission{{
			Section: "cloudtrail_activity",
			Detail:  "NOT_OBSERVED: reason=permission_denied (collector recorded aws_warning warning_kind=permission_denied for operation=LookupEvents)",
		}}
	}
	return ReasonUncollected, []querycontract.TruthOmission{{
		Section: "cloudtrail_activity",
		Detail:  "NOT_OBSERVED: reason=uncollected (no active-generation aws_cloudtrail_activity_summary facts observed for query filters)",
	}}
}

func decodeAndFilterSummaries(
	rows []pgct.RawSummaryRow,
	filters Filters,
	logger *slog.Logger,
	ctx context.Context,
) []ActivitySummaryItem {
	items := make([]ActivitySummaryItem, 0, len(rows))
	for _, row := range rows {
		summary, err := decodeAWSCloudTrailActivitySummary(row.Payload)
		if err != nil {
			if logger != nil {
				logger.WarnContext(ctx, "skipping invalid aws_cloudtrail_activity_summary row", "fact_id", row.FactID, "error", err)
			}
			continue
		}
		if !matchesFilters(summary, filters) {
			continue
		}
		events := summary.Events
		if events == nil {
			events = []awsv1.CloudTrailActivityEvent{}
		}
		sourceService := ""
		if summary.SourceService != nil {
			sourceService = *summary.SourceService
		}
		items = append(items, ActivitySummaryItem{
			ScopeID:                row.ScopeID,
			GenerationID:           row.GenerationID,
			FactID:                 row.FactID,
			ObservedAt:             row.ObservedAt.UTC().Format(time.RFC3339),
			AccountID:              summary.AccountID,
			Region:                 summary.Region,
			AnchorFindingUID:       summary.AnchorFindingUID,
			AnchorFindingUpdatedAt: summary.AnchorFindingUpdatedAt,
			AnchorKind:             summary.AnchorKind,
			AnchorValue:            summary.AnchorValue,
			WindowStart:            summary.WindowStart,
			WindowEnd:              summary.WindowEnd,
			Events:                 events,
			EventCount:             len(events),
			Truncated:              summary.Truncated,
			SourceService:          sourceService,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].ObservedAt != items[j].ObservedAt {
			return items[i].ObservedAt > items[j].ObservedAt
		}
		if items[i].AnchorFindingUID != items[j].AnchorFindingUID {
			return items[i].AnchorFindingUID < items[j].AnchorFindingUID
		}
		return items[i].FactID < items[j].FactID
	})
	return items
}

func matchesFilters(summary awsv1.CloudTrailActivitySummary, f Filters) bool {
	if f.FindingUID != "" && summary.AnchorFindingUID != f.FindingUID {
		return false
	}
	if f.AccountID != "" && summary.AccountID != f.AccountID {
		return false
	}
	if f.Region != "" && summary.Region != f.Region {
		return false
	}
	if f.AnchorKind != "" && summary.AnchorKind != f.AnchorKind {
		return false
	}
	if f.AnchorValue != "" && summary.AnchorValue != f.AnchorValue {
		return false
	}
	return true
}

func slicePage(items []ActivitySummaryItem, offset, limit int) ([]ActivitySummaryItem, bool) {
	if offset >= len(items) {
		return []ActivitySummaryItem{}, false
	}
	end := offset + limit
	truncated := false
	if end < len(items) {
		truncated = true
	} else {
		end = len(items)
	}
	return items[offset:end], truncated
}

func parseQueryParams(r *http.Request) (parsedQuery, error) {
	q := r.URL.Query()
	findingUID := strings.TrimSpace(q.Get("finding_uid"))
	if len(findingUID) > 256 {
		return parsedQuery{}, fmt.Errorf("finding_uid exceeds maximum length of 256")
	}
	accountID := strings.TrimSpace(q.Get("account_id"))
	if len(accountID) > 64 {
		return parsedQuery{}, fmt.Errorf("account_id exceeds maximum length of 64")
	}
	region := strings.TrimSpace(q.Get("region"))
	if len(region) > 64 {
		return parsedQuery{}, fmt.Errorf("region exceeds maximum length of 64")
	}
	anchorKind := strings.TrimSpace(q.Get("anchor_kind"))
	if anchorKind != "" && anchorKind != awsv1.CloudTrailAnchorKindAccessKeyID && anchorKind != awsv1.CloudTrailAnchorKindPrincipalARN {
		return parsedQuery{}, fmt.Errorf("anchor_kind must be %q or %q", awsv1.CloudTrailAnchorKindAccessKeyID, awsv1.CloudTrailAnchorKindPrincipalARN)
	}
	anchorValue := strings.TrimSpace(q.Get("anchor_value"))
	if len(anchorValue) > 512 {
		return parsedQuery{}, fmt.Errorf("anchor_value exceeds maximum length of 512")
	}

	limit := defaultLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > maxLimit {
			return parsedQuery{}, fmt.Errorf("limit must be an integer between 1 and %d", maxLimit)
		}
		limit = v
	}
	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 || v > maxOffset {
			return parsedQuery{}, fmt.Errorf("offset must be an integer between 0 and %d", maxOffset)
		}
		offset = v
	}

	return parsedQuery{
		Filters: Filters{
			FindingUID:  findingUID,
			AccountID:   accountID,
			Region:      region,
			AnchorKind:  anchorKind,
			AnchorValue: anchorValue,
		},
		Limit:  limit,
		Offset: offset,
	}, nil
}
