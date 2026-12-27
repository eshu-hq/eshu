// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"fmt"
	"sort"
	"strings"
)

const maxThresholdEdges = 20

// Graph is an expected or observed code graph compared by ScoreAccuracy.
type Graph struct {
	Edges []Edge
}

// Edge identifies one source-derived relationship between graph nodes.
type Edge struct {
	SourceID string
	TargetID string
	Type     string
}

// Key returns the stable identity used for graph edge comparison.
func (e Edge) Key() string {
	return e.SourceID + "|" + e.Type + "|" + e.TargetID
}

// Score captures precision and recall for one relationship type or the overall
// roll-up.
type Score struct {
	Precision     float64
	Recall        float64
	CorrectEdges  int
	ObservedEdges int
	GoldenEdges   int
}

// TypeAccuracy is the precision/recall score for a single relationship type.
type TypeAccuracy struct {
	Type string
	Score
}

// AccuracyResult reports per-relationship-type and overall precision/recall of
// observed edges against golden edges, plus a deterministic mismatch breakdown.
type AccuracyResult struct {
	Overall     Score
	ByType      []TypeAccuracy
	WrongTarget []Edge
	Missing     []Edge
	Extra       []Edge
}

// Summary returns a stable one-line accuracy summary for test failures.
func (r AccuracyResult) Summary() string {
	return fmt.Sprintf(
		"precision=%.3f recall=%.3f correct=%d observed=%d golden=%d wrong_target=%d missing=%d extra=%d",
		r.Overall.Precision, r.Overall.Recall,
		r.Overall.CorrectEdges, r.Overall.ObservedEdges, r.Overall.GoldenEdges,
		len(r.WrongTarget), len(r.Missing), len(r.Extra),
	)
}

// MeetsThreshold returns (true, "") when precision and recall both meet or
// exceed their minimum bars, or (false, detail) listing offending edges.
func (r AccuracyResult) MeetsThreshold(minPrecision, minRecall float64) (bool, string) {
	if r.Overall.Precision >= minPrecision && r.Overall.Recall >= minRecall {
		return true, ""
	}
	var b strings.Builder
	fmt.Fprintf(
		&b,
		"accuracy below threshold: precision=%.3f (min %.3f) recall=%.3f (min %.3f)",
		r.Overall.Precision, minPrecision, r.Overall.Recall, minRecall,
	)
	appendThresholdEdges(&b, "wrong_target", r.WrongTarget)
	appendThresholdEdges(&b, "missing", r.Missing)
	appendThresholdEdges(&b, "extra", r.Extra)
	return false, b.String()
}

// ScoreAccuracy computes precision and recall of observed edges against golden
// edges, classifying mismatches as wrong-target, missing, or extra.
func ScoreAccuracy(golden, observed Graph) AccuracyResult {
	goldenKeys := edgeKeySet(golden.Edges)
	observedKeys := edgeKeySet(observed.Edges)
	goldenSourceTargets := sourceTypeTargets(golden.Edges)

	perType := make(map[string]*typeTally)
	tallyOf := func(relType string) *typeTally {
		t, ok := perType[relType]
		if !ok {
			t = &typeTally{}
			perType[relType] = t
		}
		return t
	}

	var wrongTarget, extra, missing []Edge
	for key, edge := range observedKeys {
		tally := tallyOf(edge.Type)
		tally.observed++
		if _, ok := goldenKeys[key]; ok {
			tally.correct++
			continue
		}
		if _, ok := goldenSourceTargets[sourceTypeKey(edge)]; ok {
			wrongTarget = append(wrongTarget, edge)
		} else {
			extra = append(extra, edge)
		}
	}
	for key, edge := range goldenKeys {
		tally := tallyOf(edge.Type)
		tally.golden++
		if _, ok := observedKeys[key]; !ok {
			missing = append(missing, edge)
		}
	}

	sortEdges(wrongTarget)
	sortEdges(extra)
	sortEdges(missing)

	result := AccuracyResult{
		ByType:      make([]TypeAccuracy, 0, len(perType)),
		WrongTarget: wrongTarget,
		Missing:     missing,
		Extra:       extra,
	}

	var overall typeTally
	relTypes := make([]string, 0, len(perType))
	for relType := range perType {
		relTypes = append(relTypes, relType)
	}
	sort.Strings(relTypes)
	for _, relType := range relTypes {
		tally := perType[relType]
		overall.correct += tally.correct
		overall.observed += tally.observed
		overall.golden += tally.golden
		result.ByType = append(result.ByType, TypeAccuracy{
			Type:  relType,
			Score: tally.score(),
		})
	}
	result.Overall = overall.score()
	return result
}

type typeTally struct {
	correct  int
	observed int
	golden   int
}

func (t typeTally) score() Score {
	return Score{
		Precision:     ratio(t.correct, t.observed, t.golden == 0),
		Recall:        ratio(t.correct, t.golden, t.observed == 0),
		CorrectEdges:  t.correct,
		ObservedEdges: t.observed,
		GoldenEdges:   t.golden,
	}
}

func ratio(numerator, denominator int, emptyCounterpart bool) float64 {
	if denominator == 0 {
		if emptyCounterpart {
			return 1.0
		}
		return 0.0
	}
	return float64(numerator) / float64(denominator)
}

func edgeKeySet(edges []Edge) map[string]Edge {
	set := make(map[string]Edge, len(edges))
	for _, edge := range edges {
		set[edge.Key()] = edge
	}
	return set
}

func sourceTypeKey(e Edge) string {
	return e.SourceID + "|" + e.Type
}

func sourceTypeTargets(edges []Edge) map[string]map[string]struct{} {
	index := make(map[string]map[string]struct{}, len(edges))
	for _, edge := range edges {
		key := sourceTypeKey(edge)
		targets, ok := index[key]
		if !ok {
			targets = make(map[string]struct{})
			index[key] = targets
		}
		targets[edge.TargetID] = struct{}{}
	}
	return index
}

func sortEdges(edges []Edge) {
	sort.Slice(edges, func(i, j int) bool {
		return edges[i].Key() < edges[j].Key()
	})
}

func appendThresholdEdges(b *strings.Builder, label string, edges []Edge) {
	if len(edges) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s (%d):", label, len(edges))
	shown := edges
	if len(shown) > maxThresholdEdges {
		shown = shown[:maxThresholdEdges]
	}
	for _, edge := range shown {
		fmt.Fprintf(b, "\n  %s", edge.Key())
	}
	if len(edges) > maxThresholdEdges {
		fmt.Fprintf(b, "\n  (+%d more)", len(edges)-maxThresholdEdges)
	}
}
