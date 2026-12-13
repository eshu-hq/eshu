// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/search/rank"
)

// TestCodeSearchRankWalkCarriesCursorPagination is the #12746 review P2-1
// regression: a find_code rank-walk page carried the rank_walk block but no
// canonical pagination, unlike the entity-content walk. Each page now carries
// cursor-mode pagination whose next_args resume through rank_cursor, and the
// last page advertises no continuation.
func TestCodeSearchRankWalkCarriesCursorPagination(t *testing.T) {
	t.Parallel()
	handler, _ := walkCodeHandler(30, windowRanker{reversingRanker: reversingRanker{applied: true}})
	token := rank.StartToken
	for page := 0; page < 10; page++ {
		recorder, response := postCodeSearch(t, handler, map[string]any{
			"query": "decode", "repo_id": "repo-a", "limit": 20, "rank_cursor": token,
		})
		if recorder.Code != http.StatusOK {
			t.Fatalf("page %d status = %d body = %s", page, recorder.Code, recorder.Body.String())
		}
		meta, _ := response["pagination"].(map[string]any)
		if meta["mode"] != "cursor" {
			t.Fatalf("page %d pagination = %#v, want cursor mode", page, response["pagination"])
		}
		if _, ok := response["next_offset"]; ok {
			t.Fatalf("page %d carries next_offset %#v on a rank walk", page, response["next_offset"])
		}
		walk, _ := response["rank_walk"].(map[string]any)
		next, _ := walk["next_cursor"].(string)
		args, _ := meta["next_args"].(map[string]any)
		if next == "" {
			if args != nil || meta["has_more"] != false {
				t.Fatalf("last page pagination = %#v, want no continuation", meta)
			}
			return
		}
		if args["rank_cursor"] != next || meta["has_more"] != true {
			t.Fatalf("page %d next_args = %#v, want rank_cursor %q", page, args, next)
		}
		token = next
	}
	t.Fatal("walk did not end")
}
