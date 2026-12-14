// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// offsetRowsHandler answers like an offset-paged list route: it honors the
// offset and limit the dispatcher sends and returns rows of rowBytes each
// under collection, with the canonical count, offset, limit, and pagination
// fields.
func offsetRowsHandler(collection string, total, rowBytes int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		offset, limit := 0, total
		if raw := r.URL.Query().Get("offset"); raw != "" {
			offset, _ = strconv.Atoi(raw)
		}
		if raw := r.URL.Query().Get("limit"); raw != "" {
			limit, _ = strconv.Atoi(raw)
		}
		if r.Body != nil {
			var body struct {
				Offset *int `json:"offset"`
				Limit  *int `json:"limit"`
			}
			if json.NewDecoder(r.Body).Decode(&body) == nil {
				if body.Offset != nil {
					offset = *body.Offset
				}
				if body.Limit != nil {
					limit = *body.Limit
				}
			}
		}
		rows := []any{}
		for i := offset; i < total && len(rows) < limit; i++ {
			rows = append(rows, map[string]any{
				"id":     fmt.Sprintf("row-%04d", i),
				"blob":   strings.Repeat("x", rowBytes),
				"nested": map[string]any{"keep": i, "drop": strings.Repeat("y", 64)},
			})
		}
		query.WriteSuccess(w, r, http.StatusOK, map[string]any{
			collection: rows,
			"count":    len(rows),
			"limit":    limit,
			"offset":   offset,
			"pagination": map[string]any{
				"mode": "offset", "returned": len(rows), "limit": limit, "has_more": false,
				"suggested_rollup_tool": "count_infra_resources",
			},
		}, query.BuildTruthEnvelope(
			query.ProfileLocalAuthoritative,
			"code_search.fuzzy_symbol",
			query.TruthBasisContentIndex,
			"test rows",
		))
	})
}

func toolsCall(t *testing.T, handler http.Handler, name string, args map[string]any, opts ...ServerOption) mcpToolResult {
	t.Helper()
	params, err := json.Marshal(map[string]any{"name": name, "arguments": args})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	server := NewServer(handler, slog.New(slog.NewTextHandler(io.Discard, nil)), opts...)
	resp := server.handleMessage(context.Background(), &jsonrpcRequest{
		JSONRPC: "2.0", ID: float64(1), Method: "tools/call", Params: params,
	}, "")
	if resp == nil || resp.Error != nil {
		t.Fatalf("handleMessage(%s) = %#v, want a tool result", name, resp)
	}
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var result mcpToolResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	return result
}

func resultData(t *testing.T, result mcpToolResult) map[string]any {
	t.Helper()
	if len(result.Content) < 2 || result.Content[1].Resource == nil {
		t.Fatalf("content = %#v, want an envelope resource", result.Content)
	}
	var envelope struct {
		Data  map[string]any `json:"data"`
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal([]byte(result.Content[1].Resource.Text), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if envelope.Error != nil {
		t.Fatalf("envelope error = %#v, want success", envelope.Error)
	}
	return envelope.Data
}

func wireBytes(t *testing.T, value any) int {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return len(raw)
}

func TestGenericBudgetPagingWalksEveryRowWithinSixtyFourKiB(t *testing.T) {
	t.Parallel()

	const total, rowBytes = 100, 2048
	handler := offsetRowsHandler("findings", total, rowBytes)
	seen := map[string]bool{}
	offset := 0
	for pages := 0; ; pages++ {
		if pages > total {
			t.Fatal("paging does not advance")
		}
		result := toolsCall(t, handler, "investigate_hardcoded_secrets",
			map[string]any{"repo_id": "r", "limit": total, "offset": offset})
		if result.IsError {
			t.Fatalf("offset %d: tool error %#v, want a page", offset, result)
		}
		if size := wireBytes(t, result); size > 64*1024 {
			t.Fatalf("offset %d: wire bytes = %d, want <= 65536", offset, size)
		}
		data := resultData(t, result)
		rows, _ := data["findings"].([]any)
		for _, row := range rows {
			id, _ := row.(map[string]any)["id"].(string)
			if seen[id] {
				t.Fatalf("row %s returned twice", id)
			}
			seen[id] = true
		}
		next, more := data["next_offset"].(float64)
		if !more {
			break
		}
		if data["truncated"] != true || data["count"] != float64(len(rows)) {
			t.Fatalf("offset %d: truncated=%v count=%v rows=%d", offset, data["truncated"], data["count"], len(rows))
		}
		pagination, _ := data["pagination"].(map[string]any)
		args, _ := pagination["next_args"].(map[string]any)
		if pagination["returned"] != float64(len(rows)) || pagination["has_more"] != true || args["offset"] != next {
			t.Fatalf("offset %d: pagination = %#v, want returned=%d next_args.offset=%v", offset, pagination, len(rows), next)
		}
		hints, _ := data["response_hints"].(map[string]any)
		if hints["fields_hint"] == nil || hints["suggested_rollup_tool"] != "count_infra_resources" {
			t.Fatalf("offset %d: response_hints = %#v", offset, hints)
		}
		offset = int(next)
	}
	if len(seen) != total {
		t.Fatalf("rows seen = %d, want %d", len(seen), total)
	}
}

func TestCursorPagedResponseIsNeverCutByOffset(t *testing.T) {
	t.Parallel()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rows := []any{}
		for i := 0; i < 100; i++ {
			rows = append(rows, map[string]any{"id": i, "blob": strings.Repeat("x", 2048)})
		}
		query.WriteSuccess(w, r, http.StatusOK, map[string]any{
			"findings": rows, "count": len(rows), "limit": 100,
			"next_cursor": "opaque",
			"pagination":  map[string]any{"mode": "cursor", "returned": len(rows)},
		}, query.BuildTruthEnvelope(query.ProfileLocalAuthoritative, "code_search.fuzzy_symbol", query.TruthBasisContentIndex, "t"))
	})
	result := toolsCall(t, handler, "investigate_hardcoded_secrets", map[string]any{"repo_id": "r"})
	if !result.IsError {
		t.Fatalf("cursor-paged over-budget response = %#v, want the over-budget error (no offset cut)", result)
	}
}

func TestFieldsArgumentProjectsRowsAndIsNotSentToTheRoute(t *testing.T) {
	t.Parallel()

	var sent string
	inner := offsetRowsHandler("findings", 20, 1024)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sent = string(raw) + "?" + r.URL.RawQuery
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
		inner.ServeHTTP(w, r)
	})
	full := toolsCall(t, handler, "investigate_hardcoded_secrets", map[string]any{"repo_id": "r", "limit": 20})
	slim := toolsCall(t, handler, "investigate_hardcoded_secrets",
		map[string]any{"repo_id": "r", "limit": 20, "fields": []any{"id", "nested.keep"}})
	if strings.Contains(sent, "fields") {
		t.Fatalf("route request carries fields: %q", sent)
	}
	if slim.IsError || wireBytes(t, slim)*3 > wireBytes(t, full) {
		t.Fatalf("projected bytes = %d, full = %d, want under a third", wireBytes(t, slim), wireBytes(t, full))
	}
	data := resultData(t, slim)
	if data["count"] != float64(20) || data["limit"] != float64(20) || data["pagination"] == nil {
		t.Fatalf("control keys lost: %#v", data)
	}
	row := data["findings"].([]any)[1].(map[string]any)
	nested, _ := row["nested"].(map[string]any)
	if len(row) != 2 || row["id"] != "row-0001" || len(nested) != 1 || nested["keep"] != float64(1) {
		t.Fatalf("projected row = %#v", row)
	}
}

func TestMalformedFieldsIsAStructuredToolError(t *testing.T) {
	t.Parallel()

	handler := offsetRowsHandler("findings", 1, 8)
	for name, value := range map[string]any{
		"not an array": "id",
		"bad char":     []any{"id;drop"},
		"too deep":     []any{"a.b.c.d.e"},
		"empty part":   []any{"a..b"},
		"not a string": []any{1},
	} {
		result := toolsCall(t, handler, "investigate_hardcoded_secrets", map[string]any{"repo_id": "r", "fields": value})
		if !result.IsError {
			t.Errorf("%s: fields=%v accepted, want a tool error", name, value)
			continue
		}
		raw, _ := json.Marshal(result)
		if !strings.Contains(string(raw), "invalid_argument") {
			t.Errorf("%s: error = %s, want invalid_argument", name, raw)
		}
	}
}

func TestRouterAndDispatchErrorResponsesAreBudgeted(t *testing.T) {
	t.Parallel()

	huge := strings.Repeat("x", 200*1024)
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(huge))
	})
	for name, call := range map[string]mcpToolResult{
		"plain dispatch error": toolsCall(t, handler, "investigate_hardcoded_secrets", map[string]any{"repo_id": "r"}),
		"routed dispatch error": toolsCall(t, handler, "call_tool", map[string]any{
			"name": "investigate_hardcoded_secrets", "arguments": map[string]any{"repo_id": "r"},
		}),
		"router rejection echo": toolsCall(t, handler, "call_tool", map[string]any{
			"name":      "investigate_hardcoded_secrets",
			"arguments": map[string]any{"repo_id": "r", strings.Repeat("k", 100*1024): 1},
		}),
	} {
		if !call.IsError {
			t.Errorf("%s: IsError = false, want true", name)
		}
		if size := wireBytes(t, call); size > 64*1024 {
			t.Errorf("%s: wire bytes = %d, want <= 65536", name, size)
		}
	}
}

// A route that does not forward offset cannot honor a next_offset, so its
// over-budget response must stay an error rather than a page that loops.
// get_repository_stats with a repo_id selects the single-repository stats
// route, which drops offset (it applies only to the repo_id-omitted list
// mode). analyze_code_relationships no longer serves as the example:
// every query type, dead_code included, forwards offset (#12742).
func TestRouteThatDropsOffsetIsNeverPaged(t *testing.T) {
	t.Parallel()

	handler := offsetRowsHandler("findings", 100, 2048)
	result := toolsCall(t, handler, "get_repository_stats",
		map[string]any{"repo_id": "r", "limit": 100})
	if !result.IsError {
		t.Fatal("route drops offset, want the over-budget error instead of a page")
	}
	paged := toolsCall(t, handler, "analyze_code_relationships",
		map[string]any{"query_type": "find_callers", "target": "f", "limit": 100})
	if paged.IsError {
		t.Fatalf("story route forwards offset, want a page, got %#v", paged)
	}
}

func TestPagedOffsetStopsAtSchemaMaximum(t *testing.T) {
	t.Parallel()

	handler := offsetRowsHandler("findings", 20000, 2048)
	result := toolsCall(t, handler, "get_code_relationship_story",
		map[string]any{"target": "f", "limit": 100, "offset": 9999})
	if result.IsError {
		t.Fatalf("want a page, got %#v", result)
	}
	data := resultData(t, result)
	pagination, _ := data["pagination"].(map[string]any)
	if _, ok := data["next_offset"]; ok || pagination["next_args"] != nil || data["truncated"] != true {
		t.Fatalf("next_offset past the schema maximum: data.next_offset=%v next_args=%v", data["next_offset"], pagination["next_args"])
	}
}

func TestCallToolProjectsItsTargetWithEitherFieldsPosition(t *testing.T) {
	t.Parallel()

	handler := offsetRowsHandler("findings", 3, 16)
	target := map[string]any{"repo_id": "r", "limit": 3}
	for name, args := range map[string]map[string]any{
		"top level": {"name": "investigate_hardcoded_secrets", "arguments": target, "fields": []any{"id"}},
		"nested": {
			"name":      "investigate_hardcoded_secrets",
			"arguments": map[string]any{"repo_id": "r", "limit": 3, "fields": []any{"id"}},
		},
	} {
		result := toolsCall(t, handler, "call_tool", args)
		if result.IsError {
			t.Fatalf("%s: call_tool error = %#v", name, result.Content)
		}
		row := resultData(t, result)["findings"].([]any)[0].(map[string]any)
		if len(row) != 1 || row["id"] != "row-0000" {
			t.Errorf("%s: row = %#v, want only id", name, row)
		}
	}
}
