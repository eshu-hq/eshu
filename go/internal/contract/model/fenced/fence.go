// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fenced

import (
	"strconv"
	"time"
)

// Fence orders writes for one row or node key (#12769). Token is the fact's
// lease fencing token, which is monotonic only within one generation's work
// item: it restarts at 1 for every new generation. So the order depends on
// whether the two writes share a generation:
//
//   - Same GenerationID: the higher Token wins, then the later ObservedAt. A
//     generation's own lease retry outranks its stale lease even under clock
//     skew.
//   - Different GenerationID: the later ObservedAt wins, then the higher
//     Token, then the bytewise greater GenerationID. A newer generation on
//     its first lease outranks an older generation that retried, and a late
//     retry of the older generation never regresses the newer one. The
//     GenerationID tie-break keeps the cross-generation order antisymmetric,
//     so a row never flaps between two generations.
//
// An empty GenerationID means the write's own generation; callers fill it
// with [Fence.OrGeneration] before binding the fence. Each row binds its own
// fact's generation, so a retained fact from an older generation can never
// freeze a newer generation's row.
type Fence struct {
	GenerationID string
	Token        int64
	ObservedAt   time.Time
}

// After reports whether f strictly outranks other under the
// generation-aware fencing rule.
func (f Fence) After(other Fence) bool {
	if f.GenerationID == other.GenerationID {
		if f.Token != other.Token {
			return f.Token > other.Token
		}
		return f.ObservedAt.After(other.ObservedAt)
	}
	if !f.ObservedAt.Equal(other.ObservedAt) {
		return f.ObservedAt.After(other.ObservedAt)
	}
	if f.Token != other.Token {
		return f.Token > other.Token
	}
	return f.GenerationID > other.GenerationID
}

// Equal reports whether f and other are the same fence: the same
// GenerationID, the same Token, and the same ObservedAt instant. It compares
// instants with time.Time.Equal, so one instant in two locations (time.UTC and
// a zero-offset zone, or a monotonic and a stripped reading) is one fence.
// Never compare Fence values with ==, which also compares the location and
// monotonic reading.
func (f Fence) Equal(other Fence) bool {
	return f.GenerationID == other.GenerationID && f.Token == other.Token && f.ObservedAt.Equal(other.ObservedAt)
}

// OrGeneration returns f with an empty GenerationID set to generationID, the
// generation of the write that carries it.
func (f Fence) OrGeneration(generationID string) Fence {
	if f.GenerationID == "" {
		f.GenerationID = generationID
	}
	return f
}

// Cells renders f as the canonical [generation_id, fencing_token, observed_at]
// text cells (base-10 token, UTC RFC 3339 with nanoseconds). An empty
// GenerationID is filled with writeGenerationID.
func (f Fence) Cells(writeGenerationID string) []string {
	g := f.OrGeneration(writeGenerationID)
	return []string{g.GenerationID, strconv.FormatInt(g.Token, 10), g.ObservedAt.UTC().Format(time.RFC3339Nano)}
}
