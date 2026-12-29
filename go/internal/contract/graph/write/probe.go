// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package write

import (
	"context"
	"errors"
)

// MatchedCountColumn is the RETURN alias every counted write template reports.
const MatchedCountColumn = "matched"

// CountProbeExecutor answers how many rows a read-only COUNT statement matches.
type CountProbeExecutor interface {
	ExecuteCountProbe(ctx context.Context, stmt Statement) (int64, error)
}

// ErrCountProbeUnsupported is reported when the executor lacks CountProbe capability.
var ErrCountProbeUnsupported = errors.New("executor chain does not support ExecuteCountProbe")

// CountProbeIntValue converts Bolt integer types.
func CountProbeIntValue(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}

// CountedWriteExecutor reports how many rows a mutating write matched.
type CountedWriteExecutor interface {
	ExecuteCountedWrite(ctx context.Context, stmt Statement) (int64, error)
}

// CountedWriteGroupExecutor is the grouped companion of CountedWriteExecutor.
type CountedWriteGroupExecutor interface {
	ExecuteCountedWriteGroup(ctx context.Context, stmts []Statement) ([]int64, error)
}

// ErrCountedWriteUnsupported is reported when the executor lacks counted-write capability.
var ErrCountedWriteUnsupported = errors.New("executor chain does not support counted writes")

// CountedWriteCounts validates counted-write group counts.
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
