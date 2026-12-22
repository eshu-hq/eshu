// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/ask/catalog"
	"github.com/eshu-hq/eshu/go/internal/mcp"
	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
	"github.com/eshu-hq/eshu/go/internal/mcp/router"
	"github.com/eshu-hq/eshu/go/internal/mcp/router/rank"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// responseBudget is the default MCP response-size ceiling every tools/call
// result must fit (internal/mcp dispatch budget, 64 KiB).
const responseBudget = 64 * 1024

// oversizedRows is how many rows the fake backend returns for a list page;
// at rowPadding bytes each the page is several times the budget.
const (
	oversizedRows = 200
	rowPadding    = 2048
)

// oversizedOffsetPage is an offset-paged envelope well over the budget, with
// canonical PaginationMetadata and a count witness, keyed by results.
func oversizedOffsetPage() []byte {
	rows := make([]map[string]any, 0, oversizedRows)
	for i := 0; i < oversizedRows; i++ {
		rows = append(rows, map[string]any{"id": fmt.Sprintf("row-%03d", i), "body": strings.Repeat("x", rowPadding)})
	}
	body, _ := json.Marshal(map[string]any{
		"data": map[string]any{
			"results": rows, "count": oversizedRows, "limit": oversizedRows, "offset": 0, "truncated": true,
			"pagination": map[string]any{
				"mode": "offset", "returned": oversizedRows, "limit": oversizedRows, "total_count": oversizedRows * 2,
				"total_count_accuracy": "exact", "total_pages": 2, "current_page": 1, "has_more": true,
				"next_args": map[string]any{"offset": oversizedRows},
			},
		},
		"truth": conformanceTruth(), "error": nil,
	})
	return body
}

// conformanceTruth is a real truth envelope, as every query handler sends.
func conformanceTruth() *querycontract.TruthEnvelope {
	return &querycontract.TruthEnvelope{
		Level:   querycontract.TruthLevelDerived,
		Profile: querycontract.ProfileLocalAuthoritative,
		Basis:   querycontract.TruthBasisSemanticFacts,
		Reason:  "synthetic oversized page for the MCP budget conformance gate",
	}
}

// oversizedObject is a single object over the budget with no row array, so
// no tool can page it.
func oversizedObject() []byte {
	body, _ := json.Marshal(map[string]any{
		"data":  map[string]any{"blob": strings.Repeat("y", 4*responseBudget)},
		"truth": conformanceTruth(), "error": nil,
	})
	return body
}

// resultBytes is the serialized size of a tools/call result.
func resultBytes(t *testing.T, result map[string]any) int {
	t.Helper()
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("re-encode tools/call result: %v", err)
	}
	return len(raw)
}

// envelopeOf returns the {data, truth, error} envelope of a tools/call result
// from structuredContent or, for a resource-only result, the embedded
// resource text.
func envelopeOf(t *testing.T, result map[string]any) map[string]any {
	t.Helper()
	if structured, ok := result["structuredContent"].(map[string]any); ok {
		return structured
	}
	content, _ := result["content"].([]any)
	for _, raw := range content {
		item, _ := raw.(map[string]any)
		resource, _ := item["resource"].(map[string]any)
		text, _ := resource["text"].(string)
		if text == "" {
			continue
		}
		var envelope map[string]any
		if err := json.Unmarshal([]byte(text), &envelope); err == nil {
			return envelope
		}
	}
	t.Fatalf("tools/call result carries no envelope: %.300v", result)
	return nil
}

func replyWith(body []byte) func(*http.Request) (int, []byte) {
	return func(*http.Request) (int, []byte) { return http.StatusOK, body }
}

// TestOffsetToolsAutoPageOversizedResponses is the generic budget-paging gate:
// for every read-only tool that declares offset, an offset-paged response
// over the budget comes back as the largest whole-row page that fits, with a
// continuation, re-minted pagination, and response hints, never as
// mcp_response_over_budget.
func TestOffsetToolsAutoPageOversizedResponses(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.backend.reply = replyWith(oversizedOffsetPage())
	checked := 0
	for _, tool := range mcp.ReadOnlyTools() {
		schema := jsonSchema(t, tool)
		props, _ := schema["properties"].(map[string]any)
		if props["offset"] == nil {
			continue
		}
		checked++
		_, result := h.callTool(t, tool.Name, toolArgs(tool.Name, schema))
		h.backend.drain()
		if size := resultBytes(t, result); size > responseBudget {
			t.Errorf("%s: result is %d bytes, want <= %d", tool.Name, size, responseBudget)
		}
		envelope := envelopeOf(t, result)
		if envelope["error"] != nil {
			t.Errorf("%s: oversized offset page answered error %v, want a budget page", tool.Name, envelope["error"])
			continue
		}
		data, _ := envelope["data"].(map[string]any)
		rows, _ := data["results"].([]any)
		pagination, _ := data["pagination"].(map[string]any)
		switch {
		case len(rows) == 0 || len(rows) >= oversizedRows:
			t.Errorf("%s: page kept %d of %d rows, want a cut page", tool.Name, len(rows), oversizedRows)
		case data["truncated"] != true || data["response_hints"] == nil:
			t.Errorf("%s: truncated = %v response_hints = %v, want true and present", tool.Name, data["truncated"], data["response_hints"])
		case data["next_offset"] != float64(len(rows)):
			t.Errorf("%s: next_offset = %v, want %d", tool.Name, data["next_offset"], len(rows))
		case pagination["returned"] != float64(len(rows)) || pagination["has_more"] != true:
			t.Errorf("%s: pagination = %v, want returned %d has_more true", tool.Name, pagination, len(rows))
		}
	}
	if checked == 0 {
		t.Fatal("no read-only tool declares offset; the registry did not load")
	}
}

// TestUnpageableOversizedResponsesAreRefusedWithinBudget covers a direct call
// and a call_tool call whose result has no row array to page: both answer the
// bounded mcp_response_over_budget envelope.
func TestUnpageableOversizedResponsesAreRefusedWithinBudget(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.backend.reply = replyWith(oversizedObject())
	args := map[string]any{"fact_kind": "conformance"}
	for name, call := range map[string]func() map[string]any{
		"direct": func() map[string]any {
			_, result := h.callTool(t, "get_fact_schema_version", args)
			return result
		},
		"call_tool": func() map[string]any {
			_, result := h.callTool(t, router.CallToolName, map[string]any{"name": "get_fact_schema_version", "arguments": args})
			return result
		},
	} {
		result := call()
		requireOverBudget(t, name, result)
	}
}

// TestRouterResultsPassTheBudget runs find_tool with a real ranker at its
// largest limit, and call_tool rejections, and requires each to fit.
func TestRouterResultsPassTheBudget(t *testing.T) {
	t.Parallel()

	h := newHarness(t, mcp.WithRouterRanker(func(tools []toolcontract.ToolDefinition, entries map[string]catalog.Entry) router.Ranker {
		return rank.New(tools, entries)
	}))
	limit := findToolMaxLimit(t)
	_, found := h.callTool(t, router.FindToolName, map[string]any{"intent": "list repositories services workloads dependencies findings", "limit": limit})
	if size := resultBytes(t, found); size > responseBudget {
		t.Errorf("find_tool limit %v result is %d bytes, want <= %d", limit, size, responseBudget)
	}
	if found["isError"] == true {
		t.Errorf("find_tool with a ranker answered an error: %.300v", found)
	}
	_, unknown := h.callTool(t, router.CallToolName, map[string]any{"name": "no_such_tool", "arguments": map[string]any{}})
	requireRejected(t, "call_tool unknown tool", unknown)
	_, invalid := h.callTool(t, router.CallToolName, map[string]any{"name": "get_fact_schema_version", "arguments": map[string]any{"fact_kind": 7}})
	requireRejected(t, "call_tool invalid arguments", invalid)
	// 4*responseBudget (256 KiB) exceeds the 64 KiB response budget by 4x while
	// staying under the 1 MiB HTTP MaxBytesReader cap so the request reaches
	// call_tool's rejection path.
	_, huge := h.callTool(t, router.CallToolName, map[string]any{"name": strings.Repeat("n", 4*responseBudget), "arguments": map[string]any{}})
	requireRejected(t, "call_tool oversized name", huge)
	if calls := h.backend.drain(); len(calls) != 0 {
		t.Errorf("rejected call_tool requests reached the backend: %v", calls)
	}
}

// findToolMaxLimit reads find_tool's advertised limit maximum.
func findToolMaxLimit(t *testing.T) any {
	t.Helper()
	for _, tool := range router.Tools() {
		if tool.Name != router.FindToolName {
			continue
		}
		props, _ := jsonSchema(t, tool)["properties"].(map[string]any)
		limit, _ := props["limit"].(map[string]any)
		if maximum, ok := limit["maximum"]; ok {
			return maximum
		}
		t.Fatal("find_tool limit has no maximum")
	}
	t.Fatal("router.Tools() has no find_tool")
	return nil
}

// requireRejected requires an isError result that fits the budget.
func requireRejected(t *testing.T, name string, result map[string]any) {
	t.Helper()
	if result["isError"] != true {
		t.Errorf("%s: isError = %v, want true", name, result["isError"])
	}
	if size := resultBytes(t, result); size > responseBudget {
		t.Errorf("%s: result is %d bytes, want <= %d", name, size, responseBudget)
	}
}

// overBudgetCode is the error code of the bounded over-budget envelope.
const overBudgetCode = "mcp_response_over_budget"

// requireOverBudget requires the bounded mcp_response_over_budget envelope.
func requireOverBudget(t *testing.T, name string, result map[string]any) {
	t.Helper()
	if size := resultBytes(t, result); size > responseBudget {
		t.Errorf("%s: result is %d bytes, want <= %d", name, size, responseBudget)
	}
	envelope := envelopeOf(t, result)
	envelopeErr, _ := envelope["error"].(map[string]any)
	if envelopeErr["code"] != overBudgetCode {
		t.Errorf("%s: error = %v, want code %s", name, envelope["error"], overBudgetCode)
	}
}
