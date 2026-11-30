// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// codeHandlerProbes drives the /api/v0/code/* routes on the production
// CodeHandler, wired like production (wiredCodeHandler). The handler reads the graph through the GraphRecorder and the
// content store through query.ContentReader on the SQL recorder, so one used
// set covers both. Repository-selected searches read the graph first and fall
// back to content; global searches read content only; each is its own variant.
func codeHandlerProbes() []handlerProbe {
	code := func(profile querycontract.QueryProfile, capability, variant, target, body string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredCodeHandler(sql, graph, profile), target, body)
		}}
	}
	secrets := func(variant string, ready bool) handlerProbe {
		return handlerProbe{"security.hardcoded_secrets", variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			// The readiness EXISTS (also rechecked inside the snapshot) answers
			// ready: true reads the side table, false runs the legacy content_files
			// scan. A seeded answer is not a default one, so neither variant reruns
			// in the Found state.
			sql.Rows = canned(cannedRead{"FROM content_file_secret_lines_state", row(ready)})
			return serve(ctx, wiredCodeHandler(sql, graph, ""), "/api/v0/code/security/secrets/investigate", `{"repo_id":"repository:r","limit":5}`)
		}}
	}
	prod := func(capability, variant, target, body string) handlerProbe {
		return code("", capability, variant, target, body)
	}
	const search = "/api/v0/code/search"
	const relationships = "/api/v0/code/relationships"
	return []handlerProbe{
		prod("code_search.exact_symbol", "global", search, `{"query":"handle","exact":true,"limit":5}`),
		prod("code_search.exact_symbol", "repository selected", search, `{"query":"handle","exact":true,"repo_id":"repository:r","limit":5}`),
		prod("code_search.fuzzy_symbol", "global", search, `{"query":"handle","limit":5}`),
		prod("code_search.fuzzy_symbol", "repository selected", search, `{"query":"handle","repo_id":"repository:r","limit":5}`),
		prod("code_search.variable_lookup", "global", search, `{"query":"handle","search_type":"variable","limit":5}`),
		prod("code_search.variable_lookup", "repository selected", search, `{"query":"handle","search_type":"variable","repo_id":"repository:r","limit":5}`),
		prod("code_search.symbol_lookup", "by symbol", "/api/v0/code/symbols/search", `{"symbol":"handle","match_mode":"exact","limit":5}`),
		prod("code_search.symbol_lookup", "repository selected", "/api/v0/code/symbols/search", `{"symbol":"handle","match_mode":"exact","repo_id":"repository:r","limit":5}`),
		prod("code_inventory.structural", "entity inventory", "/api/v0/code/structure/inventory", `{"repo_id":"repository:r","inventory_kind":"entity","limit":5}`),
		prod("call_graph.direct_callers", "incoming CALLS", relationships, `{"entity_id":"e1","direction":"incoming","relationship_type":"CALLS"}`),
		prod("call_graph.direct_callees", "outgoing CALLS", relationships, `{"entity_id":"e1","direction":"outgoing","relationship_type":"CALLS"}`),
		prod("call_graph.transitive_callers", "incoming", relationships, `{"entity_id":"e1","direction":"incoming","relationship_type":"CALLS","transitive":true}`),
		prod("call_graph.transitive_callees", "outgoing", relationships, `{"entity_id":"e1","direction":"outgoing","relationship_type":"CALLS","transitive":true}`),
		prod("symbol_graph.imports", "IMPORTS", relationships, `{"entity_id":"e1","direction":"outgoing","relationship_type":"IMPORTS"}`),
		prod("symbol_graph.inheritance", "INHERITS", relationships, `{"entity_id":"e1","direction":"outgoing","relationship_type":"INHERITS"}`),
		prod("call_graph.relationship_story", "by target", "/api/v0/code/relationships/story", `{"target":"handle","repo_id":"repository:r"}`),
		prod("call_graph.metrics", "hub functions", "/api/v0/code/call-graph/metrics", `{"repo_id":"repository:r","limit":5}`),
		prod("call_graph.call_chain_path", "start and end", "/api/v0/code/call-chain", `{"start":"a","end":"b","repo_id":"repository:r"}`),
		prod("call_graph.route_to_caller", "by path", "/api/v0/code/routes/callers", `{"path":"/x","method":"GET","repo_id":"repository:r"}`),
		code(querycontract.ProfileLocalAuthoritative, "call_graph.compare_code_paths", "two entities", "/api/v0/code/call-chain/compare", `{"start":"a","end":"b","repo_id":"repository:r"}`),
		prod("code_quality.complexity", "repository", "/api/v0/code/complexity", `{"repo_id":"repository:r","limit":5}`),
		prod("code_quality.refactoring", "refactoring candidates", "/api/v0/code/quality/inspect", `{"repo_id":"repository:r","check":"refactoring_candidates","limit":5}`),
		prod("code_quality.dead_code", "repository", "/api/v0/code/dead-code", `{"repo_id":"repository:r","limit":5}`),
		prod("graph_query.read_only_cypher", "read query", "/api/v0/code/cypher", `{"cypher_query":"MATCH (n) RETURN n LIMIT 1"}`),
		secrets("side table ready", true),
		secrets("legacy scan", false),
		prod("symbol_graph.import_dependencies", "imports by file", "/api/v0/code/imports/investigate", `{"query_type":"imports_by_file","repo_id":"repository:r","source_file":"a.go","limit":5}`),
		code(querycontract.ProfileLocalAuthoritative, "code_divergence.findings", "repository", "/api/v0/code/divergence/findings", `{"repo_id":"repository:r","limit":5}`),
	}
}
