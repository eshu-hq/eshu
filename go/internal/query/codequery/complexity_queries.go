// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/taxonomy"

	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/entitysemantics"
	"github.com/eshu-hq/eshu/go/internal/query/graph/rows"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// complexityNameCandidateLimit is the pre-move spelling of
	// codemodel.ComplexityNameCandidateLimit, kept for the digest-pinned
	// lookupComplexityRowByName body below.
	complexityNameCandidateLimit = codemodel.ComplexityNameCandidateLimit
	complexityListMaxOffset      = 10000
)

// complexityAmbiguousError is the pre-move spelling of
// codemodel.ComplexityAmbiguousError, kept for the same digest-pinned body.
type complexityAmbiguousError = codemodel.ComplexityAmbiguousError

// normalizeComplexityListLimit forwards to
// codemodel.NormalizeComplexityListLimit so listMostComplexFunctions keeps
// its pre-move declaration bytes (Go has no function aliases).
func normalizeComplexityListLimit(limit int) int {
	return codemodel.NormalizeComplexityListLimit(limit)
}

// trimComplexityResults forwards to codemodel.TrimComplexityResults for the
// same digest-pinned body.
func trimComplexityResults(results []map[string]any, limit int) ([]map[string]any, bool) {
	return codemodel.TrimComplexityResults(results, limit)
}

// complexityCandidateMaps forwards to codemodel.ComplexityCandidateMaps for
// the digest-pinned lookupComplexityRowByName body.
func complexityCandidateMaps(rows []map[string]any) []map[string]any {
	return codemodel.ComplexityCandidateMaps(rows)
}

// lookupComplexityRowByName resolves a complexity row by function name. access
// appends the caller's grant to the Repository anchor's WHERE, so a scoped
// caller can neither read nor be told about a function in an ungranted
// repository -- including through the ambiguity candidate list this returns
// when the name matches more than one entity.
func (h *CodeHandler) lookupComplexityRowByName(
	ctx context.Context,
	functionName, repoID string,
	access querycontract.RepositoryAccessFilter,
) (map[string]any, error) {
	params := map[string]any{"entity_name": functionName, "limit": complexityNameCandidateLimit + 1}
	cypher := "\n\t\tMATCH (repo:Repository)-[:REPO_CONTAINS]->(f:File)-[:CONTAINS]->(e)\n\t\tWHERE e.name = $entity_name"
	if repoID != "" {
		cypher = "\n\t\tMATCH (repo:Repository {id: $repo_id})-[:REPO_CONTAINS]->(f:File)-[:CONTAINS]->(e)\n\t\tWHERE e.name = $entity_name AND repo.id = $repo_id"
		params["repo_id"] = repoID
	}
	cypher += access.GraphPredicate("repo") + "\n"
	params = access.GraphParams(params)
	cypher += complexityCandidateProjection() + `
		ORDER BY file_path, start_line, id
		LIMIT $limit
	`
	rows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		if err == nil && rows == nil {
			return h.runComplexityQuery(ctx, cypher, params)
		}
		return nil, err
	}
	if len(rows) > 1 {
		truncated := len(rows) > complexityNameCandidateLimit
		if truncated {
			rows = rows[:complexityNameCandidateLimit]
		}
		return nil, complexityAmbiguousError{
			FunctionName: functionName,
			RepoID:       repoID,
			Candidates:   complexityCandidateMaps(rows),
			Truncated:    truncated,
		}
	}
	return rows[0], nil
}

// lookupComplexityRowByID resolves a complexity row by entity id.
//
// This branch previously carried no repository predicate at all: it ignored
// even a repo_id the caller supplied, so an entity id alone returned that
// entity's repository, path, and metrics from any repository in the index. It
// now anchors on the supplied repository when there is one, and always appends
// the caller's grant (#5167).
func (h *CodeHandler) lookupComplexityRowByID(
	ctx context.Context,
	entityID, repoID string,
	access querycontract.RepositoryAccessFilter,
) (map[string]any, error) {
	params := map[string]any{"entity_id": entityID}
	where := ""
	if repoID != "" {
		where = "\n\t\tWHERE repo.id = $repo_id"
		params["repo_id"] = repoID
	}
	if predicate := access.GraphCondition("repo"); access.Scoped() {
		if where == "" {
			where = "\n\t\tWHERE " + predicate
		} else {
			where += " AND " + predicate
		}
	}
	row, err := h.runComplexityQuery(ctx, `
		MATCH (repo:Repository)-[:REPO_CONTAINS]->(f:File)-[:CONTAINS]->(e {id: $entity_id})`+where+`
`+complexityCandidateProjection()+`
		LIMIT 1
	`, access.GraphParams(params))
	return row, err
}

// complexityIDLookupIsRepositoryBound reports whether the entity-id lookup was
// restricted to a set of repositories, which decides whether an empty result
// may fall back to the function name.
//
// The fallback exists for a stale id: a caller holding an id the graph no
// longer has still gets the function it named. An unrestricted lookup proves
// that case, because it searched the whole index and found nothing. A lookup
// bound to a repository -- by a supplied repo_id, or by a scoped caller's grant
// -- proves nothing of the sort: the id may be live in a repository the lookup
// excluded, and answering with a same-named function from the requested
// repository would hand an exact-id caller another entity's metrics. That
// request is not-found, which is what the route's OpenAPI description and
// [HTTP API — Code] promise for an entity id held by another repository.
//
// [HTTP API — Code]: https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/http-api/code.md
func complexityIDLookupIsRepositoryBound(repoID string, access querycontract.RepositoryAccessFilter) bool {
	return strings.TrimSpace(repoID) != "" || access.Scoped()
}

func complexityCandidateProjection() string {
	return `
		OPTIONAL MATCH (e)-[outgoingRel]->()
		OPTIONAL MATCH ()-[incomingRel]->(e)
		RETURN e.id as id, e.name as name, labels(e) as labels,
		       f.relative_path as file_path,
		       repo.id as repo_id, repo.name as repo_name,
		       coalesce(e.language, f.language) as language,
		       e.start_line as start_line,
		       e.end_line as end_line,
		       coalesce(e.cyclomatic_complexity, 0) as complexity,
		       count(DISTINCT outgoingRel) as outgoing_count,
		       count(DISTINCT incomingRel) as incoming_count,
		       count(DISTINCT outgoingRel) + count(DISTINCT incomingRel) as total_relationships,
` + rows.GraphSemanticMetadataProjection()
}

// complexityListAnchor picks the clause that binds the Repository side of the
// complexity list scan, and the params (repo_id and/or the caller's grant
// arrays) that WHERE clause needs.
//
// Every caller whose answer is restricted to some set of repositories -- a
// scoped caller, and any caller that supplied a repo_id -- seeds the walk
// from Repository, a small id-indexed label, and only then required-MATCHes
// forward through File to Function, because the alternative does not filter
// cheaply. The predecessor shape kept the required MATCH direction
// (Function-first, hops required rather than OPTIONAL) for correctness
// (#5167 -- a WHERE attached to an OPTIONAL MATCH constrains only the
// optional pattern, not the driving row set, so a grant predicate or a
// repo.id equality appended there returns every Function in the corpus with
// only the repository columns nulled; see
// (#5167)), but it still anchored
// on Function first and filtered repo identity afterward, so every
// repo-scoped or scoped-grant call paid a whole-corpus Function scan before
// the repository filter ever applied. Proven live on QA (issue #7006):
// the Function-first shape timed out past the 10s bounded-read deadline for a
// small, zero-match repository, while seeding the same repository from
// Repository first returned in under 3s. A function with no repository path
// at all is dropped by the repo-anchored shape -- the fail-closed answer for
// a row whose repository cannot be determined, unchanged from #5167.
//
// Only the unscoped caller that names no repository keeps the long-standing
// shape: a bare MATCH (e:Function) with the hops in an OPTIONAL MATCH, so a
// function the graph has not attributed to a repository still ranks in a
// corpus-wide list. That text is unchanged by #5167 or this fix.
func complexityListAnchor(access querycontract.RepositoryAccessFilter, repoID string) (string, map[string]any) {
	if !access.Scoped() && repoID == "" {
		return `
		MATCH (e:Function)
		OPTIONAL MATCH (e)<-[:CONTAINS]-(f:File)<-[:REPO_CONTAINS]-(repo:Repository)
		WHERE coalesce(e.cyclomatic_complexity, 0) > 0
	`, nil
	}
	params := map[string]any{}
	repoWhere := make([]string, 0, 2)
	if repoID != "" {
		repoWhere = append(repoWhere, "repo.id = $repo_id")
		params["repo_id"] = repoID
	}
	if access.Scoped() {
		repoWhere = append(repoWhere, access.GraphCondition("repo"))
		params = access.GraphParams(params)
	}
	return `
		MATCH (repo:Repository)
		WHERE ` + strings.Join(repoWhere, " AND ") + `
		MATCH (repo)-[:REPO_CONTAINS]->(f:File)-[:CONTAINS]->(e:Function)
		WHERE coalesce(e.cyclomatic_complexity, 0) > 0
	`, params
}

// listMostComplexFunctions ranks the most complex functions in scope. The
// caller's grant, and any repo_id it supplied, land in the WHERE
// complexityListAnchor attaches to its Repository anchor -- required whenever
// either restricts the answer, optional only for an unscoped corpus-wide
// ranking.
func (h *CodeHandler) listMostComplexFunctions(
	ctx context.Context,
	repoID string,
	limit int,
	offset int,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, int, bool, error) {
	limit = normalizeComplexityListLimit(limit)
	cypher, anchorParams := complexityListAnchor(access, repoID)
	params := map[string]any{"limit": limit + 1}
	for k, v := range anchorParams {
		params[k] = v
	}
	skipClause := ""
	if offset > 0 {
		skipClause = "\n\t\tSKIP $offset"
		params["offset"] = offset
	}
	cypher += `
		RETURN e.id as id, e.name as name, labels(e) as labels,
		       f.relative_path as file_path,
		       repo.id as repo_id, repo.name as repo_name,
		       coalesce(e.language, f.language) as language,
		       e.start_line as start_line,
		       e.end_line as end_line,
` + rows.GraphSemanticMetadataProjection() + `,
		       coalesce(e.cyclomatic_complexity, 0) as complexity
		ORDER BY complexity DESC, e.name, e.id` + skipClause + `
		LIMIT $limit
	`
	records, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return nil, 0, false, err
	}
	results := make([]map[string]any, 0, len(records))
	for _, row := range records {
		result := map[string]any{
			"entity_id":  StringVal(row, "id"),
			"name":       StringVal(row, "name"),
			"labels":     StringSliceVal(row, "labels"),
			"file_path":  StringVal(row, "file_path"),
			"repo_id":    StringVal(row, "repo_id"),
			"repo_name":  StringVal(row, "repo_name"),
			"language":   StringVal(row, "language"),
			"start_line": IntVal(row, "start_line"),
			"end_line":   IntVal(row, "end_line"),
			"complexity": IntVal(row, "complexity"),
		}
		if metadata := taxonomy.GraphResultMetadata(row); len(metadata) > 0 {
			result["metadata"] = metadata
			entitysemantics.AttachSemanticSummary(result)
		}
		results = append(results, result)
	}
	// Backend delivery order is not trusted: NornicDB mis-sorts multi-key
	// ORDER BY on distinct keys (#6915), so the same rows can arrive in a
	// different order per backend. Re-sort by the query's documented keys
	// before truncating so the API answer is top-N by contract, not by
	// delivery luck. The entity_id tiebreak keeps the order total (ids are
	// unique), so the order of the returned window is fully deterministic.
	// Residual (#6915 upstream): the backend LIMIT still applies to backend
	// order, so rows outside the returned window can differ per backend.
	sort.SliceStable(results, func(i, j int) bool {
		ci, cj := IntVal(results[i], "complexity"), IntVal(results[j], "complexity")
		if ci != cj {
			return ci > cj
		}
		ni, nj := StringVal(results[i], "name"), StringVal(results[j], "name")
		if ni != nj {
			return ni < nj
		}
		return StringVal(results[i], "entity_id") < StringVal(results[j], "entity_id")
	})
	results, truncated := trimComplexityResults(results, limit)
	return results, limit, truncated, nil
}

// handleComplexity returns relationship-based complexity metrics for an entity.
func (h *CodeHandler) handleComplexity(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepoID       string `json:"repo_id"`
		EntityID     string `json:"entity_id"`
		FunctionName string `json:"function_name"`
		Limit        int    `json:"limit"`
		Offset       int    `json:"offset"`
	}
	if err := ReadJSON(r, &req); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Offset < 0 {
		WriteError(w, http.StatusBadRequest, "offset must be >= 0")
		return
	}
	if req.Offset > complexityListMaxOffset {
		WriteError(w, http.StatusBadRequest, fmt.Sprintf("offset must be <= %d", complexityListMaxOffset))
		return
	}
	ctx := querycontract.WithGraphQueryName(r.Context(), "code_quality.complexity")
	if !h.applyRepositorySelectorForCapability(w, r, &req.RepoID, "code_quality.complexity") {
		return
	}
	// #5167 code family: the list branch's Repository anchor is optional and
	// the entity_id branch had no repository predicate at all, so the caller's
	// grant is resolved once here and pushed into every complexity builder.
	access := codeGrantAccessFilter(ctx)
	if access.Empty() {
		writeEmptyComplexityAnswer(w, r, h.profile(), req.RepoID, req.EntityID == "" && req.FunctionName == "", req.Limit, req.Offset)
		return
	}
	if req.EntityID == "" && req.FunctionName == "" {
		results, limit, truncated, err := h.listMostComplexFunctions(ctx, req.RepoID, req.Limit, req.Offset, access)
		if err != nil {
			writeCodeReadFailure(w, r, err, "code_quality.complexity", complexityRankingFailedMessage)
			return
		}
		// Clip after the page trim so the count matches the rows returned (#7234).
		clippedDocstrings := querycontract.ClipRowsDocstring(results, entitysemantics.ReattachSemanticSummary)
		pageMeta := pagination.OffsetLowerBound(len(results), limit, req.Offset, truncated, "")
		var nextOffset any
		if truncated && len(results) > 0 && req.Offset+len(results) <= complexityListMaxOffset {
			nextOffset = req.Offset + len(results)
		} else if req.Offset+len(results) > complexityListMaxOffset {
			pageMeta.NextArgs = nil
		}
		data := map[string]any{
			"repo_id":     req.RepoID,
			"results":     results,
			"limit":       limit,
			"offset":      req.Offset,
			"next_offset": nextOffset,
			"pagination":  pageMeta,
			"truncated":   truncated,
			"result_key":  "entity_id",
		}
		querycontract.AddDocstringClipMarkers(data, clippedDocstrings)
		WriteSuccess(w, r, http.StatusOK, data, BuildTruthEnvelope(h.profile(), "code_quality.complexity", TruthBasisHybrid, "resolved from graph-derived complexity metrics"))
		return
	}

	row, err := h.lookupComplexityRow(ctx, req.EntityID, req.FunctionName, req.RepoID, access)
	if err != nil {
		var ambiguous codemodel.ComplexityAmbiguousError
		if errors.As(err, &ambiguous) {
			codemodel.WriteComplexityAmbiguousError(w, r, ambiguous, h.profile())
			return
		}
		writeCodeReadFailure(w, r, err, "code_quality.complexity", complexityLookupFailedMessage)
		return
	}
	if row == nil {
		WriteError(w, http.StatusNotFound, "entity not found")
		return
	}

	response := map[string]any{
		"entity_id":           StringVal(row, "id"),
		"name":                StringVal(row, "name"),
		"labels":              StringSliceVal(row, "labels"),
		"file_path":           StringVal(row, "file_path"),
		"repo_id":             StringVal(row, "repo_id"),
		"repo_name":           StringVal(row, "repo_name"),
		"language":            StringVal(row, "language"),
		"start_line":          IntVal(row, "start_line"),
		"end_line":            IntVal(row, "end_line"),
		"complexity":          IntVal(row, "complexity"),
		"outgoing_count":      IntVal(row, "outgoing_count"),
		"incoming_count":      IntVal(row, "incoming_count"),
		"total_relationships": IntVal(row, "total_relationships"),
	}
	if metadata := taxonomy.GraphResultMetadata(row); len(metadata) > 0 {
		response["metadata"] = metadata
	}
	enriched, err := h.enrichGraphSearchResultsWithContentMetadata(
		ctx,
		[]map[string]any{response},
		StringVal(row, "repo_id"),
	)
	if err != nil {
		writeCodeReadFailure(w, r, err, "code_quality.complexity", complexityMetadataFailedMessage)
		return
	}

	WriteSuccess(w, r, http.StatusOK, enriched[0], BuildTruthEnvelope(h.profile(), "code_quality.complexity", TruthBasisHybrid, "resolved from graph-derived complexity metrics"))
}

func (h *CodeHandler) lookupComplexityRow(
	ctx context.Context,
	entityID, functionName, repoID string,
	access querycontract.RepositoryAccessFilter,
) (map[string]any, error) {
	if strings.TrimSpace(entityID) == "" {
		return h.lookupComplexityRowByName(ctx, functionName, repoID, access)
	}
	row, err := h.lookupComplexityRowByID(ctx, entityID, repoID, access)
	if err != nil {
		return nil, err
	}
	// The name fallback answers a stale id, and only a lookup that searched
	// every repository can prove the id is stale. See
	// complexityIDLookupIsRepositoryBound.
	if row == nil && strings.TrimSpace(functionName) != "" && !complexityIDLookupIsRepositoryBound(repoID, access) {
		return h.lookupComplexityRowByName(ctx, functionName, repoID, access)
	}
	return row, nil
}

// writeEmptyComplexityAnswer is the fail-closed response for a scoped caller
// with no grants: the same shape each branch returns when nothing matched, so
// an ungranted caller cannot tell an empty grant from an empty index.
func writeEmptyComplexityAnswer(
	w http.ResponseWriter,
	r *http.Request,
	profile QueryProfile,
	repoID string,
	listBranch bool,
	limit int,
	offset int,
) {
	if !listBranch {
		WriteError(w, http.StatusNotFound, "entity not found")
		return
	}
	normLimit := codemodel.NormalizeComplexityListLimit(limit)
	data := map[string]any{
		"repo_id":     repoID,
		"results":     []map[string]any{},
		"limit":       normLimit,
		"offset":      offset,
		"next_offset": nil,
		"pagination":  pagination.OffsetLowerBound(0, normLimit, offset, false, ""),
		"truncated":   false,
		"result_key":  "entity_id",
	}
	// The same markers a real empty answer carries, so a caller with no grants
	// cannot tell an empty grant from an empty index by their absence.
	querycontract.AddDocstringClipMarkers(data, 0)
	WriteSuccess(w, r, http.StatusOK, data, BuildTruthEnvelope(profile, "code_quality.complexity", TruthBasisHybrid, "resolved from graph-derived complexity metrics"))
}
