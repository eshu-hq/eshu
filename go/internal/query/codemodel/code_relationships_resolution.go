// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codemodel

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	relationshipAmbiguityCandidateLimit = 25
	// RelationshipsDefaultLimit is the default per-direction page size for
	// POST /api/v0/code/relationships (#12742).
	RelationshipsDefaultLimit = 50
	// RelationshipsMaxLimit caps per-direction rows on POST /api/v0/code/relationships.
	RelationshipsMaxLimit = 200
	// RelationshipsMaxOffset caps offset paging on POST /api/v0/code/relationships.
	RelationshipsMaxOffset = 10000
)

// RelationshipsRequest is the decoded entity-relationship lookup request.
// It split here from root code_relationships.go (#6060 lane A L1) with the
// name-target resolver that reads it. It is exported because the staying
// relationships handler constructs it; root's family_code_shim.go aliases
// it back so the staying handler keeps its literal.
type RelationshipsRequest struct {
	EntityID         string `json:"entity_id"`
	Name             string `json:"name"`
	RepoID           string `json:"repo_id"`
	Direction        string `json:"direction"`
	RelationshipType string `json:"relationship_type"`
	Transitive       bool   `json:"transitive"`
	MaxDepth         int    `json:"max_depth"`
	Limit            int    `json:"limit"`
	Offset           int    `json:"offset"`
}

// ValidatePage validates the pagination bounds of a relationships request.
func (r RelationshipsRequest) ValidatePage() error {
	if r.Limit < 0 {
		return errors.New("limit must be >= 0")
	}
	if r.Offset < 0 {
		return errors.New("offset must be >= 0")
	}
	if r.Offset > RelationshipsMaxOffset {
		return fmt.Errorf("offset must be <= %d", RelationshipsMaxOffset)
	}
	return nil
}

// NormalizedLimit clamps the requested per-direction page size to [1, RelationshipsMaxLimit].
func (r RelationshipsRequest) NormalizedLimit() int {
	if r.Limit <= 0 {
		return RelationshipsDefaultLimit
	}
	if r.Limit > RelationshipsMaxLimit {
		return RelationshipsMaxLimit
	}
	return r.Limit
}

// ResolveRelationshipsNameTarget resolves a name-only relationships lookup
// to one exact graph entity, or returns an ambiguity resolution when the
// name matches several.
func ResolveRelationshipsNameTarget(
	ctx context.Context,
	reader querycontract.ContentStore,
	req RelationshipsRequest,
) (*querycontract.EntityContent, *RelationshipStoryResolution, error) {
	candidates, err := resolveExactGraphEntityCandidates(ctx, reader, req.RepoID, req.Name)
	if err != nil {
		return nil, nil, err
	}
	candidates = grantedRelationshipCandidates(ctx, candidates)
	if len(candidates) == 0 {
		return nil, nil, nil
	}

	resolved, err := selectExactGraphEntityCandidate(req.RepoID, req.Name, candidates)
	if err == nil {
		return resolved, nil, nil
	}

	if nonTest := nonTestEntityMatches(candidates); len(nonTest) > 1 {
		candidates = nonTest
	}
	SortRelationshipStoryCandidates(candidates)
	truncated := len(candidates) > relationshipAmbiguityCandidateLimit
	resolution := RelationshipStoryResolution{
		Status:     "ambiguous",
		Target:     strings.TrimSpace(req.Name),
		RepoID:     strings.TrimSpace(req.RepoID),
		Candidates: RelationshipStoryCandidateMaps(candidates, relationshipAmbiguityCandidateLimit),
		Truncated:  truncated,
	}
	return nil, &resolution, nil
}

// grantedRelationshipCandidates drops every candidate outside the caller's
// repository grant. It is defense in depth (#5167): the candidates are read
// only for a repo_id the route's selector already resolved through the grant,
// so today nothing is dropped, but these rows become the ambiguity response's
// candidate list -- entity ids, paths and repository ids -- and a later caller
// that reached this resolver on a selector-free path must not list another
// tenant's copy. The filter is codequery's codeGrantAccessFilter expression.
func grantedRelationshipCandidates(ctx context.Context, candidates []querycontract.EntityContent) []querycontract.EntityContent {
	access := querycontract.RepositoryAccessFilterFromContext(ctx).WithCanonicalScopeRepositories()
	if !access.Scoped() {
		return candidates
	}
	kept := make([]querycontract.EntityContent, 0, len(candidates))
	for _, candidate := range candidates {
		if access.AllowsRepositoryID(candidate.RepoID) {
			kept = append(kept, candidate)
		}
	}
	return kept
}

func AmbiguousRelationshipsResponse(req RelationshipsRequest, resolution RelationshipStoryResolution) map[string]any {
	limit := req.NormalizedLimit()
	offset := req.Offset
	if offset < 0 {
		offset = 0
	}
	return map[string]any{
		"status":            "ambiguous",
		"target_resolution": resolution,
		"name":              strings.TrimSpace(req.Name),
		"repo_id":           strings.TrimSpace(req.RepoID),
		"outgoing":          []map[string]any{},
		"incoming":          []map[string]any{},
		// No neighbours are read for an unresolved target, so nothing is
		// clipped; the flags stay present so the advertised shape is stable
		// (#7151).
		"limit":              limit,
		"offset":             offset,
		"truncated":          false,
		"outgoing_truncated": false,
		"incoming_truncated": false,
		"next_offset":        nil,
		"pagination":         pagination.OffsetLowerBound(0, limit, offset, false, ""),
		"summary": map[string]any{
			"candidate_count": len(resolution.Candidates),
			"truncated":       resolution.Truncated,
		},
	}
}

// RelationshipGraphRowCypherFromAnchorFiltered builds the bounded direct
// relationship query with optional direction and relationship_type filtering
// applied inside each per-direction CALL subquery before SKIP/LIMIT (#12742).
func RelationshipGraphRowCypherFromAnchorFiltered(
	anchorClause string,
	access querycontract.RepositoryAccessFilter,
	direction string,
	relationshipType string,
) string {
	return relationshipGraphRowCypherFromAnchor(anchorClause, access, direction, relationshipType)
}

// BuildTransitiveRelationshipRowsCypherPaged builds the bounded transitive
// CALLS traversal Cypher with caller-supplied offset and limit+1 lookahead.
func BuildTransitiveRelationshipRowsCypherPaged(
	entityID string,
	direction string,
	maxDepth int,
	limit int,
	offset int,
	backend querycontract.GraphBackend,
	access querycontract.RepositoryAccessFilter,
) (string, map[string]any) {
	cypher, params := BuildTransitiveRelationshipRowsCypher(entityID, direction, maxDepth, backend, access)
	if params == nil {
		return cypher, nil
	}
	if limit <= 0 {
		limit = RelationshipsDefaultLimit
	}
	if limit > RelationshipsMaxLimit {
		limit = RelationshipsMaxLimit
	}
	if offset < 0 {
		offset = 0
	}
	params["offset"] = offset
	params["limit"] = limit + 1
	return cypher, params
}

func relationshipTypeWherePredicate(relationshipType string) string {
	switch strings.ToUpper(strings.TrimSpace(relationshipType)) {
	case "":
		return ""
	case "CALLS":
		return " AND rel.type = 'CALLS' AND coalesce(rel.call_kind, '') <> 'jsx_component'"
	case "REFERENCES":
		return " AND (rel.type = 'REFERENCES' OR (rel.type = 'CALLS' AND rel.call_kind = 'jsx_component'))"
	default:
		return " AND toUpper(rel.type) = $relationship_type"
	}
}

func relationshipOutgoingSubquery(targetGrant, typeWhere string) string {
	return `
		CALL (e, f, repo) {
			OPTIONAL MATCH (e)-[outgoingRel]->(target)` + targetGrant + `
			OPTIONAL MATCH (target)<-[:CONTAINS]-(targetFile:File)<-[:REPO_CONTAINS]-(targetRepo:Repository)
			WITH DISTINCT {
				direction: 'outgoing',
				type: type(outgoingRel),
				call_kind: outgoingRel.call_kind,
				reason: outgoingRel.reason,
				confidence: outgoingRel.confidence,
				resolution_method: outgoingRel.resolution_method,
				source_name: e.name,
				source_id: coalesce(e.id, e.uid),
				source_repo_id: repo.id,
				source_repo_name: repo.name,
				source_file_path: f.relative_path,
				source_language: coalesce(e.language, f.language),
				source_type: head(labels(e)),
				source_start_line: e.start_line,
				source_end_line: e.end_line,
				target_name: target.name,
				target_id: coalesce(target.id, target.uid),
				target_repo_id: targetRepo.id,
				target_repo_name: targetRepo.name,
				target_file_path: targetFile.relative_path,
				target_language: coalesce(target.language, targetFile.language),
				target_type: head(labels(target)),
				target_start_line: target.start_line,
				target_end_line: target.end_line
			} AS rel
			WHERE rel.type IS NOT NULL` + typeWhere + `
			WITH rel
			ORDER BY rel.type, coalesce(rel.target_id, ''), coalesce(rel.target_name, ''), coalesce(rel.call_kind, ''), coalesce(rel.reason, ''), coalesce(rel.confidence, 0)
			SKIP $offset
			LIMIT $edge_limit
			RETURN collect(rel) AS outgoing
		}`
}

func relationshipIncomingSubquery(sourceGrant, typeWhere string) string {
	return `
		CALL (e, f, repo) {
			OPTIONAL MATCH (source)-[incomingRel]->(e)` + sourceGrant + `
			OPTIONAL MATCH (source)<-[:CONTAINS]-(sourceFile:File)<-[:REPO_CONTAINS]-(sourceRepo:Repository)
			WITH DISTINCT {
				direction: 'incoming',
				type: type(incomingRel),
				call_kind: incomingRel.call_kind,
				reason: incomingRel.reason,
				confidence: incomingRel.confidence,
				resolution_method: incomingRel.resolution_method,
				source_name: source.name,
				source_id: coalesce(source.id, source.uid),
				source_repo_id: sourceRepo.id,
				source_repo_name: sourceRepo.name,
				source_file_path: sourceFile.relative_path,
				source_language: coalesce(source.language, sourceFile.language),
				source_type: head(labels(source)),
				source_start_line: source.start_line,
				source_end_line: source.end_line,
				target_name: e.name,
				target_id: coalesce(e.id, e.uid),
				target_repo_id: repo.id,
				target_repo_name: repo.name,
				target_file_path: f.relative_path,
				target_language: coalesce(e.language, f.language),
				target_type: head(labels(e)),
				target_start_line: e.start_line,
				target_end_line: e.end_line
			} AS rel
			WHERE rel.type IS NOT NULL` + typeWhere + `
			WITH rel
			ORDER BY rel.type, coalesce(rel.source_id, ''), coalesce(rel.source_name, ''), coalesce(rel.call_kind, ''), coalesce(rel.reason, ''), coalesce(rel.confidence, 0)
			SKIP $offset
			LIMIT $edge_limit
			RETURN collect(rel) AS incoming
		}`
}

// The exact-entity resolution chain below is a family-local copy of the
// querycontract/entity resolution.go helpers of the same names. The name-target resolver
// above needs them, and the staying entity, exposure-path, and call-chain
// readers that share them cannot cross the package boundary, so the leaf
// carries these byte-identical copies instead of importing root. Keep them
// behavior-identical to their root sources.
const graphEntityResolutionLimit = 50

func resolveExactGraphEntityCandidates(
	ctx context.Context,
	reader querycontract.ContentStore,
	repoID string,
	name string,
) ([]querycontract.EntityContent, error) {
	if reader == nil {
		return nil, nil
	}
	repoID = strings.TrimSpace(repoID)
	name = strings.TrimSpace(name)
	if repoID == "" || name == "" {
		return nil, nil
	}

	matches, err := reader.SearchEntitiesByName(ctx, repoID, "", name, graphEntityResolutionLimit)
	if err != nil {
		return nil, fmt.Errorf("resolve graph entity %q in repo %q: %w", name, repoID, err)
	}
	return exactEntityNameMatches(matches, name), nil
}

func selectExactGraphEntityCandidate(repoID string, name string, exact []querycontract.EntityContent) (*querycontract.EntityContent, error) {
	switch len(exact) {
	case 0:
		return nil, nil
	case 1:
		candidate := exact[0]
		return &candidate, nil
	}

	nonTest := nonTestEntityMatches(exact)
	if len(nonTest) == 1 {
		candidate := nonTest[0]
		return &candidate, nil
	}

	return nil, fmt.Errorf(
		"entity name %q in repository %q matched multiple entities: %s",
		name,
		repoID,
		formatAmbiguousEntityMatches(exact),
	)
}

func exactEntityNameMatches(matches []querycontract.EntityContent, name string) []querycontract.EntityContent {
	filtered := make([]querycontract.EntityContent, 0, len(matches))
	for _, match := range matches {
		if strings.TrimSpace(match.EntityName) != name {
			continue
		}
		filtered = append(filtered, match)
	}
	return filtered
}

func nonTestEntityMatches(matches []querycontract.EntityContent) []querycontract.EntityContent {
	filtered := make([]querycontract.EntityContent, 0, len(matches))
	for _, match := range matches {
		if isTestEntityPath(match.RelativePath) {
			continue
		}
		filtered = append(filtered, match)
	}
	return filtered
}

func isTestEntityPath(path string) bool {
	path = filepath.ToSlash(strings.TrimSpace(path))
	if path == "" {
		return false
	}
	return strings.HasSuffix(path, "_test.go")
}

func formatAmbiguousEntityMatches(matches []querycontract.EntityContent) string {
	items := make([]string, 0, len(matches))
	for _, match := range matches {
		location := strings.TrimSpace(match.RelativePath)
		if location == "" {
			location = "<unknown>"
		}
		items = append(items, fmt.Sprintf("%s (%s:%d)", match.EntityID, location, match.StartLine))
	}
	slices.Sort(items)
	return strings.Join(items, ", ")
}

// The candidate sort/map shapers below moved here from root
// code_relationship_story_resolution.go (#6060 lane A L1) with the
// name-target resolver that renders through them. Sort and Maps are
// exported because the staying story resolver still calls them via the
// root forwards; SortKey and Map serve only this package.
// SortRelationshipStoryCandidates orders ambiguous name-target candidates
// deterministically for the resolution envelope.
func SortRelationshipStoryCandidates(candidates []querycontract.EntityContent) {
	slices.SortFunc(candidates, func(a, b querycontract.EntityContent) int {
		return strings.Compare(relationshipStoryCandidateSortKey(a), relationshipStoryCandidateSortKey(b))
	})
}

func relationshipStoryCandidateSortKey(entity querycontract.EntityContent) string {
	return strings.Join([]string{
		entity.RepoID,
		entity.RelativePath,
		fmt.Sprintf("%012d", entity.StartLine),
		entity.EntityID,
	}, "\x00")
}

// RelationshipStoryCandidateMaps shapes ambiguous name-target candidates
// into the resolution envelope rows, applying the candidate limit.
func RelationshipStoryCandidateMaps(candidates []querycontract.EntityContent, limit int) []map[string]any {
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	items := make([]map[string]any, 0, len(candidates))
	for _, entity := range candidates {
		items = append(items, relationshipStoryCandidateMap(entity))
	}
	return items
}

func relationshipStoryCandidateMap(entity querycontract.EntityContent) map[string]any {
	return map[string]any{
		"entity_id":   entity.EntityID,
		"handle":      "entity:" + entity.EntityID,
		"name":        entity.EntityName,
		"entity_type": entity.EntityType,
		"file_path":   entity.RelativePath,
		"repo_id":     entity.RepoID,
		"language":    entity.Language,
		"start_line":  entity.StartLine,
		"end_line":    entity.EndLine,
	}
}
