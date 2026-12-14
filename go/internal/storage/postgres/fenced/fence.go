// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fenced

import "time"

// Fence orders writes for one row key (#12769). Token is the fact's lease
// fencing token, which is monotonic only within one generation's work item:
// it restarts at 1 for every new generation. So the order depends on whether
// the two writes share a generation:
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
// with [Fence.OrGeneration] before binding the fence. Each row binds its OWN
// fact's generation, so a retained fact from an older generation can never
// freeze a newer generation's row.
type Fence struct {
	GenerationID string
	Token        int64
	ObservedAt   time.Time
}

// After reports whether f strictly outranks other under the
// generation-aware fencing rule. It mirrors [WinsSQL] with orEqual=false.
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

// OrGeneration returns f with an empty GenerationID set to generationID, the
// generation of the write that carries it.
func (f Fence) OrGeneration(generationID string) Fence {
	if f.GenerationID == "" {
		f.GenerationID = generationID
	}
	return f
}

// Cells renders f as the generation_id, fencing token, and observed_at text
// inputs [Table.DeleteSQL] and prune statements bind. An empty generation is
// the write's own.
func (f Fence) Cells(writeGenerationID string) []string {
	g := f.OrGeneration(writeGenerationID)
	return []string{g.GenerationID, FormatInt(g.Token), FormatTime(g.ObservedAt)}
}

// WinsSQL renders the generation-aware fencing rule as a SQL predicate that
// is true when the incoming fence (gen, tok, obs) outranks the stored fence
// (sGen, sTok, sObs). orEqual admits an equal fence so an identical replay
// converges; it applies only within one generation, because two generations
// are never an equal fence. Same generation: token, then observed_at.
// Different generation: observed_at, then token, then generation_id compared
// with COLLATE "C" so the database locale cannot change the order Go's
// [Fence.After] uses.
func WinsSQL(sGen, sTok, sObs, gen, tok, obs string, orEqual bool) string {
	cmp := " > "
	if orEqual {
		cmp = " >= "
	}
	storedGen := "coalesce(" + sGen + ", '')"
	return "((" + storedGen + " = " + gen + "\n        AND (" + tok + " > " + sTok + " OR (" + tok + " = " + sTok + " AND " + obs + cmp + sObs + ")))" +
		"\n    OR (" + storedGen + " <> " + gen + "\n        AND (" + obs + " > " + sObs + " OR (" + obs + " = " + sObs +
		" AND (" + tok + " > " + sTok + " OR (" + tok + " = " + sTok + " AND " + gen + ` COLLATE "C" > ` + storedGen + ` COLLATE "C"))))))`
}
