// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/mcp/paging"
	resultshape "github.com/eshu-hq/eshu/go/internal/mcp/result/shape"
	"github.com/eshu-hq/eshu/go/internal/query/contentread"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/search/rank"
)

// defaultToolResponseByteBudget caps the serialized mcpToolResult, excluding
// the enclosing JSON-RPC response and transport newline. A heavy graph-returning
// tool (a large subgraph, a wide story, a deep visualization packet) can
// otherwise serialize an arbitrarily large payload straight into the model
// context window and blow the repo-scale performance contract. The dispatch
// boundary is the one hub every tool response passes through, so the budget is
// enforced here once rather than per route. Per-route token budgets (for
// example the relationship-story token_budget) still apply first; this is the
// outer, tool-agnostic guard. 256 KiB is roughly 64k tokens at the repo's
// conservative ~4-bytes-per-token heuristic, large enough for any honestly
// bounded read yet small enough to refuse a runaway payload.
const defaultToolResponseByteBudget = 256 * 1024

// errorCodeResponseOverBudget is the canonical error code returned when a tool
// response exceeds the dispatch response-size budget. It is an MCP-dispatch
// concern, not a query-layer capability error, so it is defined here rather than
// in the query package's ErrorCode enum, mirroring the mcp_dispatch_timeout code
// emitted by the dispatch deadline guard.
const errorCodeResponseOverBudget querycontract.ErrorCode = "mcp_response_over_budget"

// applyResponseBudget enforces a serialized response-size budget on a dispatch
// result. When budget <= 0 the guard is disabled and the result is returned
// unchanged. The budget counts the serialized result as sent in result.Shape.
// Under the dual shape, if both complete copies exceed the budget but the full
// embedded resource fits, the structured copy is omitted. The structured shape
// sends one copy, so it skips that step. If the result still exceeds the
// budget and the tool pages (budgetPagedTools), the result becomes the
// largest page of whole rows that fits, marked truncated with a next_offset
// (trimToBudgetPage). Otherwise, or when the first row alone is over budget,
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
	if budget <= 0 {
		return result
	}
	label := boundedToolLabel(toolName)
	size := estimateResponseBytes(result)
	recordResponseBytes(label, mode, size)
	if size <= budget {
		return result
	}
	// The resource fallback exists because the dual shape sends the payload
	// twice. The structured shape sends it once, so size is already the
	// emitted size and goes straight to a page or the error envelope.
	singleCopy := mode == resultshape.Structured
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
	if page, ok := trimToBudgetPage(result, toolName, budget); ok {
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

// responseBytesBuckets span the 256 KiB dispatch budget in bytes. A tool whose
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

// recordResponseResourceFallback counts a complete response emitted as one
// embedded resource after its two-copy form exceeded the byte budget.
func recordResponseResourceFallback(toolName string, mode resultshape.Mode) {
	if inst := dispatchBudgetMetrics(); inst.resourceFallback != nil {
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

// budgetPageReason is the reason string a budget page reports in
// data.budget_page.reason and in the truth.omissions detail.
const budgetPageReason = "response_byte_budget"

// budgetPagedTools names the tools whose data.results rows are independent,
// ordered, and re-readable through the data.offset the same tool accepts.
// Only these tools can answer an over-budget request with a page: a client
// that gets next_offset can pass it back as offset and read the remainder, so
// no row is lost. Every other tool keeps the over-budget error envelope. The
// value is the largest offset the tool accepts (0 when the page window bounds
// it already): a next_offset past it would be rejected, so it is not emitted.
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

// trimToBudgetPage trims an over-budget success envelope to the largest page
// of whole rows that fits budget in its single-copy (resource-only) form. It
// reports false when the tool does not page, the response is not a row list,
// or even the first row alone is over budget; the caller then keeps the
// over-budget error envelope.
//
// The trim runs on the serialized-size measure the budget itself uses
// (estimateResponseBytes), not on an estimate, so a returned page is within
// budget by construction. The page keeps the first rows of the page's offset
// order, in the order the handler displayed them, marks data.truncated, and
// sets data.next_offset to the offset of the first dropped row, so
// offset-paging the same request reads every row exactly once. When the
// handler re-ranked the page, each row carries page_position, its place in the
// offset order, and the cut keeps the rows with the smallest positions: the
// cursor is a position in the offset order, so the kept rows must be a prefix
// of it, not a prefix of the re-ranked order (#7725). A rank-walk page
// (data.rank_walk, #7746) is the exception: its rows are already in walk
// order, so the cut keeps rows[:keep], emits no next_offset, and re-mints
// rank_walk.next_cursor through rank.TrimWalk; a walk block that cannot
// prove that cursor keeps the error envelope. The cut is a binary search over
// whole rows; a row is never split.
func trimToBudgetPage(result *dispatchResult, toolName string, budget int) (budgetPage, bool) {
	maxOffset, paged := budgetPagedTools[toolName]
	if !paged || result == nil || result.IsError {
		return budgetPage{}, false
	}
	// A dual page is a single-copy resource-only result; a structured page is
	// already single-copy, so it never sets ResourceOnly.
	mode := resultshape.OrDual(result.Shape)
	envelope := result.Envelope
	if envelope == nil || envelope.Error != nil || envelope.Truth == nil {
		return budgetPage{}, false
	}
	data, ok := envelope.Data.(map[string]any)
	if !ok {
		return budgetPage{}, false
	}
	rows, ok := data["results"].([]any)
	if !ok || len(rows) < 2 {
		return budgetPage{}, false
	}
	_, rankWalk := data[rank.BlockKey]
	positions, ok := rowPagePositions(rows)
	if !ok {
		return budgetPage{}, false
	}
	offset := pageOffset(data["offset"])
	cutFailed := false
	candidate := func(keep int) *dispatchResult {
		if !rankWalk {
			page := budgetPageEnvelope(envelope, data, offsetPrefix(rows, positions, keep), len(rows), keep, offset, maxOffset, budget)
			return &dispatchResult{Value: page, Envelope: page, ToolName: toolName, Shape: mode, ResourceOnly: mode == resultshape.Dual}
		}
		// A #7746 rank-walk page is cut to a prefix of its walk order, and the
		// walk block is re-minted so next_cursor resumes at the first
		// dropped row. It never carries next_offset.
		walk, ok := rank.TrimWalk(data[rank.BlockKey], rows[:keep])
		cutFailed = cutFailed || !ok
		page := budgetPageEnvelope(envelope, data, rows[:keep], len(rows), keep, offset, -1, budget)
		page.Data.(map[string]any)[rank.BlockKey] = walk
		if prior, ok := data["pagination"]; ok {
			page.Data.(map[string]any)["pagination"] = paging.Trimmed(prior, keep, 0, map[string]any{"rank_cursor": walk["next_cursor"]})
		}
		return &dispatchResult{Value: page, Envelope: page, ToolName: toolName, Shape: mode, ResourceOnly: mode == resultshape.Dual}
	}
	if size := estimateResponseBytes(candidate(1)); size <= 0 || size > budget {
		return budgetPage{}, false
	}
	// The full row set is known to be over budget in this form, so the answer
	// lies in [1, len(rows)-1]; keep is the largest count known to fit.
	keep, over := 1, len(rows)
	for over-keep > 1 {
		middle := keep + (over-keep)/2
		if size := estimateResponseBytes(candidate(middle)); size > 0 && size <= budget {
			keep = middle
		} else {
			over = middle
		}
	}
	page := candidate(keep)
	if cutFailed {
		return budgetPage{}, false
	}
	return budgetPage{
		result:        page,
		rowsReturned:  keep,
		rowsAvailable: len(rows),
		bytes:         estimateResponseBytes(page),
	}, true
}

// rowPagePositions returns each row's position in the page's offset order. A
// page the handler did not re-rank carries no page_position key, so row i sits
// at position i. A re-ranked page must give every row a distinct integer
// position in [0, len(rows)); anything else reports false, and the caller
// keeps the over-budget error envelope rather than cut at a position it
// cannot prove.
func rowPagePositions(rows []any) ([]int, bool) {
	positions := make([]int, len(rows))
	seen := make([]bool, len(rows))
	keyed := 0
	for index, row := range rows {
		fields, _ := row.(map[string]any)
		raw, present := fields[querycontract.PagePositionKey]
		if !present {
			positions[index] = index
			continue
		}
		keyed++
		number, isNumber := raw.(float64)
		position := int(number)
		if !isNumber || float64(position) != number || position < 0 || position >= len(rows) || seen[position] {
			return nil, false
		}
		seen[position] = true
		positions[index] = position
	}
	return positions, keyed == 0 || keyed == len(rows)
}

// offsetPrefix returns the rows whose offset position is below keep, in the
// order the handler displayed them. For a page that was not re-ranked this is
// rows[:keep].
func offsetPrefix(rows []any, positions []int, keep int) []any {
	kept := make([]any, 0, keep)
	for index, row := range rows {
		if positions[index] < keep {
			kept = append(kept, row)
		}
	}
	return kept
}

// budgetPageEnvelope returns a copy of envelope that carries only kept, the
// keep rows at the front of the page's offset order. The original envelope and
// its data map are left untouched. The copy reports truncated, the next
// offset, a budget_page block, a truth.omissions entry, and clip counts
// recomputed over the kept rows. next_offset is left out when it would exceed
// maxOffset, because the tool would reject it.
func budgetPageEnvelope(
	envelope *querycontract.ResponseEnvelope,
	data map[string]any,
	kept []any,
	available, keep, offset, maxOffset, budget int,
) *querycontract.ResponseEnvelope {
	page := make(map[string]any, len(data)+2)
	for key, value := range data {
		page[key] = value
	}
	page["results"] = kept
	page["count"] = keep
	page["truncated"] = true
	var next map[string]any
	if maxOffset >= 0 && (maxOffset == 0 || offset+keep <= maxOffset) {
		page["next_offset"] = offset + keep
		next = map[string]any{"offset": offset + keep}
	} else {
		delete(page, "next_offset") // the handler's continuation would skip the dropped rows
	}
	if prior, ok := data["pagination"]; ok {
		page["pagination"] = paging.Trimmed(prior, keep, offset, next)
	}
	page["budget_page"] = map[string]any{
		"reason":         budgetPageReason,
		"budget_bytes":   budget,
		"rows_returned":  keep,
		"rows_available": available,
	}
	recountClipped(page, "source_cache_clipped_rows", "source_cache_clipped", kept)
	recountClipped(page, "docstring_clipped_rows", "docstring_clipped", kept)

	truth := *envelope.Truth
	truth.Truncated = true
	truth.Omissions = append(append([]querycontract.TruthOmission(nil), truth.Omissions...), querycontract.TruthOmission{
		Section: "results",
		Detail:  budgetPageReason,
		Total:   available,
	})
	return &querycontract.ResponseEnvelope{Data: page, Truth: &truth, Error: envelope.Error}
}

// recountClipped rewrites a response-level clipped-row count over the kept
// rows. It does nothing when the response never carried the count.
func recountClipped(page map[string]any, countKey, rowKey string, rows []any) {
	if _, present := page[countKey]; !present {
		return
	}
	clipped := 0
	for _, row := range rows {
		if fields, ok := row.(map[string]any); ok && fields[rowKey] == true {
			clipped++
		}
	}
	page[countKey] = clipped
}

// pageOffset reads the page's start offset from the decoded JSON data block.
// A missing, non-numeric, or negative value is offset zero.
func pageOffset(value any) int {
	if number, ok := value.(float64); ok && number > 0 {
		return int(number)
	}
	return 0
}
