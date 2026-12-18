// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"strconv"
	"strings"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	resultpage "github.com/eshu-hq/eshu/go/internal/mcp/result/page"
	resultshape "github.com/eshu-hq/eshu/go/internal/mcp/result/shape"
	"github.com/eshu-hq/eshu/go/internal/mcp/router"
	"github.com/eshu-hq/eshu/go/internal/query/contentread"
	queryfields "github.com/eshu-hq/eshu/go/internal/query/fields"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// defaultToolResponseByteBudget caps the serialized mcpToolResult, excluding
// the enclosing JSON-RPC response and transport newline. MCP clients and model
// context windows commonly take 25-64 KiB per tool result; 64 KiB is roughly
// 16k tokens at the repo's ~4-bytes-per-token heuristic. Every tools/call
// result passes this guard: dispatched tools, router answers, and errors.
// Per-route token budgets apply first; this is the outer, tool-agnostic guard.
const defaultToolResponseByteBudget = 64 * 1024

// responseByteBudgetEnv overrides defaultToolResponseByteBudget for a server.
const responseByteBudgetEnv = "ESHU_MCP_RESPONSE_BYTE_BUDGET"

// WithResponseByteBudget sets the server's tools/call response byte budget,
// overriding ESHU_MCP_RESPONSE_BYTE_BUDGET. A value that is not positive is
// ignored: the guard cannot be switched off through the server.
func WithResponseByteBudget(budget int) ServerOption {
	return func(s *Server) {
		if budget > 0 {
			s.responseByteBudget = budget
		}
	}
}

// responseByteBudgetFromEnv parses the environment override. An unset value
// selects the default; anything that is not a positive integer is logged and
// also selects the default.
func responseByteBudgetFromEnv(raw string, logger *slog.Logger) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultToolResponseByteBudget
	}
	budget, err := strconv.Atoi(raw)
	if err != nil || budget <= 0 {
		logger.Error("invalid mcp response byte budget, using the default",
			"variable", responseByteBudgetEnv, "value", truncateForLog(raw),
			"budget_bytes", defaultToolResponseByteBudget)
		return defaultToolResponseByteBudget
	}
	return budget
}

// byteBudget is the server's budget; a Server built without NewServer gets the
// default.
func (s *Server) byteBudget() int {
	if s.responseByteBudget <= 0 {
		return defaultToolResponseByteBudget
	}
	return s.responseByteBudget
}

// budgetToolLabel is boundedToolLabel plus the two router tools, which never
// reach the dispatcher's own catalog.
func budgetToolLabel(toolName string) string {
	if router.Intercepts(toolName) {
		return toolName
	}
	return boundedToolLabel(toolName)
}

// errorCodeResponseOverBudget is the canonical error code returned when a tool
// response exceeds the dispatch response-size budget. It is an MCP-dispatch
// concern, not a query-layer capability error, so it is defined here rather than
// in the query package's ErrorCode enum, mirroring the mcp_dispatch_timeout code
// emitted by the dispatch deadline guard.
const errorCodeResponseOverBudget querycontract.ErrorCode = "mcp_response_over_budget"

// applyResponseBudget applies the call's fields projection and truncation
// hints, then enforces a serialized response-size budget on the result. When
// budget <= 0 the guard is disabled. The budget counts the serialized result as sent in result.Shape.
// Under the dual shape, if both complete copies exceed the budget but the full
// embedded resource fits, the structured copy is omitted. The structured shape
// sends one copy, so it skips that step. If the result still exceeds the
// budget and the response can be continued by offset (pagingPlan), the result
// becomes the largest page of whole rows that fits, marked truncated with a
// next_offset (trimToBudgetPage). Otherwise, or when the first row alone is over budget,
// a bounded error envelope replaces the result.
//
// The replacement is itself an error envelope (IsError=true) so MCP clients and
// summarizers treat it as a structured failure, not partial data. A structured
// log event records every budget hit for 3 AM operability.
func applyResponseBudget(result *dispatchResult, toolName string, budget int, logger *slog.Logger) *dispatchResult {
	if result == nil {
		return result
	}
	result.ToolName = toolName
	result.Shape = resultshape.OrDual(result.Shape)
	mode := result.Shape
	var cloudCursors []resultpage.CloudResourceCursor
	if toolName == "list_cloud_resources" && result.Envelope != nil {
		cloudCursors = resultpage.SnapshotCloudResourceCursors(result.Envelope.Data)
	}
	shapeResultData(result)
	if budget <= 0 {
		return result
	}
	label := budgetToolLabel(toolName)
	size := estimateResponseBytes(result)
	recordResponseBytes(label, mode, size)
	if size <= budget {
		return result
	}
	// The resource fallback exists because the dual shape sends the payload
	// twice. The structured shape sends it once, so size is already the
	// emitted size and goes straight to a page or the error envelope.
	// A prebuilt result (router answer or dispatch error) carries two copies
	// whatever the shape.
	singleCopy := mode == resultshape.Structured && result.Prebuilt == nil
	emittedSize := size
	if !singleCopy {
		result.ResourceOnly = true
		emittedSize = estimateResponseBytes(result)
	}
	if !singleCopy && emittedSize > 0 && emittedSize <= budget {
		recordResponseResourceFallback(label, mode)
		if logger != nil {
			logger.Info("mcp tool response resource fallback",
				"tool", label,
				"shape", string(mode),
				"response_bytes", size,
				"emitted_bytes", emittedSize,
				"budget_bytes", budget,
			)
		}
		return result
	}
	if page, ok := trimToBudgetPageWithCursors(result, toolName, budget, cloudCursors); ok {
		recordResponseBudgetPage(label, mode)
		if logger != nil {
			logger.Info("mcp tool response budget page",
				"tool", label,
				"shape", string(mode),
				"response_bytes", size,
				"emitted_bytes", page.bytes,
				"budget_bytes", budget,
				"rows_returned", page.rowsReturned,
				"rows_available", page.rowsAvailable,
			)
		}
		return page.result
	}
	recordResponseOverBudget(label, mode)
	if logger != nil {
		// resource_bytes is the size of the resource-only copy, so it exists
		// only where that copy was measured. The structured shape has no such
		// copy: response_bytes is already the single emitted size.
		attrs := []any{
			"tool", label,
			"shape", string(mode),
			"response_bytes", size,
		}
		if !singleCopy {
			attrs = append(attrs, "resource_bytes", emittedSize)
		}
		attrs = append(attrs, "budget_bytes", budget)
		logger.Warn("mcp tool response over budget", attrs...)
	}
	overBudget := overBudgetResult(label, size, budget)
	overBudget.Shape = mode
	return overBudget
}

// estimateResponseBytes returns the exact serialized size of mcpToolResult,
// including the summary, embedded resource, and optional structured copy. It
// excludes the JSON-RPC wrapper and transport newline, as the old guard did.
// A marshal failure yields 0 so the guard does not refuse an unsized response.
func estimateResponseBytes(result *dispatchResult) int {
	if result == nil {
		return 0
	}
	encoded, err := json.Marshal(renderToolResult(result.ToolName, result))
	if err != nil {
		return 0
	}
	return len(encoded)
}

// dispatchBudgetMeterName scopes the lazily registered budget instruments to
// this package. Like the transport-auth counter, they record through the global
// meter provider cmd/mcp-server installs, because this package does not build a
// telemetry.Instruments value.
const dispatchBudgetMeterName = "eshu/go/internal/mcp"

// responseBytesBuckets span the 64 KiB dispatch budget and the attempted sizes
// above it, in bytes. A tool whose
// p95 climbs toward the top bucket is heading for mcp_response_over_budget
// before any caller sees the error.
var responseBytesBuckets = []float64{
	1024, 4096, 16384, 32768, 65536, 98304, 131072, 196608, 262144, 524288, 1048576,
}

// dispatchBudgetInstruments holds the per-tool response-size histogram and the
// over-budget counter. Fields stay nil when registration fails (for example
// before a meter provider is installed); callers nil-check before recording.
type dispatchBudgetInstruments struct {
	bytes            metric.Int64Histogram
	overBudget       metric.Int64Counter
	resourceFallback metric.Int64Counter
	budgetPage       metric.Int64Counter
}

var (
	dispatchBudgetOnce sync.Once
	dispatchBudgetInst *dispatchBudgetInstruments
)

// dispatchBudgetMetrics returns the process-wide budget instruments,
// registering them once against the global meter.
func dispatchBudgetMetrics() *dispatchBudgetInstruments {
	dispatchBudgetOnce.Do(func() {
		meter := otel.Meter(dispatchBudgetMeterName)
		inst := &dispatchBudgetInstruments{}
		if hist, err := meter.Int64Histogram(
			"eshu_dp_mcp_response_bytes",
			metric.WithDescription("Attempted serialized MCP tools/call result size in bytes, as sent for the connection's result shape (dual carries two copies, structured one), labeled by tool and shape"),
			metric.WithUnit("By"),
			metric.WithExplicitBucketBoundaries(responseBytesBuckets...),
		); err == nil {
			inst.bytes = hist
		}
		if counter, err := meter.Int64Counter(
			"eshu_dp_mcp_response_over_budget_total",
			metric.WithDescription("MCP tool responses replaced by the mcp_response_over_budget error envelope, labeled by tool and shape, so an operator sees which tool defaults exceed the response budget"),
		); err == nil {
			inst.overBudget = counter
		}
		if counter, err := meter.Int64Counter(
			"eshu_dp_mcp_response_resource_fallback_total",
			metric.WithDescription("MCP tool responses whose full resource was preserved by omitting oversized structuredContent, labeled by tool and shape; dual only, zero by construction under structured"),
		); err == nil {
			inst.resourceFallback = counter
		}
		if counter, err := meter.Int64Counter(
			"eshu_dp_mcp_response_budget_page_total",
			metric.WithDescription("MCP tool responses trimmed to a page of whole rows with truncated=true and a next_offset because the full result exceeded the response budget, labeled by tool and shape"),
		); err == nil {
			inst.budgetPage = counter
		}
		dispatchBudgetInst = inst
	})
	return dispatchBudgetInst
}

// resetDispatchBudgetMetricsForTest rebinds the lazily registered instruments so
// a test can register them against its own meter provider.
func resetDispatchBudgetMetricsForTest() {
	dispatchBudgetOnce = sync.Once{}
	dispatchBudgetInst = nil
}

// toolAttr labels a budget sample with a name already normalized by
// boundedToolLabel. Unknown names share one bucket, so cardinality is bounded.
func toolAttr(toolName string) attribute.KeyValue {
	return attribute.String("tool", toolName)
}

// shapeAttr labels a budget sample with the connection's result shape. The set
// is closed (dual, structured), so the label cannot grow the series count past
// twice the tool catalog. Samples recorded before the structured shape existed
// were all dual.
func shapeAttr(mode resultshape.Mode) attribute.KeyValue {
	return attribute.String("shape", string(resultshape.OrDual(mode)))
}

// recordResponseBytes records one sized response for toolName.
func recordResponseBytes(toolName string, mode resultshape.Mode, size int) {
	if inst := dispatchBudgetMetrics(); inst.bytes != nil {
		inst.bytes.Record(context.Background(), int64(size), metric.WithAttributes(toolAttr(toolName), shapeAttr(mode)))
	}
}

// recordResponseOverBudget counts one response replaced by the over-budget
// envelope for toolName.
func recordResponseOverBudget(toolName string, mode resultshape.Mode) {
	if inst := dispatchBudgetMetrics(); inst.overBudget != nil {
		inst.overBudget.Add(context.Background(), 1, metric.WithAttributes(toolAttr(toolName), shapeAttr(mode)))
	}
}

// recordResponseResourceFallback counts a dual response emitted as one copy.
// A structured prebuilt collapse has no embedded resource and is not counted.
func recordResponseResourceFallback(toolName string, mode resultshape.Mode) {
	if inst := dispatchBudgetMetrics(); inst.resourceFallback != nil && mode == resultshape.Dual {
		inst.resourceFallback.Add(context.Background(), 1, metric.WithAttributes(toolAttr(toolName), shapeAttr(mode)))
	}
}

// recordResponseBudgetPage counts one over-budget response answered as a page
// of whole rows instead of the over-budget error envelope.
func recordResponseBudgetPage(toolName string, mode resultshape.Mode) {
	if inst := dispatchBudgetMetrics(); inst.budgetPage != nil {
		inst.budgetPage.Add(context.Background(), 1, metric.WithAttributes(toolAttr(toolName), shapeAttr(mode)))
	}
}

// budgetPagedTools names the tools whose over-budget data.results page is cut
// without the generic proof: their rows are the offset order (or a rank walk),
// and they were paged before generic paging existed. The value is the largest
// offset the tool accepts (0 when the page window bounds it already).
var budgetPagedTools = map[string]int{
	"find_code":             0,
	"search_entity_content": contentread.ContentSearchMaxOffset,
}

// budgetPage is the outcome of trimming an over-budget response to a page.
type budgetPage struct {
	result        *dispatchResult
	rowsReturned  int
	rowsAvailable int
	bytes         int
}

func trimToBudgetPage(result *dispatchResult, toolName string, budget int) (budgetPage, bool) {
	return trimToBudgetPageWithCursors(result, toolName, budget, nil)
}

func trimToBudgetPageWithCursors(result *dispatchResult, toolName string, budget int, cloudCursors []resultpage.CloudResourceCursor) (budgetPage, bool) {
	if result == nil || result.IsError || result.Envelope == nil {
		return budgetPage{}, false
	}
	data, ok := result.Envelope.Data.(map[string]any)
	if !ok {
		return budgetPage{}, false
	}
	collection, maxOffset, keysetCursor, ok := pagingPlan(toolName, data, result.Args, cloudCursors)
	if !ok {
		return budgetPage{}, false
	}
	mode := resultshape.OrDual(result.Shape)
	candidate := func(envelope *querycontract.ResponseEnvelope) *dispatchResult {
		return &dispatchResult{
			Value: envelope, Envelope: envelope, ToolName: toolName, Shape: mode,
			ResourceOnly: mode == resultshape.Dual,
		}
	}
	out, ok := resultpage.Trim(resultpage.Input{
		Tool: toolName, Args: result.Args, Envelope: result.Envelope,
		Collection: collection, MaxOffset: maxOffset, Budget: budget, KeysetCursor: keysetCursor,
		Size: func(envelope *querycontract.ResponseEnvelope) int {
			return estimateResponseBytes(candidate(envelope))
		},
	})
	if !ok {
		return budgetPage{}, false
	}
	page := candidate(out.Envelope)
	return budgetPage{
		result:        page,
		rowsReturned:  out.Returned,
		rowsAvailable: out.Available,
		bytes:         estimateResponseBytes(page),
	}, true
}

// pagingPlan selects offset or keyset budget paging for toolName.
func pagingPlan(toolName string, data, args map[string]any, cloudCursors []resultpage.CloudResourceCursor) (string, int, func(map[string]any, int) (map[string]any, bool), bool) {
	if toolName == "list_cloud_resources" {
		return "resources", 0, resultpage.CloudResourceKeysetCursor(cloudCursors), true
	}
	if maxOffset, listed := budgetPagedTools[toolName]; listed {
		return "results", maxOffset, nil, true
	}
	maxOffset, declared := offsetArgument(toolName)
	if !declared || !routeForwardsOffset(toolName, args) {
		return "", 0, nil, false
	}
	collection, ok := resultpage.Collection(data)
	return collection, maxOffset, nil, ok
}

// offsetArguments caches, per tool that declares an offset argument, the
// schema's maximum (0 when it has none).
var offsetArguments = sync.OnceValue(func() map[string]int {
	out := map[string]int{}
	for _, tool := range ReadOnlyTools() {
		schema, _ := tool.InputSchema.(map[string]any)
		properties, _ := schema["properties"].(map[string]any)
		offset, ok := properties["offset"].(map[string]any)
		if !ok {
			continue
		}
		switch maximum := offset["maximum"].(type) {
		case int:
			out[tool.Name] = maximum
		case float64:
			out[tool.Name] = int(maximum)
		default:
			out[tool.Name] = 0
		}
	}
	return out
})

func offsetArgument(toolName string) (int, bool) {
	maximum, ok := offsetArguments()[toolName]
	return maximum, ok
}

// offsetProbe is a value no route would produce as a default.
const offsetProbe = 7919

// routeForwardsOffset reports whether the route args select carries the offset
// argument. Some tools declare offset but route a few of their modes to a
// handler without it, where a next_offset would repeat the same page forever.
func routeForwardsOffset(toolName string, args map[string]any) bool {
	probe := maps.Clone(args)
	if probe == nil {
		probe = map[string]any{}
	}
	probe["offset"] = float64(offsetProbe)
	route, err := resolveRoute(toolName, probe)
	if err != nil {
		return false
	}
	if route.Query["offset"] == strconv.Itoa(offsetProbe) {
		return true
	}
	encoded, err := json.Marshal(route.Body)
	if err != nil {
		return false
	}
	var body struct {
		Offset *int `json:"offset"`
	}
	return json.Unmarshal(encoded, &body) == nil && body.Offset != nil && *body.Offset == offsetProbe
}

// shapeResultData applies the call's fields projection to a success payload
// and annotates a truncated one with narrowing hints, before it is sized.
func shapeResultData(result *dispatchResult) {
	if result.IsError || result.Prebuilt != nil {
		return
	}
	if result.Envelope == nil {
		result.Value = projectValue(result.Fields, result.Value)
		return
	}
	if result.Envelope.Error != nil {
		return
	}
	data := result.Fields.Project(result.Envelope.Data)
	annotated := false
	if object, ok := data.(map[string]any); ok {
		if hinted, added := resultpage.Annotate(object); added {
			data, annotated = hinted, true
		}
	}
	if result.Fields.Empty() && !annotated {
		return
	}
	envelope := *result.Envelope
	envelope.Data = data
	result.Envelope = &envelope
	result.Value = &envelope
}

// projectValue projects a non-envelope payload, including the raw JSON a
// structured non-object response carries, keeping its numbers exact.
func projectValue(set queryfields.Set, value any) any {
	raw, ok := value.(json.RawMessage)
	if !ok || set.Empty() {
		return set.Project(value)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return value
	}
	encoded, err := json.Marshal(set.Project(decoded))
	if err != nil {
		return value
	}
	return json.RawMessage(encoded)
}
