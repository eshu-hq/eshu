// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// Scoped-token authorization helpers for the reducer-owned SBOM/attestation
// attachment read routes (list, count, inventory). Empty-grant and out-of-grant
// paths perform no store or repository-selector reads; the grant set overlaps
// each fact's repository_ids and the missing-evidence probe stays grant-bounded.

// resolveSBOMAttachmentRepositorySelector resolves a human repository selector
// under the caller's scoped grants. Out-of-grant selectors return a not-found
// response without reading the attachment or aggregate stores.
func (h *Handler) resolveSBOMAttachmentRepositorySelector(
	w http.ResponseWriter,
	r *http.Request,
	rawSelector string,
	access querycontract.RepositoryAccessFilter,
	capability string,
) (string, bool) {
	return selector.ResolveForRequestWithAccess(w, r, h.Neo4j, h.Content, rawSelector, access, capability)
}

// writeEmptySBOMAttachmentPage returns the bounded zero-attachments page for an
// empty-grant scoped token without reading the attachment store.
func (h *Handler) writeEmptySBOMAttachmentPage(
	w http.ResponseWriter,
	r *http.Request,
	limit int,
) {
	hasCursor := querycontract.QueryParam(r, "after_attachment_id") != ""
	body := map[string]any{
		"attachments": []SBOMAttestationAttachmentResult{},
		"count":       0,
		"limit":       limit,
		"truncated":   false,
		"pagination":  pagination.CursorExact(0, limit, 0, hasCursor, false, nil, "count_sbom_attestation_attachments"),
	}
	attachCollectorListReadiness(r.Context(), body, h.CollectorReadiness, scope.CollectorSBOMAttestation, 0, false)
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		SBOMAttestationAttachmentsCapability,
		querycontract.TruthBasisSemanticFacts,
		"scoped token grants authorize no repositories; no SBOM or attestation attachments are attributable",
	))
}

// writeEmptySBOMAttachmentCount returns the zero-count aggregate shape for an
// empty-grant scoped token without reading the aggregate store.
func (h *Handler) writeEmptySBOMAttachmentCount(w http.ResponseWriter, r *http.Request) {
	querycontract.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"total_attachments":    0,
		"by_attachment_status": map[string]int{},
		"by_artifact_kind":     map[string]int{},
		"scope":                map[string]string{},
	}, querycontract.BuildTruthEnvelope(
		h.profile(),
		SBOMAttestationAttachmentAggregateCapability,
		querycontract.TruthBasisSemanticFacts,
		"scoped token grants authorize no repositories; aggregate totals are zero",
	))
}

// writeEmptySBOMAttachmentInventory returns the empty inventory page for an
// empty-grant scoped token without reading the aggregate store.
func (h *Handler) writeEmptySBOMAttachmentInventory(
	w http.ResponseWriter,
	r *http.Request,
	dimension SBOMAttestationAttachmentInventoryDimension,
	limit int,
	offset int,
) {
	querycontract.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"buckets":     []SBOMAttestationAttachmentInventoryRow{},
		"count":       0,
		"limit":       limit,
		"offset":      offset,
		"group_by":    string(dimension),
		"truncated":   false,
		"next_offset": nil,
		"pagination":  pagination.OffsetExact(0, limit, offset, 0, false, "count_sbom_attestation_attachments"),
		"scope":       map[string]string{},
	}, querycontract.BuildTruthEnvelope(
		h.profile(),
		SBOMAttestationAttachmentAggregateCapability,
		querycontract.TruthBasisSemanticFacts,
		"scoped token grants authorize no repositories; inventory buckets are empty",
	))
}
