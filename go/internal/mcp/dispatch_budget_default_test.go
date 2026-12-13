// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// The route-sized tests in this package name routeSizedResponseByteBudget. The
// tests below dispatch the same real handlers at the default budget and pin how
// an agent gets an answer: an offset page is cut to fit, and a reply that
// cannot be paged is refused and then fits once fields narrows its items.

func dispatchAtDefault(t *testing.T, handler http.Handler, tool string, args map[string]any) *dispatchResult {
	t.Helper()
	result, err := dispatchTool(context.Background(), handler, tool, args, "",
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil || result == nil || result.Envelope == nil {
		t.Fatalf("dispatchTool(%s) = (%#v, %v), want an envelope", tool, result, err)
	}
	if size := estimateResponseBytes(result); size > defaultToolResponseByteBudget {
		t.Fatalf("%s response = %d bytes, want <= %d", tool, size, defaultToolResponseByteBudget)
	}
	return result
}

func TestDefaultBudgetPagesOffsetRowsFromRealHandlers(t *testing.T) {
	t.Parallel()

	repo := sourceCacheBudgetRepoID
	for name, store := range map[string]func() *sourceCacheBudgetStore{
		"source_cache": newSourceCacheBudgetStore,
		"docstring":    newDocstringBudgetStore,
	} {
		for tool, args := range map[string]map[string]any{
			"find_symbol":            {"symbol": "handleRequest", "repo_id": repo},
			"inspect_code_inventory": {"repo_id": repo, "inventory_kind": "entity", "entity_kind": "function"},
		} {
			t.Run(name+"/"+tool, func(t *testing.T) {
				t.Parallel()

				result := dispatchAtDefault(t, sourceCacheBudgetMux(store()), tool, args)
				if result.IsError {
					t.Fatalf("%s error = %#v, want a budget page", tool, result.Envelope.Error)
				}
				data, _ := result.Envelope.Data.(map[string]any)
				rows, _ := data["results"].([]any)
				if len(rows) == 0 || len(rows) >= 20 || data["truncated"] != true {
					t.Fatalf("%s rows = %d truncated = %v, want a cut page", tool, len(rows), data["truncated"])
				}
				if got := numberValue(data["next_offset"]); got != len(rows) {
					t.Fatalf("%s next_offset = %v, want %d", tool, data["next_offset"], len(rows))
				}
			})
		}
	}
	t.Run("docstring/find_dead_code", func(t *testing.T) {
		t.Parallel()

		result := dispatchAtDefault(t, siblingDocstringMux(), "find_dead_code", map[string]any{"repo_id": "repo-1"})
		if result.IsError {
			t.Fatalf("find_dead_code error = %#v, want a budget page", result.Envelope.Error)
		}
		data, _ := result.Envelope.Data.(map[string]any)
		rows, _ := data["results"].([]any)
		if len(rows) == 0 || data["truncated"] != true {
			t.Fatalf("find_dead_code rows = %d truncated = %v, want a cut page", len(rows), data["truncated"])
		}
		if got := numberValue(data["next_offset"]); got != len(rows) {
			t.Fatalf("find_dead_code next_offset = %v, want %d", data["next_offset"], len(rows))
		}
	})
}

func TestDefaultBudgetRefusalRecoversWithFields(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		tool string
		mux  func() http.Handler
		args map[string]any
		// fields is the recovery selection; nil names the row identity.
		fields []any
		// rows counts the items the recovered reply must still hold.
		rows func(data map[string]any) int
	}{
		"investigate_dead_code": {
			tool: "investigate_dead_code",
			mux:  func() http.Handler { return deadCodeBudgetMux(newDeadCodeBudgetStore(0)) },
			args: map[string]any{"repo_id": deadCodeBudgetProducerRepoID}, rows: bucketRows,
		},
		"find_cross_repo_dead_code": {
			tool: "find_cross_repo_dead_code",
			mux:  func() http.Handler { return deadCodeBudgetMux(newDeadCodeBudgetStore(2)) },
			args: map[string]any{"repo_id": deadCodeBudgetProducerRepoID}, rows: bucketRows,
		},
		"get_service_story": {
			tool: "get_service_story",
			mux: func() http.Handler {
				return serviceStoryLargeHandler(t, querycontract.ContextEvidenceDetailHandles)
			},
			args:   map[string]any{"service_name": "checkout-service"},
			fields: []any{"story", "story_sections", "service_identity"},
			rows: func(data map[string]any) int {
				if data["story"] == nil {
					return 0
				}
				return 1
			},
		},
		"calculate_cyclomatic_complexity": {
			tool: "calculate_cyclomatic_complexity", mux: siblingDocstringMux,
			args: map[string]any{"repo_id": "repo-1", "entity_id": "fn-000"},
			rows: func(data map[string]any) int {
				if data["name"] == nil {
					return 0
				}
				return 1
			},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			refused := dispatchAtDefault(t, tt.mux(), tt.tool, tt.args)
			if !refused.IsError || refused.Envelope.Error == nil ||
				refused.Envelope.Error.Code != errorCodeResponseOverBudget {
				t.Fatalf("%s default reply = %#v, want mcp_response_over_budget", tt.tool, refused.Envelope)
			}

			args := maps.Clone(tt.args)
			args["fields"] = tt.fields
			if tt.fields == nil {
				args["fields"] = []any{"entity_id", "name", "file_path"}
			}
			result := dispatchAtDefault(t, tt.mux(), tt.tool, args)
			if result.IsError {
				t.Fatalf("%s with fields error = %#v, want success", tt.tool, result.Envelope.Error)
			}
			data, _ := result.Envelope.Data.(map[string]any)
			if got := tt.rows(data); got == 0 {
				t.Fatalf("%s with fields kept no items: %v", tt.tool, data)
			}
		})
	}
}

func bucketRows(data map[string]any) int {
	buckets, _ := data["candidate_buckets"].(map[string]any)
	total := 0
	for _, bucket := range buckets {
		rows, _ := bucket.([]any)
		total += len(rows)
	}
	return total
}
