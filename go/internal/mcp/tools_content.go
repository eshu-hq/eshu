// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

func contentTools() []ToolDefinition {
	return []ToolDefinition{
		{
			Name:        "get_file_content",
			Description: "Return bounded source for a repo-relative file using a repository selector plus relative path. Large files are windowed at max_bytes (default 65,536 bytes, max 1,048,576 bytes); pass next_byte_offset as byte_offset while truncated is true." + indexedFilesRule,
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repo_id": map[string]any{
						"type":        "string",
						"description": "Repository selector: canonical ID, name, repo slug, or indexed path",
					},
					"relative_path": map[string]any{
						"type":        "string",
						"description": "Repository-relative path to the file",
					},
					"byte_offset": map[string]any{
						"type":        "integer",
						"description": "Optional zero-based byte offset to resume reading a truncated file",
						"default":     0,
						"minimum":     0,
					},
					"max_bytes": map[string]any{
						"type":        "integer",
						"description": "Optional maximum bytes to return in one read (default 65536, max 1048576)",
						"default":     65536,
						"minimum":     1,
						"maximum":     1048576,
					},
				},
				"required": []string{"repo_id", "relative_path"},
			},
		},
		{
			Name:        "get_file_lines",
			Description: "Return a bounded line range (up to 500 lines per call) for a repo-relative file using a repository selector plus relative path. Wider ranges are clamped to 500 lines with truncated=true and next_start_line." + indexedFilesRule,
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repo_id": map[string]any{
						"type":        "string",
						"description": "Repository selector: canonical ID, name, repo slug, or indexed path",
					},
					"relative_path": map[string]any{
						"type":        "string",
						"description": "Repository-relative path to the file",
					},
					"start_line": map[string]any{
						"type":        "integer",
						"description": "Starting line number (1-indexed)",
					},
					"end_line": map[string]any{
						"type":        "integer",
						"description": "Ending line number (1-indexed)",
					},
				},
				"required":             []string{"repo_id", "relative_path", "start_line", "end_line"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "get_entity_content",
			Description: "Return bounded source for a content-bearing graph entity. source_cache is capped at 65,536 bytes (64 KiB) with source_truncated=true, source_total_bytes, and source_max_bytes when exceeded; use get_file_lines or get_file_content for larger bodies.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"entity_id": map[string]any{
						"type":        "string",
						"description": "Canonical entity identifier",
					},
				},
				"required": []string{"entity_id"},
			},
		},
		{
			Name:        "build_evidence_citation_packet",
			Description: "Hydrate a bounded set of file and entity handles into ranked source, docs, manifest, and deployment citations.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"subject": map[string]any{
						"type":        "object",
						"description": "Optional answer subject such as repo, service, workload, or code_topic.",
					},
					"question": map[string]any{
						"type":        "string",
						"description": "Prompt or answer fragment the citations support.",
					},
					"handles": map[string]any{
						"type":        "array",
						"description": "Evidence handles returned by story, investigation, search, or drilldown tools.",
						"maxItems":    500,
						"items": map[string]any{
							"type":                 "object",
							"additionalProperties": false,
							"properties": map[string]any{
								"kind": map[string]any{
									"type":        "string",
									"enum":        []string{"file", "entity"},
									"description": "Handle kind. If omitted, Eshu infers file from repo_id plus relative_path or entity from entity_id.",
								},
								"repo_id": map[string]any{
									"type":        "string",
									"description": "Canonical repository ID for a file handle.",
								},
								"relative_path": map[string]any{
									"type":        "string",
									"description": "Repository-relative file path for a file handle.",
								},
								"entity_id": map[string]any{
									"type":        "string",
									"description": "Canonical entity ID for an entity handle.",
								},
								"evidence_family": map[string]any{
									"type":        "string",
									"description": "Optional family such as source, documentation, manifest, deployment, or relationship.",
								},
								"reason": map[string]any{
									"type":        "string",
									"description": "Why this handle supports the answer.",
								},
								"start_line": map[string]any{
									"type":        "integer",
									"description": "Optional starting line for file citations.",
								},
								"end_line": map[string]any{
									"type":        "integer",
									"description": "Optional ending line for file citations.",
								},
								"confidence": map[string]any{
									"type":        "number",
									"minimum":     0,
									"maximum":     1,
									"description": "Optional caller-supplied confidence carried through onto the hydrated citation.",
								},
							},
						},
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum handles to hydrate in this packet.",
						"default":     10,
						"minimum":     1,
						"maximum":     50,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Zero-based deduplicated handle offset for paging.",
						"default":     0,
						"minimum":     0,
					},
				},
				"required": []string{"handles"},
			},
		},
		{
			Name:        "search_file_content",
			Description: "Search indexed file content across repositories (substring match, ordered by repository then path by default). Pass group_by=\"repo_id\" (default limit 50, requires a trigram when unscoped) to prefilter and rank matching repositories by match_count before drilling into specific repo_ids, or pass order=\"unordered\" for a fast bounded trigram scan when deterministic order and cursor pagination are not needed. A call with no repo_ids runs inside a work budget (2000 ms by default): when the budget ends before the page is proven complete, the reply is still a success with truncated=true, truth.level=partial, and a partial object (reason, rows_scanned_in_order, rows_matched, cursor, budget_ms, elapsed_ms, overrun_ms, progressed, hint). The rows returned are an ordered prefix of the exact answer. To continue, pass partial.cursor as cursor and offset = max(0, offset - rows_matched), but only while partial.progressed is true: progressed=false means the call scanned nothing inside the budget and resuming repeats the same request, so scope with repo_ids, raise budget_ms for this request (100..10000), or stop, and bound any resume loop. Omitted budget_ms uses the configured server budget; budget_ms on scoped searches is refused. To get an exact answer, add repo_ids to scope the search; find candidate repositories first with `list_indexed_repositories` (`name` filter). Search rows carry match_snippet (a bounded excerpt around the first match; it may start or end mid-token) and match_line (the 1-based line: exact or absent, never approximate); either field is absent when its derivation does not apply. Use get_file_lines for wider context. documents_not_searched names how many documents no completed statement read on an unscoped reply (0 on an exact page; -1 when the count itself was cancelled and the number is unknown, never zero); documents_not_searched_state labels it in-band as exact, partial, or unknown. Scoped searches and search_entity_content carry neither field. Unscoped group_by and order=\"unordered\" calls exclude lockfiles and files over 262144 bytes by default (truth.omissions says so); pass include_lockfiles=true to search them, and language or path_prefix to narrow unscoped or grouped calls." + indexedFilesRule,
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pattern": map[string]any{
						"type":        "string",
						"description": "Case-insensitive substring to find in file content. Matched literally: `%`, `_`, and `\\` are ordinary characters, not wildcards or regular expression syntax.",
					},
					"query": map[string]any{
						"type":        "string",
						"description": "Deprecated override for pattern; pattern must still be supplied — when non-empty, takes precedence over pattern.",
					},
					"repo_id": map[string]any{
						"type":        "string",
						"description": "Optional single-repository selector used when repo_ids is empty.",
					},
					"repo_ids": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Filter by repository selectors: canonical IDs, names, repo slugs, or indexed paths",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum search results to return",
						"default":     10,
						"minimum":     1,
						"maximum":     200,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Zero-based result offset for paging",
						"default":     0,
						"minimum":     0,
						"maximum":     10000,
					},
					"budget_ms": map[string]any{
						"type": "integer", "minimum": 100, "maximum": 10000,
						"description": "Optional per-request work budget in milliseconds for a file search with no repository filter; omitted uses the configured server budget. Refused on scoped searches.",
					},
					"cursor": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"description":          "Resume a search with no repo_ids after this key: pass partial.cursor from a previous partial reply. Refused when repo_ids is set, and refused when it carries start_line or entity_id (a search_entity_content cursor).",
						"properties": map[string]any{
							"repo_id":       map[string]any{"type": "string"},
							"relative_path": map[string]any{"type": "string"},
						},
					},
					"group_by": map[string]any{
						"type":        "string",
						"enum":        []string{"repo_id"},
						"description": "Optional aggregation mode. Use \"repo_id\" to prefilter matching repositories ordered by match_count DESC, repo_id ASC (default limit 50) without returning file rows. Refused with cursor, order=\"unordered\", or unscoped non-trigram patterns.",
					},
					"order": map[string]any{
						"type":        "string",
						"enum":        []string{"ordered", "unordered"},
						"default":     "ordered",
						"description": "Result ordering mode. \"ordered\" (default) keeps deterministic repo_id, relative_path order and cursor resume. \"unordered\" uses a fast bounded trigram scan with unspecified order; refused with cursor, offset > 0, or group_by=\"repo_id\".",
					},
					"include_lockfiles": map[string]any{
						"type":        "boolean",
						"default":     false,
						"description": "Unscoped fast paths (group_by and order=\"unordered\") exclude lockfiles and files over 262144 bytes by default through a source-only partial index, disclosed in truth.omissions. Pass true to search them through the full index (slower on lockfile-heavy corpora). Explicit false is the default on every shape and is a no-op without a truth.omissions entry where nothing is excluded.",
					},
					"language": map[string]any{
						"type":        "string",
						"description": "Optional exact stored-language filter (for example \"go\") for unscoped and grouped file search.",
					},
					"path_prefix": map[string]any{
						"type":        "string",
						"description": "Optional relative_path prefix filter (for example \"src/\") for unscoped and grouped file search.",
					},
				},
				"required": []string{"pattern"},
			},
		},
		{
			Name:        "search_entity_content",
			Description: "Search cached entity source snippets across repositories (default 10 rows). Each row's source_cache is clipped to 4,096 bytes and a clipped row carries source_cache_clipped; the response reports source_cache_clip_bytes and source_cache_clipped_rows. A docstring is clipped to 512 bytes the same way (docstring_clipped, docstring_total_bytes, docstring_clip_bytes, docstring_clipped_rows). Use get_entity_content with the row's entity_id for the full body and docstring. A call with no repo_ids runs inside a work budget (2000 ms by default): when the budget ends before the page is proven complete, the reply is still a success with truncated=true, truth.level=partial, and a partial object (reason, rows_scanned_in_order, rows_matched, cursor, budget_ms, elapsed_ms, overrun_ms, progressed, hint). The rows returned are an ordered prefix of the exact answer. To continue, pass partial.cursor as cursor and offset = max(0, offset - rows_matched), but only while partial.progressed is true: progressed=false means the call scanned nothing inside the budget and resuming repeats the same request, so scope with repo_ids, ask the operator to raise the server budget, or stop, and bound any resume loop. To get an exact answer, add repo_ids to scope the search; find candidate repositories first with `list_indexed_repositories` (`name` filter). A reply is capped at 65,536 bytes (64 KiB) by default. Rows carry up to several KiB each, so a limit near 200 can exceed the cap: the reply is then a page of whole rows with truncated=true, budget_page, and next_offset; pass next_offset as offset to read the remainder. A reply can carry both partial and next_offset when the cap trimmed a partial page. Then page with next_offset first, keeping the same cursor; follow partial.cursor only from a reply without budget_page, because partial.rows_matched also counts the rows the cap trimmed and resuming from partial.cursor would skip them. A budget_page without next_offset has reached the 10,000 offset cap: repeat the call with a limit no larger than budget_page.rows_returned.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pattern": map[string]any{
						"type":        "string",
						"description": "Case-insensitive substring to find in entity source snippets. Matched literally: `%`, `_`, and `\\` are ordinary characters, not wildcards or regular expression syntax.",
					},
					"query": map[string]any{
						"type":        "string",
						"description": "Deprecated override for pattern; pattern must still be supplied — when non-empty, takes precedence over pattern.",
					},
					"repo_id": map[string]any{
						"type":        "string",
						"description": "Optional single-repository selector used when repo_ids is empty.",
					},
					"repo_ids": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Filter by repository selectors: canonical IDs, names, repo slugs, or indexed paths",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum search results to return; the 65,536-byte reply cap can return fewer rows with next_offset",
						"default":     10,
						"minimum":     1,
						"maximum":     200,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Zero-based result offset for paging; use next_offset from a truncated reply",
						"default":     0,
						"minimum":     0,
						"maximum":     10000,
					},
					"cursor": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"description":          "Resume a search with no repo_ids after this entity key: pass partial.cursor from a previous partial reply. Refused when repo_ids is set, and refused when it has no entity_id (a search_file_content cursor).",
						"properties": map[string]any{
							"repo_id":       map[string]any{"type": "string"},
							"relative_path": map[string]any{"type": "string"},
							"start_line":    map[string]any{"type": "integer"},
							"entity_id":     map[string]any{"type": "string"},
						},
					},
					"order": map[string]any{
						"type":        "string",
						"enum":        []string{"ordered", "unordered"},
						"default":     "ordered",
						"description": "Result ordering mode. \"unordered\" uses a fast bounded trigram scan with unspecified order on unscoped search; refused with cursor, offset > 0, or rank_cursor.",
					},
					"budget_ms": map[string]any{
						"type": "integer", "minimum": 100, "maximum": 10000,
						"description": "Optional per-request work budget in milliseconds for an entity search with no repository filter; omitted uses the configured server budget. Refused on scoped searches.",
					},
					"include_lockfiles": map[string]any{
						"type":        "boolean",
						"default":     false,
						"description": "Unscoped entity search excludes lockfile entity rows (for example package-lock.json variables) by default through a partial index, disclosed in truth.omissions. Pass true to search them through the full index. Explicit false is the default on every shape and is a no-op without a truth.omissions entry on scoped and rank_cursor searches.",
					},
					"rank_cursor": map[string]any{
						"type":        "string",
						"description": "Opt-in relevance walk (needs the hybrid ranker and exactly one repository in repo_ids; not with offset or cursor). Pass \"start\" to rank the first 200 lexical matches by hybrid BM25+vector relevance, then pass rank_walk.next_cursor from each reply until it is absent (rank_walk.window_end=true). Each row is read once. A 409 rank_cursor_basis_mismatch means the matches or their order changed (details.reason basis_changed or order_changed; mixed-architecture replicas can answer order_changed on every page): restart with \"start\". rank_walk.lexical_truncated=true means more than 200 matches exist; the walk does not read them.",
					},
				},
				"required": []string{"pattern"},
			},
		},
	}
}

// dockerfileInstallTool registers the install search at the registry tail so
// existing tool positions remain stable.
func dockerfileInstallTool() ToolDefinition {
	return ToolDefinition{
		Name:        "search_dockerfile_installs",
		Description: "Find persisted Dockerfile install declarations by exact package or download name across authorized repositories. Results are ordered by repository, path, line and entity ID. Pass next_cursor to continue until truncated is false.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"package":  map[string]any{"type": "string", "description": "Exact install name as declared in the Dockerfile; case sensitive"},
				"repo_id":  map[string]any{"type": "string", "description": "Optional repository selector"},
				"repo_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional repository selectors"},
				"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "default": 10},
				"cursor": map[string]any{"type": "object", "additionalProperties": false, "description": "Full next_cursor from the prior page", "properties": map[string]any{
					"basis": map[string]any{"type": "string"}, "repo_id": map[string]any{"type": "string"}, "relative_path": map[string]any{"type": "string"}, "start_line": map[string]any{"type": "integer"}, "entity_id": map[string]any{"type": "string"},
				}},
			},
			"required": []string{"package"},
		},
	}
}

// phpConfigurationTool is appended after the existing registry to retain
// the established positions of every earlier tool.
func phpConfigurationTool() ToolDefinition {
	return ToolDefinition{
		Name:        "search_php_configuration",
		Description: "Find repositories declaring a PHP directive or server mode in committed PHP/Apache configuration. Returns only guarded structured evidence with file and line; raw configuration bodies are withheld.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"directive": map[string]any{"type": "string", "description": "PHP directive name, for example memory_limit"},
				"mode":      map[string]any{"type": "string", "enum": []string{"mod_php", "php-fpm"}, "description": "Declared server mode"},
				"repo_id":   map[string]any{"type": "string", "description": "Optional repository selector"},
				"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "default": 50},
				"cursor":    map[string]any{"type": "string", "description": "Opaque next_cursor from the preceding page"},
			},
		},
	}
}
