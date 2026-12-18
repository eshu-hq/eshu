// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentread

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// contentSearchRequest is the decoded body of the two content search routes.
type contentSearchRequest struct {
	RepoID  string   `json:"repo_id"`
	RepoIDs []string `json:"repo_ids"`
	Query   string   `json:"query"`
	Pattern string   `json:"pattern"`
	Limit   int      `json:"limit"`
	Offset  int      `json:"offset"`
	// BudgetMS overrides the configured budget for an unscoped file search.
	// Raw bytes distinguish omission from explicit null or zero.
	BudgetMS json.RawMessage `json:"budget_ms,omitempty"`
	// Cursor resumes an unscoped search strictly after the named key. It
	// is the cursor a partial result returned (#7730) and is refused on every
	// other search shape.
	Cursor *querycontract.SearchCursor `json:"cursor,omitempty"`
	// RankCursor opens ("start") or resumes a relevance walk over the first
	// rank.WindowSize lexical rows (#7746). Empty means offset paging.
	RankCursor string `json:"rank_cursor,omitempty"`
	// GroupBy aggregates matching file counts per bucket (currently "repo_id").
	GroupBy string `json:"group_by,omitempty"`
	// Order selects "ordered" (default key-ordered) or "unordered" (trigram fast path).
	Order string `json:"order,omitempty"`
	// IncludeLockfiles opts back into lockfile rows (and oversized blobs on
	// the file fast paths) that unscoped searches exclude by default
	// (#12975). A pointer distinguishes an explicit false from omission.
	IncludeLockfiles *bool `json:"include_lockfiles,omitempty"`
	// Language keeps only files whose stored language equals it (#12975).
	Language string `json:"language,omitempty"`
	// PathPrefix keeps only files whose relative_path starts with it (#12975).
	PathPrefix string `json:"path_prefix,omitempty"`
}

// includeLockfiles reports the explicit lockfile opt-in; omitted means false.
func (req contentSearchRequest) includeLockfiles() bool {
	return req.IncludeLockfiles != nil && *req.IncludeLockfiles
}

// language returns the trimmed language filter.
func (req contentSearchRequest) language() string { return strings.TrimSpace(req.Language) }

// pathPrefix returns the trimmed path-prefix filter.
func (req contentSearchRequest) pathPrefix() string { return strings.TrimSpace(req.PathPrefix) }

const (
	contentSearchGroupByRepoID  = "repo_id"
	contentSearchOrderOrdered   = "ordered"
	contentSearchOrderUnordered = "unordered"
)

func readContentSearchRequest(r *http.Request) (contentSearchRequest, error) {
	var req contentSearchRequest
	if err := querycontract.ReadJSONPositiveLimit(r, &req); err != nil {
		return contentSearchRequest{}, err
	}
	return req, nil
}

func (req contentSearchRequest) validate() error {
	if req.pattern() == "" {
		return errors.New("query is required")
	}
	if req.Limit < 0 {
		return errors.New("limit must be >= 1")
	}
	if req.Offset > ContentSearchMaxOffset {
		return fmt.Errorf("offset exceeds maximum of %d", ContentSearchMaxOffset)
	}
	return nil
}

func (req contentSearchRequest) order() string {
	if req.Order != "" {
		return req.Order
	}
	return contentSearchOrderOrdered
}

func (req contentSearchRequest) validateFileSearch() error {
	if req.GroupBy != "" && req.GroupBy != contentSearchGroupByRepoID {
		return errors.New(`group_by must be "repo_id"`)
	}
	if req.Order != "" && req.Order != contentSearchOrderOrdered && req.Order != contentSearchOrderUnordered {
		return errors.New(`order must be "ordered" or "unordered"`)
	}
	if req.GroupBy == contentSearchGroupByRepoID {
		if req.Cursor != nil {
			return errors.New("group_by and cursor cannot be used together")
		}
		if req.order() == contentSearchOrderUnordered {
			return errors.New(`group_by and order="unordered" cannot be used together`)
		}
	}
	if req.order() == contentSearchOrderUnordered {
		if req.Cursor != nil {
			return errors.New(`order="unordered" and cursor cannot be used together`)
		}
		if req.Offset > 0 {
			return errors.New(`order="unordered" and offset > 0 cannot be used together`)
		}
	}
	return nil
}

func (req contentSearchRequest) validateEntitySearchOptions() error {
	if req.GroupBy != "" {
		return errors.New("group_by is only supported on file content search")
	}
	if req.Language != "" || req.PathPrefix != "" {
		return errors.New("language and path_prefix are only supported on file content search")
	}
	if req.Order != "" && req.Order != contentSearchOrderOrdered && req.Order != contentSearchOrderUnordered {
		return errors.New(`order must be "ordered" or "unordered"`)
	}
	if req.order() == contentSearchOrderUnordered {
		if req.Cursor != nil {
			return errors.New(`order="unordered" and cursor cannot be used together`)
		}
		if req.Offset > 0 {
			return errors.New(`order="unordered" and offset > 0 cannot be used together`)
		}
		if req.RankCursor != "" {
			return errors.New(`order="unordered" and rank_cursor cannot be used together`)
		}
	}
	return nil
}

// fileCursorError refuses a cursor that names an entity on the file route.
// A zero cursor names no key and starts at the first row, so it is accepted.
func (req contentSearchRequest) fileCursorError() error {
	if c := req.cursor(); c.StartLine != 0 || c.EntityID != "" {
		return errFileCursorNamesEntity
	}
	return nil
}

// entityCursorError refuses a non-zero cursor without entity_id on the entity
// route. A zero cursor names no key and starts at the first row, so it is
// accepted.
func (req contentSearchRequest) entityCursorError() error {
	if c := req.cursor(); !c.IsZero() && c.EntityID == "" {
		return errEntityCursorNeedsEntityID
	}
	return nil
}

// cursor returns the resume key, or the zero cursor when the request has none.
func (req contentSearchRequest) cursor() querycontract.SearchCursor {
	if req.Cursor == nil {
		return querycontract.SearchCursor{}
	}
	return *req.Cursor
}

func (req contentSearchRequest) repoID() string {
	if req.RepoID != "" {
		return req.RepoID
	}
	if len(req.RepoIDs) == 1 {
		return req.RepoIDs[0]
	}
	return ""
}

func (req contentSearchRequest) pattern() string {
	if req.Query != "" {
		return req.Query
	}
	return req.Pattern
}

func (req contentSearchRequest) limit() int {
	if req.Limit <= 0 {
		return ContentSearchDefaultLimit
	}
	if req.Limit > ContentSearchMaxLimit {
		return ContentSearchMaxLimit
	}
	return req.Limit
}

func (req contentSearchRequest) offset() int {
	if req.Offset < 0 {
		return 0
	}
	return req.Offset
}

func (req contentSearchRequest) cleanSelectors() contentSearchRequest {
	req.RepoID = strings.TrimSpace(req.RepoID)
	if len(req.RepoIDs) == 0 {
		return req
	}
	cleaned := make([]string, 0, len(req.RepoIDs))
	for _, selector := range req.RepoIDs {
		if selector = strings.TrimSpace(selector); selector != "" {
			cleaned = append(cleaned, selector)
		}
	}
	req.RepoIDs = cleaned
	return req
}

func (req contentSearchRequest) explicitRepoIDs() []string {
	if req.RepoID != "" {
		return nil
	}

	repoIDs := make([]string, 0, len(req.RepoIDs))
	seen := make(map[string]struct{}, len(req.RepoIDs))
	for _, repoID := range req.RepoIDs {
		if repoID == "" {
			continue
		}
		if _, ok := seen[repoID]; ok {
			continue
		}
		seen[repoID] = struct{}{}
		repoIDs = append(repoIDs, repoID)
	}
	return repoIDs
}

func contentSearchResponse(results any, req contentSearchRequest, truncated bool) map[string]any {
	count := 0
	switch typed := results.(type) {
	case []querycontract.FileContent:
		count = len(typed)
	case []querycontract.EntityContent:
		count = len(typed)
	case []querycontract.RepoContentMatchGroup:
		count = len(typed)
	case []map[string]any:
		count = len(typed)
	}
	limit := req.limit()
	offset := req.offset()
	pageMeta := pagination.OffsetLowerBound(count, limit, offset, truncated, "")
	var nextOffset any
	if truncated && count > 0 && offset+count <= ContentSearchMaxOffset {
		nextOffset = offset + count
	} else if offset+count > ContentSearchMaxOffset {
		pageMeta.NextArgs = nil
	}
	return map[string]any{
		"results":        results,
		"count":          count,
		"limit":          limit,
		"offset":         offset,
		"next_offset":    nextOffset,
		"pagination":     pageMeta,
		"truncated":      truncated,
		"source_backend": "postgres_content_store",
	}
}

func trimFileContentSearchPage(results []querycontract.FileContent, limit int) []querycontract.FileContent {
	if len(results) <= limit {
		return results
	}
	return results[:limit]
}

func trimEntityContentSearchPage(results []querycontract.EntityContent, limit int) []querycontract.EntityContent {
	if len(results) <= limit {
		return results
	}
	return results[:limit]
}
