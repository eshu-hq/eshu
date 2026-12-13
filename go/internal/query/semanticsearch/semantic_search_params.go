// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package semanticsearch

import (
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/searchbench"
	"github.com/eshu-hq/eshu/go/internal/searchdocs"
	"github.com/eshu-hq/eshu/go/internal/searchretrieval"
)

// semanticSearchLanguages parses and normalises a raw languages slice from the
// request. Each value is lowercased and trimmed; empty entries are dropped. No
// registry validation is performed: the index is the source of truth for which
// language values exist. An unmatched language simply produces an empty result
// set instead of an error, keeping the filter open to content-store-derived
// labels that are not in the parser registry.
//
// An empty input returns a nil slice meaning "no language filter".
func semanticSearchLanguages(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	langs := make([]string, 0, len(raw))
	for _, value := range raw {
		lang := strings.ToLower(strings.TrimSpace(value))
		if lang == "" {
			continue
		}
		langs = append(langs, lang)
	}
	return langs
}

func normalizeSemanticSearchRequest(req semanticSearchRequest) semanticSearchRequest {
	req.RepoID = strings.TrimSpace(req.RepoID)
	req.Query = strings.TrimSpace(req.Query)
	req.Mode = strings.TrimSpace(req.Mode)
	req.ServiceID = strings.TrimSpace(req.ServiceID)
	req.WorkloadID = strings.TrimSpace(req.WorkloadID)
	req.Environment = strings.TrimSpace(req.Environment)
	for i, kind := range req.SourceKinds {
		req.SourceKinds[i] = strings.TrimSpace(kind)
	}
	for i, lang := range req.Languages {
		req.Languages[i] = strings.TrimSpace(lang)
	}
	return req
}

// semanticSearchRankedWindow is the deepest ranked row an offset page can
// reach. It equals the retrieval limit cap: a page at offset retrieves the
// offset+limit prefix of one ranking and serves its tail, so no page can see
// past this window.
const semanticSearchRankedWindow = 100

// semanticSearchMaxOffset is the largest offset that can still return a row
// inside the ranked window.
const semanticSearchMaxOffset = semanticSearchRankedWindow - 1

func semanticSearchRetrievalRequest(body semanticSearchRequest) (searchretrieval.Request, error) {
	if body.RepoID == "" {
		return searchretrieval.Request{}, fmt.Errorf("repo_id is required")
	}
	if body.Offset < 0 {
		return searchretrieval.Request{}, fmt.Errorf("offset must be >= 0")
	}
	if body.Offset > semanticSearchMaxOffset {
		return searchretrieval.Request{}, fmt.Errorf("offset must be <= %d", semanticSearchMaxOffset)
	}
	if body.Offset > 0 && body.Rerank {
		// Reranking reorders the retrieved window, so a deeper window would
		// reorder rows an earlier page already served.
		return searchretrieval.Request{}, fmt.Errorf("offset paging is not supported with rerank")
	}
	window := body.Limit
	if body.Offset > 0 && body.Limit > 0 && body.Limit <= semanticSearchRankedWindow {
		window = min(body.Offset+body.Limit, semanticSearchRankedWindow)
	}
	req := searchretrieval.Request{
		Query: body.Query,
		Scope: searchretrieval.Scope{
			ServiceID:   body.ServiceID,
			WorkloadID:  body.WorkloadID,
			RepoID:      body.RepoID,
			Environment: body.Environment,
		},
		Mode:    searchbench.Mode(body.Mode),
		Limit:   window,
		Timeout: time.Duration(body.TimeoutMS) * time.Millisecond,
	}
	if err := searchretrieval.ValidateRequest(req); err != nil {
		return searchretrieval.Request{}, err
	}
	return req, nil
}

func semanticSearchSourceKinds(raw []string) ([]searchdocs.SourceKind, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	kinds := make([]searchdocs.SourceKind, 0, len(raw))
	for _, value := range raw {
		switch kind := searchdocs.SourceKind(strings.TrimSpace(value)); kind {
		case searchdocs.SourceKindCodeEntity,
			searchdocs.SourceKindRepositoryFile,
			searchdocs.SourceKindRuntimeSummary,
			searchdocs.SourceKindSemanticContext:
			kinds = append(kinds, kind)
		case "":
			continue
		default:
			return nil, fmt.Errorf("source_kinds contains unsupported value %q", value)
		}
	}
	return kinds, nil
}

func emptySemanticSearchResponse(req searchretrieval.Request, body semanticSearchRequest) semanticSearchResponse {
	return semanticSearchResponse{
		Query:          req.Query,
		RepoID:         req.Scope.RepoID,
		Anchor:         req.Scope.Anchor(),
		Mode:           req.Mode,
		SearchMode:     string(req.Mode),
		Limit:          body.Limit,
		Offset:         body.Offset,
		NextOffset:     nil,
		Pagination:     pagination.OffsetLowerBound(0, body.Limit, body.Offset, false, ""),
		TimeoutMS:      int(req.Timeout / time.Millisecond),
		Results:        []semanticSearchResult{},
		CorpusLimit:    0,
		Truncated:      false,
		RetrievalState: defaultSemanticSearchRetrievalState(req.Mode),
		// Both early paths (no grant at all, no resolved scope) answer
		// before any corpus is read, so the resolved corpus holds no
		// documents. Deriving from zero keeps the field consistent with
		// the retrieval path, and every caller without a grant gets the
		// identical shape, so the field is never an oracle.
		CorpusState: semanticSearchCorpusState(0, false, 0),
		Facets:      semanticSearchFacets{Languages: map[string]int{}},
	}
}
