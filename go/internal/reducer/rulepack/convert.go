// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// evaluatorSource pairs an evaluator fact with its tombstone flag.
type evaluatorSource struct {
	fact      evaluator.Fact
	tombstone bool
}

// truthFromConfidence maps a fact's source_confidence onto the pack truth
// scale, so weaker evidence clamps the truth of every output built on it:
// observed, reported, and derived facts reach the derived ceiling, inferred
// facts are partial, and unknown or unrecognized values are fallback. Blank
// fails closed to fallback rather than being trusted.
func truthFromConfidence(c string) pack.TruthLevel {
	switch c {
	case facts.SourceConfidenceObserved, facts.SourceConfidenceReported, facts.SourceConfidenceDerived:
		return pack.TruthLevelDerived
	case facts.SourceConfidenceInferred:
		return pack.TruthLevelPartial
	default:
		return pack.TruthLevelFallback
	}
}

// toSources normalizes fact envelopes into evaluator facts. The payload becomes
// the fact's attributes, which is what a pack's fact.attributes.<field> refs
// read; the envelope is not mutated. Fact.Stale stays false on purpose: the
// loader only returns facts of the intent's own generation and other scopes'
// active generations and drops tombstones, so no superseded evidence reaches
// the evaluator.
func toSources(envs []facts.Envelope) []evaluatorSource {
	out := make([]evaluatorSource, 0, len(envs))
	for _, env := range envs {
		out = append(out, evaluatorSource{
			tombstone: env.IsTombstone,
			fact: evaluator.Fact{
				ID: env.FactID, Kind: env.FactKind, ScopeID: env.ScopeID, Attributes: env.Payload,
				TruthLevel: truthFromConfidence(env.SourceConfidence),
			},
		})
	}
	return out
}
