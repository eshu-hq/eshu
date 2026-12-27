// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/apicontract/resultshape"
)

func TestStructuredVsDualAndCompactRendering(t *testing.T) {
	t.Parallel()

	env := apicontract.ResponseEnvelope{
		Data: map[string]any{"store": "sqlite", "symbols": []map[string]any{{"name": "Main"}}},
		Truth: &apicontract.TruthEnvelope{
			Level:      apicontract.TruthLevelExact,
			Capability: "localgraph.find_symbol",
			Profile:    apicontract.ProfileLocalLightweight,
			Basis:      apicontract.TruthBasisSemanticFacts,
			Freshness:  apicontract.TruthFreshness{State: apicontract.FreshnessFresh},
		},
	}

	structuredRes, cut, _, err := RenderEnvelope(ToolFindSymbol, env, RenderOptions{
		Shape:   resultshape.Structured,
		Compact: true,
	})
	if err != nil || cut {
		t.Fatalf("RenderEnvelope(structured) err=%v cut=%v", err, cut)
	}
	if len(structuredRes.Content) != 1 || structuredRes.Content[0].Type != "text" {
		t.Fatalf("structured shape should have only 1 text block, got %+v", structuredRes.Content)
	}
	if structuredRes.StructuredContent == nil {
		t.Fatal("structured shape must include structuredContent")
	}

	dualRes, cut, _, err := RenderEnvelope(ToolFindSymbol, env, RenderOptions{
		Shape:   resultshape.Dual,
		Compact: false,
	})
	if err != nil || cut {
		t.Fatalf("RenderEnvelope(dual) err=%v cut=%v", err, cut)
	}
	if len(dualRes.Content) != 2 {
		t.Fatalf("dual shape should have text + embedded resource, got %d blocks", len(dualRes.Content))
	}
	resBlock := dualRes.Content[1]
	if resBlock.Type != "resource" || resBlock.Resource == nil || resBlock.Resource.MIMEType != apicontract.EnvelopeMIMEType {
		t.Fatalf("unexpected resource block: %+v", resBlock)
	}
	if !strings.Contains(resBlock.Resource.Text, "\n  ") {
		t.Errorf("expected indented JSON in dual non-compact mode, got %q", resBlock.Resource.Text)
	}
}

func TestResponseByteBudgetListTruncationAndOverBudgetError(t *testing.T) {
	t.Parallel()

	t.Run("list payload truncates whole rows under 64 KiB", func(t *testing.T) {
		rows := make([]map[string]any, 200)
		payload := strings.Repeat("x", 500)
		for i := range rows {
			rows[i] = map[string]any{
				"uid":       fmt.Sprintf("sym-%03d", i),
				"signature": payload,
			}
		}

		exec := &stubExecutor{
			fn: func(_ context.Context, _ string, _ map[string]any) (apicontract.ResponseEnvelope, error) {
				return apicontract.ResponseEnvelope{
					Data: map[string]any{
						"store":   "sqlite",
						"offset":  10,
						"symbols": rows,
					},
					Truth: &apicontract.TruthEnvelope{
						Level:      apicontract.TruthLevelDerived,
						Capability: "localgraph.find_symbol",
						Profile:    apicontract.ProfileLocalLightweight,
						Basis:      apicontract.TruthBasisSemanticFacts,
						Freshness:  apicontract.TruthFreshness{State: apicontract.FreshnessFresh},
					},
				}, nil
			},
		}

		var logBuf bytes.Buffer
		srv := NewServer(exec, WithLogger(slog.New(slog.NewJSONHandler(&logBuf, nil))))

		req := mustMarshalJSON(t, JSONRPCRequest{
			JSONRPC: JSONRPCVersion,
			ID:      json.RawMessage("1"),
			Method:  "tools/call",
			Params: mustMarshalRaw(t, ToolsCallParams{
				Name:      ToolFindSymbol,
				Arguments: map[string]any{"symbol": "Test"},
			}),
		})
		var out bytes.Buffer
		if err := srv.ServeStdio(context.Background(), bytes.NewReader(append(req, '\n')), &out); err != nil {
			t.Fatalf("ServeStdio() error = %v", err)
		}

		responses := readAllResponses(t, &out)
		resBytes := mustMarshalJSON(t, responses[0].Result)
		if len(resBytes) > DefaultResponseByteBudget {
			t.Fatalf("marshaled ToolResult = %d bytes, exceeds %d budget", len(resBytes), DefaultResponseByteBudget)
		}

		resMap := responses[0].Result.(map[string]any)
		if isErr, _ := resMap["isError"].(bool); isErr {
			t.Fatalf("expected truncated success, got isError=true: %+v", resMap)
		}
		sc := resMap["structuredContent"].(map[string]any)
		truth := sc["truth"].(map[string]any)
		if truth["truncated"] != true || truth["level"] != string(apicontract.TruthLevelPartial) {
			t.Fatalf("truth = %+v, want truncated=true and level=partial", truth)
		}
		omissions := truth["omissions"].([]any)
		if len(omissions) == 0 {
			t.Fatal("expected response_byte_budget omission")
		}
		om := omissions[0].(map[string]any)
		if om["section"] != "symbols" || om["detail"] != "response_byte_budget" || int(om["total"].(float64)) != 200 {
			t.Fatalf("unexpected omission: %+v", om)
		}

		data := sc["data"].(map[string]any)
		kept := data["symbols"].([]any)
		if len(kept) == 0 || len(kept) >= 200 {
			t.Fatalf("kept rows = %d, want 0 < kept < 200", len(kept))
		}
		if data["truncated"] != true {
			t.Errorf("data.truncated = %v, want true", data["truncated"])
		}
		if gotNext := int(data["next_offset"].(float64)); gotNext != 10+len(kept) {
			t.Errorf("data.next_offset = %d, want %d", gotNext, 10+len(kept))
		}

		snap := srv.MetricsSnapshot()
		if snap.BudgetCutsTotal != 1 || snap.BudgetCutsByTool[ToolFindSymbol] != 1 {
			t.Errorf("expected budget cut metric = 1, got %+v", snap)
		}
	})

	t.Run("single oversized item returns mcp_response_over_budget error", func(t *testing.T) {
		exec := &stubExecutor{
			fn: func(_ context.Context, _ string, _ map[string]any) (apicontract.ResponseEnvelope, error) {
				return apicontract.ResponseEnvelope{
					Data: map[string]any{
						"store": "sqlite",
						"symbols": []map[string]any{
							{"uid": "giant", "body": strings.Repeat("Z", DefaultResponseByteBudget+2048)},
						},
					},
					Truth: &apicontract.TruthEnvelope{
						Level:      apicontract.TruthLevelDerived,
						Capability: "localgraph.find_symbol",
						Profile:    apicontract.ProfileLocalLightweight,
						Freshness:  apicontract.TruthFreshness{State: apicontract.FreshnessFresh},
					},
				}, nil
			},
		}

		var logBuf bytes.Buffer
		srv := NewServer(exec, WithLogger(slog.New(slog.NewJSONHandler(&logBuf, nil))))

		req := mustMarshalJSON(t, JSONRPCRequest{
			JSONRPC: JSONRPCVersion,
			ID:      json.RawMessage("1"),
			Method:  "tools/call",
			Params: mustMarshalRaw(t, ToolsCallParams{
				Name:      ToolFindSymbol,
				Arguments: map[string]any{"symbol": "Giant"},
			}),
		})
		var out bytes.Buffer
		if err := srv.ServeStdio(context.Background(), bytes.NewReader(append(req, '\n')), &out); err != nil {
			t.Fatalf("ServeStdio() error = %v", err)
		}

		responses := readAllResponses(t, &out)
		resBytes := mustMarshalJSON(t, responses[0].Result)
		if len(resBytes) > DefaultResponseByteBudget {
			t.Fatalf("over-budget error ToolResult = %d bytes, exceeds budget", len(resBytes))
		}
		resMap := responses[0].Result.(map[string]any)
		if isErr, _ := resMap["isError"].(bool); !isErr {
			t.Fatalf("expected isError=true for oversized single row, got %+v", resMap)
		}
		sc := resMap["structuredContent"].(map[string]any)
		errObj := sc["error"].(map[string]any)
		if errObj["code"] != string(ErrorCodeResponseOverBudget) {
			t.Fatalf("error code = %v, want %s", errObj["code"], ErrorCodeResponseOverBudget)
		}
		msg, _ := errObj["message"].(string)
		for _, hint := range []string{"fields", "limit", "max_depth"} {
			if !strings.Contains(msg, hint) {
				t.Errorf("error message %q missing narrowing hint %q", msg, hint)
			}
		}
	})
}

func TestBudgetCutUpdatesDataCountToMatchTrimmedSlice(t *testing.T) {
	t.Parallel()

	items := make([]map[string]any, 20)
	for i := range items {
		items[i] = map[string]any{
			"name":    "Sym",
			"padding": strings.Repeat("x", 400),
		}
	}
	env := apicontract.ResponseEnvelope{
		Data: map[string]any{
			"store":  "sqlite",
			"items":  items,
			"count":  len(items),
			"total":  len(items),
			"offset": 0,
		},
		Truth: &apicontract.TruthEnvelope{
			Level:      apicontract.TruthLevelDerived,
			Capability: "localgraph.find_symbol",
			Profile:    apicontract.ProfileLocalLightweight,
			Freshness:  apicontract.TruthFreshness{State: apicontract.FreshnessFresh},
		},
	}

	res, cut, _, err := RenderEnvelope(ToolFindSymbol, env, RenderOptions{
		Shape:      resultshape.Structured,
		Compact:    true,
		ByteBudget: 2500,
	})
	if err != nil {
		t.Fatalf("RenderEnvelope() error = %v", err)
	}
	if !cut {
		t.Fatal("expected budget cut")
	}
	rendered := res.StructuredContent.(apicontract.ResponseEnvelope)
	dataMap := rendered.Data.(map[string]any)
	trimmedItems := dataMap["items"].([]any)
	gotCount, ok := intFromAny(dataMap["count"])
	if !ok || gotCount != len(trimmedItems) {
		t.Fatalf("data.count = %v, want %d to match trimmed items length", dataMap["count"], len(trimmedItems))
	}
}
