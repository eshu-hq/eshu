// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestRefValidatingRoutesDocumentTheRefConflict pins the #12492 route
// contract in this fragment: the two routes that validate a ref selector
// document the structured RepositoryRefConflict as their 409 and describe the
// ref-free read, while a sibling route that only resolves the repository
// selector keeps the shared Conflict response.
func TestRefValidatingRoutesDocumentTheRefConflict(t *testing.T) {
	t.Parallel()

	parse := func(raw, where string) map[string]any {
		t.Helper()
		trimmed := strings.TrimSuffix(strings.TrimSpace(raw), ",")
		var doc map[string]any
		if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
			t.Fatalf("%s: fragment is not valid JSON: %v", where, err)
		}
		return doc
	}
	operation := func(doc map[string]any, path string) map[string]any {
		t.Helper()
		route, ok := doc[path].(map[string]any)
		if !ok {
			t.Fatalf("fragment paths missing %s", path)
		}
		get, ok := route["get"].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing get operation", path)
		}
		return get
	}
	conflictRef := func(doc map[string]any, path string) any {
		t.Helper()
		responses, ok := operation(doc, path)["responses"].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing responses", path)
		}
		conflict, ok := responses["409"].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing 409 response", path)
		}
		return conflict["$ref"]
	}

	routes := parse(Routes, "Routes")
	for _, path := range []string{
		"/api/v0/repositories/{repo_id}/tree",
		"/api/v0/repositories/{repo_id}/content",
	} {
		if got, want := conflictRef(routes, path), "#/components/responses/RepositoryRefConflict"; got != want {
			t.Errorf("%s 409 = %v, want %v", path, got, want)
		}
		description, _ := operation(routes, path)["description"].(string)
		for _, want := range []string{"ref_not_indexed", "ref_metadata_unavailable", "requested_ref", "indexed_ref", "Without ref"} {
			if !strings.Contains(description, want) {
				t.Errorf("%s description does not mention %q", path, want)
			}
		}
	}

	const statsPath = "/api/v0/repositories/{repo_id}/stats"
	if got, want := conflictRef(parse(StatsAndCoverage, "StatsAndCoverage"), statsPath), "#/components/responses/Conflict"; got != want {
		t.Errorf("%s 409 = %v, want %v", statsPath, got, want)
	}
}
