// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentread

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/search/unscoped"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

// errCursorNeedsUnscopedSearch rejects a resume cursor on any search the
// bounded walk does not serve, so a client never believes a cursor was honored.
var errCursorNeedsUnscopedSearch = errors.New("cursor is only supported by a search with no repository filter")

var errBudgetNeedsUnscopedSearch = errors.New("budget_ms is only supported by a search with no repository filter")

// applyFileLockfileOmission discloses the default source-only exclusion of
// the file fast paths (#12975) in truth.omissions.
func applyFileLockfileOmission(truth *querycontract.TruthEnvelope, req contentSearchRequest) {
	if req.includeLockfiles() {
		return
	}
	truth.Omissions = append(truth.Omissions, querycontract.TruthOmission{
		Section: "results",
		Detail:  "lockfiles (package-lock.json, yarn.lock, pnpm-lock.yaml, composer.lock, Cargo.lock, poetry.lock, Gemfile.lock) and files over 262144 bytes excluded by default; pass include_lockfiles=true to search them",
	})
}

// applyEntityLockfileOmission discloses the default lockfile-row exclusion
// of unscoped entity search (#12975) in truth.omissions.
func applyEntityLockfileOmission(truth *querycontract.TruthEnvelope, req contentSearchRequest) {
	if req.includeLockfiles() {
		return
	}
	truth.Omissions = append(truth.Omissions, querycontract.TruthOmission{
		Section: "results",
		Detail:  "lockfile entity rows (metadata lockfile=true, e.g. package-lock.json variables) excluded by default; pass include_lockfiles=true to search them",
	})
}

func (req contentSearchRequest) fileBudgetMS() (int, error) {
	if len(req.BudgetMS) == 0 {
		return 0, nil
	}
	ms, err := strconv.Atoi(string(req.BudgetMS))
	if err != nil {
		return 0, errors.New("budget_ms must be an integer between 100 and 10000")
	}
	if ms < int(unscoped.MinBudget.Milliseconds()) || ms > int(unscoped.MaxBudget.Milliseconds()) {
		return 0, errors.New("budget_ms must be between 100 and 10000")
	}
	return ms, nil
}

// errFileCursorNamesEntity rejects a cursor that names an entity (start_line
// or entity_id) on the file route. The file walk binds only repo_id and
// relative_path, so honoring it would silently resume from the whole file.
var errFileCursorNamesEntity = errors.New("cursor: a file search resumes from repo_id and relative_path only; start_line and entity_id belong to an entity search cursor")

// errEntityCursorNeedsEntityID rejects a cursor without entity_id on the
// entity route. Several entities share one file, so resuming after the file
// key alone would skip the rest of that file's entities.
var errEntityCursorNeedsEntityID = errors.New("cursor: an entity search cursor needs entity_id; a file search cursor cannot resume an entity search")

// trySearchFilesFastPathOrUnscoped dispatches grouped, unordered, or
// bounded-unscoped file searches, returning true if the request was answered.
func (h *ContentHandler) trySearchFilesFastPathOrUnscoped(w http.ResponseWriter, r *http.Request, req contentSearchRequest) bool {
	if req.GroupBy == contentSearchGroupByRepoID {
		h.searchFilesGrouped(w, r, req)
		return true
	}
	if req.order() == contentSearchOrderUnordered && req.repoID() == "" && len(req.explicitRepoIDs()) == 0 {
		if searcher, ok := h.Content.(querycontract.UnorderedFileSearcher); ok {
			h.searchFilesUnordered(w, r, req, searcher)
			return true
		}
	}
	if searcher, ok := h.unscopedFileSearcher(req); ok {
		h.searchFilesUnscoped(w, r, req, searcher)
		return true
	}
	return false
}

// unscopedFileSearcher returns the bounded unscoped seam when the request
// carries no repository filter (explicit or injected from a scoped token's
// grant) and the store implements it.
func (h *ContentHandler) unscopedFileSearcher(req contentSearchRequest) (querycontract.UnscopedFileSearcher, bool) {
	if req.repoID() != "" || len(req.explicitRepoIDs()) > 0 {
		return nil, false
	}
	searcher, ok := h.Content.(querycontract.UnscopedFileSearcher)
	return searcher, ok
}

const unorderedEarlyStopReason = "resolved from bounded unordered trigram file content search; stopped at limit before exhausting matching documents; row order is unspecified and not cursor-resumable"

// searchFilesUnscoped answers a file search that has no repository filter from
// the bounded walk (#7730). A page the budget cut short is HTTP 200 with
// truncated=true, data.partial, and truth level partial: it is never an error
// and never reads as complete.
func (h *ContentHandler) searchFilesUnscoped(
	w http.ResponseWriter,
	r *http.Request,
	req contentSearchRequest,
	searcher querycontract.UnscopedFileSearcher,
) {
	ctx := r.Context()
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() || access.Scoped() {
		truth := querycontract.BuildTruthEnvelope(h.profile(), "code_search.content_search", querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		querycontract.WriteSuccess(w, r, http.StatusOK, contentSearchResponse([]querycontract.FileContent{}, req, false), truth)
		return
	}
	cursor := req.cursor()
	budgetMS, _ := req.fileBudgetMS() // searchFiles validated the value before routing.
	pgStart := time.Now()
	page, err := searcher.SearchFilesUnscoped(ctx, req.pattern(), req.limit(), req.offset(), cursor.RepoID, cursor.RelativePath, budgetMS, req.language(), req.pathPrefix())
	querycontract.ObservePG(ctx, time.Since(pgStart))
	if err != nil {
		h.writeFileSearchError(w, r, err)
		return
	}
	h.writeUnscopedFileSearchPage(w, r, req, page, h.fileSearchTruth(), false)
}

func (h *ContentHandler) searchFilesUnordered(
	w http.ResponseWriter,
	r *http.Request,
	req contentSearchRequest,
	searcher querycontract.UnorderedFileSearcher,
) {
	ctx := r.Context()
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() || access.Scoped() {
		truth := querycontract.BuildTruthEnvelope(h.profile(), "code_search.content_search", querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		querycontract.WriteSuccess(w, r, http.StatusOK, contentSearchResponse([]querycontract.FileContent{}, req, false), truth)
		return
	}
	budgetMS, _ := req.fileBudgetMS()
	pgStart := time.Now()
	page, err := searcher.SearchFilesUnordered(ctx, req.pattern(), req.limit(), budgetMS, req.includeLockfiles(), req.language(), req.pathPrefix())
	querycontract.ObservePG(ctx, time.Since(pgStart))
	if err != nil {
		h.writeFileSearchError(w, r, err)
		return
	}
	h.writeUnscopedFileSearchPage(w, r, req, page, h.unorderedFileSearchTruth(), true)
}

func (h *ContentHandler) writeUnscopedFileSearchPage(
	w http.ResponseWriter,
	r *http.Request,
	req contentSearchRequest,
	page querycontract.FileSearchPage,
	truth *querycontract.TruthEnvelope,
	unordered bool,
) {
	results := h.rerankFileResults(r.Context(), req, page.Files)
	body := contentSearchResponse(results, req, page.More || page.Partial != nil)
	if unordered {
		body["order"] = contentSearchOrderUnordered
		// Only the trigram fast path excludes lockfiles; a non-trigram
		// pattern falls back to the ordered walk, which searches them, so
		// claiming an omission there would be false (#12975 P2).
		if unscoped.PatternHasTrigram(req.pattern()) {
			applyFileLockfileOmission(truth, req)
		}
		withholdContentSearchContinuation(body)
	} else {
		if req.order() == contentSearchOrderUnordered {
			body["order"] = contentSearchOrderOrdered
		}
		applyUnscopedCursorPagination(body, req, len(results), page.More, page.Partial)
	}
	// documents_not_searched rides on every answer: the rows no completed
	// statement read on a partial page, zero on an exact one (#7975). A page
	// that left any document unsearched is never exact, even without a
	// partial marker. documents_not_searched_state labels the integer
	// in-band (#10611); it is omitted only when the integer is outside the
	// documented sentinel space, which the walk never emits, so the label
	// never lies about an unknown value.
	body["documents_not_searched"] = page.DocumentsNotSearched
	if state, ok := querycontract.DocumentsNotSearchedState(page.DocumentsNotSearched); ok {
		body["documents_not_searched_state"] = state
	}
	if page.Partial != nil {
		body["partial"] = page.Partial
		truth.Level = querycontract.MinTruthLevel(truth.Level, querycontract.TruthLevelPartial)
		truth.Truncated = true
		truth.Reason = page.Partial.Reason
	}
	if page.DocumentsNotSearched != 0 {
		truth.Level = querycontract.MinTruthLevel(truth.Level, querycontract.TruthLevelPartial)
		truth.Truncated = true
		if page.Partial == nil {
			if unordered {
				truth.Reason = unorderedEarlyStopReason
			} else {
				truth.Reason = querycontract.SearchPartialCandidateBudgetExceeded
			}
		}
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, truth)
}

func (h *ContentHandler) searchFilesGrouped(w http.ResponseWriter, r *http.Request, req contentSearchRequest) {
	ctx := r.Context()
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	var repoIDs []string
	if req.RepoID != "" {
		repoIDs = []string{req.RepoID}
	} else {
		repoIDs = req.explicitRepoIDs()
	}
	if access.Empty() || (access.Scoped() && len(repoIDs) == 0) {
		truth := querycontract.BuildTruthEnvelope(h.profile(), "code_search.content_search", querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		querycontract.WriteSuccess(w, r, http.StatusOK, groupedContentSearchResponse([]querycontract.RepoContentMatchGroup{}, req, false), truth)
		return
	}
	if len(repoIDs) == 0 && !unscoped.PatternHasTrigram(req.pattern()) {
		writeInvalidArgument(w, r, `unscoped group_by="repo_id" requires a pattern with at least one 3-character alphanumeric trigram`)
		return
	}
	searcher, ok := h.Content.(querycontract.GroupedFileSearcher)
	if !ok {
		querycontract.WriteError(w, http.StatusBadRequest, errUnsupportedPagedFileSearch.Error())
		return
	}
	budgetMS, _ := req.fileBudgetMS()
	pgStart := time.Now()
	page, err := searcher.SearchFilesGrouped(ctx, repoIDs, req.pattern(), req.limit(), req.offset(), budgetMS, req.includeLockfiles(), req.language(), req.pathPrefix())
	querycontract.ObservePG(ctx, time.Since(pgStart))
	if err != nil {
		h.writeFileSearchError(w, r, err)
		return
	}
	truth := h.fileSearchTruth()
	applyFileLockfileOmission(truth, req)
	body := groupedContentSearchResponse(page.Groups, req, page.More || page.Partial != nil)
	if len(repoIDs) == 0 {
		body["documents_not_searched"] = page.DocumentsNotSearched
		if state, ok := querycontract.DocumentsNotSearchedState(page.DocumentsNotSearched); ok {
			body["documents_not_searched_state"] = state
		}
	}
	if page.Partial != nil || page.DocumentsNotSearched != 0 {
		if len(repoIDs) > 0 {
			body["documents_not_searched"] = page.DocumentsNotSearched
			if state, ok := querycontract.DocumentsNotSearchedState(page.DocumentsNotSearched); ok {
				body["documents_not_searched_state"] = state
			}
		}
		truth.Level = querycontract.MinTruthLevel(truth.Level, querycontract.TruthLevelPartial)
		truth.Truncated = true
		truth.Reason = querycontract.SearchPartialCandidateBudgetExceeded
	}
	if page.Partial != nil {
		body["partial"] = page.Partial
		truth.Reason = page.Partial.Reason
		// A budget-cut grouped page undercounts its groups and has no resume
		// cursor, so the next offset would skip groups the cut never counted.
		withholdContentSearchContinuation(body)
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, truth)
}

func groupedContentSearchResponse(groups []querycontract.RepoContentMatchGroup, req contentSearchRequest, truncated bool) map[string]any {
	if groups == nil {
		groups = []querycontract.RepoContentMatchGroup{}
	}
	// Groups page by offset like the ungrouped shapes, so the reply carries
	// the same next_offset and pagination contract.
	body := contentSearchResponse(groups, req, truncated)
	delete(body, "results")
	body["group_by"] = contentSearchGroupByRepoID
	body["groups"] = groups
	return body
}

// withholdContentSearchContinuation removes the offset continuation from a
// page whose shape refuses offset > 0 (order="unordered"); truncated and
// pagination.has_more still report that more rows exist.
func withholdContentSearchContinuation(body map[string]any) {
	body["next_offset"] = nil
	if pageMeta, ok := body["pagination"].(pagination.Metadata); ok {
		pageMeta.NextArgs = nil
		body["pagination"] = pageMeta
	}
}

// applyUnscopedCursorPagination switches an unscoped walk page to cursor-mode
// pagination when the walk is keyset-positioned: the caller resumed from a
// cursor, or the budget cut the page short. Either way a bare next_offset
// would restart the walk from the first key, so it is withheld.
//
// A budget-cut page resumes from partial.cursor with the offset not yet
// consumed, max(0, offset - rows_matched) (the SearchPartial contract). A
// resumed page that was not cut keeps the request cursor and advances the
// offset inside it. A partial page with an empty cursor completed no step, so
// it advertises no continuation; truncated still reports the rest.
func applyUnscopedCursorPagination(body map[string]any, req contentSearchRequest, returned int, more bool, partial *querycontract.SearchPartial) {
	if req.Cursor == nil && partial == nil {
		return
	}
	offset := req.offset()
	var nextArgs map[string]any
	switch {
	case partial != nil && !partial.Cursor.IsZero():
		nextArgs = map[string]any{"cursor": partial.Cursor}
		if rest := offset - partial.RowsMatched; rest > 0 {
			nextArgs["offset"] = rest
		}
	case partial == nil && more && returned > 0 && offset+returned <= ContentSearchMaxOffset:
		nextArgs = map[string]any{"cursor": *req.Cursor, "offset": offset + returned}
	}
	hasMore := more || partial != nil
	body["next_offset"] = nil
	body["pagination"] = pagination.CursorLowerBoundScan(returned, req.limit(), req.Cursor != nil, hasMore, more, nextArgs, "")
}

func writeInvalidArgument(w http.ResponseWriter, r *http.Request, message string) {
	querycontract.WriteErrorEnvelope(w, r, http.StatusBadRequest, &querycontract.ErrorEnvelope{
		Code:    querycontract.ErrorCodeInvalidArgument,
		Message: message,
	})
}

func (h *ContentHandler) fileSearchTruth() *querycontract.TruthEnvelope {
	return querycontract.BuildTruthEnvelope(h.profile(), "code_search.content_search", querycontract.TruthBasisContentIndex, "resolved from bounded file content search")
}

func (h *ContentHandler) unorderedFileSearchTruth() *querycontract.TruthEnvelope {
	return querycontract.BuildTruthEnvelope(h.profile(), "code_search.content_search", querycontract.TruthBasisContentIndex, "resolved from bounded unordered trigram file content search; row order is unspecified and not cursor-resumable")
}

// unscopedEntitySearcher returns the bounded unscoped entity seam when the
// request carries no repository filter (explicit or injected from a scoped
// token's grant) and the store implements it.
func (h *ContentHandler) unscopedEntitySearcher(req contentSearchRequest) (querycontract.UnscopedEntitySearcher, bool) {
	if req.repoID() != "" || len(req.explicitRepoIDs()) > 0 {
		return nil, false
	}
	searcher, ok := h.Content.(querycontract.UnscopedEntitySearcher)
	return searcher, ok
}

// searchEntitiesUnscoped answers an entity search that has no repository
// filter from the bounded walk (#7730). A page the budget cut short is HTTP
// 200 with truncated=true, data.partial, and truth level partial: it is never
// an error and never reads as complete.
func (h *ContentHandler) searchEntitiesUnscoped(
	w http.ResponseWriter,
	r *http.Request,
	req contentSearchRequest,
	searcher querycontract.UnscopedEntitySearcher,
) {
	ctx := r.Context()
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() || access.Scoped() {
		truth := querycontract.BuildTruthEnvelope(h.profile(), "code_search.content_search", querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		querycontract.WriteSuccess(w, r, http.StatusOK, entityContentSearchResponse([]querycontract.EntityContent{}, req, false), truth)
		return
	}
	cursor := req.cursor()
	budgetMS, _ := req.fileBudgetMS() // searchEntities validated the value before routing.
	unordered := req.order() == contentSearchOrderUnordered
	pgStart := time.Now()
	page, err := searcher.SearchEntitiesUnscoped(ctx, req.pattern(), req.limit(), req.offset(), cursor, budgetMS, req.includeLockfiles(), unordered)
	querycontract.ObservePG(ctx, time.Since(pgStart))
	if err != nil {
		h.writeEntitySearchError(w, r, err)
		return
	}

	results := h.rerankEntityResults(ctx, req, page.Entities)
	truth := h.entitySearchTruth()
	applyEntityLockfileOmission(truth, req)
	body := entityContentSearchResponse(results, req, page.More || page.Partial != nil)
	if unordered {
		body["order"] = contentSearchOrderUnordered
		withholdContentSearchContinuation(body)
	} else {
		applyUnscopedCursorPagination(body, req, len(results), page.More, page.Partial)
	}
	if page.Partial != nil {
		body["partial"] = page.Partial
		truth.Level = querycontract.MinTruthLevel(truth.Level, querycontract.TruthLevelPartial)
		truth.Truncated = true
		truth.Reason = page.Partial.Reason
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, truth)
}

func (h *ContentHandler) entitySearchTruth() *querycontract.TruthEnvelope {
	return querycontract.BuildTruthEnvelope(h.profile(), "code_search.content_search", querycontract.TruthBasisContentIndex, "resolved from bounded entity content search")
}

// writeEntitySearchError answers a failed entity search in the shared order:
// the substring-index readiness 503, the reader-fence 503, the
// unsupported-paging 400, then the fixed-message 500.
func (h *ContentHandler) writeEntitySearchError(w http.ResponseWriter, r *http.Request, err error) {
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

// writeFileSearchError answers a failed file search in the shared order: the
// substring-index readiness 503, the reader-fence 503, the unsupported-paging
// 400, then the fixed-message 500.
func (h *ContentHandler) writeFileSearchError(w http.ResponseWriter, r *http.Request, err error) {
	if querycontract.WriteContentSubstringIndexUnavailable(w, err) {
		return
	}
	if querycontract.WriteGraphReadError(w, r, err, "code_search.content_search") {
		return
	}
	if errors.Is(err, errUnsupportedPagedFileSearch) {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, contentFileSearchFailedMessage)
}
