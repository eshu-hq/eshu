// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intent

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// repositoryFactKinds are the spellings of the git repository fact kind. The
// legacy "repositoryFact" spelling normalizes to "repository" everywhere else
// in the projector (decode.NormalizeFactKind), so the delta check reads both.
var repositoryFactKinds = []string{"repository", "repositoryFact"}

// ZeroRefreshEligible reports whether a scope generation may carry a #12436
// zero-refresh reducer intent for a lane whose eligible collector kinds are
// collectors. It is a pure scope-identity gate; the lane builder separately
// requires that the generation carries zero facts for the lane. All of these
// must hold:
//
//   - the scope has a previous generation, so there may be prior rows to
//     prune (a first generation has nothing to retract);
//   - the scope's collector kind is in collectors, compared after trimming
//     and lower-casing both sides so a mis-cased or padded stored kind can
//     never slip past or fall out of the allowlist;
//   - the generation is complete: generation.IsDelta is false, no delta
//     base marker (DeltaUnionBaseGenerationID, DeltaUnionBaseCommitSHA,
//     DeltaBaselineCommitSHA) is set, AND no repository fact carries
//     delta_generation. The base markers are defense in depth: scope
//     validation sets them only on a delta, so any one of them means the
//     generation is not a complete observation. The repository check is
//     load-bearing because the projector claim scan does not stamp IsDelta
//     for non-union delta generations, and a delta that touched no lane
//     files is not evidence the lane's rows are gone.
//
// The delta decision uses facts.ParseDeltaScope, the same definition the
// union overlay uses, on every repository fact (a git generation emits one).
func ZeroRefreshEligible(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup FactLookup,
	collectors ...scope.CollectorKind,
) bool {
	if !scopeValue.PreviousGenerationExists {
		return false
	}
	if !collectorKindEligible(scopeValue.CollectorKind, collectors) {
		return false
	}
	if generation.IsDelta || generationHasDeltaBase(generation) {
		return false
	}
	for _, kind := range repositoryFactKinds {
		for _, envelope := range lookup.allOfKind(kind) {
			if facts.ParseDeltaScope([]facts.Envelope{envelope}).IsDelta {
				return false
			}
		}
	}
	return true
}

// collectorKindEligible reports whether kind matches one of collectors after
// trimming and lower-casing both sides. A blank kind is never eligible.
func collectorKindEligible(kind scope.CollectorKind, collectors []scope.CollectorKind) bool {
	normalized := normalizeCollectorKind(kind)
	if normalized == "" {
		return false
	}
	for _, candidate := range collectors {
		if normalizeCollectorKind(candidate) == normalized {
			return true
		}
	}
	return false
}

func normalizeCollectorKind(kind scope.CollectorKind) string {
	return strings.ToLower(strings.TrimSpace(string(kind)))
}

// generationHasDeltaBase reports whether any delta base marker is set on
// generation. Each one names the base a delta was diffed from or overlaid
// on, so its presence means the generation is not a complete observation.
func generationHasDeltaBase(generation scope.ScopeGeneration) bool {
	return strings.TrimSpace(generation.DeltaUnionBaseGenerationID) != "" ||
		strings.TrimSpace(generation.DeltaUnionBaseCommitSHA) != "" ||
		strings.TrimSpace(generation.DeltaBaselineCommitSHA) != ""
}

// allOfKind returns every envelope of kind in original generation order. It
// borrows the lookup's backing slice read-only.
func (l FactLookup) allOfKind(kind string) []facts.Envelope {
	positions := l.positionsByKind[kind]
	if len(positions) == 0 {
		return nil
	}
	out := make([]facts.Envelope, 0, len(positions))
	for _, position := range positions {
		out = append(out, l.inputFacts[position])
	}
	return out
}
