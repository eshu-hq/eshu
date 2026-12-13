// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fields

import (
	"maps"
	"strings"
)

// collectionKeys are the top-level data keys that hold a response's rows.
var collectionKeys = map[string]bool{
	"advisories": true, "alerts": true, "attachments": true, "buckets": true, "candidates": true,
	"capabilities": true, "chains": true, "checks": true, "collectors": true, "components": true,
	"consumers": true, "correlations": true, "dashboards": true, "decisions": true,
	"dependencies": true, "deployments": true, "drift_findings": true, "edges": true,
	"endpoints": true, "entries": true, "events": true, "extensions": true, "facts": true,
	"findings": true, "groups": true, "hints": true, "identities": true, "images": true,
	"incidents": true, "invitations": true, "items": true, "matches": true, "modules": true,
	"observations": true, "owners": true, "packages": true, "packets": true, "paths": true,
	"playbooks": true, "policies": true, "providers": true, "reconciliations": true,
	"records": true, "repositories": true, "resources": true, "results": true, "roles": true,
	"rules": true, "runs": true, "schedules": true, "scopes": true, "services": true,
	"sessions": true, "signals": true, "tags": true, "tokens": true, "versions": true,
	"work_items": true, "workflows": true,
}

// controlKeys carry pagination, truncation, and continuation state. Projection
// always keeps them.
var controlKeys = map[string]bool{
	"budget_page": true, "count": true, "coverage": true, "deadline_truncated": true,
	"hints": true, "limit": true, "next_cursor": true, "next_offset": true, "offset": true,
	"pagination": true, "partial": true, "rank_walk": true, "response_hints": true,
	"result_limits": true, "total": true, "total_count": true, "truncated": true,
}

// rowMarkers are row keys the MCP response budget and the clip reporting read,
// so a projected row keeps them.
var rowMarkers = []string{"page_position", "source_cache_clipped", "docstring_clipped"}

// IsCollectionKey reports whether key is a top-level data key that holds rows.
func IsCollectionKey(key string) bool { return collectionKeys[key] }

// Project returns data restricted to s. It returns data unchanged when s is
// empty and never mutates data. data is a decoded JSON value.
func (s Set) Project(data any) any {
	if s.Empty() {
		return data
	}
	switch value := data.(type) {
	case []any:
		return projectRows(value, s.root, nil)
	case map[string]any:
		return s.projectObject(value)
	default:
		return data
	}
}

// projectObject projects the rows of data's collections and keeps everything
// else. Without rows, or when the requested roots name only the response
// object, it selects top-level keys instead. A selection that matches nothing
// in a rowless response leaves data unchanged, so rows held under a key this
// package does not know are never dropped.
func (s Set) projectObject(data map[string]any) map[string]any {
	rows := collections(data)
	nested := bucketCollections(data)
	var lists [][]any
	for _, key := range rows {
		lists = append(lists, data[key].([]any))
	}
	for _, members := range nested {
		lists = append(lists, members...)
	}
	if len(lists) == 0 || s.namesOnlyTopLevel(data, lists) {
		return s.selectTopLevel(data)
	}
	keep := rowMarkers
	if _, walk := data["rank_walk"]; walk {
		// The rank walk re-mints its cursor from the kept rows' entity_id.
		keep = append([]string{"entity_id"}, rowMarkers...)
	}
	out := maps.Clone(data)
	for _, key := range rows {
		out[key] = projectRows(data[key].([]any), s.root, keep)
	}
	for key := range nested {
		bucket := maps.Clone(data[key].(map[string]any))
		for name, value := range bucket {
			if list, ok := value.([]any); ok && objectRows(list) {
				bucket[name] = projectRows(list, s.root, keep)
			}
		}
		out[key] = bucket
	}
	return out
}

func (s Set) selectTopLevel(data map[string]any) map[string]any {
	out := map[string]any{}
	matched := false
	buckets := bucketCollections(data)
	for key, value := range data {
		if controlKeys[key] {
			out[key] = value
			continue
		}
		if child, requested := s.root[key]; requested {
			if projected, ok := project(value, child); ok {
				out[key] = projected
				matched = true
				continue
			}
		}
		// An empty collection says "no rows"; dropping it would hide that.
		if emptyCollection(key, value, buckets) {
			out[key] = value
		}
	}
	if !matched {
		return data
	}
	return out
}

// emptyCollection reports whether value is a collection holding no rows.
func emptyCollection(key string, value any, buckets map[string][][]any) bool {
	if list, ok := value.([]any); ok {
		return collectionKeys[key] && len(list) == 0
	}
	lists, ok := buckets[key]
	for _, list := range lists {
		if len(list) > 0 {
			return false
		}
	}
	return ok
}

// bucketCollections returns, per top-level "buckets" or "*_buckets" object,
// the row lists it holds.
func bucketCollections(data map[string]any) map[string][][]any {
	out := map[string][][]any{}
	for key, value := range data {
		bucket, ok := value.(map[string]any)
		if !ok || key != "buckets" && !strings.HasSuffix(key, "_buckets") {
			continue
		}
		for _, member := range bucket {
			if list, ok := member.([]any); ok && objectRows(list) {
				out[key] = append(out[key], list)
			}
		}
	}
	return out
}

// collections returns the keys of data that hold rows. "hints" counts only
// when no other collection does, because elsewhere it carries response advice.
func collections(data map[string]any) []string {
	var keys []string
	for key, value := range data {
		if !collectionKeys[key] || controlKeys[key] && key != "hints" {
			continue
		}
		if list, ok := value.([]any); ok && key != "hints" && objectRows(list) {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		if list, ok := data["hints"].([]any); ok && len(list) > 0 && objectRows(list) {
			return []string{"hints"}
		}
	}
	return keys
}

func objectRows(list []any) bool {
	for _, item := range list {
		if _, ok := item.(map[string]any); !ok {
			return false
		}
	}
	return true
}

// namesOnlyTopLevel reports whether every requested root that is not a control
// key names a top-level key and none appears in a row, so the caller meant the
// response object rather than its rows. A root found in neither place may be a
// row field these rows omit, so it keeps the rows.
func (s Set) namesOnlyTopLevel(data map[string]any, lists [][]any) bool {
	top := false
	for name := range s.root {
		for _, list := range lists {
			for _, item := range list {
				if _, ok := item.(map[string]any)[name]; ok {
					return false
				}
			}
		}
		if controlKeys[name] {
			continue
		}
		if _, ok := data[name]; !ok {
			return false
		}
		top = true
	}
	return top
}

func projectRows(rows []any, root tree, keep []string) []any {
	out := make([]any, len(rows))
	for index, row := range rows {
		fields, ok := row.(map[string]any)
		if !ok {
			out[index] = row
			continue
		}
		projected := projectMap(fields, root)
		for _, marker := range keep {
			if value, present := fields[marker]; present {
				projected[marker] = value
			}
		}
		out[index] = projected
	}
	return out
}

func projectMap(value map[string]any, node tree) map[string]any {
	out := make(map[string]any, len(node))
	for name, child := range node {
		if raw, present := value[name]; present {
			if projected, ok := project(raw, child); ok {
				out[name] = projected
			}
		}
	}
	return out
}

// project applies node below one value. It reports false when nothing below
// value matches, so the caller omits the key instead of sending an empty one.
func project(value any, node tree) (any, bool) {
	if node == nil {
		return value, true
	}
	switch typed := value.(type) {
	case map[string]any:
		out := projectMap(typed, node)
		return out, len(out) > 0
	case []any:
		// An empty source list stays. In a partly matched list an unmatched
		// object keeps its place as {}, so the list length stays true.
		out := make([]any, 0, len(typed))
		matched := len(typed) == 0
		for _, item := range typed {
			if projected, ok := project(item, node); ok {
				out, matched = append(out, projected), true
			} else if _, object := item.(map[string]any); object {
				out = append(out, map[string]any{})
			}
		}
		return out, matched
	default:
		return nil, false
	}
}
