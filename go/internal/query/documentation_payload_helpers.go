// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func scanJSONPayload(rows db.Rows) (map[string]any, error) {
	var raw []byte
	if err := rows.Scan(&raw); err != nil {
		return nil, err
	}
	payload, err := payloadstore.UnmarshalFactPayload(raw)
	if err != nil {
		return nil, fmt.Errorf("decode payload JSON: %w", err)
	}
	if payload == nil {
		payload = map[string]any{}
	}
	return payload, nil
}

func ensureEvidencePacketURL(finding map[string]any) {
	if stringFromMap(finding, "evidence_packet_url") != "" {
		return
	}
	findingID := stringFromMap(finding, "finding_id")
	if findingID == "" {
		return
	}
	finding["evidence_packet_url"] = "/api/v0/documentation/findings/" + findingID + "/evidence-packet"
}

func documentationPermissionReason(packet map[string]any) string {
	if reason := nestedString(packet, "permissions", "denied_reason"); reason != "" {
		return reason
	}
	if reason := nestedString(packet, "states", "permission_reason"); reason != "" {
		return reason
	}
	if reason := documentationVisibilityDecision(packet).reason; reason != "" {
		return reason
	}
	return "caller cannot view documentation evidence"
}

type documentationVisibility struct {
	allowed bool
	reason  string
}

func documentationVisibilityDecision(payload map[string]any) documentationVisibility {
	if strings.EqualFold(nestedString(payload, "states", "permission_decision"), "denied") {
		return documentationVisibility{reason: "caller cannot view documentation evidence"}
	}
	if evaluated, ok := nestedBoolValue(payload, "permissions", "source_acl_evaluated"); ok && !evaluated {
		return documentationVisibility{reason: "documentation source ACL was not evaluated"}
	}
	canRead, ok := nestedBoolValue(payload, "permissions", "viewer_can_read_source")
	if !ok {
		return documentationVisibility{reason: "documentation evidence visibility is unknown"}
	}
	if !canRead {
		return documentationVisibility{reason: "caller cannot view documentation evidence"}
	}
	return documentationVisibility{allowed: true}
}

func stringFromMap(values map[string]any, key string) string {
	value, _ := values[key].(string)
	return strings.TrimSpace(value)
}

func nestedString(values map[string]any, objectKey, valueKey string) string {
	nested, _ := values[objectKey].(map[string]any)
	value, _ := nested[valueKey].(string)
	return strings.TrimSpace(value)
}

func nestedBoolValue(values map[string]any, objectKey, valueKey string) (bool, bool) {
	nested, _ := values[objectKey].(map[string]any)
	value, ok := nested[valueKey].(bool)
	return value, ok
}

// appendDocumentationMetadataFilters appends optional source_system, space_key,
// and document_class filters onto a documentation facts or findings query.
// When all three values are empty it returns clauses and args unchanged so
// existing SQL shapes stay byte-identical.
func appendDocumentationMetadataFilters(
	clauses []string,
	args []any,
	sourceSystem, spaceKey, documentClass string,
) ([]string, []any) {
	if v := strings.TrimSpace(sourceSystem); v != "" {
		args = append(args, v)
		p := len(args)
		clauses = append(clauses, fmt.Sprintf("(fact_records.source_system = $%d OR fact_records.payload->>'source_system' = $%d)", p, p))
	}
	if v := strings.TrimSpace(spaceKey); v != "" {
		args = append(args, v)
		p := len(args)
		docExists := fmt.Sprintf(
			" OR EXISTS (SELECT 1 FROM fact_records AS doc WHERE doc.scope_id = fact_records.scope_id AND doc.generation_id = fact_records.generation_id AND doc.fact_kind = '%s' AND doc.domain_family = 'documentation' AND doc.is_tombstone = FALSE AND doc.payload->>'document_id' = fact_records.payload->>'document_id' AND (doc.payload->>'space_key' = $%d OR doc.payload->'source_metadata'->>'space_key' = $%d))",
			docs.DocumentFactKind, p, p,
		)
		clauses = append(clauses, fmt.Sprintf("(fact_records.payload->>'space_key' = $%d OR fact_records.payload->'source_metadata'->>'space_key' = $%d%s)", p, p, docExists))
	}
	if v := strings.TrimSpace(documentClass); v != "" {
		args = append(args, v)
		p := len(args)
		docExists := fmt.Sprintf(
			" OR EXISTS (SELECT 1 FROM fact_records AS doc WHERE doc.scope_id = fact_records.scope_id AND doc.generation_id = fact_records.generation_id AND doc.fact_kind = '%s' AND doc.domain_family = 'documentation' AND doc.is_tombstone = FALSE AND doc.payload->>'document_id' = fact_records.payload->>'document_id' AND doc.payload->>'document_class' = $%d)",
			docs.DocumentFactKind, p,
		)
		clauses = append(clauses, fmt.Sprintf("(fact_records.payload->>'document_class' = $%d%s)", p, docExists))
	}
	return clauses, args
}

func (h *DocumentationHandler) searchDocumentation(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryDocumentationSearch,
		"GET /api/v0/documentation/search",
		documentationSearchCapability,
	)
	defer span.End()

	if h.unsupported(w, r, documentationSearchCapability) {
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
	factKind, ok := normalizeDocumentationFactKind(QueryParam(r, "fact_kind"))
	if !ok {
		writeDocumentationError(w, r, http.StatusBadRequest, ErrorCodeInvalidArgument, "unsupported documentation fact_kind", "")
		return
	}
	filter := documentationFactFilter{
		FactKind:      factKind,
		ScopeID:       QueryParam(r, "scope_id"),
		GenerationID:  QueryParam(r, "generation_id"),
		Repository:    QueryParam(r, "repo"),
		TargetKind:    QueryParam(r, "target_kind"),
		TargetID:      QueryParam(r, "target_id"),
		ServiceID:     QueryParam(r, "service_id"),
		SourceID:      QueryParam(r, "source_id"),
		DocumentID:    QueryParam(r, "document_id"),
		SectionID:     QueryParam(r, "section_id"),
		SourceSystem:  QueryParam(r, "source_system"),
		SpaceKey:      QueryParam(r, "space_key"),
		DocumentClass: QueryParam(r, "document_class"),
		Query:         QueryParam(r, "q"),
		UpdatedSince:  updatedSince,
		Limit:         page.limit,
		Cursor:        page.cursor,
		Offset:        page.offset,
	}
	if strings.TrimSpace(filter.Query) == "" && !documentationFactFilterHasScopeOrAnchor(filter) {
		writeDocumentationError(
			w, r, http.StatusBadRequest, ErrorCodeInvalidArgument,
			"documentation search requires q or at least one filter (source_system, space_key, document_class, scope_id, repo, target_id, service_id, source_id, document_id, or section_id)",
			"",
		)
		return
	}
	// Reuse documentationFactFilterWithRepositoryAccess per Fork 2a.
	filter, ok = documentationFactFilterWithRepositoryAccess(r.Context(), filter)
	if !ok {
		state := documentationFactUngrantedPageState(filter)
		empty := documentationFactListReadModel{
			Binding:     state.Binding,
			Freshness:   state.Freshness,
			EmptyReason: state.EmptyReason,
		}
		WriteSuccess(w, r, http.StatusOK, documentationSearchResponse(empty, page, filter), documentationSearchTruth(h.profile(), empty))
		return
	}
	span.SetAttributes(attribute.String(documentationGenerationBindingAttr, documentationFactBindingForm(filter)))
	store, ok := h.documentationStore(w, r)
	if !ok {
		return
	}
	readModel, err := store.DocumentationFacts(r.Context(), filter)
	if err != nil {
		writeDocumentationReadFailure(w, r, err, documentationSearchCapability)
		return
	}
	WriteSuccess(w, r, http.StatusOK, documentationSearchResponse(readModel, page, filter), documentationSearchTruth(h.profile(), readModel))
}

func documentationSearchTruth(profile QueryProfile, readModel documentationFactListReadModel) *TruthEnvelope {
	truth := BuildTruthEnvelope(
		profile,
		documentationSearchCapability,
		TruthBasisSemanticFacts,
		"resolved from durable collected documentation facts",
	)
	return withDocumentationGenerationFreshness(truth, readModel.Freshness)
}

func documentationSearchResponse(
	readModel documentationFactListReadModel,
	page documentationPage,
	filter documentationFactFilter,
) map[string]any {
	results := make([]map[string]any, 0, len(readModel.Facts))
	for _, row := range readModel.Facts {
		results = append(results, documentationSearchHit(row))
	}
	nextCursor := strings.TrimSpace(readModel.NextCursor)
	hasMore := nextCursor != ""
	var nextArgs map[string]any
	if hasMore {
		nextArgs = map[string]any{"cursor": nextCursor}
	}
	pageMeta := pagination.CursorLowerBound(len(results), page.limit, strings.TrimSpace(page.cursor) != "", hasMore, nextArgs, "")
	missingEvidence := len(results) == 0
	body := map[string]any{
		"results":          results,
		"count":            len(results),
		"limit":            page.limit,
		"truncated":        hasMore,
		"pagination":       pageMeta,
		"missing_evidence": missingEvidence,
		"states":           documentationFactListStates(missingEvidence, readModel.EmptyReason),
		"generation_binding": map[string]any{
			"mode":          documentationFactBindingMode(documentationFactBindingForm(filter)),
			"generation_id": readModel.Binding.GenerationID,
			"is_active":     readModel.Binding.IsActive,
		},
	}
	if nextCursor != "" {
		body["next_cursor"] = nextCursor
	}
	return body
}

func documentationSearchHit(row map[string]any) map[string]any {
	payload, _ := row["payload"].(map[string]any)
	hit := map[string]any{
		"fact_id":       stringFromMap(row, "fact_id"),
		"fact_kind":     stringFromMap(row, "fact_kind"),
		"scope_id":      stringFromMap(row, "scope_id"),
		"generation_id": stringFromMap(row, "generation_id"),
		"source_system": stringFromMap(row, "source_system"),
	}
	if v := stringFromMap(row, "source_uri"); v != "" {
		hit["source_uri"] = v
	}
	if v, ok := row["observed_at"]; ok && v != nil {
		hit["observed_at"] = v
	}
	if payload != nil {
		for _, k := range []string{"source_id", "document_id", "section_id", "title", "display_name", "heading_text", "document_class", "space_key"} {
			if v := stringFromMap(payload, k); v != "" {
				hit[k] = v
			}
		}
		if _, hasSpace := hit["space_key"]; !hasSpace {
			if v := nestedString(payload, "source_metadata", "space_key"); v != "" {
				hit["space_key"] = v
			}
		}
		if content := stringFromMap(payload, "content"); content != "" {
			hit["snippet"] = truncateUTF8Bytes(content, 400)
		}
		hit["payload"] = payload
	}
	return hit
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
