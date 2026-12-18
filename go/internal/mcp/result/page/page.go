// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package page

import (
	"maps"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/search/rank"
)

// Reason is the reason string a budget page reports in data.budget_page.reason
// and in the truth.omissions detail.
const Reason = "response_byte_budget"

// Input describes one over-budget response.
type Input struct {
	// Tool is the MCP tool name, echoed in the recommended next call.
	Tool string
	// Args are the caller's arguments, echoed in the recommended next call.
	Args map[string]any
	// Envelope is the success envelope to cut. Its data must be an object and
	// its truth must be present.
	Envelope *querycontract.ResponseEnvelope
	// Collection is the data key holding the rows to cut.
	Collection string
	// MaxOffset is the largest offset the tool accepts, or 0 for no bound. A
	// next offset past it is not emitted because the tool would reject it.
	MaxOffset int
	// Budget is the response byte budget.
	Budget int
	// Size returns the serialized size of the response built from an envelope,
	// or 0 when it cannot be measured.
	Size func(*querycontract.ResponseEnvelope) int
	// KeysetCursor, when non-nil, enables keyset-paged trimming instead of
	// offset trimming: given the last retained row and its 0-based index, it
	// returns the continuation cursor fields to emit in next_cursor,
	// pagination.next_args, and response_hints.recommended_next_calls.
	KeysetCursor func(lastRow map[string]any, lastIndex int) (map[string]any, bool)
}

// Output is a page that fits the budget.
type Output struct {
	Envelope  *querycontract.ResponseEnvelope
	Returned  int
	Available int
}

// Trim cuts in.Envelope to the largest page of whole rows whose Size fits
// in.Budget. It reports false when the response is not a row list of at least
// two rows or even the first row alone is over budget.
//
// The page keeps the first rows of the offset order, in the order the handler
// displayed them, marks data.truncated, and continues at the offset of the
// first dropped row, so offset-paging the same request reads every row exactly
// once. When the handler re-ranked the page, each row carries page_position,
// its place in the offset order, and the cut keeps the rows with the smallest
// positions (#7725). A rank-walk page (data.rank_walk, #7746) instead keeps
// rows[:keep], emits no next_offset, and re-mints rank_walk.next_cursor
// through rank.TrimWalk. The cut is a binary search over whole rows.
func Trim(in Input) (Output, bool) {
	if in.Envelope == nil || in.Envelope.Error != nil || in.Envelope.Truth == nil || in.Size == nil {
		return Output{}, false
	}
	data, ok := in.Envelope.Data.(map[string]any)
	if !ok {
		return Output{}, false
	}
	rows, ok := data[in.Collection].([]any)
	if !ok || len(rows) < 2 {
		return Output{}, false
	}
	if in.KeysetCursor != nil {
		return trimKeyset(in, data, rows)
	}
	positions, ok := rowPagePositions(rows)
	if !ok {
		return Output{}, false
	}
	_, rankWalk := data[rank.BlockKey]
	cutFailed := false
	candidate := func(keep int) *querycontract.ResponseEnvelope {
		if !rankWalk {
			return envelopeFor(in, data, offsetPrefix(rows, positions, keep), len(rows), false)
		}
		walk, ok := rank.TrimWalk(data[rank.BlockKey], rows[:keep])
		cutFailed = cutFailed || !ok
		out := envelopeFor(in, data, rows[:keep], len(rows), true)
		out.Data.(map[string]any)[rank.BlockKey] = walk
		return out
	}
	fits := func(keep int) bool {
		size := in.Size(candidate(keep))
		return size > 0 && size <= in.Budget
	}
	if !fits(1) {
		return Output{}, false
	}
	// The full row set is known to be over budget, so the answer lies in
	// [1, len(rows)-1]; keep is the largest count known to fit.
	keep, over := 1, len(rows)
	for over-keep > 1 {
		middle := keep + (over-keep)/2
		if fits(middle) {
			keep = middle
		} else {
			over = middle
		}
	}
	out := candidate(keep)
	if cutFailed {
		return Output{}, false
	}
	return Output{Envelope: out, Returned: keep, Available: len(rows)}, true
}

// envelopeFor returns a copy of in.Envelope that carries only kept. The
// original envelope and its data map are left untouched.
func envelopeFor(in Input, data map[string]any, kept []any, available int, rankWalk bool) *querycontract.ResponseEnvelope {
	keep := len(kept)
	out := maps.Clone(data)
	out[in.Collection] = kept
	out["count"] = keep
	out["truncated"] = true
	next := startOffset(data, in.Args) + keep
	continues := !rankWalk && (in.MaxOffset <= 0 || next <= in.MaxOffset)
	// The handler's own continuation points past the rows dropped here.
	delete(out, "next_offset")
	if continues {
		out["next_offset"] = next
	}
	if _, ok := out["next_cursor"].(map[string]any); ok {
		delete(out, "next_cursor")
		if continues {
			out["next_cursor"] = map[string]any{"offset": next}
		}
	}
	if pagination, ok := data["pagination"].(map[string]any); ok {
		block := maps.Clone(pagination)
		block["returned"] = keep
		block["has_more"] = true
		delete(block, "next_args")
		if continues {
			args, _ := pagination["next_args"].(map[string]any)
			args = maps.Clone(args)
			if args == nil {
				args = map[string]any{}
			}
			args["offset"] = next
			block["next_args"] = args
		}
		out["pagination"] = block
	}
	out["budget_page"] = map[string]any{
		"reason":         Reason,
		"budget_bytes":   in.Budget,
		"rows_returned":  keep,
		"rows_available": available,
	}
	advice := hints(data)
	if continues {
		if call, ok := nextCall(in.Tool, in.Args, next); ok {
			advice["recommended_next_calls"] = []any{call}
		}
	}
	out[HintsKey] = advice
	recountClipped(out, "source_cache_clipped_rows", "source_cache_clipped", kept)
	recountClipped(out, "docstring_clipped_rows", "docstring_clipped", kept)

	truth := *in.Envelope.Truth
	truth.Truncated = true
	truth.Omissions = append(append([]querycontract.TruthOmission(nil), truth.Omissions...), querycontract.TruthOmission{
		Section: in.Collection,
		Detail:  Reason,
		Total:   available,
	})
	return &querycontract.ResponseEnvelope{Data: out, Truth: &truth, Error: in.Envelope.Error}
}

// startOffset reads the page's start offset from the response, then from the
// request. A missing, non-numeric, or negative value is offset zero.
func startOffset(data, args map[string]any) int {
	value, present := data["offset"]
	if !present {
		value = args["offset"]
	}
	switch number := value.(type) {
	case float64:
		return max(int(number), 0)
	case int:
		return max(number, 0)
	}
	return 0
}

// rowPagePositions returns each row's position in the page's offset order. A
// page the handler did not re-rank carries no page_position key, so row i sits
// at position i. A re-ranked page must give every row a distinct integer
// position in [0, len(rows)); anything else reports false, and the caller
// keeps the over-budget error rather than cut at a position it cannot prove.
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

// recountClipped rewrites a response-level clipped-row count over the kept
// rows. It does nothing when the response never carried the count.
func recountClipped(data map[string]any, countKey, rowKey string, rows []any) {
	if _, present := data[countKey]; !present {
		return
	}
	clipped := 0
	for _, row := range rows {
		if fields, ok := row.(map[string]any); ok && fields[rowKey] == true {
			clipped++
		}
	}
	data[countKey] = clipped
}
