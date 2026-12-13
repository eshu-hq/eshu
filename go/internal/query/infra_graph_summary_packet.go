// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/codequery/metrics"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	graphSummaryDefaultHotLimit   = 10
	graphSummaryMaxHotLimit       = 100
	graphSummaryMaxHotOffset      = 1000
	graphSummaryRawMaxHotEntities = 200
	// graphSummaryNeedsRepoNote explains why hot-entity ranking and relationship
	// counts are omitted from the ecosystem-wide packet.
	graphSummaryNeedsRepoNote = "hot-entity ranking and key-relationship counts require a repo_id scope; only bounded ecosystem-wide label counts are returned without one"
)

var errGraphSummaryScopeTooBroad = errors.New("graph summary scope exceeds internal edge scan limit")

// Fixed bodies of the two failed reads on POST /api/v0/ecosystem/graph-summary
// (#7674): the ecosystem-wide packet (no repo_id) and the repository packet.
// The graph error can quote Cypher and hosts, so it goes on the handler span,
// never into the body. The 422 for an over-broad scope keeps its own text.
const (
	graphSummaryEcosystemReadFailedMessage  = "graph summary ecosystem read failed"
	graphSummaryRepositoryReadFailedMessage = "graph summary repository read failed"
)

type graphSummaryPacketRequest struct {
	RepoID string `json:"repo_id"`
	Limit  *int   `json:"limit"`
	Offset *int   `json:"offset"`
}

func (req graphSummaryPacketRequest) repoID() string {
	return strings.TrimSpace(req.RepoID)
}

func (req graphSummaryPacketRequest) hotOffset() (int, error) {
	if req.Offset == nil {
		return 0, nil
	}
	if *req.Offset < 0 || *req.Offset > graphSummaryMaxHotOffset {
		return 0, fmt.Errorf("offset must be between 0 and %d", graphSummaryMaxHotOffset)
	}
	return *req.Offset, nil
}

// hotLimit clamps the requested hot-entity limit into the bounded range. The
// hot-entity Cypher always carries a LIMIT so the degree query can never return
// an unbounded result set.
func (req graphSummaryPacketRequest) hotLimit() int {
	if req.Limit == nil {
		return graphSummaryDefaultHotLimit
	}
	switch {
	case *req.Limit < 1:
		return 1
	case *req.Limit > graphSummaryMaxHotLimit:
		return graphSummaryMaxHotLimit
	default:
		return *req.Limit
	}
}

// getGraphSummaryPacket returns a bounded, summary-first graph packet for a
// resolved scope.
//
// POST /api/v0/ecosystem/graph-summary
//
// With repo_id the packet is repo-scoped: hot entities ranked by call degree via
// the proven repo-anchored hub-function shape (bounded by LIMIT), per-type
// repo-anchored relationship counts, and a repo-anchored ecosystem map. Without
// repo_id only the bounded per-label ecosystem counts (identical to
// getEcosystemOverview) plus a note are returned; no whole-graph hot-entity scan
// is ever run. Every count is a single bounded label/repo-anchored scan and the
// hot-entity list is always LIMIT-bounded, so the tool stays within the bounded
// MCP/API read contract.
func (h *InfraHandler) getGraphSummaryPacket(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryGraphSummaryPacket,
		"POST /api/v0/ecosystem/graph-summary",
		graphSummaryPacketCapability,
	)
	defer span.End()

	var req graphSummaryPacketRequest
	if err := ReadJSON(r, &req); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	offset, err := req.hotOffset()
	if err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if querycontract.CapabilityUnsupported(h.profile(), graphSummaryPacketCapability) {
		WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"graph summary packet requires an authoritative platform graph",
			ErrorCodeUnsupportedCapability,
			graphSummaryPacketCapability,
			h.profile(),
			querycontract.RequiredProfile(graphSummaryPacketCapability),
		)
		return
	}

	if h == nil || h.Neo4j == nil {
		WriteError(w, http.StatusServiceUnavailable, "graph summary packet is unavailable")
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	recordScopeGrantInlineCap(r.Context(), h.Instruments, access, "infra_graph_summary_packet")

	if req.repoID() == "" {
		data, err := h.graphSummaryEcosystemPacket(r.Context(), access, req.hotLimit(), offset)
		if err != nil {
			writeReadFailure(w, r, err, graphSummaryPacketCapability, graphSummaryEcosystemReadFailedMessage)
			return
		}
		WriteSuccess(w, r, http.StatusOK, data, ecosystemOverviewTruth(h.profile(), access))
		return
	}

	// Access scoping (#5167 Group B): the repo-scoped branch runs hot-entity
	// ranking, relationship counts, and the repo ecosystem map anchored
	// entirely on the caller-supplied repo_id with no grant check of its own.
	// A scoped caller whose repo_id is outside its granted repositories/
	// ingestion scopes -- or who holds no grants at all -- gets not_found, the
	// same no-existence-disclosure contract scopedIncidentContextRoute and
	// scopedInfraRelationshipsRoute use for an out-of-grant seed.
	if access.Scoped() && !access.AllowsRepositoryID(req.repoID()) {
		WriteError(w, http.StatusNotFound, "repository not found")
		return
	}

	data, err := h.graphSummaryRepoPacket(r.Context(), req)
	if err != nil {
		if errors.Is(err, errGraphSummaryScopeTooBroad) {
			WriteError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		writeReadFailure(w, r, err, graphSummaryPacketCapability, graphSummaryRepositoryReadFailedMessage)
		return
	}
	WriteSuccess(w, r, http.StatusOK, data, h.graphSummaryEnvelope())
}

func (h *InfraHandler) graphSummaryEnvelope() *TruthEnvelope {
	return BuildTruthEnvelope(
		h.profile(),
		graphSummaryPacketCapability,
		TruthBasisHybrid,
		"resolved from bounded per-label, per-type, and degree-centrality summary counters",
	)
}

// graphSummaryEcosystemPacket returns the bounded ecosystem-wide label counts
// (the same single-label count shapes as getEcosystemOverview, restricted to
// access's grant per runEcosystemOverviewCounts) plus a note that a repo_id
// scope is required for hot entities and relationship counts.
func (h *InfraHandler) graphSummaryEcosystemPacket(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	limit, offset int,
) (map[string]any, error) {
	ecosystem, err := runEcosystemOverviewCounts(ctx, h.Neo4j, access)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"scope":         "ecosystem",
		"ecosystem_map": ecosystem,
		"note":          graphSummaryNeedsRepoNote,
		"count":         0,
		"limit":         limit,
		"offset":        offset,
		"truncated":     false,
		"pagination":    pagination.OffsetExact(0, limit, offset, 0, false, ""),
	}, nil
}

// graphSummaryRepoPacket assembles the repo-scoped packet from bounded,
// repo-anchored reads: hot entities (degree-bounded LIMIT/offset), per-type
// relationship counts, and the repo ecosystem map.
func (h *InfraHandler) graphSummaryRepoPacket(ctx context.Context, req graphSummaryPacketRequest) (map[string]any, error) {
	repoID := req.repoID()
	params := map[string]any{"repo_id": repoID}
	limit := req.hotLimit()
	offset, _ := req.hotOffset()

	hot, truncated, minTotal, maxNextOffset, err := h.graphSummaryHotEntitiesPage(ctx, repoID, limit, offset)
	if err != nil {
		return nil, err
	}

	relationships, err := h.graphSummaryRelationshipCounts(ctx, params)
	if err != nil {
		return nil, err
	}

	ecosystem, err := h.graphSummaryRepoEcosystemMap(ctx, params)
	if err != nil {
		return nil, err
	}

	pageMeta := pagination.OffsetLowerBound(len(hot), limit, offset, truncated, "").WithMinTotalCount(minTotal)
	resp := map[string]any{
		"scope":                  "repository",
		"repo_id":                repoID,
		"hot_entities":           hot,
		"hot_entities_truncated": truncated,
		"count":                  len(hot),
		"limit":                  limit,
		"offset":                 offset,
		"truncated":              truncated,
		"key_relationships":      relationships,
		"ecosystem_map":          ecosystem,
		"pagination":             pageMeta,
	}
	if truncated && len(hot) > 0 && offset+len(hot) <= maxNextOffset {
		resp["next_offset"] = offset + len(hot)
	} else {
		pageMeta.NextArgs = nil
		resp["pagination"] = pageMeta
	}
	return resp, nil
}

// graphSummaryHotEntities selects the proven backend-specific degree read.
func (h *InfraHandler) graphSummaryHotEntities(ctx context.Context, repoID string, limit int) ([]map[string]any, bool, error) {
	if h.GraphBackend == GraphBackendNeo4j {
		return h.graphSummaryHotEntitiesNeo4j(ctx, repoID, limit)
	}
	return h.graphSummaryHotEntitiesRaw(ctx, repoID, limit)
}

func (h *InfraHandler) graphSummaryHotEntitiesPage(
	ctx context.Context,
	repoID string,
	limit, offset int,
) ([]map[string]any, bool, int, int, error) {
	allHot, truncated, err := h.graphSummaryHotEntities(ctx, repoID, offset+limit)
	if err != nil {
		return nil, false, 0, 0, err
	}
	maxNextOffset := graphSummaryMaxHotOffset
	if h.GraphBackend != GraphBackendNeo4j {
		maxNextOffset = graphSummaryRawMaxHotEntities - 1
	}
	if truncated && len(allHot) < offset+limit {
		maxNextOffset = min(maxNextOffset, len(allHot)-1)
	}
	minTotal := 0
	if truncated {
		minTotal = len(allHot) + 1
	}
	if offset >= len(allHot) {
		return []map[string]any{}, truncated, minTotal, maxNextOffset, nil
	}
	return allHot[offset:], truncated, minTotal, maxNextOffset, nil
}

// graphSummaryHotEntitiesRaw ranks a bounded, repository-scoped CALLS edge pass
// in Go. The unchanged query avoids NornicDB's aggregate corruption.
func (h *InfraHandler) graphSummaryHotEntitiesRaw(ctx context.Context, repoID string, limit int) ([]map[string]any, bool, error) {
	// The repo-scoped branch already answers not-found for a scoped caller whose
	// repo_id is outside its grant (getGraphSummaryPacket above), so this route's
	// binding is that check, not a predicate in the shared edge pass; the pass
	// runs the same text for every caller (#5167).
	cypher, params := callGraphMetricsEdgesCypher(repoID)
	edges, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return nil, false, err
	}
	span := trace.SpanFromContext(ctx)
	overflow := len(edges) > callGraphMetricsEdgeScanLimit
	span.SetAttributes(
		attribute.Int("eshu.query.graph_summary.expanded_edge_count", len(edges)),
		attribute.Int("eshu.query.graph_summary.edge_scan_limit", callGraphMetricsEdgeScanLimit),
		attribute.Bool("eshu.query.graph_summary.scan_overflow", overflow),
	)
	if overflow {
		return nil, false, fmt.Errorf(
			"%w: reached the %d-edge sentinel; maximum exact scope is %d",
			errGraphSummaryScopeTooBroad,
			len(edges),
			callGraphMetricsEdgeScanLimit,
		)
	}

	req := callGraphMetricsRequest{RepoID: repoID, Limit: &limit}
	rows := callGraphMetricsRows(req, edges)
	effectiveLimit := min(limit, graphSummaryRawMaxHotEntities)
	truncated := len(rows) > effectiveLimit
	if truncated {
		rows = rows[:effectiveLimit]
	}
	hot := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		hot = append(hot, map[string]any{
			"function_id":    StringVal(row, "function_id"),
			"function_name":  StringVal(row, "function_name"),
			"file_path":      StringVal(row, "file_path"),
			"incoming_calls": IntVal(row, "incoming_calls"),
			"outgoing_calls": IntVal(row, "outgoing_calls"),
			"total_degree":   IntVal(row, "total_degree"),
		})
	}
	return hot, truncated, nil
}

// graphSummaryRelationshipCounts counts each code relationship type with its own
// bounded, repo-anchored count query, mirroring the per-label portability rule.
func (h *InfraHandler) graphSummaryRelationshipCounts(ctx context.Context, params map[string]any) (map[string]any, error) {
	counts := make(map[string]any, len(graphSummaryRelationshipCounts))
	for _, entry := range graphSummaryRelationshipCounts {
		row, err := h.Neo4j.RunSingle(ctx, entry.cypher, params)
		if err != nil {
			return nil, err
		}
		counts[entry.relType] = IntVal(row, "count")
	}
	return counts, nil
}

// graphSummaryRepoEcosystemMap returns the repo-anchored structural counts using
// the same narrow count shapes proven by repository/context_counts.go.
func (h *InfraHandler) graphSummaryRepoEcosystemMap(ctx context.Context, params map[string]any) (map[string]any, error) {
	ecosystem := make(map[string]any, len(graphSummaryRepoEcosystemCounts)+1)
	for _, entry := range graphSummaryRepoEcosystemCounts {
		row, err := h.Neo4j.RunSingle(ctx, entry.cypher, params)
		if err != nil {
			return nil, err
		}
		ecosystem[entry.field] = IntVal(row, "count")
	}
	languages, err := h.graphSummaryRepoLanguages(ctx, params)
	if err != nil {
		return nil, err
	}
	ecosystem["languages"] = languages
	return ecosystem, nil
}

// graphSummaryRepoLanguages returns the bounded set of distinct languages in the
// repo, reusing the repo-anchored file-language shape from the story summary.
func (h *InfraHandler) graphSummaryRepoLanguages(ctx context.Context, params map[string]any) ([]string, error) {
	rows, err := h.Neo4j.Run(ctx, graphSummaryRepoLanguagesCypher, params)
	if err != nil {
		return nil, err
	}
	languages := make([]string, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		language := StringVal(row, "language")
		if language == "" {
			continue
		}
		if _, ok := seen[language]; ok {
			continue
		}
		seen[language] = struct{}{}
		languages = append(languages, language)
	}
	return languages, nil
}

// callGraphMetricsEdgesCypher forwards to metrics.CallGraphMetricsEdgesCypher
// so graphSummaryHotEntities keeps its pre-move declaration bytes: the
// queryplan source_sha256 for that symbol covers the call text, and Go has
// no function aliases to preserve the bare name. #6642 removed the
// equivalent authz forwarders because nothing pinned their call text;
// this one is pinned, so it stays until its entry is re-pinned.
func callGraphMetricsEdgesCypher(repoID string) (string, map[string]any) {
	return metrics.CallGraphMetricsEdgesCypher(repoID)
}

const (
	// callGraphMetricsEdgeScanLimit is the pre-move spelling of
	// codequery.CallGraphMetricsEdgeScanLimit, kept for the same
	// digest-pinned call text as callGraphMetricsEdgesCypher above.
	callGraphMetricsEdgeScanLimit = codequery.CallGraphMetricsEdgeScanLimit
)

// callGraphMetricsRequest is the pre-move spelling of
// codemodel.CallGraphMetricsRequest, kept for the digest-pinned
// graphSummaryHotEntities body above.
type callGraphMetricsRequest = codemodel.CallGraphMetricsRequest

// callGraphMetricsRows forwards to codemodel.CallGraphMetricsRows so
// graphSummaryHotEntities keeps its pre-move declaration bytes (Go has no
// function aliases).
func callGraphMetricsRows(req callGraphMetricsRequest, edgeRows []map[string]any) []map[string]any {
	return codemodel.CallGraphMetricsRows(req, edgeRows)
}

// graphSummaryHotEntitiesNeo4j asks Neo4j for the bounded degree page while
// preserving the raw-edge overflow marker and the Go fallback for missing UID.
func (h *InfraHandler) graphSummaryHotEntitiesNeo4j(
	ctx context.Context, repoID string, limit int,
) ([]map[string]any, bool, error) {
	rows, err := h.Neo4j.Run(ctx, graphSummaryNeo4jDegreeCypher, map[string]any{
		"repo_id":         strings.TrimSpace(repoID),
		"edge_scan_limit": codequery.CallGraphMetricsEdgeScanLimit + 1,
		"rank_limit":      limit + 1,
	})
	if err != nil {
		return nil, false, err
	}
	if len(rows) == 0 {
		return nil, false, fmt.Errorf("graph summary Neo4j degree read omitted its count row")
	}

	rawEdges := IntVal(rows[0], "raw_edges")
	invalidUIDEdges := IntVal(rows[0], "invalid_uid_edges")
	overflow := rawEdges > codequery.CallGraphMetricsEdgeScanLimit
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int("eshu.query.graph_summary.expanded_edge_count", rawEdges),
		attribute.Int("eshu.query.graph_summary.edge_scan_limit", codequery.CallGraphMetricsEdgeScanLimit),
		attribute.Bool("eshu.query.graph_summary.scan_overflow", overflow),
		attribute.Bool("eshu.query.graph_summary.neo4j_degree_aggregate", true),
		attribute.Bool("eshu.query.graph_summary.missing_uid_fallback", invalidUIDEdges > 0),
	)
	if overflow {
		return nil, false, fmt.Errorf(
			"%w: reached the %d-edge sentinel; maximum exact scope is %d",
			errGraphSummaryScopeTooBroad, rawEdges, codequery.CallGraphMetricsEdgeScanLimit,
		)
	}
	if invalidUIDEdges > 0 {
		return h.graphSummaryHotEntitiesRaw(ctx, repoID, limit)
	}
	if rawEdges == 0 {
		return []map[string]any{}, false, nil
	}

	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	hot := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		hot = append(hot, map[string]any{
			"function_id":    StringVal(row, "function_id"),
			"function_name":  StringVal(row, "function_name"),
			"file_path":      StringVal(row, "file_path"),
			"incoming_calls": IntVal(row, "incoming"),
			"outgoing_calls": IntVal(row, "outgoing"),
			"total_degree":   IntVal(row, "total_degree"),
		})
	}
	return hot, truncated, nil
}
