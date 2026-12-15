// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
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
	HasMore    bool                  `json:"has_more"`
	NextOffset *int                  `json:"next_offset"`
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
			HasMore:    false,
			NextOffset: nil,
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

	items, decodeErrors := decodeAndFilterSummaries(page.Rows, pq.Filters, deps.Logger, r.Context())
	resp, truth := buildListResponse(r.Context(), deps, profile, access, pq, filter, page, items, decodeErrors)

	recordQueryDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.result_count", resp.Count),
		attribute.String("eshu.observation_status", resp.Status),
	)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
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
