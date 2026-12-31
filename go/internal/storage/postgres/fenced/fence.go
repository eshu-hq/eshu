// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fenced

import contractfenced "github.com/eshu-hq/eshu/go/internal/contract/model/fenced"

// Fence orders writes for one row key (#12769). See
// github.com/eshu-hq/eshu/go/internal/contract/model/fenced.Fence for the
// generation-aware ordering, OrGeneration, and Cells contract; Fence.After
// mirrors [WinsSQL] with orEqual=false.
type Fence = contractfenced.Fence

// WinsSQL renders the generation-aware fencing rule as a SQL predicate that
// is true when the incoming fence (gen, tok, obs) outranks the stored fence
// (sGen, sTok, sObs). orEqual admits an equal fence so an identical replay
// converges; it applies only within one generation, because two generations
// are never an equal fence. Same generation: token, then observed_at.
// Different generation: observed_at, then token, then generation_id compared
// with COLLATE "C" so the database locale cannot change the order Go's
// Fence.After uses.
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
