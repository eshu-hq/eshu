// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentread

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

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
