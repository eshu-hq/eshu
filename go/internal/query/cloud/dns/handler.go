// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	pgclouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

const (
	listRoute                   = "GET /api/v0/cloud/dns-records"
	dnsRecordsReadTimeout       = 10 * time.Second
	dnsRecordsReadFailedMessage = "cloud DNS records readback failed"
)

// DNSRecordReader reads bounded active-generation DNS records from Postgres.
type DNSRecordReader interface {
	ReadDNSRecords(ctx context.Context, filter pgclouddns.Filter) (pgclouddns.Page, error)
}

// NewPostgresReader returns a Postgres-backed DNSRecordReader for queryer,
// returning nil when queryer is nil so unconfigured stores answer 503.
func NewPostgresReader(queryer db.Queryer) DNSRecordReader {
	if queryer == nil {
		return nil
	}
	return pgclouddns.NewReader(queryer)
}

// ListResponse is the bounded HTTP payload returned by GET /api/v0/cloud/dns-records.
type ListResponse struct {
	Records    []pgclouddns.Record `json:"records"`
	Count      int                 `json:"count"`
	Limit      int                 `json:"limit"`
	Truncated  bool                `json:"truncated"`
	NextCursor string              `json:"next_cursor,omitempty"`
	Pagination pagination.Metadata `json:"pagination"`
}

// Handler serves bounded, filterable multi-cloud DNS record reads from dns_records_current.
type Handler struct {
	Store   DNSRecordReader
	Profile querycontract.QueryProfile
}

// Mount registers GET /api/v0/cloud/dns-records on mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/cloud/dns-records", h.listDNSRecords)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil || h.Profile == "" {
		return querycontract.ProfileProduction
	}
	return h.Profile
}

func (h *Handler) listDNSRecords(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryCloudDNSRecords,
		listRoute,
		Capability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), Capability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"cloud DNS record readback requires the authoritative read model",
			querycontract.ErrorCodeUnsupportedCapability,
			Capability,
			h.profile(),
			querycontract.RequiredProfile(Capability),
		)
		return
	}

	filter, ok := h.filterFromRequest(w, r)
	if !ok {
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		querycontract.WriteSuccess(w, r, http.StatusOK, ListResponse{
			Records:    []pgclouddns.Record{},
			Count:      0,
			Limit:      filter.Limit,
			Truncated:  false,
			Pagination: pagination.CursorExact(0, filter.Limit, 0, filter.Cursor != "", false, nil, ""),
		}, querycontract.BuildTruthEnvelope(
			h.profile(),
			Capability,
			querycontract.TruthBasisNoBackendRead,
			querycontract.ReasonEmptyGrantNoBackendRead,
		))
		return
	}
	filter.AllScopes = !access.Scoped()
	filter.AllowedScopeIDs = access.GrantedScopeIDs()
	filter.AllowedRepoIDs = access.GrantedRepositoryIDs()

	if h == nil || h.Store == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"cloud DNS record read model is unavailable",
			querycontract.ErrorCodeBackendUnavailable,
			Capability,
			h.profile(),
			querycontract.RequiredProfile(Capability),
		)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), dnsRecordsReadTimeout)
	defer cancel()
	ctx = db.WithQuerySummary(ctx, "query.cloud_dns_records")

	page, err := h.Store.ReadDNSRecords(ctx, filter)
	if err != nil {
		if errors.Is(err, pgclouddns.ErrInvalidFilter) || errors.Is(err, pgclouddns.ErrInvalidCursor) {
			h.writeInvalidArgument(w, r, err.Error())
			return
		}
		h.writeDNSReadFailure(w, r, ctx, err)
		return
	}

	records := page.Records
	if records == nil {
		records = []pgclouddns.Record{}
	}
	span.SetAttributes(
		attribute.Int("eshu.cloud_dns.count", len(records)),
		attribute.Int("eshu.cloud_dns.limit", filter.Limit),
		attribute.Bool("eshu.cloud_dns.truncated", page.Truncated),
	)
	if filter.Provider != "" {
		span.SetAttributes(attribute.String("eshu.cloud_dns.provider", filter.Provider))
	}

	var nextArgs map[string]any
	if page.NextCursor != "" {
		nextArgs = map[string]any{"cursor": page.NextCursor}
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, ListResponse{
		Records:    records,
		Count:      len(records),
		Limit:      filter.Limit,
		Truncated:  page.Truncated,
		NextCursor: page.NextCursor,
		Pagination: pagination.CursorLowerBound(len(records), filter.Limit, filter.Cursor != "", page.Truncated, nextArgs, ""),
	}, querycontract.BuildTruthEnvelope(
		h.profile(),
		Capability,
		querycontract.TruthBasisSemanticFacts,
		"active-generation multi-cloud DNS records read from dns_records_current",
	))
}

func (h *Handler) filterFromRequest(w http.ResponseWriter, r *http.Request) (pgclouddns.Filter, bool) {
	provider := strings.ToLower(strings.TrimSpace(querycontract.QueryParam(r, "provider")))
	if provider != "" && !pgclouddns.IsValidProvider(provider) {
		h.writeInvalidArgument(w, r, fmt.Sprintf("provider must be one of aws, gcp, azure, or cloudflare (got %q)", provider))
		return pgclouddns.Filter{}, false
	}

	limit := pgclouddns.DefaultLimit
	if rawLimit := strings.TrimSpace(querycontract.QueryParam(r, "limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > pgclouddns.MaxLimit {
			h.writeInvalidArgument(w, r, fmt.Sprintf("limit must be an integer between 1 and %d", pgclouddns.MaxLimit))
			return pgclouddns.Filter{}, false
		}
		limit = parsed
	}

	cursor := strings.TrimSpace(querycontract.QueryParam(r, "cursor"))
	if cursor != "" {
		if _, err := pgclouddns.DecodeCursor(cursor); err != nil {
			h.writeInvalidArgument(w, r, "cursor must be a valid DNS records continuation cursor")
			return pgclouddns.Filter{}, false
		}
	}

	return pgclouddns.Filter{
		Provider:       provider,
		AccountID:      strings.TrimSpace(querycontract.QueryParam(r, "account_id")),
		HostedZoneID:   strings.TrimSpace(querycontract.QueryParam(r, "hosted_zone_id")),
		HostedZoneName: strings.TrimSpace(querycontract.QueryParam(r, "hosted_zone_name")),
		RecordName:     strings.TrimSpace(querycontract.QueryParam(r, "record_name")),
		RecordType:     strings.ToUpper(strings.TrimSpace(querycontract.QueryParam(r, "record_type"))),
		Target:         strings.TrimSpace(querycontract.QueryParam(r, "target")),
		OwningRepoID:   strings.TrimSpace(querycontract.QueryParam(r, "owning_repo_id")),
		Limit:          limit,
		Cursor:         cursor,
	}, true
}

func (h *Handler) writeInvalidArgument(w http.ResponseWriter, r *http.Request, message string) {
	querycontract.WriteContractError(
		w,
		r,
		http.StatusBadRequest,
		message,
		querycontract.ErrorCodeInvalidArgument,
		Capability,
		h.profile(),
		querycontract.RequiredProfile(Capability),
	)
}

func (h *Handler) writeDNSReadFailure(w http.ResponseWriter, r *http.Request, ctx context.Context, err error) {
	status, errEnv := tracing.ServerFailureEnvelope(ctx, err, dnsRecordsReadFailedMessage, Capability)
	errEnv.Profiles = &querycontract.ErrorProfiles{
		Current:  h.profile(),
		Required: querycontract.RequiredProfile(Capability),
	}
	querycontract.WriteErrorEnvelope(w, r, status, errEnv)
}
