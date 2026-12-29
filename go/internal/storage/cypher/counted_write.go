// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"errors"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
)

// MatchedCountColumn is the RETURN alias every counted write template reports:
// the number of rows whose MATCH bound and whose MERGE committed (#10938).
// It is atomic with the write because it rides the same statement, so a
// MATCH-only row that binds nothing (first-generation absence, non-atomic
// re-projection clear) is counted instead of completing silently. The code-call
// edge templates report it; the runner reads it through this seam.
const MatchedCountColumn = "matched"

// CountedWriteExecutor is an optional capability an Executor implementation
// can add to report how many rows a mutating write statement matched. It
// aliases the Layer 0 contract so writers in this package and in
// contractwrite map the same sentinel with errors.Is; the probe-to-write
// race rationale and the all-or-nothing forwarding rule live on
// contractwrite.CountedWriteExecutor and apply unchanged here.
type CountedWriteExecutor = contractwrite.CountedWriteExecutor

// CountedWriteGroupExecutor is the grouped companion of CountedWriteExecutor:
// it runs stmts in one atomic transaction and reports one matched count per
// statement, aligned with stmts. It aliases the Layer 0 contract; the
// fail-closed rule on short or errored counts applies unchanged here.
type CountedWriteGroupExecutor = contractwrite.CountedWriteGroupExecutor

// ErrCountedWriteUnsupported is the shared sentinel every wrapper's
// counted-write fail-closed path reports (wrapping its own specific error)
// when the inner executor lacks the counted-write capability. It aliases
// the Layer 0 contract sentinel so errors.Is matches across both packages;
// an unverified batch never completes silently.
var ErrCountedWriteUnsupported = contractwrite.ErrCountedWriteUnsupported

// CountedWriteCounts validates the counts a counted-write group execution
// returned: same length as stmts, no negatives. It fails closed so callers
// never act on a short or negative count as if it were a verified write.
func CountedWriteCounts(stmts []Statement, counts []int64) error {
	if len(counts) != len(stmts) {
		return errors.New("counted write group returned a short count slice")
	}
	for _, count := range counts {
		if count < 0 {
			return errors.New("counted write group returned a negative count")
		}
	}
	return nil
}
