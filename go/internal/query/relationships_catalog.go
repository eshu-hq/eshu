// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/sourcetool"
)

const (
	// relationshipEdgesDefaultLimit is the default page size for the per-verb
	// concrete edge slice.
	relationshipEdgesDefaultLimit = 50
	// relationshipEdgesMaxLimit clamps the requested edge page size so a single
	// verb drill-down can never request an unbounded slice.
	relationshipEdgesMaxLimit = 200
	// relationshipBreakdownMaxConcurrency is the retained-data-proven safe
	// overlap for the catalog's source-label scans on NornicDB. The slots belong
	// to the handler, so simultaneous HTTP requests share the same cap instead of
	// multiplying per-request fan-out.
	relationshipBreakdownMaxConcurrency = 4
)

// Fixed bodies of the failed graph reads on POST /api/v0/relationships/catalog
// and POST /api/v0/relationships/edges (#7674). The graph error can quote
// Cypher and hosts, so it goes on the request span, never into the body.
const (
	relationshipsCatalogReadFailedMessage = "relationships catalog read failed"
	relationshipEdgesReadFailedMessage    = "relationship edges read failed"
)

// relationshipVerbTile is one entry in the relationships catalog: a typed-edge
// verb with its layer, whole-graph edge count, evidence/source label, and an
// optional per-source-tool breakdown for Tier-2 verbs that carry source_tool.
type relationshipVerbTile struct {
	Verb        string         `json:"verb"`
	Layer       string         `json:"layer"`
	Count       int            `json:"count"`
	Evidence    string         `json:"evidence"`
	Detail      string         `json:"detail"`
	SourceTools map[string]int `json:"source_tools,omitempty"`
}

// relationshipEdge is one concrete typed edge with its endpoints, evidence,
// and the optional source_tool property stamped by the Tier-2 resolver.
type relationshipEdge struct {
	SourceID   string `json:"source_id"`
	SourceName string `json:"source_name"`
	TargetID   string `json:"target_id"`
	TargetName string `json:"target_name"`
	Evidence   string `json:"evidence,omitempty"`
	SourceTool string `json:"source_tool,omitempty"`
	// SourceLabel is the source node's first graph label (the multi-anchor
	// branch label when the node label is unavailable).
	SourceLabel string `json:"source_label,omitempty"`
	// SourceRepoID is the source node's repo_id when it carries one.
	SourceRepoID string `json:"source_repo_id,omitempty"`
	// SourceFilePath is the source node's relative_path or path, omitted when
	// it repeats SourceName.
	SourceFilePath string `json:"source_file_path,omitempty"`
	// TargetLabel is the target node's first graph label.
	TargetLabel string `json:"target_label,omitempty"`
	// TargetRepoID is the target node's repo_id when it carries one.
	TargetRepoID string `json:"target_repo_id,omitempty"`
	// TargetFilePath is the target node's relative_path or path, omitted when
	// it repeats TargetName.
	TargetFilePath string `json:"target_file_path,omitempty"`
}

type relationshipEdgesRequest struct {
	Verb       string  `json:"verb"`
	SourceTool string  `json:"source_tool"`
	Limit      *int    `json:"limit"`
	Cursor     *string `json:"cursor"`
}

// limit clamps the requested edge page size into the bounded range. The edge
// Cypher always carries a LIMIT, so the slice can never be unbounded.
func (req relationshipEdgesRequest) limit() int {
	if req.Limit == nil {
		return relationshipEdgesDefaultLimit
	}
	return max(1, min(relationshipEdgesMaxLimit, *req.Limit))
}

// getRelationshipsCatalog returns the fixed typed-edge verb catalog with one
// relationship-type-indexed whole-graph count per verb.
//
// POST /api/v0/relationships/catalog
//
// Counts use the anonymous-endpoint relationship-type aggregate so every source
// label that writes the verb is included. Source-label anchoring applies only
// to the concrete edge slices and source_tool breakdowns.
func (h *InfraHandler) getRelationshipsCatalog(w http.ResponseWriter, r *http.Request) {
	if querycontract.CapabilityUnsupported(h.profile(), relationshipsCatalogCapability) {
		WriteContractError(
			w, r, http.StatusNotImplemented,
			"relationships catalog requires an authoritative platform graph",
			ErrorCodeUnsupportedCapability, relationshipsCatalogCapability,
			h.profile(), querycontract.RequiredProfile(relationshipsCatalogCapability),
		)
		return
	}
	limit, offset, err := parseRelationshipsCatalogRequest(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h == nil || h.Neo4j == nil {
		WriteError(w, http.StatusServiceUnavailable, "relationships catalog is unavailable")
		return
	}

	tiles, err := h.relationshipVerbTiles(r.Context())
	if err != nil {
		writeReadFailure(w, r, err, relationshipsCatalogCapability, relationshipsCatalogReadFailedMessage)
		return
	}

	WriteSuccess(w, r, http.StatusOK, buildRelationshipsCatalogResponse(tiles, limit, offset), BuildTruthEnvelope(
		h.profile(),
		relationshipsCatalogCapability,
		TruthBasisAuthoritativeGraph,
		"resolved from per-verb relationship-type-indexed whole-graph counts",
	))
}

// relationshipVerbTiles runs one relationship-type-indexed whole-graph count
// per catalog verb and returns the verb tiles in catalog order. Source-tool
// distributions use one label-grouped aggregate so each owning source label is
// scanned once rather than once per stamped verb.
func (h *InfraHandler) relationshipVerbTiles(ctx context.Context) ([]relationshipVerbTile, error) {
	tiles := make([]relationshipVerbTile, 0, len(relationshipVerbCatalog))
	for _, entry := range relationshipVerbCatalog {
		row, err := h.Neo4j.RunSingle(ctx, relationshipCountCypher(entry), nil)
		if err != nil {
			return nil, err
		}
		tile := relationshipVerbTile{
			Verb:     entry.verb,
			Layer:    entry.layer,
			Count:    IntVal(row, "count"),
			Evidence: entry.evidence,
			Detail:   entry.detail,
		}
		tiles = append(tiles, tile)
	}

	breakdowns, err := h.relationshipSourceToolBreakdowns(ctx)
	if err != nil {
		return nil, err
	}
	for i := range tiles {
		if breakdown := breakdowns[tiles[i].Verb]; len(breakdown) > 0 {
			tiles[i].SourceTools = breakdown
		}
	}
	return tiles, nil
}

// relationshipBreakdownSemaphore returns the handler-wide slots shared by all
// catalog requests. Lazy initialization keeps direct handler construction in
// tests and embedded callers safe while sync.Once prevents a first-request race.
func (h *InfraHandler) relationshipBreakdownSemaphore() chan struct{} {
	h.relationshipBreakdownOnce.Do(func() {
		h.relationshipBreakdownSlots = make(chan struct{}, relationshipBreakdownMaxConcurrency)
	})
	return h.relationshipBreakdownSlots
}

// acquireRelationshipBreakdownSlot waits for one handler-wide source-tool
// breakdown permit and returns its release function. The surrounding queue and
// in-flight telemetry is label-free and does not change the four-slot admission
// order, cancellation behavior, or permit ownership contract.
func (h *InfraHandler) acquireRelationshipBreakdownSlot(ctx context.Context) (func(), error) {
	slots := h.relationshipBreakdownSemaphore()
	started := time.Now()
	h.adjustRelationshipBreakdownQueued(ctx, 1)
	select {
	case slots <- struct{}{}:
		h.adjustRelationshipBreakdownQueued(ctx, -1)
		h.recordRelationshipBreakdownPermitWait(ctx, time.Since(started))
		h.adjustRelationshipBreakdownInFlight(ctx, 1)
		return func() {
			h.adjustRelationshipBreakdownInFlight(ctx, -1)
			<-slots
		}, nil
	case <-ctx.Done():
		h.adjustRelationshipBreakdownQueued(ctx, -1)
		h.recordRelationshipBreakdownPermitWait(ctx, time.Since(started))
		return nil, ctx.Err()
	}
}

func (h *InfraHandler) adjustRelationshipBreakdownQueued(ctx context.Context, delta int64) {
	if h != nil && h.Instruments != nil && h.Instruments.RelationshipBreakdownQueued != nil {
		h.Instruments.RelationshipBreakdownQueued.Add(ctx, delta)
	}
}

func (h *InfraHandler) adjustRelationshipBreakdownInFlight(ctx context.Context, delta int64) {
	if h != nil && h.Instruments != nil && h.Instruments.RelationshipBreakdownInFlight != nil {
		h.Instruments.RelationshipBreakdownInFlight.Add(ctx, delta)
	}
}

func (h *InfraHandler) recordRelationshipBreakdownPermitWait(ctx context.Context, duration time.Duration) {
	if h != nil && h.Instruments != nil && h.Instruments.RelationshipBreakdownPermitWaitDuration != nil {
		h.Instruments.RelationshipBreakdownPermitWaitDuration.Record(ctx, duration.Seconds())
	}
}

type relationshipSourceToolBreakdownResult struct {
	index int
	rows  []map[string]any
	err   error
}

// relationshipSourceToolBreakdowns returns source-tool distributions keyed by
// verb. Each source-owner aggregate owns one handler-wide permit, so the two
// independent label scans overlap while all catalog requests share the same
// four-read backend cap.
func (h *InfraHandler) relationshipSourceToolBreakdowns(ctx context.Context) (map[string]map[string]int, error) {
	queries := relationshipSourceToolBreakdownCyphers()
	completed := make(chan relationshipSourceToolBreakdownResult, len(queries))
	for index, cypher := range queries {
		go func() {
			rows, err := h.relationshipSourceToolBreakdown(ctx, cypher)
			completed <- relationshipSourceToolBreakdownResult{index: index, rows: rows, err: err}
		}()
	}
	ordered := make([]relationshipSourceToolBreakdownResult, len(queries))
	for range queries {
		result := <-completed
		ordered[result.index] = result
	}
	allRows := make([]map[string]any, 0)
	for _, result := range ordered {
		if result.err != nil {
			return nil, result.err
		}
		allRows = append(allRows, result.rows...)
	}

	result := make(map[string]map[string]int, len(allRows))
	for _, row := range allRows {
		verb := StringVal(row, "verb")
		tool := StringVal(row, "source_tool")
		if verb == "" || tool == "" {
			continue
		}
		if result[verb] == nil {
			result[verb] = make(map[string]int)
		}
		result[verb][tool] = IntVal(row, "count")
	}
	return result, nil
}

func (h *InfraHandler) relationshipSourceToolBreakdown(
	ctx context.Context,
	cypher string,
) ([]map[string]any, error) {
	release, err := h.acquireRelationshipBreakdownSlot(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	return h.Neo4j.Run(ctx, cypher, nil)
}

// getRelationshipEdges returns a bounded slice of concrete edges for one verb,
// each with its source and target endpoints plus evidence.
//
// POST /api/v0/relationships/edges
//
// The verb must be one of the fixed catalog verbs; the edge query is anchored on
// that verb's source label and always carries a LIMIT, so the slice is bounded.
// The handler over-fetches limit+1 to set a truncated flag on the indexed path.
func (h *InfraHandler) getRelationshipEdges(w http.ResponseWriter, r *http.Request) {
	if querycontract.CapabilityUnsupported(h.profile(), relationshipsCatalogCapability) {
		WriteContractError(
			w, r, http.StatusNotImplemented,
			"relationship edges require an authoritative platform graph",
			ErrorCodeUnsupportedCapability, relationshipsCatalogCapability,
			h.profile(), querycontract.RequiredProfile(relationshipsCatalogCapability),
		)
		return
	}

	var req relationshipEdgesRequest
	if err := ReadJSON(r, &req); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	verb := strings.ToUpper(strings.TrimSpace(req.Verb))
	if verb == "" {
		WriteError(w, http.StatusBadRequest, "verb is required")
		return
	}
	entry, ok := resolveRelationshipVerbEntry(verb)
	if !ok {
		WriteError(w, http.StatusBadRequest, "unknown relationship verb")
		return
	}
	if h == nil || h.Neo4j == nil {
		WriteError(w, http.StatusServiceUnavailable, "relationship edges are unavailable")
		return
	}

	tool := strings.ToLower(strings.TrimSpace(req.SourceTool))
	if tool != "" && !sourcetool.IsValid(tool) {
		WriteError(w, http.StatusBadRequest, "unknown source_tool")
		return
	}

	var cursor *pagination.RelationshipEdgeCursor
	if req.Cursor != nil {
		decoded, err := pagination.DecodeRelationshipEdgeCursor(*req.Cursor, entry.verb, tool, entry.sourceAnchorLabels())
		if err != nil {
			WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		cursor = &decoded
	}

	// Access scoping (#5167 Group B): an empty grant returns an empty page
	// without reading the graph; granted callers bind both endpoints via
	// relationshipEdgesScopeExpr (target when target-attributable).
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())

	limit := req.limit()
	var (
		edges      []relationshipEdge
		truncated  bool
		nextCursor string
		exactEmpty bool
	)
	switch {
	case access.Empty():
		edges = []relationshipEdge{}
		exactEmpty = true
	// Short-circuit source_tool filters on unstamped Tier-1/Tier-3 verbs so
	// sparse filters never scan large source labels like File for zero edges.
	case tool != "" && !entry.carriesSourceTool:
		edges = []relationshipEdge{}
		exactEmpty = true
	default:
		var err error
		edges, truncated, nextCursor, err = h.relationshipEdges(r.Context(), entry, tool, limit, cursor, access)
		if err != nil {
			writeReadFailure(w, r, err, relationshipsCatalogCapability, relationshipEdgesReadFailedMessage)
			return
		}
	}

	resp := buildRelationshipEdgesResponse(entry, tool, edges, limit, cursor != nil, truncated, nextCursor, exactEmpty)
	WriteSuccess(w, r, http.StatusOK, resp, BuildTruthEnvelope(
		h.profile(),
		relationshipsCatalogCapability,
		TruthBasisAuthoritativeGraph,
		"resolved from a bounded source-anchored typed-edge slice",
	))
}

// relationshipEdges runs the source-anchored edge slice for a verb. It probes
// limit+1 rows to set the truncation/has_more flag and emits an opaque keyset
// next_cursor when more rows exist. Unscoped, unfiltered CALLS pages (initial
// and non-null continuations) start with an index-backed query and fall back to
// the complete query when fewer than limit+1 anchored rows exist so null-anchor
// rows stay preserved. Null-tail continuations, other verbs, scoped callers,
// and source-tool filters use one read so sparse pages do not pay twice.
func (h *InfraHandler) relationshipEdges(
	ctx context.Context,
	entry relationshipVerbEntry,
	tool string,
	limit int,
	cursor *pagination.RelationshipEdgeCursor,
	access querycontract.RepositoryAccessFilter,
) ([]relationshipEdge, bool, string, error) {
	params := map[string]any{"limit": limit + 1}
	if tool != "" {
		params["source_tool"] = tool
	}
	var completeCypher string
	switch {
	case cursor != nil:
		if !cursor.SourceNull {
			params["cursor_source"] = cursor.SourceKey
		}
		params["cursor_target"] = cursor.TargetKey
		completeCypher = relationshipEdgesCypherForOptions(entry, access, relationshipEdgesQueryOptions{
			filterSourceTool: tool != "",
			cursor:           cursor,
		})
	case tool != "":
		completeCypher = relationshipEdgesCypherFilteredWithAnchor(entry, access, false)
	default:
		completeCypher = relationshipEdgesCypherWithAnchor(entry, access, false)
	}
	indexed := entry.verb == "CALLS" && tool == "" && !access.Scoped() && (cursor == nil || !cursor.SourceNull)
	cypher := completeCypher
	if indexed {
		if cursor == nil {
			cypher = relationshipEdgesCypher(entry, access)
		} else {
			cypher = relationshipEdgesCypherForOptions(entry, access, relationshipEdgesQueryOptions{
				indexed: true,
				cursor:  cursor,
			})
		}
	}
	params = access.GraphParams(params)
	rows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return nil, false, "", err
	}
	// An indexed range scan excludes sources without the anchor. The complete
	// query preserves those rows and the truncation bit when the page cannot be
	// filled by indexed sources alone.
	if indexed && len(rows) <= limit {
		rows, err = h.Neo4j.Run(ctx, completeCypher, params)
		if err != nil {
			return nil, false, "", err
		}
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	edges := make([]relationshipEdge, 0, len(rows))
	for _, row := range rows {
		edges = append(edges, relationshipEdgeFromRow(row))
	}
	var nextCursor string
	if truncated && len(rows) > 0 {
		token, err := encodeRelationshipEdgeNextCursor(entry, tool, cursor, rows[len(rows)-1])
		if err != nil {
			return nil, false, "", err
		}
		nextCursor = token
	}
	return edges, truncated, nextCursor, nil
}

// relationshipEdgeFromRow decodes one edge-slice row, including the additive
// endpoint context. A file path equal to its endpoint name (File nodes) is
// dropped so the response does not repeat it.
func relationshipEdgeFromRow(row map[string]any) relationshipEdge {
	edge := relationshipEdge{
		SourceID:       StringVal(row, "source_id"),
		SourceName:     StringVal(row, "source_name"),
		TargetID:       StringVal(row, "target_id"),
		TargetName:     StringVal(row, "target_name"),
		Evidence:       StringVal(row, "evidence"),
		SourceTool:     StringVal(row, "source_tool"),
		SourceLabel:    StringVal(row, "source_node_label"),
		SourceRepoID:   StringVal(row, "source_repo_id"),
		SourceFilePath: StringVal(row, "source_file_path"),
		TargetLabel:    StringVal(row, "target_node_label"),
		TargetRepoID:   StringVal(row, "target_repo_id"),
		TargetFilePath: StringVal(row, "target_file_path"),
	}
	if edge.SourceLabel == "" {
		edge.SourceLabel = StringVal(row, "source_label")
	}
	if edge.SourceFilePath == edge.SourceName {
		edge.SourceFilePath = ""
	}
	if edge.TargetFilePath == edge.TargetName {
		edge.TargetFilePath = ""
	}
	redactRelationshipEdgeTarget(&edge, row)
	return edge
}
