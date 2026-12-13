// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// requireSkipAfterOrderBy pins the #12746 offset shape: SKIP sits after the
// final ORDER BY (whose last key is a unique tie-breaker) and directly before
// LIMIT, with no WITH ... WHERE ... ORDER BY form the Neo4j 5.23 floor rejects.
func requireSkipAfterOrderBy(t *testing.T, cypher, tieBreaker string) {
	t.Helper()
	orderAt := strings.LastIndex(cypher, "ORDER BY")
	skipAt := strings.Index(cypher, "SKIP $offset")
	limitAt := strings.LastIndex(cypher, "LIMIT $limit")
	if orderAt < 0 || skipAt < orderAt || limitAt < skipAt {
		t.Fatalf("cypher must order, then SKIP $offset, then LIMIT $limit:\n%s", cypher)
	}
	orderClause := strings.TrimSpace(cypher[orderAt+len("ORDER BY") : skipAt])
	if !strings.HasSuffix(orderClause, tieBreaker) {
		t.Fatalf("ORDER BY %q must end with unique tie-breaker %q", orderClause, tieBreaker)
	}
}

func TestSearchRegistryBundlesCypherOffsetShape(t *testing.T) {
	t.Parallel()

	cypher, params := searchRegistryBundlesCypher("react", "", false, true, 51, 40)
	requireSkipAfterOrderBy(t, cypher, "p.uid")
	if params["offset"] != 40 {
		t.Fatalf("params[offset] = %#v, want 40", params["offset"])
	}
	// The scoped visibility gate filters before SKIP, so a page offset never
	// counts rows the caller cannot see.
	if gate := strings.Index(cypher, "p.visibility = 'public'"); gate < 0 || gate > strings.Index(cypher, "SKIP") {
		t.Fatalf("visibility gate must precede SKIP:\n%s", cypher)
	}
	unpaged, unpagedParams := searchRegistryBundlesCypher("react", "", false, true, 51, 0)
	if strings.Contains(unpaged, "SKIP") || unpagedParams["offset"] != nil {
		t.Fatalf("offset 0 must not render SKIP: %s %#v", unpaged, unpagedParams)
	}
}

func TestListMostComplexFunctionsOffsetShape(t *testing.T) {
	t.Parallel()

	var seen string
	var seenParams map[string]any
	handler := &CodeHandler{Neo4j: fakeGraphReader{
		run: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			seen, seenParams = cypher, params
			return nil, nil
		},
	}}
	access := querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: []string{"repo-1"}}
	if _, _, _, err := handler.listMostComplexFunctions(context.Background(), "repo-1", 5, 20, access); err != nil {
		t.Fatalf("listMostComplexFunctions() error = %v", err)
	}
	requireSkipAfterOrderBy(t, seen, "e.id")
	if seenParams["offset"] != 20 || seenParams["limit"] != 6 {
		t.Fatalf("params = %#v, want offset 20 and limit 6", seenParams)
	}
	if grant := strings.Index(seen, "$allowed_repository_ids"); grant < 0 || grant > strings.Index(seen, "SKIP") {
		t.Fatalf("tenant grant must precede SKIP:\n%s", seen)
	}
}
