// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	documentationFindingsCapability        = "documentation_findings.list"
	documentationFactsCapability           = "documentation_facts.list"
	documentationSearchCapability          = "documentation.search"
	documentationEvidencePacketCapability  = "documentation_evidence_packet.read"
	documentationPacketFreshnessCapability = "documentation_evidence_packet.freshness"
)

// documentationReadFailedMessage is the fixed body of a failed documentation
// store read on the documentation findings, facts, evidence packet, packet
// freshness, findings count, and findings inventory routes (#7674). The store
// error can quote SQL and hosts, so it goes on the handler span, never into
// the body.
const documentationReadFailedMessage = "documentation evidence request failed"

// DocumentationHandler exposes documentation truth findings and evidence packets.
type DocumentationHandler struct {
	Content    ContentStore
	Aggregates DocumentationFindingAggregateStore
	Profile    QueryProfile
}

// The documentation read models and filters are aliases onto querycontract, so
// this package's call sites keep their unexported spelling while a
// ContentStore double outside package query can still name them (#6060).
type (
	documentationFindingFilter                    = querycontract.DocumentationFindingFilter
	documentationFindingListReadModel             = querycontract.DocumentationFindingListReadModel
	documentationEvidencePacketReadModel          = querycontract.DocumentationEvidencePacketReadModel
	documentationEvidencePacketFreshnessReadModel = querycontract.DocumentationEvidencePacketFreshnessReadModel
)

type documentationReadModelStore interface {
	DocumentationFindings(context.Context, documentationFindingFilter) (documentationFindingListReadModel, error)
	DocumentationFacts(context.Context, documentationFactFilter) (documentationFactListReadModel, error)
	DocumentationEvidencePacket(context.Context, string) (documentationEvidencePacketReadModel, error)
	DocumentationEvidencePacketFreshness(context.Context, string, string) (documentationEvidencePacketFreshnessReadModel, error)
	DocumentationEvidencePacketWithFilter(context.Context, documentationEvidencePacketFilter) (documentationEvidencePacketReadModel, error)
	DocumentationEvidencePacketFreshnessWithFilter(
		context.Context,
		documentationEvidencePacketFreshnessFilter,
	) (documentationEvidencePacketFreshnessReadModel, error)
}

// Mount registers documentation truth routes.
func (h *DocumentationHandler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/documentation/findings", h.listDocumentationFindings)
	mux.HandleFunc("GET /api/v0/documentation/facts", h.listFacts)
	mux.HandleFunc("GET /api/v0/documentation/search", h.searchDocumentation)
	mux.HandleFunc("GET /api/v0/documentation/findings/{finding_id}/evidence-packet", h.getEvidencePacket)
	mux.HandleFunc("GET /api/v0/documentation/evidence-packets/{packet_id}/freshness", h.getPacketFreshness)
	h.documentationFindingAggregateRoutes(mux)
}

func (h *DocumentationHandler) profile() QueryProfile {
	if h.Profile == "" {
		return ProfileProduction
	}
	return h.Profile
}

func (h *DocumentationHandler) listDocumentationFindings(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryDocumentationFindings,
		"GET /api/v0/documentation/findings",
		documentationFindingsCapability,
	)
	defer span.End()

	if h.unsupported(w, r, documentationFindingsCapability) {
		return
	}
	updatedSince, ok := documentationUpdatedSince(w, r)
	if !ok {
		return
	}
	page, ok := documentationPagination(w, r)
	if !ok {
		return
	}
	store, ok := h.documentationStore(w, r)
	if !ok {
		return
	}
	filter := documentationFindingFilter{
		ScopeID:        QueryParam(r, "scope_id"),
		GenerationID:   QueryParam(r, "generation_id"),
		Repository:     QueryParam(r, "repo"),
		TargetKind:     QueryParam(r, "target_kind"),
		TargetID:       QueryParam(r, "target_id"),
		ServiceID:      QueryParam(r, "service_id"),
		FindingType:    QueryParam(r, "finding_type"),
		SourceID:       QueryParam(r, "source_id"),
		DocumentID:     QueryParam(r, "document_id"),
		Status:         QueryParam(r, "status"),
		TruthLevel:     QueryParam(r, "truth_level"),
		FreshnessState: QueryParam(r, "freshness_state"),
		SourceSystem:   QueryParam(r, "source_system"),
		SpaceKey:       QueryParam(r, "space_key"),
		DocumentClass:  QueryParam(r, "document_class"),
		UpdatedSince:   updatedSince,
		Limit:          page.limit,
		Cursor:         page.cursor,
		Offset:         page.offset,
	}
	filter, ok = documentationFindingFilterWithRepositoryAccess(r.Context(), filter)
	if !ok {
		state := documentationFactUngrantedPageState(documentationFactFilter{
			ScopeID: filter.ScopeID, GenerationID: filter.GenerationID,
		})
		empty := documentationFindingListReadModel{
			Binding: state.Binding, Freshness: state.Freshness, EmptyReason: state.EmptyReason,
		}
		WriteSuccess(w, r, http.StatusOK, documentationFindingsResponse(empty, filter), documentationFindingsTruth(h.profile(), empty))
		return
	}
	readModel, err := store.DocumentationFindings(r.Context(), filter)
	if err != nil {
		writeDocumentationReadFailure(w, r, err, documentationFindingsCapability)
		return
	}
	WriteSuccess(w, r, http.StatusOK, documentationFindingsResponse(readModel, filter), documentationFindingsTruth(h.profile(), readModel))
}

func documentationFindingsTruth(profile QueryProfile, readModel documentationFindingListReadModel) *TruthEnvelope {
	truth := BuildTruthEnvelope(
		profile, documentationFindingsCapability, TruthBasisSemanticFacts,
		"resolved from durable documentation finding facts",
	)
	return withDocumentationGenerationFreshness(truth, readModel.Freshness)
}

func (h *DocumentationHandler) getEvidencePacket(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryDocumentationEvidencePacket,
		"GET /api/v0/documentation/findings/{finding_id}/evidence-packet",
		documentationEvidencePacketCapability,
	)
	defer span.End()

	if h.unsupported(w, r, documentationEvidencePacketCapability) {
		return
	}
	findingID := strings.TrimSpace(PathParam(r, "finding_id"))
	if findingID == "" {
		writeDocumentationError(w, r, http.StatusBadRequest, ErrorCodeInvalidArgument, "finding_id is required", "")
		return
	}
	store, ok := h.documentationStore(w, r)
	if !ok {
		return
	}
	filter := documentationEvidencePacketFilter{FindingID: findingID}
	filter, ok = documentationEvidencePacketFilterWithRepositoryAccess(r.Context(), filter)
	if !ok {
		writeDocumentationPacketNotFound(w, r)
		return
	}
	readModel, err := store.DocumentationEvidencePacketWithFilter(r.Context(), filter)
	if err != nil {
		writeDocumentationReadFailure(w, r, err, documentationEvidencePacketCapability)
		return
	}
	if readModel.Denied {
		writeDocumentationPermissionDenied(w, r, readModel.DeniedReason)
		return
	}
	if !readModel.Available || len(readModel.Packet) == 0 {
		writeDocumentationPacketNotFound(w, r)
		return
	}
	boundDocumentationEvidencePacket(readModel.Packet)
	WriteSuccess(w, r, http.StatusOK, readModel.Packet, BuildTruthEnvelope(
		h.profile(),
		documentationEvidencePacketCapability,
		TruthBasisSemanticFacts,
		"resolved from durable documentation evidence packet facts",
	))
}

func (h *DocumentationHandler) getPacketFreshness(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryDocumentationPacketFreshness,
		"GET /api/v0/documentation/evidence-packets/{packet_id}/freshness",
		documentationPacketFreshnessCapability,
	)
	defer span.End()

	if h.unsupported(w, r, documentationPacketFreshnessCapability) {
		return
	}
	packetID := strings.TrimSpace(PathParam(r, "packet_id"))
	if packetID == "" {
		writeDocumentationError(w, r, http.StatusBadRequest, ErrorCodeInvalidArgument, "packet_id is required", "")
		return
	}
	packetVersion := QueryParam(r, "packet_version")
	store, ok := h.documentationStore(w, r)
	if !ok {
		return
	}
	filter := documentationEvidencePacketFreshnessFilter{
		PacketID:           packetID,
		SavedPacketVersion: packetVersion,
	}
	filter, ok = documentationEvidencePacketFreshnessFilterWithRepositoryAccess(r.Context(), filter)
	if !ok {
		writeDocumentationPacketNotFound(w, r)
		return
	}
	readModel, err := store.DocumentationEvidencePacketFreshnessWithFilter(r.Context(), filter)
	if err != nil {
		writeDocumentationReadFailure(w, r, err, documentationPacketFreshnessCapability)
		return
	}
	if readModel.Denied {
		writeDocumentationPermissionDenied(w, r, readModel.DeniedReason)
		return
	}
	if !readModel.Available {
		writeDocumentationPacketNotFound(w, r)
		return
	}
	WriteSuccess(w, r, http.StatusOK, readModel, BuildTruthEnvelope(
		h.profile(),
		documentationPacketFreshnessCapability,
		TruthBasisSemanticFacts,
		"resolved from durable documentation evidence packet facts",
	))
}

func (h *DocumentationHandler) unsupported(w http.ResponseWriter, r *http.Request, capability string) bool {
	if querycontract.CapabilityUnsupported(h.profile(), capability) {
		writeDocumentationCapabilityError(
			w,
			r,
			http.StatusNotImplemented,
			ErrorCodeUnsupportedCapability,
			"documentation routes require durable documentation facts",
			capability,
			h.profile(),
		)
		return true
	}
	return false
}

func (h *DocumentationHandler) documentationStore(
	w http.ResponseWriter,
	r *http.Request,
) (documentationReadModelStore, bool) {
	if h.Content == nil {
		writeDocumentationError(
			w,
			r,
			http.StatusNotImplemented,
			ErrorCodeReadModelUnavailable,
			"documentation routes require the Postgres documentation read model",
			"",
		)
		return nil, false
	}
	store, ok := h.Content.(documentationReadModelStore)
	if !ok {
		writeDocumentationError(
			w,
			r,
			http.StatusNotImplemented,
			ErrorCodeReadModelUnavailable,
			"documentation routes require the Postgres documentation read model",
			"",
		)
		return nil, false
	}
	return store, true
}

type documentationPage struct {
	limit  int
	cursor string
	offset int
}

func documentationPagination(w http.ResponseWriter, r *http.Request) (documentationPage, bool) {
	page := documentationPage{limit: 50}
	rawLimit := QueryParam(r, "limit")
	if rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil || limit < 1 || limit > 200 {
			writeDocumentationError(
				w,
				r,
				http.StatusBadRequest,
				ErrorCodeInvalidArgument,
				"limit must be an integer between 1 and 200",
				"",
			)
			return documentationPage{}, false
		}
		page.limit = limit
	}
	page.cursor = QueryParam(r, "cursor")
	if page.cursor != "" {
		offset, err := strconv.Atoi(page.cursor)
		if err != nil || offset < 0 {
			writeDocumentationError(
				w,
				r,
				http.StatusBadRequest,
				ErrorCodeInvalidArgument,
				"cursor must be a non-negative integer offset",
				"",
			)
			return documentationPage{}, false
		}
		page.offset = offset
	}
	return page, true
}

func documentationUpdatedSince(w http.ResponseWriter, r *http.Request) (*time.Time, bool) {
	raw := QueryParam(r, "updated_since")
	if raw == "" {
		return nil, true
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		writeDocumentationError(
			w,
			r,
			http.StatusBadRequest,
			ErrorCodeInvalidArgument,
			"updated_since must be an RFC3339 timestamp",
			"",
		)
		return nil, false
	}
	return &parsed, true
}

// writeDocumentationReadFailure answers a failed documentation store read.
// Both stores behind the documentation routes read through the guarded
// PostgreSQL reader, so WriteGraphReadError runs first: a stale or timed-out
// reader answers the retryable 503 with Retry-After and names capability.
// Anything else goes through tracing.ServerFailureEnvelope, which records err
// on the handler span and answers 500, or 499 with only the client-cancel
// event when the caller canceled. The body keeps the documentation error
// shape (error code, fixed documentationReadFailedMessage, correlation id, no
// capability field); err's text never reaches it.
func writeDocumentationReadFailure(w http.ResponseWriter, r *http.Request, err error, capability string) {
	if WriteGraphReadError(w, r, err, capability) {
		return
	}
	status, errEnv := tracing.ServerFailureEnvelope(r.Context(), err, documentationReadFailedMessage, capability)
	WriteJSON(w, status, documentationErrorBody(r, errEnv.Code, errEnv.Message, ""))
}

func writeDocumentationPermissionDenied(w http.ResponseWriter, r *http.Request, reason string) {
	if strings.TrimSpace(reason) == "" {
		reason = "caller cannot view documentation evidence"
	}
	writeDocumentationError(w, r, http.StatusForbidden, ErrorCodePermissionDenied, reason, "")
}

func writeDocumentationPacketNotFound(w http.ResponseWriter, r *http.Request) {
	writeDocumentationError(
		w,
		r,
		http.StatusNotFound,
		ErrorCodeNotFound,
		"documentation evidence packet not found",
		"",
	)
}

func writeDocumentationError(
	w http.ResponseWriter,
	r *http.Request,
	status int,
	code ErrorCode,
	message string,
	capability string,
) {
	WriteJSON(w, status, documentationErrorBody(r, code, message, capability))
}

// documentationErrorBody builds the documentation error body: the canonical
// error envelope when the caller accepts it, else the plain error_code,
// message, and correlation_id object. An empty capability is left out of both.
func documentationErrorBody(r *http.Request, code ErrorCode, message, capability string) any {
	correlationID := documentationCorrelationID(r)
	if querycontract.AcceptsEnvelope(r) {
		return ResponseEnvelope{Error: &ErrorEnvelope{
			Code:          code,
			Message:       message,
			Capability:    capability,
			CorrelationID: correlationID,
		}}
	}
	body := map[string]any{
		"error_code":     code,
		"message":        message,
		"correlation_id": correlationID,
	}
	if capability != "" {
		body["capability"] = capability
	}
	return body
}

func writeDocumentationCapabilityError(
	w http.ResponseWriter,
	r *http.Request,
	status int,
	code ErrorCode,
	message string,
	capability string,
	currentProfile QueryProfile,
) {
	correlationID := documentationCorrelationID(r)
	if querycontract.AcceptsEnvelope(r) {
		WriteJSON(w, status, ResponseEnvelope{Error: &ErrorEnvelope{
			Code:          code,
			Message:       message,
			Capability:    capability,
			CorrelationID: correlationID,
			Profiles: &ErrorProfiles{
				Current:  currentProfile,
				Required: querycontract.RequiredProfile(capability),
			},
		}})
		return
	}
	body := map[string]any{
		"error_code":     code,
		"message":        message,
		"capability":     capability,
		"correlation_id": correlationID,
	}
	WriteJSON(w, status, body)
}

// documentationCorrelationID forwards to querycontract.DocumentationCorrelationID.
// The implementation moved there for #6642 as a dependency of
// querycontract.WriteUnauthorized; every other existing caller (auth_audit.go,
// sign_in_policy_mutations.go, this file) keeps its exact behavior through
// this wrapper.
func documentationCorrelationID(r *http.Request) string {
	return querycontract.DocumentationCorrelationID(r)
}
