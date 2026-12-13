// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// supplyChainSBOMAttachmentOperation names the log.Operation attribute on
// every stage event this route emits (query_timing.go).
const supplyChainSBOMAttachmentOperation = "supply_chain_sbom_attachment_read"

// sbomAttachmentReadFailedMessage is this route's fixed failure body (#7674); the
// response never carries err.Error().
const sbomAttachmentReadFailedMessage = "SBOM attestation attachment read failed"

// SBOMAttestationAttachmentResult is one reducer-owned SBOM or attestation
// attachment row returned by the public API.
type SBOMAttestationAttachmentResult struct {
	AttachmentID               string                 `json:"attachment_id"`
	SubjectDigest              string                 `json:"subject_digest,omitempty"`
	DocumentID                 string                 `json:"document_id,omitempty"`
	DocumentDigest             string                 `json:"document_digest,omitempty"`
	AttachmentStatus           string                 `json:"attachment_status"`
	ParseStatus                string                 `json:"parse_status,omitempty"`
	VerificationStatus         string                 `json:"verification_status,omitempty"`
	VerificationPolicy         string                 `json:"verification_policy,omitempty"`
	ArtifactKind               string                 `json:"artifact_kind,omitempty"`
	Format                     string                 `json:"format,omitempty"`
	SpecVersion                string                 `json:"spec_version,omitempty"`
	Reason                     string                 `json:"reason,omitempty"`
	AttachmentScope            string                 `json:"attachment_scope,omitempty"`
	CanonicalWrites            int                    `json:"canonical_writes"`
	ComponentCount             int                    `json:"component_count"`
	ComponentEvidence          []ComponentEvidenceRow `json:"component_evidence,omitempty"`
	ComponentEvidenceTruncated bool                   `json:"component_evidence_truncated"`
	// DependencyRelationships, DependencyRelationshipCount, and
	// DependencyRelationshipsTruncated mirror ComponentEvidence's evidence
	// contract for sbom.dependency_relationship evidence: bounded rows plus
	// an honest full count and truncation flag. See
	// SBOMAttestationAttachmentRow for the shared field documentation.
	DependencyRelationships          []DependencyRelationshipRow `json:"dependency_relationships,omitempty"`
	DependencyRelationshipCount      int                         `json:"dependency_relationship_count"`
	DependencyRelationshipsTruncated bool                        `json:"dependency_relationships_truncated"`
	// ExternalReferences mirrors DependencyRelationships for
	// sbom.external_reference evidence.
	ExternalReferences          []ExternalReferenceRow `json:"external_references,omitempty"`
	ExternalReferenceCount      int                    `json:"external_reference_count"`
	ExternalReferencesTruncated bool                   `json:"external_references_truncated"`
	// SLSAProvenancePredicateType and SLSAProvenanceBuilderID mirror
	// SBOMAttestationAttachmentRow's fields of the same name: the joined
	// attestation.slsa_provenance evidence for this statement, empty when no
	// such fact joined.
	SLSAProvenancePredicateType string `json:"slsa_provenance_predicate_type,omitempty"`
	SLSAProvenanceBuilderID     string `json:"slsa_provenance_builder_id,omitempty"`
	// SLSAProvenanceMaterials, SLSAProvenanceMaterialCount, and
	// SLSAProvenanceMaterialsTruncated (#5456) mirror
	// SBOMAttestationAttachmentRow's fields of the same name — see there for
	// the shared field documentation. Field name, type, and ORDER must match
	// SBOMAttestationAttachmentRow exactly: buildSBOMAttestationAttachmentResult
	// does a raw struct conversion between the two.
	SLSAProvenanceMaterials              []SLSAMaterialRow `json:"slsa_provenance_materials,omitempty"`
	SLSAProvenanceMaterialCount          int               `json:"slsa_provenance_material_count"`
	SLSAProvenanceMaterialsTruncated     bool              `json:"slsa_provenance_materials_truncated"`
	SLSAProvenanceConfigSourceURI        string            `json:"slsa_provenance_config_source_uri,omitempty"`
	SLSAProvenanceConfigSourceEntryPoint string            `json:"slsa_provenance_config_source_entry_point,omitempty"`
	SLSAProvenanceConfigSourceDigest     map[string]string `json:"slsa_provenance_config_source_digest,omitempty"`
	RepositoryIDs                        []string          `json:"repository_ids,omitempty"`
	WorkloadIDs                          []string          `json:"workload_ids,omitempty"`
	ServiceIDs                           []string          `json:"service_ids,omitempty"`
	WarningSummaries                     []string          `json:"warning_summaries,omitempty"`
	WarningSummaryCount                  int               `json:"warning_summary_count"`
	WarningSummariesTruncated            bool              `json:"warning_summaries_truncated"`
	EvidenceFactIDs                      []string          `json:"evidence_fact_ids,omitempty"`
	MissingEvidence                      []string          `json:"missing_evidence,omitempty"`
	SourceFreshness                      string            `json:"source_freshness,omitempty"`
	SourceConfidence                     string            `json:"source_confidence,omitempty"`
}

func (h *Handler) listSBOMAttachments(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQuerySBOMAttestationAttachments,
		"GET /api/v0/supply-chain/sbom-attestations/attachments",
		SBOMAttestationAttachmentsCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), SBOMAttestationAttachmentsCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"SBOM and attestation attachments require the Postgres reducer read model",
			querycontract.ErrorCodeUnsupportedCapability,
			SBOMAttestationAttachmentsCapability,
			h.profile(),
			querycontract.RequiredProfile(SBOMAttestationAttachmentsCapability),
		)
		return
	}
	limit, ok := requiredSBOMAttestationAttachmentLimit(w, r)
	if !ok {
		return
	}
	// Empty scoped grants return the zero-attachments page without resolving a
	// selector or reading the attachment store.
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		h.writeEmptySBOMAttachmentPage(w, r, limit)
		return
	}
	repositoryID, ok := h.resolveSBOMAttachmentRepositorySelector(w, r, querycontract.QueryParam(r, "repository_id"), access, SBOMAttestationAttachmentsCapability)
	if !ok {
		return
	}
	filter := SBOMAttestationAttachmentFilter{
		SubjectDigest:              impact.FirstNonEmptyQueryParam(r, "subject_digest", "digest"),
		DocumentID:                 querycontract.QueryParam(r, "document_id"),
		DocumentDigest:             querycontract.QueryParam(r, "document_digest"),
		RepositoryID:               repositoryID,
		WorkloadID:                 querycontract.QueryParam(r, "workload_id"),
		ServiceID:                  querycontract.QueryParam(r, "service_id"),
		AttachmentStatus:           querycontract.QueryParam(r, "attachment_status"),
		ArtifactKind:               querycontract.QueryParam(r, "artifact_kind"),
		AfterAttachmentID:          querycontract.QueryParam(r, "after_attachment_id"),
		Limit:                      limit + 1,
		AllowedSourceRepositoryIDs: access.RepositorySearchIDs(),
	}
	if !filter.HasScope() {
		querycontract.WriteError(w, http.StatusBadRequest, "subject_digest, document_id, document_digest, repository_id, workload_id, or service_id is required")
		return
	}
	if h.SBOMAttachments == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"SBOM and attestation attachments require the Postgres reducer read model",
			querycontract.ErrorCodeBackendUnavailable,
			SBOMAttestationAttachmentsCapability,
			h.profile(),
			querycontract.RequiredProfile(SBOMAttestationAttachmentsCapability),
		)
		return
	}

	attachmentTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainSBOMAttachmentOperation, filter.RepositoryID, "sbom_attachment_query")
	page, err := h.SBOMAttachments.ListSBOMAttestationAttachments(r.Context(), filter)
	attachmentTimer.Done(r.Context(), slog.Bool("error", err != nil))
	if err != nil {
		// #7549: a stale or timed-out guarded PostgreSQL reader answers the
		// retryable 503 envelope. The mapped verdict is not a handler-owned
		// 500, so it returns before writeStageFailure.
		if querycontract.WriteGraphReadError(w, r, err, SBOMAttestationAttachmentsCapability) {
			return
		}
		writeStageFailure(w, r, attachmentTimer, err, sbomAttachmentReadFailedMessage)
		return
	}
	rows := page.Attachments
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	results := make([]SBOMAttestationAttachmentResult, 0, len(rows))
	for _, row := range rows {
		results = append(results, buildSBOMAttestationAttachmentResult(row))
	}
	const suggestedRollupTool = "count_sbom_attestation_attachments"
	hasCursor := filter.AfterAttachmentID != ""
	var nextArgs map[string]any
	body := map[string]any{
		"attachments": results,
		"count":       len(results),
		"limit":       limit,
		"truncated":   truncated,
	}
	if len(page.MissingEvidence) > 0 {
		body["missing_evidence"] = page.MissingEvidence
	}
	if truncated && len(results) > 0 {
		lastID := results[len(results)-1].AttachmentID
		body["next_cursor"] = map[string]string{
			"after_attachment_id": lastID,
		}
		nextArgs = map[string]any{
			"after_attachment_id": lastID,
		}
	}
	body["pagination"] = h.buildSBOMAttachmentPagination(r.Context(), filter, len(results), limit, hasCursor, truncated, nextArgs, suggestedRollupTool)
	attachCollectorListReadiness(r.Context(), body, h.CollectorReadiness, scope.CollectorSBOMAttestation, len(results), truncated)
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		SBOMAttestationAttachmentsCapability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from reducer-owned SBOM and attestation attachment facts; parse validity and verification trust remain separate",
	))
}

func (h *Handler) buildSBOMAttachmentPagination(
	ctx context.Context,
	filter SBOMAttestationAttachmentFilter,
	returned int,
	limit int,
	hasCursor bool,
	truncated bool,
	nextArgs map[string]any,
	suggestedRollupTool string,
) pagination.Metadata {
	if !truncated && !hasCursor {
		return pagination.CursorExact(returned, limit, returned, false, false, nil, suggestedRollupTool)
	}
	if h != nil && h.SBOMAttachmentAggregates != nil &&
		(filter.AttachmentStatus == "" || isSupportedSBOMAttachmentStatus(filter.AttachmentStatus)) &&
		(filter.ArtifactKind == "" || isSupportedSBOMArtifactKind(filter.ArtifactKind)) {
		aggFilter := SBOMAttestationAttachmentAggregateFilter{
			SubjectDigest:              filter.SubjectDigest,
			DocumentID:                 filter.DocumentID,
			DocumentDigest:             filter.DocumentDigest,
			RepositoryID:               filter.RepositoryID,
			WorkloadID:                 filter.WorkloadID,
			ServiceID:                  filter.ServiceID,
			AttachmentStatus:           filter.AttachmentStatus,
			ArtifactKind:               filter.ArtifactKind,
			AllowedSourceRepositoryIDs: filter.AllowedSourceRepositoryIDs,
		}
		countTimer := startSupplyChainQueryStage(ctx, h.Logger, supplyChainSBOMAttachmentOperation, filter.RepositoryID, "sbom_attachment_count")
		count, err := h.SBOMAttachmentAggregates.CountSBOMAttestationAttachments(ctx, aggFilter)
		donePaginationCountStage(ctx, countTimer, err, count.TotalAttachments)
		if err == nil {
			return pagination.CursorExact(returned, limit, count.TotalAttachments, hasCursor, truncated, nextArgs, suggestedRollupTool)
		}
	}
	return pagination.CursorLowerBound(returned, limit, hasCursor, truncated, nextArgs, suggestedRollupTool)
}

func requiredSBOMAttestationAttachmentLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "limit is required")
		return 0, false
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > SBOMAttestationAttachmentMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", SBOMAttestationAttachmentMaxLimit))
		return 0, false
	}
	return limit, true
}

func buildSBOMAttestationAttachmentResult(row SBOMAttestationAttachmentRow) SBOMAttestationAttachmentResult {
	warnings, warningCount, warningsTruncated := BoundedSBOMWarningSummaries(row.WarningSummaries)
	if row.WarningSummaryCount > warningCount {
		warningCount = row.WarningSummaryCount
	}
	if row.WarningSummariesTruncated || warningCount > len(warnings) {
		warningsTruncated = true
	}
	row.WarningSummaries = warnings
	row.WarningSummaryCount = warningCount
	row.WarningSummariesTruncated = warningsTruncated
	return SBOMAttestationAttachmentResult(row)
}
