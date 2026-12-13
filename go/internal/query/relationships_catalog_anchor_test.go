// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestRelationshipEdgeQueriesRequireIndexableSourceAnchor checks every catalog
// verb and dispatch variant. Neo4j can use the source-property range index for
// the ordered page only when the query excludes null anchor values.
func TestRelationshipEdgeQueriesRequireIndexableSourceAnchor(t *testing.T) {
	t.Parallel()

	accesses := map[string]querycontract.RepositoryAccessFilter{
		"all":    {AllScopes: true},
		"scoped": {AllowedRepositoryIDs: []string{"repository:test"}},
	}
	for _, entry := range relationshipVerbCatalog {
		for accessName, access := range accesses {
			queries := map[string]string{
				"unfiltered": relationshipEdgesCypher(entry, access),
				"filtered":   relationshipEdgesCypherFilteredWithAnchor(entry, access, true),
			}
			for variant, query := range queries {
				name := entry.verb + "/" + accessName + "/" + variant
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					anchors := entry.sourceAnchors()
					branches := strings.Split(query, "\nUNION ALL\n")
					if len(branches) != len(anchors) {
						t.Fatalf("query has %d branch(es), want %d for %s:\n%s", len(branches), len(anchors), entry.verb, query)
					}
					for i, anchor := range anchors {
						branch := branches[i]
						predicate := "s." + anchor.property + " IS NOT NULL"
						if strings.Count(branch, predicate) != 1 {
							t.Fatalf("branch %s source anchor predicate %q occurs %d times in %s", anchor.label, predicate, strings.Count(branch, predicate), branch)
						}
						if strings.Index(branch, predicate) > strings.Index(branch, "RETURN ") || strings.Index(branch, predicate) < strings.Index(branch, "WHERE ") {
							t.Fatalf("branch %s source anchor predicate is outside WHERE clause: %s", anchor.label, branch)
						}
					}
				})
			}
		}
	}
}

func TestRelationshipEdgesOpenAPIIncludesCursorAndHasMoreContract(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(OpenAPISpec()), &spec); err != nil {
		t.Fatalf("unmarshal OpenAPI spec: %v", err)
	}
	reqProps := digSpec(t, spec,
		"paths", "/api/v0/relationships/edges", "post", "requestBody",
		"content", "application/json", "schema", "properties").(map[string]any)
	if _, ok := reqProps["cursor"]; !ok {
		t.Fatal("OpenAPI POST /api/v0/relationships/edges requestBody missing cursor property")
	}
	respProps := digSpec(t, spec,
		"paths", "/api/v0/relationships/edges", "post", "responses", "200",
		"content", "application/json", "schema", "properties").(map[string]any)
	for _, key := range []string{"has_more", "next_cursor", "truncated"} {
		if _, ok := respProps[key]; !ok {
			t.Fatalf("OpenAPI POST /api/v0/relationships/edges 200 response missing %q", key)
		}
	}
}
