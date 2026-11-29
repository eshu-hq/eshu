// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// entityHandlerProbes drives the entity resolve and entity context routes on
// the production EntityHandler, wired like production (wiredEntityHandler).
// Both serve code_search.exact_symbol and code_search.fuzzy_symbol: a
// repository-selected resolve reads the graph and hydrates each found row from
// the content store through the keys statement (WITH keys(...) AS (VALUES ...),
// ContentReader.ListRepoEntitiesByKeys), a global resolve by type reads the
// content name index, a name-only resolve fans out across the repository,
// workload, package and content indexes, and a canonical content id resolves
// from content. The generic graph-hit variants (probes_handler_hit_test.go)
// supply the found row that reaches the hydration read.
func entityHandlerProbes() []handlerProbe {
	route := func(capability, variant, target, body string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredEntityHandler(sql, graph), target, body)
		}}
	}
	const resolve = "/api/v0/entities/resolve"
	return []handlerProbe{
		route("code_search.exact_symbol", "entity resolve, repository selected", resolve, `{"name":"handle","type":"function","repo_id":"repository:r","limit":5}`),
		route("code_search.exact_symbol", "entity resolve, global by type", resolve, `{"name":"handle","type":"function","limit":5}`),
		route("code_search.exact_symbol", "entity resolve, global name first", resolve, `{"name":"handle","limit":5}`),
		route("code_search.exact_symbol", "entity resolve, canonical content id", resolve, `{"name":"content-entity:e1","limit":5}`),
		route("code_search.fuzzy_symbol", "entity resolve, repository selected", resolve, `{"name":"handle","repo_id":"repository:r","limit":5}`),
		route("code_search.fuzzy_symbol", "entity resolve, global by type", resolve, `{"name":"handle","type":"function","limit":5}`),
		route("code_search.fuzzy_symbol", "entity context", "/api/v0/entities/e1/context", ""),
		route("code_search.fuzzy_symbol", "content entity context", "/api/v0/entities/content-entity:e1/context", ""),
	}
}

// TestEntityResolveProbeReachesTheKeysStatement pins that the probes drive the
// column-list CTE that kept both capabilities waived (#11805): a
// repository-selected resolve whose graph lookup finds a row hydrates it with
// the keys statement, and the classifier reads it as content, not a keys table.
func TestEntityResolveProbeReachesTheKeysStatement(t *testing.T) {
	t.Parallel()
	sql, graph := &audit.Recorder{}, &audit.GraphRecorder{}
	graph.Rows = func(string) []map[string]any { return []map[string]any{hitRow()} }
	serve(context.Background(), wiredEntityHandler(sql, graph), "/api/v0/entities/resolve",
		`{"name":"handle","repo_id":"repository:r","limit":5}`)
	var keys []audit.Statement
	for _, statement := range sql.Statements() {
		if strings.Contains(statement.SQL, "WITH keys(") {
			keys = append(keys, statement)
		}
	}
	if len(keys) == 0 {
		t.Fatalf("the repository-selected resolve hit issued no keys statement; recorded %d statements", len(sql.Statements()))
	}
	used := audit.Classify(keys...)
	if _, ok := used.Stores[audit.ReadTablePrefix+"keys"]; ok || len(used.Unresolved) != 0 {
		t.Fatalf("keys statement classified as %v unresolved %v", used.Stores, used.Unresolved)
	}
	if _, ok := used.Stores[audit.StoreContentSearch]; !ok {
		t.Fatalf("keys statement did not read content: %v", used.Stores)
	}
}
