// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package unscoped

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

// progressed reports whether the call completed its answer or advanced the
// cursor. Only a partial that completed no window is false: resuming it
// repeats the identical request.
func (w *walk[R, K]) progressed() bool {
	return w.finished || w.cursor != w.requested
}

func (w *walk[R, K]) partial() *partial[K] {
	reason := querycontract.SearchPartialCandidateBudgetExceeded
	if w.noTrigram {
		reason = querycontract.SearchPartialPatternHasNoTrigram
	}
	if w.overrun.Milliseconds() > querycontract.SearchLargeDocumentOverrunMS {
		reason = querycontract.SearchPartialBudgetExceededOnLargeDocument
	}
	progressed := w.progressed()
	hint := querycontract.SearchPartialHint
	if !progressed {
		hint = querycontract.SearchPartialNoProgressHint
	}
	return &partial[K]{
		reason:             reason,
		rowsScannedInOrder: w.visited,
		rowsMatched:        len(w.matches),
		cursor:             w.cursor,
		budgetMS:           w.plan.budget.Milliseconds(),
		elapsedMS:          w.elapsed().Milliseconds(),
		overrunMS:          w.overrun.Milliseconds(),
		progressed:         progressed,
		hint:               hint,
		notSearched:        w.notSearched,
	}
}
