// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/sourcetool"
)

const (
	relationshipsCatalogDefaultLimit    = 100
	relationshipsCatalogMaxLimit        = 200
	relationshipsCatalogMaxOffset       = 10000
	relationshipEdgesDefaultLimit       = 50
	relationshipEdgesMaxLimit           = 200
	relationshipBreakdownMaxConcurrency = 4
)

// Fixed bodies of failed graph reads on POST /api/v0/relationships/{catalog,edges} (#7674).
const (
	relationshipsCatalogReadFailedMessage = "relationships catalog read failed"
	relationshipEdgesReadFailedMessage    = "relationship edges read failed"
)

// relationshipVerbTile is one entry in the relationships catalog.
type relationshipVerbTile struct {
	Verb        string         `json:"verb"`
	Layer       string         `json:"layer"`
	Count       int            `json:"count"`
	Evidence    string         `json:"evidence"`
	Detail      string         `json:"detail"`
	SourceTools map[string]int `json:"source_tools,omitempty"`
}

// relationshipEdge is one concrete typed edge with its endpoints, evidence, and optional source_tool.
type relationshipEdge struct {
	SourceID   string `json:"source_id"`
	SourceName string `json:"source_name"`
	TargetID   string `json:"target_id"`
	TargetName string `json:"target_name"`
	Evidence   string `json:"evidence,omitempty"`
	SourceTool string `json:"source_tool,omitempty"`
}

type relationshipEdgesRequest struct {
	Verb       string  `json:"verb"`
	SourceTool string  `json:"source_tool"`
	Limit      *int    `json:"limit"`
	Cursor     *string `json:"cursor"`
}

// limit clamps the requested edge page size into the bounded range.
func (req relationshipEdgesRequest) limit() int {
	if req.Limit == nil {
		return relationshipEdgesDefaultLimit
	}
	return max(1, min(relationshipEdgesMaxLimit, *req.Limit))
}

type relationshipsCatalogRequest struct {
	Limit  *int `json:"limit"`
	Offset *int `json:"offset"`
}

func parseRelationshipsCatalogRequest(r *http.Request) (int, int, error) {
	var req relationshipsCatalogRequest
	if r.Body != nil && r.Body != http.NoBody {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		_ = r.Body.Close()
		if err != nil {
			return 0, 0, fmt.Errorf("read request body: %w", err)
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			r.Body = io.NopCloser(bytes.NewReader(raw))
			if err := ReadJSON(r, &req); err != nil {
				return 0, 0, err
			}
		}
	}
	limit := relationshipsCatalogDefaultLimit
	if req.Limit != nil {
		if *req.Limit < 1 || *req.Limit > relationshipsCatalogMaxLimit {
			return 0, 0, fmt.Errorf("limit must be between 1 and %d", relationshipsCatalogMaxLimit)
		}
		limit = *req.Limit
	}
	offset := 0
	if req.Offset != nil {
		if *req.Offset < 0 || *req.Offset > relationshipsCatalogMaxOffset {
			return 0, 0, fmt.Errorf("offset must be between 0 and %d", relationshipsCatalogMaxOffset)
		}
		offset = *req.Offset
	}
	return limit, offset, nil
}

// getRelationshipsCatalog returns the fixed typed-edge verb catalog with one
// relationship-type-indexed whole-graph count per verb (POST /api/v0/relationships/catalog).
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

	totalEdges := 0
	layers := make(map[string]struct{}, 6)
	for _, tile := range tiles {
		totalEdges += tile.Count
		layers[tile.Layer] = struct{}{}
	}
	totalVerbs := len(tiles)
	paged := []relationshipVerbTile{}
	if offset < totalVerbs {
		paged = tiles[offset:min(offset+limit, totalVerbs)]
	}
	truncated := offset+len(paged) < totalVerbs
	pageMeta := pagination.OffsetExact(len(paged), limit, offset, totalVerbs, truncated, "")
	resp := map[string]any{
		"verbs":       paged,
		"count":       len(paged),
		"verb_count":  totalVerbs,
		"total_edges": totalEdges,
		"layer_count": len(layers),
		"limit":       limit,
		"offset":      offset,
		"truncated":   truncated,
		"pagination":  pageMeta,
	}
	if truncated && len(paged) > 0 && offset+len(paged) <= relationshipsCatalogMaxOffset {
		resp["next_offset"] = offset + len(paged)
	} else {
		pageMeta.NextArgs = nil
		resp["pagination"] = pageMeta
	}

	WriteSuccess(w, r, http.StatusOK, resp, BuildTruthEnvelope(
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

// relationshipBreakdownSemaphore lazily initializes the handler-wide breakdown slots.
func (h *InfraHandler) relationshipBreakdownSemaphore() chan struct{} {
	h.relationshipBreakdownOnce.Do(func() {
		h.relationshipBreakdownSlots = make(chan struct{}, relationshipBreakdownMaxConcurrency)
	})
	return h.relationshipBreakdownSlots
}

// acquireRelationshipBreakdownSlot waits for one handler-wide source-tool breakdown permit.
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

// relationshipSourceToolBreakdowns returns source-tool distributions keyed by verb.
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

// getRelationshipEdges returns a bounded slice of concrete edges for one verb (POST /api/v0/relationships/edges).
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
	entry, ok := relationshipVerbByName[verb]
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

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	limit := req.limit()
	var (
		edges      []relationshipEdge
		truncated  bool
		nextCursor string
	)
	switch {
	case access.Empty() || (tool != "" && !entry.carriesSourceTool):
		edges = []relationshipEdge{}
	default:
		var err error
		edges, truncated, nextCursor, err = h.relationshipEdges(r.Context(), entry, tool, limit, cursor, access)
		if err != nil {
			writeReadFailure(w, r, err, relationshipsCatalogCapability, relationshipEdgesReadFailedMessage)
			return
		}
	}

	hasCursor := cursor != nil
	var nextArgs map[string]any
	if truncated && nextCursor != "" {
		nextArgs = map[string]any{"cursor": nextCursor}
	}
	var pageMeta pagination.Metadata
	if access.Empty() || (tool != "" && !entry.carriesSourceTool) {
		pageMeta = pagination.CursorExact(0, limit, 0, hasCursor, false, nil, "")
	} else {
		pageMeta = pagination.CursorLowerBound(len(edges), limit, hasCursor, truncated, nextArgs, "")
	}
	resp := map[string]any{
		"verb":       entry.verb,
		"layer":      entry.layer,
		"evidence":   entry.evidence,
		"detail":     entry.detail,
		"edges":      edges,
		"count":      len(edges),
		"truncated":  truncated,
		"has_more":   truncated,
		"limit":      limit,
		"pagination": pageMeta,
	}
	if truncated && nextCursor != "" {
		resp["next_cursor"] = nextCursor
	}
	if tool != "" {
		resp["source_tool"] = tool
	}
	WriteSuccess(w, r, http.StatusOK, resp, BuildTruthEnvelope(
		h.profile(),
		relationshipsCatalogCapability,
		TruthBasisAuthoritativeGraph,
		"resolved from a bounded source-anchored typed-edge slice",
	))
}

// relationshipEdges probes limit+1 source-anchored edges for a verb and emits an opaque keyset next_cursor.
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
		edges = append(edges, relationshipEdge{
			SourceID:   StringVal(row, "source_id"),
			SourceName: StringVal(row, "source_name"),
			TargetID:   StringVal(row, "target_id"),
			TargetName: StringVal(row, "target_name"),
			Evidence:   StringVal(row, "evidence"),
			SourceTool: StringVal(row, "source_tool"),
		})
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
