// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// Paging bounds for GET /api/v0/repositories/{repo_id}/tree.
const (
	// TreePageDefaultLimit is the default page size when a caller omits limit.
	TreePageDefaultLimit = 200
	// TreePageMaxLimit is the maximum page size accepted for a repository tree page.
	TreePageMaxLimit = 1000
	// TreePageCursorVersion is the only repository-tree cursor payload version accepted.
	TreePageCursorVersion = 1
)

// TreePageCursor is the forward-only keyset cursor for the sorted repository
// tree entry stream (directories first, then files, each ordered by path).
type TreePageCursor struct {
	Version int    `json:"v"`
	RepoID  string `json:"repo"`
	Type    string `json:"t"` // "dir" or "file"
	Path    string `json:"p"`
}

// EncodeRepositoryTreePageCursor renders one tree entry's (type, path) sort key
// as an opaque forward-only page token scoped to repoID.
func EncodeRepositoryTreePageCursor(repoID string, entry map[string]any) string {
	cursor := TreePageCursor{
		Version: TreePageCursorVersion,
		RepoID:  repoID,
		Type:    querycontract.StringVal(entry, "type"),
		Path:    querycontract.StringVal(entry, "path"),
	}
	raw, _ := json.Marshal(cursor)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// DecodeRepositoryTreePageCursor validates and decodes an opaque cursor
// produced by EncodeRepositoryTreePageCursor. Malformed base64/JSON, unknown
// version or entry type, empty path, or a cross-repository cursor returns an
// error so the handler can answer 400.
func DecodeRepositoryTreePageCursor(raw, repoID string) (TreePageCursor, error) {
	var cursor TreePageCursor
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return cursor, fmt.Errorf("invalid cursor encoding: %w", err)
	}
	if err := json.Unmarshal(decoded, &cursor); err != nil {
		return cursor, fmt.Errorf("invalid cursor payload: %w", err)
	}
	if cursor.Version != TreePageCursorVersion {
		return cursor, fmt.Errorf("unsupported cursor version %d", cursor.Version)
	}
	if cursor.Type != "dir" && cursor.Type != "file" {
		return cursor, fmt.Errorf("unsupported cursor type %q", cursor.Type)
	}
	if cursor.Path == "" {
		return cursor, fmt.Errorf("cursor path is required")
	}
	if cursor.RepoID != repoID {
		return cursor, fmt.Errorf("cursor repo mismatch")
	}
	return cursor, nil
}

// TreeEntryKeyLess reports whether key a sorts strictly before key b under the
// repository tree ordering: directories before files, then path ascending.
func TreeEntryKeyLess(a, b TreePageCursor) bool {
	aDir := a.Type == "dir"
	bDir := b.Type == "dir"
	if aDir != bDir {
		return aDir
	}
	return a.Path < b.Path
}

// TreePageWindow returns the bounded page of sorted tree entries strictly after
// cursor (or from the start when cursor is nil). pageTruncated is true when
// more entries exist past window, and nextCursor carries the last returned
// entry's keyset cursor when pageTruncated is true.
func TreePageWindow(repoID string, entries []map[string]any, cursor *TreePageCursor, limit int) (window []map[string]any, pageTruncated bool, nextCursor string) {
	start := 0
	if cursor != nil {
		for start < len(entries) {
			entryKey := TreePageCursor{
				Type: querycontract.StringVal(entries[start], "type"),
				Path: querycontract.StringVal(entries[start], "path"),
			}
			if TreeEntryKeyLess(*cursor, entryKey) {
				break
			}
			start++
		}
	}
	after := entries[start:]
	if len(after) > limit {
		window = after[:limit]
		return window, true, EncodeRepositoryTreePageCursor(repoID, window[len(window)-1])
	}
	if after == nil {
		return []map[string]any{}, false, ""
	}
	return after, false, ""
}
