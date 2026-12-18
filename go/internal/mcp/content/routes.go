// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contenttools

import "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"

// Route selects the internal HTTP request for a content tool without
// executing it. It reports handled only for the five tools this package
// owns: repo-relative file read, repo-relative line-range read, indexed
// file-content search, cached entity-source-snippet search, and bounded
// evidence-citation hydration. Family membership is an explicit name
// switch, never a prefix match, so a future tool spelled similarly cannot
// be silently absorbed.
//
// get_entity_content is deliberately not part of this family even though
// its registration lives beside these five in tools_content.go: its route
// selection lives in entityresolution, which shares no helper with this
// package, so moving its schema entry here would split a coherent
// registration group without moving any coupled routing.
func Route(toolName string, args routecontract.Arguments) (routecontract.Request, bool) {
	switch toolName {
	case "search_php_configuration":
		body := map[string]any{
			"directive": args.String("directive"),
			"mode":      args.String("mode"),
			"limit":     args.IntOr("limit", 50),
		}
		if repoID := args.String("repo_id"); repoID != "" {
			body["repo_id"] = repoID
		}
		if cursor := args.String("cursor"); cursor != "" {
			body["cursor"] = cursor
		}
		return routecontract.Request{Method: "POST", Path: "/api/v0/content/php-config/search", Body: body}, true
	case "get_file_content":
		body := map[string]any{
			"repo_id":       args.String("repo_id"),
			"relative_path": args.String("relative_path"),
		}
		if byteOffset, ok := args["byte_offset"]; ok {
			body["byte_offset"] = byteOffset
		}
		if maxBytes, ok := args["max_bytes"]; ok {
			body["max_bytes"] = maxBytes
		}
		return routecontract.Request{Method: "POST", Path: "/api/v0/content/files/read", Body: body}, true
	case "get_file_lines":
		// The root arm forwarded args unchanged rather than building a fresh
		// map, so the handler alone owns start_line/end_line/repo_id/
		// relative_path validation; this preserves that exact aliasing
		// behavior instead of copying it into a new map.
		return routecontract.Request{Method: "POST", Path: "/api/v0/content/files/lines", Body: map[string]any(args)}, true
	case "build_evidence_citation_packet":
		return routecontract.Request{Method: "POST", Path: "/api/v0/evidence/citations", Body: map[string]any{
			"subject":  args["subject"],
			"question": args.String("question"),
			"handles":  args["handles"],
			"limit":    args.IntOr("limit", 10),
			"offset":   args.IntOr("offset", 0),
		}}, true
	case "search_file_content":
		body := contentSearchBody(args)
		if groupBy := args.String("group_by"); groupBy != "" {
			body["group_by"] = groupBy
			if groupBy == "repo_id" {
				body["limit"] = args.IntOr("limit", 50)
			}
		}
		if order := args.String("order"); order != "" {
			body["order"] = order
		}
		if budget, ok := args["budget_ms"]; ok {
			body["budget_ms"] = budget
		}
		if _, ok := args["include_lockfiles"]; ok {
			body["include_lockfiles"] = args.BoolOr("include_lockfiles", false)
		}
		if language := args.String("language"); language != "" {
			body["language"] = language
		}
		if pathPrefix := args.String("path_prefix"); pathPrefix != "" {
			body["path_prefix"] = pathPrefix
		}
		// The resume cursor of a partial unscoped search (#7730) goes to the
		// file search; the entity search takes its own cursor below.
		if cursor, ok := args["cursor"].(map[string]any); ok && len(cursor) > 0 {
			body["cursor"] = cursor
		}
		return routecontract.Request{Method: "POST", Path: "/api/v0/content/files/search", Body: body}, true
	case "search_dockerfile_installs":
		body := map[string]any{"package": args.String("package"), "limit": args.IntOr("limit", 10)}
		if repoID := args.String("repo_id"); repoID != "" {
			body["repo_id"] = repoID
		}
		if repoIDs := args.StringSlice("repo_ids"); len(repoIDs) > 0 {
			body["repo_ids"] = repoIDs
		}
		if cursor, ok := args["cursor"].(map[string]any); ok && len(cursor) > 0 {
			body["cursor"] = cursor
		}
		return routecontract.Request{Method: "POST", Path: "/api/v0/content/dockerfile-installs/search", Body: body}, true
	case "search_entity_content":
		body := contentSearchBody(args)
		if order := args.String("order"); order != "" {
			body["order"] = order
		}
		if budget, ok := args["budget_ms"]; ok {
			body["budget_ms"] = budget
		}
		if _, ok := args["include_lockfiles"]; ok {
			body["include_lockfiles"] = args.BoolOr("include_lockfiles", false)
		}
		// The resume cursor of a partial unscoped entity search (#7730)
		// resumes after the cursor entity; refused when repo_ids is set.
		if cursor, ok := args["cursor"].(map[string]any); ok && len(cursor) > 0 {
			body["cursor"] = cursor
		}
		return routecontract.Request{Method: "POST", Path: "/api/v0/content/entities/search", Body: body}, true
	default:
		return routecontract.Request{}, false
	}
}

// contentSearchBody preserves the exact wire shape the root switch built for
// search_file_content and search_entity_content through the former root
// helper of the same name: query prefers the query argument and falls back
// to pattern when query is blank; repo scope collapses to a single repo_id
// key when zero or one repo selector is supplied and to repo_ids only when
// more than one is supplied, matching the handler's single/multi-repo
// contract. limit defaults to 10 and offset to 0. These are this selector's
// own defaults and are deliberately NOT the handler's: query/contentread/content_handler.go
// substitutes 50 for a call that bypasses this selector or supplies a
// nonpositive limit. The two are independent, so changing one does not change
// the other.
func contentSearchBody(args routecontract.Arguments) map[string]any {
	body := map[string]any{
		"query":  args.String("query"),
		"limit":  args.IntOr("limit", 10),
		"offset": args.IntOr("offset", 0),
	}
	if body["query"] == "" {
		body["query"] = args.String("pattern")
	}

	repoIDs := args.StringSlice("repo_ids")
	switch len(repoIDs) {
	case 0:
		if repoID := args.String("repo_id"); repoID != "" {
			body["repo_id"] = repoID
		}
	case 1:
		if repoID := firstString(repoIDs); repoID != "" {
			body["repo_id"] = repoID
		}
	default:
		body["repo_ids"] = repoIDs
	}
	// The #7746 relevance-walk cursor is sent only when set, so a call
	// without it keeps its exact wire body. The file route refuses it with a
	// typed 400 rather than this selector dropping it.
	if rankCursor := args.String("rank_cursor"); rankCursor != "" {
		body["rank_cursor"] = rankCursor
	}

	return body
}

// firstString mirrors the root dispatcher's helper of the same name: it
// narrows a decoded []any to its first string member, or an empty string
// when the slice is empty or the first element is not a string.
func firstString(values []any) string {
	if len(values) == 0 {
		return ""
	}
	value, _ := values[0].(string)
	return value
}
