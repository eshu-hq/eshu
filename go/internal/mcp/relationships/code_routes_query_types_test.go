// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationshiptools

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

// relationshipsRouteQueryTypes are the analyze_code_relationships query types
// that share the fall-through dispatch to POST /api/v0/code/relationships
// (#7216).
var relationshipsRouteQueryTypes = []string{
	"who_modifies",
	"module_deps",
	"variable_scope",
	"find_complexity",
	"find_functions_by_argument",
	"find_functions_by_decorator",
}

// TestCodeRouteRelationshipsQueryTypesForwardRepoIDAndNameTarget pins the
// request each fall-through query type sends: the caller's repo_id reaches the
// route (so its grant selector can reject an ungranted one), and target is
// sent as the name to resolve, the way the relationship-story query types
// treat it, not as an entity id (#7216).
func TestCodeRouteRelationshipsQueryTypesForwardRepoIDAndNameTarget(t *testing.T) {
	t.Parallel()

	for _, queryType := range relationshipsRouteQueryTypes {
		t.Run(queryType, func(t *testing.T) {
			t.Parallel()
			request, handled, err := CodeRoute("analyze_code_relationships", routecontract.Arguments{
				"query_type": queryType,
				"target":     "checkout",
				"repo_id":    "repo-1",
				"limit":      float64(10),
				"offset":     float64(20),
			})
			if err != nil || !handled {
				t.Fatalf("CodeRoute() = (_, %v, %v), want handled without error", handled, err)
			}
			if got, want := request.Path, "/api/v0/code/relationships"; got != want {
				t.Fatalf("Path = %q, want %q", got, want)
			}
			want := map[string]any{
				"name":       "checkout",
				"entity_id":  "",
				"repo_id":    "repo-1",
				"query_type": queryType,
				"limit":      10,
				"offset":     20,
			}
			if got := requireRequestBody(t, request); !reflect.DeepEqual(got, want) {
				t.Fatalf("Body = %#v, want %#v", got, want)
			}
		})
	}
}

// TestCodeRouteRelationshipsQueryTypesPreferExplicitEntityID: an exact
// entity_id argument is forwarded as entity_id alongside the target name, so a
// caller can still anchor on an exact entity; the handler prefers entity_id
// over name (#7216).
func TestCodeRouteRelationshipsQueryTypesPreferExplicitEntityID(t *testing.T) {
	t.Parallel()

	for _, queryType := range relationshipsRouteQueryTypes {
		t.Run(queryType, func(t *testing.T) {
			t.Parallel()
			request, _, err := CodeRoute("analyze_code_relationships", routecontract.Arguments{
				"query_type": queryType,
				"target":     "checkout",
				"entity_id":  "entity:checkout",
				"repo_id":    "repo-1",
			})
			if err != nil {
				t.Fatalf("CodeRoute() error = %v, want nil", err)
			}
			body := requireRequestBody(t, request)
			if got, want := body["name"], "checkout"; got != want {
				t.Errorf("body[name] = %#v, want %#v", got, want)
			}
			if got, want := body["entity_id"], "entity:checkout"; got != want {
				t.Errorf("body[entity_id] = %#v, want %#v", got, want)
			}
			if got, want := body["repo_id"], "repo-1"; got != want {
				t.Errorf("body[repo_id] = %#v, want %#v", got, want)
			}
		})
	}
}

// TestCodeRouteDeadCodeForwardsLimitAndOffset pins #12742's "every query
// type" rule for dead_code: POST /api/v0/code/dead-code accepts offset
// (deadcode.HandleDeadCode), so dropping it would silently re-serve page
// one and break next_offset continuation.
func TestCodeRouteDeadCodeForwardsLimitAndOffset(t *testing.T) {
	t.Parallel()

	request, handled, err := CodeRoute("analyze_code_relationships", routecontract.Arguments{
		"query_type": "dead_code",
		"repo_id":    "repo-1",
		"limit":      float64(15),
		"offset":     float64(5),
	})
	if err != nil || !handled {
		t.Fatalf("CodeRoute() = (_, %v, %v), want handled without error", handled, err)
	}
	if got, want := request.Path, "/api/v0/code/dead-code"; got != want {
		t.Fatalf("Path = %q, want %q", got, want)
	}
	body := requireRequestBody(t, request)
	if body["limit"] != 15 || body["offset"] != 5 {
		t.Fatalf("body limit/offset = %v/%v, want 15/5", body["limit"], body["offset"])
	}
}

func TestCodeRouteCallChainForwardsLimitAndOffset(t *testing.T) {
	t.Parallel()

	for _, queryType := range []string{"call_chain", "find_cross_repo_call_chain"} {
		t.Run(queryType, func(t *testing.T) {
			t.Parallel()
			request, handled, err := CodeRoute("analyze_code_relationships", routecontract.Arguments{
				"query_type": queryType,
				"target":     "start->end",
				"repo_id":    "repo-1",
				"limit":      float64(15),
				"offset":     float64(5),
			})
			if err != nil || !handled {
				t.Fatalf("CodeRoute() = (_, %v, %v), want handled without error", handled, err)
			}
			body := requireRequestBody(t, request)
			if body["limit"] != 15 || body["offset"] != 5 {
				t.Fatalf("body limit/offset = %v/%v, want 15/5", body["limit"], body["offset"])
			}
		})
	}
}
