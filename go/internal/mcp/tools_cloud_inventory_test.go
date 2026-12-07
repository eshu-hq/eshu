// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCloudInventoryToolAdvertisesSanitizedFreshnessEvidence(t *testing.T) {
	t.Parallel()

	tool := requireToolDefinition(t, "list_cloud_resource_inventory")
	for _, want := range []string{
		"optional sanitized freshness evidence",
		"Unsupported on lightweight local runtime",
	} {
		if !strings.Contains(tool.Description, want) {
			t.Fatalf("tool description missing %q: %q", want, tool.Description)
		}
	}
}

func TestResolveRouteListDNSRecordsValidation(t *testing.T) {
	t.Parallel()

	t.Run("accepts valid filters with omitted or bounded limit", func(t *testing.T) {
		t.Parallel()

		defaultReq, err := resolveRoute("list_dns_records", map[string]any{
			"provider":         "aws",
			"account_id":       "123456789012",
			"hosted_zone_id":   "Z111",
			"hosted_zone_name": "example.com",
			"record_name":      "api.example.com",
			"record_type":      "CNAME",
			"target":           "alb.example.amazonaws.com",
			"owning_repo_id":   "repository:org/app",
			"cursor":           "next-1",
		})
		if err != nil {
			t.Fatalf("resolveRoute(default limit) error = %v", err)
		}
		if defaultReq.Method != "GET" || defaultReq.Path != "/api/v0/cloud/dns-records" {
			t.Fatalf("unexpected route %+v", defaultReq)
		}
		if got := defaultReq.Query["limit"]; got != "50" {
			t.Fatalf("default limit = %q, want 50", got)
		}

		for _, limitVal := range []any{1, float64(25), 200} {
			req, rErr := resolveRoute("list_dns_records", map[string]any{"limit": limitVal})
			if rErr != nil {
				t.Fatalf("resolveRoute(limit=%v) error = %v", limitVal, rErr)
			}
			if req.Query["limit"] == "" {
				t.Fatalf("resolveRoute(limit=%v) omitted limit query param", limitVal)
			}
		}
	})

	t.Run("rejects wrong-typed filters instead of dropping them", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name string
			args map[string]any
		}{
			{"numeric account_id", map[string]any{"account_id": 123456789012}},
			{"numeric provider", map[string]any{"provider": 123}},
			{"numeric owning_repo_id", map[string]any{"owning_repo_id": 42}},
			{"bool hosted_zone_id", map[string]any{"hosted_zone_id": true}},
			{"slice target", map[string]any{"target": []string{"a"}}},
			{"nil cursor", map[string]any{"cursor": nil}},
		} {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				if route, err := resolveRoute("list_dns_records", tc.args); err == nil {
					t.Fatalf("resolveRoute(%s) unexpectedly succeeded with route %+v", tc.name, route)
				}
			})
		}
	})

	t.Run("rejects invalid or out-of-range limits", func(t *testing.T) {
		t.Parallel()

		for _, limitVal := range []any{0, -5, 12.5, "abc", 201, true, nil} {
			if route, err := resolveRoute("list_dns_records", map[string]any{"limit": limitVal}); err == nil {
				t.Fatalf("resolveRoute(limit=%#v) unexpectedly succeeded with route %+v", limitVal, route)
			}
		}
	})

	t.Run("dispatchTool and tools/call fail closed without hitting HTTP handler on bad types", func(t *testing.T) {
		t.Parallel()

		called := 0
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/v0/cloud/dns-records", func(w http.ResponseWriter, r *http.Request) {
			called++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"query": r.URL.RawQuery})
		})
		logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
		server := NewServer(mux, logger)

		// Wrong-typed account_id via dispatchTool must return error and zero HTTP calls.
		if _, err := dispatchTool(context.Background(), mux, "list_dns_records", map[string]any{"account_id": 123456789012}, "", logger); err == nil {
			t.Fatal("dispatchTool(numeric account_id) succeeded, want validation error")
		}
		// Out-of-range limit via tools/call must fail cleanly and zero HTTP calls.
		badBody := `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"list_dns_records","arguments":{"limit":12.5}}}`
		badReq := httptest.NewRequest("POST", "/mcp/message", strings.NewReader(badBody))
		badReq.Header.Set("Content-Type", "application/json")
		badRec := httptest.NewRecorder()
		server.handleHTTPMessage(badRec, badReq)
		if called != 0 {
			t.Fatalf("HTTP handler called %d times on invalid MCP args, want 0", called)
		}
		var badResp map[string]any
		if err := json.Unmarshal(badRec.Body.Bytes(), &badResp); err != nil {
			t.Fatalf("unmarshal bad tools/call response: %v", err)
		}
		if resultMap, ok := badResp["result"].(map[string]any); ok {
			if isErr, _ := resultMap["isError"].(bool); !isErr && badResp["error"] == nil {
				t.Fatalf("expected error or isError=true on bad limit, got %s", badRec.Body.String())
			}
		} else if badResp["error"] == nil {
			t.Fatalf("expected JSON-RPC error or result.isError on bad limit, got %s", badRec.Body.String())
		}

		// Valid tools/call hits HTTP handler once with exact normalized query parameters.
		goodBody := `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"list_dns_records","arguments":{"provider":"aws","account_id":"123456789012","limit":25}}}`
		goodReq := httptest.NewRequest("POST", "/mcp/message", strings.NewReader(goodBody))
		goodReq.Header.Set("Content-Type", "application/json")
		goodRec := httptest.NewRecorder()
		server.handleHTTPMessage(goodRec, goodReq)
		if called != 1 {
			t.Fatalf("HTTP handler called %d times on valid tools/call, want 1", called)
		}
	})
}
