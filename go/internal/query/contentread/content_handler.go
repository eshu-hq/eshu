// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentread

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/search/rank"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

// Search-page bounds for the content read surface. Exported (#6060) so
// root's OpenAPI sweep test can keep asserting the emitted schema maximum
// against the same constant the handler validates: the offset maximum is
// already wire-public (openapi/paths/search/content.go emits it), so naming it here
// adds no new surface.
const (
	ContentSearchDefaultLimit = 50
	ContentSearchMaxLimit     = 200
	ContentSearchMaxOffset    = 10000
)

var (
	errUnsupportedPagedFileSearch   = errors.New("content store does not support paged file search")
	errUnsupportedPagedEntitySearch = errors.New("content store does not support paged entity search")
)

// ContentHandler serves HTTP endpoints for reading file and entity content
// from the Postgres content store.
type ContentHandler struct {
	Content querycontract.ContentStore
	Profile querycontract.QueryProfile
	// HybridRanker, when set, reorders bounded content-search results by fused
	// BM25+vector relevance over the already-authorized lexical rows. It is gated
	// on the semantic-search embedder being enabled; when nil the lexical
	// content-index order is served unchanged.
	HybridRanker ContentResultReranker
}

func (h *ContentHandler) profile() querycontract.QueryProfile {
	if h == nil {
		return querycontract.ProfileProduction
	}
	return querycontract.NormalizeQueryProfile(string(h.Profile))
}

// Mount registers content query routes on the given mux.
func (h *ContentHandler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/content/files/read", h.readFile)
	mux.HandleFunc("POST /api/v0/content/files/lines", h.readFileLines)
	mux.HandleFunc("POST /api/v0/content/entities/read", h.readEntity)
	mux.HandleFunc("POST /api/v0/content/files/search", h.searchFiles)
	mux.HandleFunc("POST /api/v0/content/entities/search", h.searchEntities)
	mux.HandleFunc("POST /api/v0/content/dockerfile-installs/search", h.searchDockerfileInstalls)
	mux.HandleFunc("POST /api/v0/content/php-config/search", h.searchPHPConfig)
}

// readFile reads full file content.
// POST /api/v0/content/files/read
// Body: {"repo_id": "...", "relative_path": "..."}
func (h *ContentHandler) readFile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepoID       string `json:"repo_id"`
		RelativePath string `json:"relative_path"`
		ByteOffset   int    `json:"byte_offset"`
		MaxBytes     int    `json:"max_bytes"`
	}
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.RepoID == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "repo_id is required")
		return
	}
	if req.RelativePath == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "relative_path is required")
		return
	}
	if req.ByteOffset < 0 {
		querycontract.WriteError(w, http.StatusBadRequest, "byte_offset must be non-negative")
		return
	}
	if req.MaxBytes < 0 {
		querycontract.WriteError(w, http.StatusBadRequest, "max_bytes must be positive")
		return
	}
	maxBytes := req.MaxBytes
	if maxBytes == 0 {
		maxBytes = ContentFileReadDefaultMaxBytes
	}
	if maxBytes > ContentFileReadMaxBytes {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("max_bytes exceeds maximum of %d", ContentFileReadMaxBytes))
		return
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	resolvedRepoID, err := h.resolveRepositorySelectorForAccess(r.Context(), req.RepoID, access)
	if err != nil {
		writeContentSelectorError(w, r, err, "code_search.content_search")
		return
	}
	req.RepoID = resolvedRepoID

	fc, err := h.Content.GetFileContent(r.Context(), req.RepoID, req.RelativePath)
	if err != nil {
		if querycontract.WriteGraphReadError(w, r, err, "code_search.content_search") {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, contentFileReadFailedMessage)
		return
	}
	if fc == nil {
		querycontract.WriteError(w, http.StatusNotFound, "file not found")
		return
	}
	if !isValidUTF8Offset(fc.Content, req.ByteOffset) {
		querycontract.WriteError(w, http.StatusBadRequest, "byte_offset must fall on a UTF-8 character boundary")
		return
	}

	resp := boundFileContentRead(*fc, req.ByteOffset, maxBytes)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(h.profile(), "code_search.content_search", querycontract.TruthBasisContentIndex, "resolved from exact file content lookup"))
}

// readFileLines reads a line range from a file.
// POST /api/v0/content/files/lines
// Body: {"repo_id": "...", "relative_path": "...", "start_line": 1, "end_line": 50}
func (h *ContentHandler) readFileLines(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepoID       string `json:"repo_id"`
		RelativePath string `json:"relative_path"`
		StartLine    int    `json:"start_line"`
		EndLine      int    `json:"end_line"`
	}
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.RepoID == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "repo_id is required")
		return
	}
	if req.RelativePath == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "relative_path is required")
		return
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	resolvedRepoID, err := h.resolveRepositorySelectorForAccess(r.Context(), req.RepoID, access)
	if err != nil {
		writeContentSelectorError(w, r, err, "code_search.content_search")
		return
	}
	req.RepoID = resolvedRepoID

	reqStart, reqEnd, effectiveStart, clamped := resolveFileLinesWindow(req.StartLine, req.EndLine)
	fc, err := h.Content.GetFileLines(r.Context(), req.RepoID, req.RelativePath, reqStart, reqEnd)
	if err != nil {
		if querycontract.WriteGraphReadError(w, r, err, "code_search.content_search") {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, contentFileReadFailedMessage)
		return
	}
	if fc == nil {
		querycontract.WriteError(w, http.StatusNotFound, "file not found")
		return
	}

	resp := boundFileLinesRead(*fc, effectiveStart, clamped)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(h.profile(), "code_search.content_search", querycontract.TruthBasisContentIndex, "resolved from exact file line lookup"))
}

// readEntity reads entity content by entity_id.
// POST /api/v0/content/entities/read
// Body: {"entity_id": "..."}
func (h *ContentHandler) readEntity(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EntityID string `json:"entity_id"`
	}
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.EntityID == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "entity_id is required")
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		querycontract.WriteError(w, http.StatusNotFound, "entity not found")
		return
	}
	ec, err := getEntityContentForRepositoryAccess(r.Context(), h.Content, req.EntityID, access)
	if err != nil {
		if querycontract.WriteGraphReadError(w, r, err, "code_search.content_search") {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, contentEntityReadFailedMessage)
		return
	}
	if ec == nil {
		querycontract.WriteError(w, http.StatusNotFound, "entity not found")
		return
	}

	resp := boundEntityContentRead(*ec)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(h.profile(), "code_search.content_search", querycontract.TruthBasisContentIndex, "resolved from exact entity content lookup"))
}

// searchFiles searches file content by pattern.
// POST /api/v0/content/files/search
// Body: {"repo_id": "...", "query": "...", "limit": 50}
func (h *ContentHandler) searchFiles(w http.ResponseWriter, r *http.Request) {
	req, err := readContentSearchRequest(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := req.validate(); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := req.validateFileSearch(); err != nil {
		writeInvalidArgument(w, r, err.Error())
		return
	}
	if _, err := req.fileBudgetMS(); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	req = req.cleanSelectors()
	if req.BudgetMS != nil && (req.RepoID != "" || len(req.RepoIDs) != 0 || querycontract.RepositoryAccessFilterFromContext(r.Context()).Scoped()) {
		querycontract.WriteError(w, http.StatusBadRequest, errBudgetNeedsUnscopedSearch.Error())
		return
	}
	if req.RankCursor != "" {
		writeRankError(w, r, rank.ToolSearchFileContent, rank.Unsupported(rank.ReasonFileSearch))
		return
	}
	if err := req.fileCursorError(); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	req, err = h.normalizeContentSearchRequest(r.Context(), req)
	if err != nil {
		writeContentSelectorError(w, r, err, "code_search.content_search")
		return
	}
	if h.trySearchFilesFastPathOrUnscoped(w, r, req) {
		return
	}
	if req.BudgetMS != nil {
		querycontract.WriteError(w, http.StatusBadRequest, errBudgetNeedsUnscopedSearch.Error())
		return
	}
	if req.Cursor != nil {
		querycontract.WriteError(w, http.StatusBadRequest, errCursorNeedsUnscopedSearch.Error())
		return
	}
	if req.language() != "" || req.pathPrefix() != "" || (req.IncludeLockfiles != nil && !req.includeLockfiles()) {
		querycontract.WriteError(w, http.StatusBadRequest, "language, path_prefix, and include_lockfiles=false are only supported on unscoped or grouped file search")
		return
	}

	results, truncated, err := h.searchFilesByScope(r.Context(), req)
	if err != nil {
		h.writeFileSearchError(w, r, err)
		return
	}

	results = h.rerankFileResults(r.Context(), req, results)

	body := contentSearchResponse(results, req, truncated)
	if req.order() == contentSearchOrderUnordered {
		body["order"] = contentSearchOrderOrdered
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(h.profile(), "code_search.content_search", querycontract.TruthBasisContentIndex, "resolved from bounded file content search"))
}

// writeEntitySearchError answers a failed entity search in the shared order
// (see README.md): substring index unavailable, graph read error, the
// unsupported-paging 400, then a fixed-body server failure.
func writeEntitySearchError(w http.ResponseWriter, r *http.Request, err error) {
	if querycontract.WriteContentSubstringIndexUnavailable(w, err) {
		return
	}
	if querycontract.WriteGraphReadError(w, r, err, "code_search.content_search") {
		return
	}
	if errors.Is(err, errUnsupportedPagedEntitySearch) {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, contentEntitySearchFailedMessage)
}

// searchEntities searches entity source cache by pattern.
// POST /api/v0/content/entities/search
// Body: {"repo_id": "...", "query": "...", "limit": 50}
func (h *ContentHandler) searchEntities(w http.ResponseWriter, r *http.Request) {
	req, err := readContentSearchRequest(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := req.validate(); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := req.validateEntitySearchOptions(); err != nil {
		writeInvalidArgument(w, r, err.Error())
		return
	}
	if _, err := req.fileBudgetMS(); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	req = req.cleanSelectors()
	if req.BudgetMS != nil && (req.RepoID != "" || len(req.RepoIDs) != 0 || querycontract.RepositoryAccessFilterFromContext(r.Context()).Scoped()) {
		querycontract.WriteError(w, http.StatusBadRequest, errBudgetNeedsUnscopedSearch.Error())
		return
	}
	if req.BudgetMS != nil && req.RankCursor != "" {
		querycontract.WriteError(w, http.StatusBadRequest, "budget_ms and rank_cursor cannot be used together")
		return
	}
	if req.RankCursor != "" {
		h.searchEntitiesRanked(w, r, req)
		return
	}
	if err := req.entityCursorError(); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	req, err = h.normalizeContentSearchRequest(r.Context(), req)
	if err != nil {
		writeContentSelectorError(w, r, err, "code_search.content_search")
		return
	}

	if searcher, ok := h.unscopedEntitySearcher(req); ok {
		h.searchEntitiesUnscoped(w, r, req, searcher)
		return
	}
	if req.Cursor != nil {
		querycontract.WriteError(w, http.StatusBadRequest, errCursorNeedsUnscopedSearch.Error())
		return
	}
	if req.BudgetMS != nil {
		querycontract.WriteError(w, http.StatusBadRequest, errBudgetNeedsUnscopedSearch.Error())
		return
	}
	if req.IncludeLockfiles != nil && !req.includeLockfiles() {
		querycontract.WriteError(w, http.StatusBadRequest, "include_lockfiles=false is only supported on unscoped entity search")
		return
	}

	results, truncated, err := h.searchEntitiesByScope(r.Context(), req)
	if err != nil {
		writeEntitySearchError(w, r, err)
		return
	}

	results = h.rerankEntityResults(r.Context(), req, results)

	body := entityContentSearchResponse(results, req, truncated)
	if req.order() == contentSearchOrderUnordered {
		body["order"] = contentSearchOrderOrdered
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(h.profile(), "code_search.content_search", querycontract.TruthBasisContentIndex, "resolved from bounded entity content search"))
}

func (h *ContentHandler) resolveRepositorySelectorForAccess(
	ctx context.Context,
	rawSelector string,
	access querycontract.RepositoryAccessFilter,
) (string, error) {
	return selector.ResolveExactForAccess(ctx, nil, h.Content, rawSelector, access)
}

func (h *ContentHandler) normalizeContentSearchRequest(ctx context.Context, req contentSearchRequest) (contentSearchRequest, error) {
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	req = req.cleanSelectors()
	if req.RepoID != "" {
		repoID, err := h.resolveRepositorySelectorForAccess(ctx, req.RepoID, access)
		if err != nil {
			return contentSearchRequest{}, err
		}
		req.RepoID = repoID
		req.RepoIDs = nil
		return req, nil
	}
	if len(req.RepoIDs) == 0 {
		if access.Scoped() {
			req.RepoIDs = access.RepositorySearchIDs()
		}
		return req, nil
	}
	resolved := make([]string, 0, len(req.RepoIDs))
	seen := make(map[string]struct{}, len(req.RepoIDs))
	for _, selector := range req.RepoIDs {
		repoID, err := h.resolveRepositorySelectorForAccess(ctx, selector, access)
		if err != nil {
			return contentSearchRequest{}, err
		}
		if repoID == "" {
			continue
		}
		if _, ok := seen[repoID]; ok {
			continue
		}
		seen[repoID] = struct{}{}
		resolved = append(resolved, repoID)
	}
	if len(resolved) == 0 && access.Scoped() {
		req.RepoIDs = access.RepositorySearchIDs()
		return req, nil
	}
	req.RepoIDs = resolved
	return req, nil
}

func (h *ContentHandler) searchFilesByScope(ctx context.Context, req contentSearchRequest) ([]querycontract.FileContent, bool, error) {
	// The whole body is the request's Postgres phase: every store call
	// below reads the content store, and the paging trim is in-handler
	// shaping of those rows. Mirrors searchEntitiesByScope so the file route
	// carries the same ObservePG clock.
	pgStart := time.Now()
	defer func() { querycontract.ObservePG(ctx, time.Since(pgStart)) }()
	if querycontract.RepositoryAccessFilterFromContext(ctx).Empty() {
		return []querycontract.FileContent{}, false, nil
	}
	if searcher, ok := h.Content.(querycontract.PagedContentSearcher); ok {
		results, err := searcher.SearchFiles(ctx, req.repoID(), req.explicitRepoIDs(), req.pattern(), req.limit()+1, req.offset())
		if err != nil {
			return nil, false, err
		}
		return trimFileContentSearchPage(results, req.limit()), len(results) > req.limit(), nil
	}
	if req.offset() > 0 {
		return nil, false, errUnsupportedPagedFileSearch
	}
	probeLimit := req.limit() + 1
	if repoID := req.repoID(); repoID != "" {
		results, err := h.Content.SearchFileContent(ctx, repoID, req.pattern(), probeLimit)
		return trimFileContentSearchPage(results, req.limit()), len(results) > req.limit(), err
	}
	if repoIDs := req.explicitRepoIDs(); len(repoIDs) > 0 {
		results := make([]querycontract.FileContent, 0, probeLimit)
		for _, repoID := range repoIDs {
			remaining := probeLimit - len(results)
			if remaining <= 0 {
				break
			}
			rows, err := h.Content.SearchFileContent(ctx, repoID, req.pattern(), remaining)
			if err != nil {
				return nil, false, err
			}
			results = append(results, rows...)
		}
		return trimFileContentSearchPage(results, req.limit()), len(results) > req.limit(), nil
	}
	results, err := h.Content.SearchFileContentAnyRepo(ctx, req.pattern(), probeLimit)
	return trimFileContentSearchPage(results, req.limit()), len(results) > req.limit(), err
}

func (h *ContentHandler) searchEntitiesByScope(ctx context.Context, req contentSearchRequest) ([]querycontract.EntityContent, bool, error) {
	// The whole body is the request's Postgres phase: every store call
	// below reads the content store, and the paging trim is in-handler
	// shaping of those rows.
	pgStart := time.Now()
	defer func() { querycontract.ObservePG(ctx, time.Since(pgStart)) }()
	if querycontract.RepositoryAccessFilterFromContext(ctx).Empty() {
		return []querycontract.EntityContent{}, false, nil
	}
	if searcher, ok := h.Content.(querycontract.PagedContentSearcher); ok {
		results, err := searcher.SearchEntities(ctx, req.repoID(), req.explicitRepoIDs(), req.pattern(), req.limit()+1, req.offset())
		if err != nil {
			return nil, false, err
		}
		return trimEntityContentSearchPage(results, req.limit()), len(results) > req.limit(), nil
	}
	if req.offset() > 0 {
		return nil, false, errUnsupportedPagedEntitySearch
	}
	probeLimit := req.limit() + 1
	if repoID := req.repoID(); repoID != "" {
		results, err := h.Content.SearchEntityContent(ctx, repoID, req.pattern(), probeLimit)
		return trimEntityContentSearchPage(results, req.limit()), len(results) > req.limit(), err
	}
	if repoIDs := req.explicitRepoIDs(); len(repoIDs) > 0 {
		results := make([]querycontract.EntityContent, 0, probeLimit)
		for _, repoID := range repoIDs {
			remaining := probeLimit - len(results)
			if remaining <= 0 {
				break
			}
			rows, err := h.Content.SearchEntityContent(ctx, repoID, req.pattern(), remaining)
			if err != nil {
				return nil, false, err
			}
			results = append(results, rows...)
		}
		return trimEntityContentSearchPage(results, req.limit()), len(results) > req.limit(), nil
	}
	results, err := h.Content.SearchEntityContentAnyRepo(ctx, req.pattern(), probeLimit)
	return trimEntityContentSearchPage(results, req.limit()), len(results) > req.limit(), err
}
