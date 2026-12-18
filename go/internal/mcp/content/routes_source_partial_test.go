// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contenttools

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

// TestRouteForwardsSourceSearchOptions pins #12975 route selection: the
// lockfile opt-in and the file filters reach the file search body, and the
// entity search forwards order, budget_ms, and include_lockfiles. Absent
// arguments stay absent so default calls keep their exact wire body.
func TestRouteForwardsSourceSearchOptions(t *testing.T) {
	t.Parallel()

	fileReq, handled := Route("search_file_content", routecontract.Arguments{
		"pattern": "x", "include_lockfiles": true, "language": "go", "path_prefix": "src/",
	})
	if !handled {
		t.Fatal("search_file_content not handled")
	}
	if fileReq.Body.(map[string]any)["include_lockfiles"] != true || fileReq.Body.(map[string]any)["language"] != "go" || fileReq.Body.(map[string]any)["path_prefix"] != "src/" {
		t.Fatalf("file body = %#v, want the source options forwarded", fileReq.Body)
	}

	entityReq, handled := Route("search_entity_content", routecontract.Arguments{
		"pattern": "x", "order": "unordered", "budget_ms": float64(500), "include_lockfiles": false,
	})
	if !handled {
		t.Fatal("search_entity_content not handled")
	}
	if entityReq.Body.(map[string]any)["order"] != "unordered" || entityReq.Body.(map[string]any)["include_lockfiles"] != false {
		t.Fatalf("entity body = %#v, want order and include_lockfiles forwarded", entityReq.Body)
	}
	if _, ok := entityReq.Body.(map[string]any)["budget_ms"]; !ok {
		t.Fatalf("entity body = %#v, want budget_ms forwarded", entityReq.Body)
	}

	plain, _ := Route("search_file_content", routecontract.Arguments{"pattern": "x"})
	for _, key := range []string{"include_lockfiles", "language", "path_prefix"} {
		if _, ok := plain.Body.(map[string]any)[key]; ok {
			t.Fatalf("default file body carries %q: %#v", key, plain.Body)
		}
	}
}

// TestRouteForwardsIncludeLockfilesRaw pins P2#7: a non-boolean
// include_lockfiles is forwarded verbatim so the handler's strict JSON
// decoding answers 400, instead of BoolOr silently coercing it to false.
func TestRouteForwardsIncludeLockfilesRaw(t *testing.T) {
	t.Parallel()

	for _, tool := range []string{"search_file_content", "search_entity_content"} {
		req, handled := Route(tool, routecontract.Arguments{
			"pattern": "x", "include_lockfiles": "yes",
		})
		if !handled {
			t.Fatalf("%s not handled", tool)
		}
		if got := req.Body.(map[string]any)["include_lockfiles"]; got != "yes" {
			t.Fatalf("%s include_lockfiles = %#v, want raw %q forwarded", tool, got, "yes")
		}
	}
}
