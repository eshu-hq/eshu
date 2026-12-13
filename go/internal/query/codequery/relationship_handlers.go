// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/taxonomy"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"

	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	entitycontract "github.com/eshu-hq/eshu/go/internal/query/querycontract/entity"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
)

// The relationshipsRequest type split to
// codemodel/code_relationships_resolution.go (#6060 lane A L1) with the
// name-target resolver that reads it. Root's family_code_shim.go aliases
// it back so the staying relationships handler keeps its literal.

// errContentRelationshipBuilderNotConfigured is relationshipsFromEntity's
// sentinel for a nil CodeHandler.ContentRelationships. It is returned only
// after the entity is already resolved (relationshipsFromContent calls
// resolveRelationshipEntity first), so an unknown entity still gets its
// existing 404 instead of this 503 (#6060).
var errContentRelationshipBuilderNotConfigured = errors.New("content relationship builder not configured")

// handleRelationships returns incoming and outgoing relationships for an entity.
func (h *CodeHandler) handleRelationships(w http.ResponseWriter, r *http.Request) {
	var req relationshipsRequest
	if err := ReadJSON(r, &req); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.EntityID == "" && strings.TrimSpace(req.Name) == "" {
		WriteError(w, http.StatusBadRequest, "entity_id or name is required")
		return
	}
	if err := req.ValidatePage(); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !h.applyRepositorySelectorForCapability(w, r, &req.RepoID, relationshipCapability(req.Direction, req.RelationshipType)) {
		return
	}
	ctx := r.Context()
	if strings.TrimSpace(req.EntityID) == "" && strings.TrimSpace(req.Name) != "" {
		resolved, resolution, err := codemodel.ResolveRelationshipsNameTarget(ctx, h.Content, req)
		if err != nil {
			if WriteGraphReadError(w, r, err, relationshipCapability(req.Direction, req.RelationshipType)) {
				return
			}
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, relationshipTargetFailedMessage)
			return
		}
		if resolution != nil {
			WriteSuccess(
				w,
				r,
				http.StatusOK,
				codemodel.AmbiguousRelationshipsResponse(req, *resolution),
				BuildTruthEnvelope(h.profile(), relationshipCapability(req.Direction, req.RelationshipType), TruthBasisContentIndex, "resolved from content-backed relationship target candidates"),
			)
			return
		}
		if resolved != nil {
			req.EntityID = resolved.EntityID
		}
	}

	direction, err := normalizeRelationshipDirection(req.Direction)
	if err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	relationshipType := strings.ToUpper(strings.TrimSpace(req.RelationshipType))
	if req.Transitive {
		h.serveTransitiveRelationships(w, r, ctx, req, direction, relationshipType)
		return
	}
	capability := relationshipCapability(direction, relationshipType)
	if relationshipsGrantBlocked(ctx, req.RepoID) {
		WriteError(w, http.StatusNotFound, "entity not found")
		return
	}

	row, err := h.relationshipsGraphRowPaged(ctx, req.EntityID, req.Name, req.RepoID, direction, relationshipType, req.NormalizedLimit(), req.Offset)
	if err != nil {
		if WriteGraphReadError(w, r, err, capability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, relationshipGraphFailedMessage)
		return
	}
	if row == nil {
		response, fallbackErr := h.relationshipsFromContent(ctx, req.EntityID, req.Name, req.RepoID)
		if fallbackErr != nil {
			if writeCodeUnavailable(w, r, fallbackErr, errContentRelationshipBuilderNotConfigured, capability) {
				return
			}
			if WriteGraphReadError(w, r, fallbackErr, capability) {
				return
			}
			tracing.WriteServerFailure(w, r, fallbackErr, http.StatusInternalServerError, relationshipContentFallbackFailedMessage)
			return
		}
		if response == nil {
			WriteError(w, http.StatusNotFound, "entity not found")
			return
		}
		shaped := scopeContentTruncationToType(filterRelationshipResponse(response, direction, relationshipType), relationshipType)
		WriteSuccess(w, r, http.StatusOK, paginateRelationshipResponse(shaped, direction, req.NormalizedLimit(), req.Offset, true), BuildTruthEnvelope(h.profile(), capability, TruthBasisContentIndex, "resolved from content-backed relationship fallback"))
		return
	}

	response := map[string]any{
		"entity_id":          StringVal(row, "id"),
		"name":               StringVal(row, "name"),
		"labels":             StringSliceVal(row, "labels"),
		"file_path":          StringVal(row, "file_path"),
		"repo_id":            StringVal(row, "repo_id"),
		"repo_name":          StringVal(row, "repo_name"),
		"language":           StringVal(row, "language"),
		"start_line":         IntVal(row, "start_line"),
		"end_line":           IntVal(row, "end_line"),
		"outgoing":           querycontract.FilterNullRelationships(row["outgoing"]),
		"incoming":           querycontract.FilterNullRelationships(row["incoming"]),
		"outgoing_truncated": BoolVal(row, "outgoing_truncated"),
		"incoming_truncated": BoolVal(row, "incoming_truncated"),
	}
	if metadata := taxonomy.GraphResultMetadata(row); len(metadata) > 0 {
		response["metadata"] = metadata
	}
	if err := h.hydrateRelationshipResponseRepoIdentity(ctx, response); err != nil {
		if WriteGraphReadError(w, r, err, capability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, relationshipRepositoryFailedMessage)
		return
	}
	codemodel.NormalizeGraphRelationships(response)
	response = filterRelationshipResponse(response, direction, relationshipType)
	response = paginateRelationshipResponse(response, direction, req.NormalizedLimit(), req.Offset, h.graphBackend() == GraphBackendNornicDB)
	enriched, err := h.enrichGraphSearchResultsWithContentMetadata(
		ctx,
		[]map[string]any{response},
		StringVal(row, "repo_id"),
	)
	if err != nil {
		if WriteGraphReadError(w, r, err, capability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, relationshipMetadataFailedMessage)
		return
	}

	WriteSuccess(w, r, http.StatusOK, enriched[0], BuildTruthEnvelope(h.profile(), capability, TruthBasisAuthoritativeGraph, "resolved from graph relationships"))
}

// serveTransitiveRelationships answers a transitive CALLS request. Every
// path writes exactly one response. Extracted from handleRelationships to
// keep the handler under the repo's 150-line function cap; the logic is
// unchanged.
func (h *CodeHandler) serveTransitiveRelationships(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	req relationshipsRequest,
	direction string,
	relationshipType string,
) {
	if relationshipType != "CALLS" {
		WriteError(w, http.StatusBadRequest, "transitive relationships are only supported for CALLS")
		return
	}
	if direction == "" {
		WriteError(w, http.StatusBadRequest, "direction is required for transitive CALLS relationships")
		return
	}
	if req.MaxDepth <= 0 {
		req.MaxDepth = 5
	}
	if req.MaxDepth > 10 {
		req.MaxDepth = 10
	}
	capability := transitiveRelationshipCapability(direction)
	if querycontract.CapabilityUnsupported(h.profile(), capability) {
		WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			transitiveRelationshipUnsupportedMessage(direction),
			ErrorCodeUnsupportedCapability,
			capability,
			h.profile(),
			querycontract.RequiredProfile(capability),
		)
		return
	}
	if relationshipsGrantBlocked(ctx, req.RepoID) {
		WriteError(w, http.StatusNotFound, "entity not found")
		return
	}

	row, err := h.transitiveRelationshipsGraphRow(ctx, req)
	if err != nil {
		if WriteGraphReadError(w, r, err, capability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, transitiveRelationshipGraphFailedMessage)
		return
	}
	if row == nil {
		WriteError(w, http.StatusNotFound, "entity not found")
		return
	}

	response := map[string]any{
		"entity_id":  StringVal(row, "id"),
		"name":       StringVal(row, "name"),
		"labels":     StringSliceVal(row, "labels"),
		"file_path":  StringVal(row, "file_path"),
		"repo_id":    StringVal(row, "repo_id"),
		"repo_name":  StringVal(row, "repo_name"),
		"language":   StringVal(row, "language"),
		"start_line": IntVal(row, "start_line"),
		"end_line":   IntVal(row, "end_line"),
		"outgoing":   mapRelationships(row["outgoing"]),
		"incoming":   mapRelationships(row["incoming"]),
	}
	if metadata := taxonomy.GraphResultMetadata(row); len(metadata) > 0 {
		response["metadata"] = metadata
	}
	if err := h.hydrateRelationshipResponseRepoIdentity(ctx, response); err != nil {
		if WriteGraphReadError(w, r, err, capability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, transitiveRelationshipRepositoryFailedMessage)
		return
	}
	codemodel.NormalizeGraphRelationships(response)
	response = filterRelationshipResponse(response, direction, relationshipType)
	response = paginateRelationshipResponse(response, direction, req.NormalizedLimit(), req.Offset, h.graphBackend() == GraphBackendNornicDB)
	enriched, err := h.enrichGraphSearchResultsWithContentMetadata(
		ctx,
		[]map[string]any{response},
		StringVal(row, "repo_id"),
	)
	if err != nil {
		if WriteGraphReadError(w, r, err, capability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, transitiveRelationshipMetadataFailedMessage)
		return
	}

	WriteSuccess(w, r, http.StatusOK, enriched[0], BuildTruthEnvelope(h.profile(), capability, TruthBasisAuthoritativeGraph, "resolved from transitive graph relationships"))
}

func (h *CodeHandler) hydrateRelationshipResponseRepoIdentity(ctx context.Context, response map[string]any) error {
	if len(response) == 0 {
		return nil
	}
	entityID := StringVal(response, "entity_id")
	if entityID == "" {
		entityID = StringVal(response, "id")
	}
	entity := map[string]any{
		"id":        entityID,
		"repo_id":   StringVal(response, "repo_id"),
		"repo_name": StringVal(response, "repo_name"),
		"labels":    response["labels"],
	}
	entitycontract.ClearResolvedEntityRepoProjectionPlaceholders(entity)
	if h == nil {
		return nil
	}
	if _, err := selector.HydrateResolvedEntityRepoIdentity(ctx, h.Neo4j, h.Content, []map[string]any{entity}); err != nil {
		return fmt.Errorf("hydrate relationship repo identity: %w", err)
	}
	response["repo_id"] = StringVal(entity, "repo_id")
	response["repo_name"] = StringVal(entity, "repo_name")
	return nil
}

// The pre-move spellings the handler and the pinned readers below
// resolve live in relationship_forwarders.go, forwarding to the
// relationships leaf. The pinned readers stay here under their
// queryplan source_sha256 pins.

func (h *CodeHandler) relationshipsGraphRowPaged(
	ctx context.Context,
	entityID string,
	name string,
	repoID string,
	direction string,
	relationshipType string,
	limit int,
	offset int,
) (map[string]any, error) {
	if h == nil || h.Neo4j == nil {
		return nil, nil
	}
	if h.graphBackend() == GraphBackendNornicDB {
		return h.nornicDBRelationshipsGraphRow(ctx, entityID, name, repoID, direction, relationshipType)
	}
	if limit <= 0 {
		limit = codemodel.RelationshipsDefaultLimit
	}
	if offset < 0 {
		offset = 0
	}

	access := codeGrantAccessFilter(ctx)
	baseParams := map[string]any{"offset": offset, "edge_limit": limit + 1}
	if relationshipType != "" {
		baseParams["relationship_type"] = relationshipType
	}
	if strings.TrimSpace(entityID) != "" {
		baseParams["entity_id"] = entityID
		return h.Neo4j.RunSingle(ctx, relationshipGraphRowCypherFromAnchorFiltered(neo4jEntityIDAnchor("e", "$entity_id"), access, direction, relationshipType), access.GraphParams(baseParams))
	}
	if strings.TrimSpace(name) == "" {
		return nil, nil
	}
	if strings.TrimSpace(repoID) != "" {
		baseParams["name"] = name
		baseParams["repo_id"] = repoID
		return h.Neo4j.RunSingle(ctx, relationshipGraphRowCypherFromAnchorFiltered(
			"MATCH (anchorRepo:Repository {id: $repo_id})-[:REPO_CONTAINS]->(anchorFile:File)-[:CONTAINS]->(e) WHERE e.name = $name",
			access,
			direction,
			relationshipType,
		), access.GraphParams(baseParams))
	}

	baseParams["name"] = name
	rows, err := h.Neo4j.Run(ctx, relationshipGraphRowCypherFromAnchorFiltered("MATCH (e) WHERE e.name = $name", access, direction, relationshipType), access.GraphParams(baseParams))
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, nil
	}
	return rows[0], nil
}

func (h *CodeHandler) transitiveRelationshipsGraphRow(
	ctx context.Context,
	req relationshipsRequest,
) (map[string]any, error) {
	if h == nil || h.Neo4j == nil {
		return nil, nil
	}
	if h.graphBackend() == GraphBackendNornicDB {
		metadataRow, err := h.nornicDBRelationshipMetadataRow(ctx, req.EntityID, req.Name, req.RepoID)
		if err != nil || metadataRow == nil {
			return metadataRow, err
		}
		rows, err := h.nornicDBTransitiveRelationshipRows(
			ctx,
			StringVal(metadataRow, "id"),
			req.Direction,
			req.MaxDepth,
		)
		if err != nil {
			return nil, err
		}
		return buildTransitiveRelationshipGraphResponse(metadataRow, rows, req.Direction), nil
	}

	metadataRow, err := h.relationshipsGraphRowPaged(ctx, req.EntityID, req.Name, req.RepoID, "", "", 1, 0)
	if err != nil || metadataRow == nil {
		return metadataRow, err
	}

	cypher, params := buildTransitiveRelationshipRowsCypherPaged(
		StringVal(metadataRow, "id"),
		req.Direction,
		req.MaxDepth,
		req.NormalizedLimit(),
		req.Offset,
		h.graphBackend(),
		codeGrantAccessFilter(ctx),
	)
	rows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	return buildTransitiveRelationshipGraphResponse(metadataRow, rows, req.Direction), nil
}

func (h *CodeHandler) relationshipsFromContent(
	ctx context.Context,
	entityID string,
	name string,
	repoID string,
) (map[string]any, error) {
	if h == nil || h.Content == nil {
		return nil, nil
	}

	entity, err := h.resolveRelationshipEntity(ctx, entityID, name, repoID)
	if err != nil || entity == nil {
		return nil, err
	}
	if !codeGrantAccessFilter(ctx).AllowsRepositoryID(entity.RepoID) {
		// The graph read already refused this anchor; the content store
		// must not answer for it either. nil is the unknown-entity answer.
		return nil, nil
	}

	return h.relationshipsFromEntity(ctx, *entity)
}

func (h *CodeHandler) resolveRelationshipEntity(
	ctx context.Context,
	entityID string,
	name string,
	repoID string,
) (*EntityContent, error) {
	if strings.TrimSpace(entityID) != "" {
		return relationshipEntityContentForAccess(ctx, h.Content, entityID)
	}
	if strings.TrimSpace(name) == "" {
		return nil, nil
	}

	var (
		matches []EntityContent
		err     error
	)
	allowed, blocked := codeContentGrantScope(ctx, repoID)
	switch {
	case blocked:
		return nil, nil
	case strings.TrimSpace(repoID) != "":
		matches, err = h.Content.SearchEntitiesByName(ctx, repoID, "", name, 2)
	case allowed != nil:
		matches, err = relationshipNameMatchesInGrant(ctx, h.Content, name, allowed, 2)
	default:
		matches, err = h.Content.SearchEntitiesByNameAnyRepo(ctx, "", name, 2)
	}
	if err != nil {
		return nil, err
	}
	if len(matches) != 1 {
		return nil, nil
	}
	return &matches[0], nil
}

func (h *CodeHandler) relationshipsFromEntity(
	ctx context.Context,
	entity EntityContent,
) (map[string]any, error) {
	if h.ContentRelationships == nil {
		return nil, errContentRelationshipBuilderNotConfigured
	}
	// CodeHandler.Logger (code.go) is not passed here: no file in the code
	// family calls the logger directly, and the sole sink -- the
	// mixed-vintage k8s SELECTS Debug diagnostic
	// (logK8sSelectMixedVintageDrop, content_relationships.go) -- nil-checks
	// it, so passing nil is a no-op rather than a behavior change (#6060).
	relationshipSet, err := h.ContentRelationships.BuildContentRelationships(ctx, h.Content, entity, nil)
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"entity_id":  entity.EntityID,
		"name":       entity.EntityName,
		"labels":     []string{entity.EntityType},
		"file_path":  entity.RelativePath,
		"repo_id":    entity.RepoID,
		"language":   entity.Language,
		"start_line": entity.StartLine,
		"end_line":   entity.EndLine,
		"metadata":   entity.Metadata,
		"outgoing":   relationshipSet.Outgoing,
		"incoming":   relationshipSet.Incoming,
		// The k8s SELECTS candidate scan and the fixed-size name lookups have
		// row ceilings the builder observes, per direction (#7151). The clip
		// types are internal: scopeContentTruncationToType consumes them.
		"outgoing_truncated": relationshipSet.OutgoingTruncated,
		"incoming_truncated": relationshipSet.IncomingTruncated,
		outgoingClipTypeKey:  relationshipSet.OutgoingClipType,
		incomingClipTypeKey:  relationshipSet.IncomingClipType,
	}, nil
}
