// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"reflect"

	mcpfields "github.com/eshu-hq/eshu/go/internal/mcp/fields"
	resultshape "github.com/eshu-hq/eshu/go/internal/mcp/result/shape"
	"github.com/eshu-hq/eshu/go/internal/mcp/router"
	queryfields "github.com/eshu-hq/eshu/go/internal/query/fields"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type dispatchResult struct {
	Value any
	// NonObjectEncoding marks a structured-only non-object HTTP success. The
	// renderer wraps Value in an object without mutating it.
	NonObjectEncoding string
	// GenericDispatchError selects the bounded summary for a generic error
	// synthesized at the MCP transport boundary. The diagnostic lives once in
	// Envelope.Error.Message, not again in text content.
	GenericDispatchError bool
	Envelope             *querycontract.ResponseEnvelope
	IsError              bool
	ToolName             string
	// ResourceOnly drops the structured copy of a dual-shape result whose two
	// copies exceed the response budget. It is never set under the structured
	// shape, which has no second copy to drop.
	ResourceOnly bool
	// Shape is the wire layout the result is rendered and budgeted in. The zero
	// value renders as resultshape.Dual.
	Shape resultshape.Mode
	// Prebuilt is an already rendered result (a router answer or a dispatch
	// error) that only needs the byte guard.
	Prebuilt *mcpToolResult
	callShaping
}

// callShaping is what the byte guard needs from the originating call.
type callShaping struct {
	// Fields is the fieldset the caller asked for.
	Fields queryfields.Set
	// Args are the caller's arguments, echoed in a recommended next call.
	Args map[string]any
}

// WithResultShape sets the process default tools/call result shape. A
// connection can still choose its own with the shape query parameter. The
// option records the value after resultshape.OrDual, so a value that did not
// come from resultshape.Parse folds to resultshape.Dual instead of reaching
// the render and budget code as a third shape.
func WithResultShape(mode resultshape.Mode) ServerOption {
	return func(s *Server) {
		s.shape = resultshape.OrDual(mode)
	}
}

// processShape returns the shape set by WithResultShape, or resultshape.Dual
// when the option is absent.
func (s *Server) processShape() resultshape.Mode {
	return resultshape.OrDual(s.shape)
}

// ResultShape reports the process default tools/call result shape, which a
// connection can override with the shape query parameter. cmd/mcp-server logs
// it once at startup beside the tool surface.
func (s *Server) ResultShape() resultshape.Mode {
	return s.processShape()
}

// shapeFor returns the result shape for the request ctx serves: the
// connection's override when ctx carries one, otherwise the process default.
// A context with no override is the stdio path.
func (s *Server) shapeFor(ctx context.Context) resultshape.Mode {
	if mode, ok := resultshape.FromContext(ctx); ok {
		return resultshape.OrDual(mode)
	}
	return s.processShape()
}

// renderToolResult keeps MCP response construction shared by the byte guard
// and the transport, so the measured shape is the one sent to clients. The
// dual shape sends a text summary, the payload as an embedded resource, and
// structuredContent (omitted when ResourceOnly). The structured shape sends the
// text summary and structuredContent only.
func renderToolResult(toolName string, result *dispatchResult) mcpToolResult {
	if result.Prebuilt != nil {
		return renderPrebuilt(toolName, result)
	}
	structuredShape := resultshape.OrDual(result.Shape) == resultshape.Structured
	var structuredContent any
	if result.Envelope != nil {
		summaryText := "MCP dispatch failed; details in structuredContent.error"
		if !structuredShape || !result.GenericDispatchError {
			summaryText = summarizeToolText(toolName, result.Envelope)
		}
		summary := mcpContent{Type: "text", Text: summaryText}
		if structuredShape {
			return mcpToolResult{Content: []mcpContent{summary}, StructuredContent: result.Envelope, IsError: result.IsError}
		}
		resourceText, _ := json.Marshal(result.Envelope)
		if !result.ResourceOnly {
			structuredContent = result.Envelope
		}
		return mcpToolResult{
			Content: []mcpContent{
				summary,
				{Type: "resource", Resource: &mcpResource{
					URI: "eshu://tool-result/envelope", MimeType: querycontract.EnvelopeMIMEType,
					Text: string(resourceText),
				}},
			},
			StructuredContent: structuredContent,
			IsError:           result.IsError,
		}
	}
	if structuredShape && result.NonObjectEncoding != "" {
		return mcpToolResult{
			Content:           []mcpContent{{Type: "text", Text: fmt.Sprintf("%s result is in structuredContent.value", toolName)}},
			StructuredContent: map[string]any{"value": result.Value},
			Meta:              map[string]string{"eshu/nonObjectEncoding": result.NonObjectEncoding},
			IsError:           result.IsError,
		}
	}
	summary := mcpContent{Type: "text", Text: summarizePlainToolText(toolName, result.Value)}
	if structuredShape {
		return mcpToolResult{Content: []mcpContent{summary}, StructuredContent: result.Value, IsError: result.IsError}
	}
	resourceText, _ := json.Marshal(result.Value)
	if !result.ResourceOnly {
		structuredContent = result.Value
	}
	return mcpToolResult{
		Content: []mcpContent{
			summary,
			{Type: "resource", Resource: &mcpResource{
				URI: "eshu://tool-result/payload", MimeType: "application/json",
				Text: string(resourceText),
			}},
		},
		StructuredContent: structuredContent,
		IsError:           result.IsError,
	}
}

// renderPrebuilt returns a prebuilt result, dropping the duplicate copy when
// the guard asked for a single one: the text under structured, the structured
// content otherwise (the text or resource block carries the same JSON).
func renderPrebuilt(toolName string, result *dispatchResult) mcpToolResult {
	out := *result.Prebuilt
	if !result.ResourceOnly {
		return out
	}
	if resultshape.OrDual(result.Shape) == resultshape.Structured && out.StructuredContent != nil {
		out.Content = []mcpContent{{Type: "text", Text: toolName + " result is in structuredContent"}}
		return out
	}
	out.StructuredContent = nil
	return out
}

// budgetPrebuilt passes a rendered result through the byte guard.
func budgetPrebuilt(mode resultshape.Mode, toolName string, result mcpToolResult, logger *slog.Logger, budget int) mcpToolResult {
	return renderToolResult(toolName, applyResponseBudget(&dispatchResult{
		Prebuilt: &result, IsError: result.IsError, Shape: mode,
	}, toolName, budget, logger))
}

// boundRouterResult projects and budgets an answer the router built itself. A
// dispatched call_tool is already the budgeted tool result and passes through,
// as does a router answer that needs no change.
func boundRouterResult(mode resultshape.Mode, toolName string, out any, set queryfields.Set, logger *slog.Logger, budget int) any {
	answer, ok := out.(router.ToolResult)
	if !ok {
		return out
	}
	rendered := mcpToolResult{StructuredContent: answer.StructuredContent, IsError: answer.IsError}
	for _, content := range answer.Content {
		rendered.Content = append(rendered.Content, mcpContent{Type: content.Type, Text: content.Text})
	}
	projected := false
	if !set.Empty() && !answer.IsError && len(rendered.Content) == 1 {
		if text, ok := projectValue(set, json.RawMessage(rendered.Content[0].Text)).(json.RawMessage); ok {
			rendered.Content[0].Text, rendered.StructuredContent, projected = string(text), text, true
		}
	}
	bounded := budgetPrebuilt(mode, toolName, rendered, logger, budget)
	if !projected && reflect.DeepEqual(bounded, rendered) {
		return answer
	}
	return bounded
}

// routerArguments handles fields on the router tools. find_tool projects its
// own candidates, so the fieldset comes back to the caller. call_tool hands
// fields to its target, unless the target arguments already name some.
func routerArguments(toolName string, args map[string]any) (map[string]any, queryfields.Set, error) {
	clean, set, err := mcpfields.Split(args)
	if err != nil || set.Empty() {
		return clean, queryfields.Set{}, err
	}
	if toolName == router.FindToolName {
		return clean, set, nil
	}
	target, ok := clean["arguments"].(map[string]any)
	if !ok {
		return clean, queryfields.Set{}, nil
	}
	if _, present := target[mcpfields.ArgumentName]; !present {
		target = maps.Clone(target)
		target[mcpfields.ArgumentName] = args[mcpfields.ArgumentName]
		clean["arguments"] = target
	}
	return clean, queryfields.Set{}, nil
}

// invalidFieldsResult is the structured refusal of a malformed fields argument.
func invalidFieldsResult(mode resultshape.Mode, toolName string, err error, logger *slog.Logger, budget int) *dispatchResult {
	envelope := &querycontract.ResponseEnvelope{Error: &querycontract.ErrorEnvelope{
		Code: querycontract.ErrorCodeInvalidArgument, Message: err.Error(), Capability: "mcp.dispatch",
	}}
	return applyResponseBudget(&dispatchResult{
		Value: envelope, Envelope: envelope, IsError: true, Shape: mode,
	}, toolName, budget, logger)
}

// mcpToolErrorResult renders a dispatch failure without a transport budget.
// Callers that can send a tools/call result use mcpToolErrorResultForCall, so
// generic structured errors pass through the exact wire-size guard.
func mcpToolErrorResult(mode resultshape.Mode, err error) mcpToolResult {
	return mcpToolErrorResultForCall(mode, "", err, nil, 0)
}

// mcpToolErrorResultForCall renders typed timeout/cancellation detail as before.
// A generic failure under structured gets an evidence-neutral error envelope,
// measured by the same renderer that sends it. Dual keeps its original bytes
// unless they exceed the budget.
func mcpToolErrorResultForCall(mode resultshape.Mode, toolName string, err error, logger *slog.Logger, budget int) mcpToolResult {
	structured, ok := dispatchErrorStructuredContent(err)
	if !ok && resultshape.OrDual(mode) == resultshape.Structured {
		envelope := &querycontract.ResponseEnvelope{Error: &querycontract.ErrorEnvelope{
			Code: "mcp_dispatch_error", Message: err.Error(), Capability: "mcp.dispatch",
		}}
		result := applyResponseBudget(&dispatchResult{
			Value: envelope, Envelope: envelope, IsError: true,
			Shape: resultshape.Structured, GenericDispatchError: true,
		}, toolName, budget, logger)
		return renderToolResult(toolName, result)
	}
	result := mcpToolResult{
		Content: []mcpContent{{Type: "text", Text: err.Error()}},
		IsError: true,
	}
	if !ok {
		return budgetPrebuilt(mode, toolName, result, logger, budget)
	}
	result.StructuredContent = structured
	if resultshape.OrDual(mode) == resultshape.Structured {
		return budgetPrebuilt(mode, toolName, result, logger, budget)
	}
	structuredJSON, _ := json.Marshal(structured)
	result.Content = append(result.Content, mcpContent{
		Type: "resource",
		Resource: &mcpResource{
			URI:      "eshu://tool-error/dispatch",
			MimeType: "application/json",
			Text:     string(structuredJSON),
		},
	})
	return budgetPrebuilt(mode, toolName, result, logger, budget)
}

// estimateResponseTokens converts a serialized byte size into a conservative
// token estimate using the repo's shared ~4-bytes-per-token heuristic. It is a
// bound, not a billing-grade tokenizer.
func estimateResponseTokens(bytes int) int {
	if bytes <= 0 {
		return 0
	}
	return (bytes + 3) / 4
}

// overBudgetResult builds the bounded canonical envelope returned in place of an
// over-budget tool response.
func overBudgetResult(toolName string, size, budget int) *dispatchResult {
	envelope := &querycontract.ResponseEnvelope{
		Data: nil,
		Error: &querycontract.ErrorEnvelope{
			Code:       errorCodeResponseOverBudget,
			Message:    fmt.Sprintf("MCP tool %q response of %d bytes exceeds the %d byte response budget", toolName, size, budget),
			Capability: "mcp.dispatch",
			Details: map[string]any{
				"tool":             toolName,
				"response_bytes":   size,
				"budget_bytes":     budget,
				"estimated_tokens": estimateResponseTokens(size),
				"guidance":         responseBudgetGuidance(),
			},
		},
	}
	return &dispatchResult{
		Value:    envelope,
		Envelope: envelope,
		IsError:  true,
	}
}

// responseBudgetGuidance returns a deterministic instruction teaching the agent
// how to shrink a tool response that exceeded the dispatch budget.
func responseBudgetGuidance() string {
	return "response exceeded the MCP response budget; lower limit, add repo_id/scope filters, " +
		"request a single relationship_type or direction, set a smaller token_budget where supported, " +
		"pass fields to return only the item fields you need, " +
		"then drill in via the returned handles instead of fetching the whole result at once; " +
		"a row with source_cache_clipped=true has a clipped body, so call get_entity_content for its full text"
}

func parseCanonicalEnvelope(body []byte) (*querycontract.ResponseEnvelope, bool) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, false
	}
	if _, ok := top["data"]; !ok {
		return nil, false
	}
	if _, ok := top["truth"]; !ok {
		return nil, false
	}
	if _, ok := top["error"]; !ok {
		return nil, false
	}

	var envelope querycontract.ResponseEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, false
	}
	return &envelope, true
}
