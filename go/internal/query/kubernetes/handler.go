// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	kubernetesCorrelationMaxLimit = 200
)

// Handler exposes reducer-owned Kubernetes correlation reads (issue
// #388, PR2). It is a bounded, paginated, read-only surface over the durable
// reducer_kubernetes_correlation facts produced by PR1; it performs no graph
// writes and adds no reducer logic.
//
// The #12232 live resource routes read the kubernetes_live_objects_current
// read model through LiveObjects; RepoBinder resolves the repo_id filter and
// Topology reads the bounded graph neighborhood.
type Handler struct {
	Correlations WorkloadCorrelationStore
	LiveObjects  LiveObjectStore
	RepoBinder   RepoLiveObjectBinder
	Topology     TopologyReader
	Profile      querycontract.QueryProfile
}

// CorrelationResult is one reducer-owned Kubernetes correlation row.
// The field order matches CorrelationRow so the handler can convert
// rows directly. Outcome is the issue #388 six-outcome contract value (exact,
// derived, ambiguous, unresolved, stale, rejected).
type CorrelationResult struct {
	CorrelationID          string   `json:"correlation_id"`
	ClusterID              string   `json:"cluster_id,omitempty"`
	WorkloadObjectID       string   `json:"workload_object_id,omitempty"`
	Namespace              string   `json:"namespace,omitempty"`
	WorkloadName           string   `json:"workload_name,omitempty"`
	WorkloadUID            string   `json:"workload_uid,omitempty"`
	ImageRef               string   `json:"image_ref,omitempty"`
	SourceDigest           string   `json:"source_digest,omitempty"`
	JoinMode               string   `json:"join_mode,omitempty"`
	IdentityEdgeKey        string   `json:"identity_edge_key,omitempty"`
	RelationshipType       string   `json:"relationship_type,omitempty"`
	Outcome                string   `json:"outcome"`
	DriftKind              string   `json:"drift_kind,omitempty"`
	Reason                 string   `json:"reason,omitempty"`
	NonPromotion           string   `json:"non_promotion,omitempty"`
	ProvenanceOnly         bool     `json:"provenance_only"`
	CandidateSourceDigests []string `json:"candidate_source_digests,omitempty"`
	Warnings               []string `json:"warnings,omitempty"`
	EvidenceFactIDs        []string `json:"evidence_fact_ids,omitempty"`
}

// Mount registers Kubernetes query routes.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/kubernetes/correlations", h.listCorrelations)
	mux.HandleFunc(resourcesRoute, h.listResources)
	mux.HandleFunc(resourceSummaryRoute, h.summarizeResources)
	mux.HandleFunc(topologyRoute, h.getTopology)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil || h.Profile == "" {
		return querycontract.ProfileProduction
	}
	return h.Profile
}

func (h *Handler) listCorrelations(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryKubernetesCorrelations,
		"GET /api/v0/kubernetes/correlations",
		Capability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), Capability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"kubernetes correlations require the Postgres reducer read model",
			querycontract.ErrorCodeUnsupportedCapability,
			Capability,
			h.profile(),
			querycontract.RequiredProfile(Capability),
		)
		return
	}
	limit, ok := requiredKubernetesCorrelationLimit(w, r)
	if !ok {
		return
	}
	filter := CorrelationFilter{
		ScopeID:            querycontract.QueryParam(r, "scope_id"),
		ClusterID:          querycontract.QueryParam(r, "cluster_id"),
		WorkloadObjectID:   querycontract.QueryParam(r, "workload_object_id"),
		Namespace:          querycontract.QueryParam(r, "namespace"),
		ImageRef:           querycontract.QueryParam(r, "image_ref"),
		SourceDigest:       querycontract.QueryParam(r, "source_digest"),
		Outcome:            querycontract.QueryParam(r, "outcome"),
		DriftKind:          querycontract.QueryParam(r, "drift_kind"),
		AfterCorrelationID: querycontract.QueryParam(r, "after_correlation_id"),
		Limit:              limit + 1,
	}
	if !filter.hasScope() {
		querycontract.WriteError(w, http.StatusBadRequest, "scope_id, cluster_id, workload_object_id, namespace, image_ref, or source_digest is required")
		return
	}
	// Access scoping (#5167 Group B): reducer_kubernetes_correlation facts
	// carry no repository grant of their own, and hasScope() above accepts
	// any single anchor (e.g. namespace alone), so an unscoped filter could
	// otherwise fan out across every tenant's ingestion scope. A scoped
	// caller with no granted repository or ingestion scope never reaches the
	// store (#5137 LiveActivityStore precedent); a granted scoped caller's
	// rows are additionally bound to its grant in ListKubernetesCorrelations.
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		h.writeEmptyKubernetesCorrelations(w, r, limit)
		return
	}
	filter.AllScopes = !access.Scoped()
	filter.AllowedRepositoryIDs = access.GrantedRepositoryIDs()
	filter.AllowedScopeIDs = access.GrantedScopeIDs()
	if h.Correlations == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"kubernetes correlations require the Postgres reducer read model",
			querycontract.ErrorCodeBackendUnavailable,
			Capability,
			h.profile(),
			querycontract.RequiredProfile(Capability),
		)
		return
	}

	rows, err := h.Correlations.ListKubernetesCorrelations(r.Context(), filter)
	if err != nil {
		if querycontract.WriteGraphReadError(w, r, err, Capability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, kubernetesCorrelationsListFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	results := make([]CorrelationResult, 0, len(rows))
	for _, row := range rows {
		results = append(results, CorrelationResult(row))
	}
	body := map[string]any{
		"correlations": results,
		"count":        len(results),
		"limit":        limit,
		"truncated":    truncated,
	}
	var nextArgs map[string]any
	if truncated && len(results) > 0 {
		nextID := results[len(results)-1].CorrelationID
		body["next_cursor"] = map[string]string{
			"after_correlation_id": nextID,
		}
		nextArgs = map[string]any{"after_correlation_id": nextID}
	}
	body["pagination"] = pagination.CursorLowerBound(len(results), limit, filter.AfterCorrelationID != "", truncated, nextArgs, "")
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		Capability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from reducer-owned Kubernetes correlation facts; a live workload stays provenance-only unless the image digest or owner edge is exact",
	))
}

// writeEmptyKubernetesCorrelations returns the bounded empty correlations page
// for a scoped caller with no granted repository or ingestion scope, without
// querying Postgres (#5167 Group B, #5137 LiveActivityStore precedent).
func (h *Handler) writeEmptyKubernetesCorrelations(w http.ResponseWriter, r *http.Request, limit int) {
	hasCursor := querycontract.QueryParam(r, "after_correlation_id") != ""
	querycontract.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"correlations": []CorrelationResult{},
		"count":        0,
		"limit":        limit,
		"truncated":    false,
		"pagination":   pagination.CursorExact(0, limit, 0, hasCursor, false, nil, ""),
	}, querycontract.BuildTruthEnvelope(
		h.profile(),
		Capability,
		querycontract.TruthBasisSemanticFacts,
		"scoped token grants authorize no repositories; kubernetes correlations are empty",
	))
}

func requiredKubernetesCorrelationLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "limit is required")
		return 0, false
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > kubernetesCorrelationMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", kubernetesCorrelationMaxLimit))
		return 0, false
	}
	return limit, true
}
