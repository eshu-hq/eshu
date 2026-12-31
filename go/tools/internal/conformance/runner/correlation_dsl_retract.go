// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
)

type recordedWrite struct {
	Kind          evaluator.IntentKind `json:"kind"`
	ID            string               `json:"id"`
	Label         string               `json:"label,omitempty"`
	From          string               `json:"from,omitempty"`
	To            string               `json:"to,omitempty"`
	Properties    map[string]string    `json:"properties,omitempty"`
	RetractionKey string               `json:"retraction_key"`
	LeftFactID    string               `json:"left_fact_id,omitempty"`
}

type recordingGraph struct {
	byKey map[string][]recordedWrite
}

func newRecordingGraph() *recordingGraph {
	return &recordingGraph{byKey: map[string][]recordedWrite{}}
}

func (g *recordingGraph) apply(res evaluator.Result) error {
	leftByDecision := map[string]string{}
	for _, d := range res.Decisions {
		leftByDecision[d.ID] = d.LeftFactID
	}
	next := map[string][]recordedWrite{}
	for _, in := range res.Intents {
		if !isGraphIntent(in.Kind) {
			continue
		}
		if in.RetractionKey == "" {
			return fmt.Errorf("graph intent %s %q has empty retraction key", in.Kind, in.ID)
		}
		next[in.RetractionKey] = append(next[in.RetractionKey], recordedWrite{
			Kind:          in.Kind,
			ID:            in.ID,
			Label:         in.Label,
			From:          in.From,
			To:            in.To,
			Properties:    maps.Clone(in.Properties),
			RetractionKey: in.RetractionKey,
			LeftFactID:    leftByDecision[in.DecisionID],
		})
	}
	g.byKey = next
	return nil
}

func (g *recordingGraph) retractMissing(live map[string]struct{}) {
	for key := range g.byKey {
		if _, ok := live[key]; !ok {
			delete(g.byKey, key)
		}
	}
}

func (g *recordingGraph) keys() []string {
	return slices.Sorted(maps.Keys(g.byKey))
}

func (g *recordingGraph) writesForLeft(leftID string) []recordedWrite {
	var out []recordedWrite
	for _, key := range g.keys() {
		for _, w := range g.byKey[key] {
			if w.LeftFactID == leftID {
				out = append(out, w)
			}
		}
	}
	return out
}

func (g *recordingGraph) digest() (string, error) {
	type row struct {
		Key    string          `json:"key"`
		Writes []recordedWrite `json:"writes"`
	}
	rows := make([]row, 0, len(g.byKey))
	for _, key := range g.keys() {
		writes := slices.Clone(g.byKey[key])
		slices.SortFunc(writes, func(a, b recordedWrite) int {
			if a.Kind != b.Kind {
				if a.Kind < b.Kind {
					return -1
				}
				return 1
			}
			if a.ID < b.ID {
				return -1
			}
			if a.ID > b.ID {
				return 1
			}
			return 0
		})
		rows = append(rows, row{Key: key, Writes: writes})
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return "", fmt.Errorf("marshal recording graph: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func liveRetractionKeys(res evaluator.Result) map[string]struct{} {
	live := map[string]struct{}{}
	for _, in := range res.Intents {
		if isGraphIntent(in.Kind) && in.RetractionKey != "" {
			live[in.RetractionKey] = struct{}{}
		}
	}
	return live
}

func checkRetractionLifecycle(run *correlationDSLRun) (string, error) {
	if len(run.corpus.Retraction) == 0 {
		return "", fmt.Errorf("retraction-lifecycle has zero cases")
	}
	for _, tc := range run.corpus.Retraction {
		if err := runRetractionCase(run, tc); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("retracted obsolete keys and preserved siblings in %d case(s)", len(run.corpus.Retraction)), nil
}

func runRetractionCase(run *correlationDSLRun, tc correlationDSLRetract) error {
	p, _, err := run.loadPack(tc.Pack)
	if err != nil {
		return fmt.Errorf("%s: %w", tc.ID, err)
	}
	initial, err := evaluator.Evaluate(p, factsFromFixture(tc.InitialFacts))
	if err != nil {
		return fmt.Errorf("%s: initial Evaluate() = %w", tc.ID, err)
	}
	graph := newRecordingGraph()
	if err := graph.apply(initial); err != nil {
		return fmt.Errorf("%s: record initial writes: %w", tc.ID, err)
	}
	if len(graph.keys()) < 2 {
		return fmt.Errorf("%s: initial admission recorded %d retraction key(s), want sibling writes", tc.ID, len(graph.keys()))
	}
	retractWrites := graph.writesForLeft(tc.RetractLeftID)
	siblingWrites := graph.writesForLeft(tc.SiblingLeftID)
	if len(retractWrites) == 0 {
		return fmt.Errorf("%s: initial admission wrote nothing for left %s", tc.ID, tc.RetractLeftID)
	}
	if len(siblingWrites) == 0 {
		return fmt.Errorf("%s: initial admission wrote nothing for sibling %s", tc.ID, tc.SiblingLeftID)
	}
	retractKeys := retractionKeysOf(retractWrites)
	siblingKeys := retractionKeysOf(siblingWrites)
	for _, key := range retractKeys {
		for _, siblingKey := range siblingKeys {
			if key == siblingKey {
				return fmt.Errorf("%s: retract and sibling share retraction key %s", tc.ID, key)
			}
		}
	}
	if err := assertExpectedRetractedKeys(tc, retractWrites); err != nil {
		return err
	}

	writers := newWriterGraph(p.Metadata.Name)
	if err := writers.applyResult(context.Background(), initial); err != nil {
		return fmt.Errorf("%s: generic writers initial apply: %w", tc.ID, err)
	}

	remaining, err := evaluator.Evaluate(p, factsFromFixture(tc.RemainingFacts))
	if err != nil {
		return fmt.Errorf("%s: remaining Evaluate() = %w", tc.ID, err)
	}
	for _, d := range remaining.Decisions {
		if d.LeftFactID == tc.RetractLeftID && d.State == model.CandidateStateAdmitted {
			return fmt.Errorf("%s: tombstoned left %s was still admitted", tc.ID, tc.RetractLeftID)
		}
	}
	retractedIDs := recordedTargetIDs(retractWrites)
	siblingIDs := recordedTargetIDs(siblingWrites)
	if err := writers.retractResult(context.Background(), initial, remaining, retractedIDs, siblingIDs); err != nil {
		return fmt.Errorf("%s: generic writers retract: %w", tc.ID, err)
	}
	graph.retractMissing(liveRetractionKeys(remaining))
	for _, key := range retractKeys {
		if _, still := graph.byKey[key]; still {
			return fmt.Errorf("%s: retraction key %s was not removed", tc.ID, key)
		}
	}
	for _, key := range expectedRetractedKeys(tc) {
		if _, still := graph.byKey[key]; still {
			return fmt.Errorf("%s: expected retracted key %s was not removed", tc.ID, key)
		}
	}
	for _, key := range siblingKeys {
		if _, kept := graph.byKey[key]; !kept {
			return fmt.Errorf("%s: sibling retraction key %s was removed", tc.ID, key)
		}
	}
	retractedKeySet := map[string]struct{}{}
	for _, key := range retractKeys {
		retractedKeySet[key] = struct{}{}
	}
	for _, in := range remaining.Intents {
		if in.Kind == evaluator.IntentNodeProperties {
			if err := writers.assertPrimaryProvenance(intentNodeLabel(in), in.ID, false); err != nil {
				return fmt.Errorf("%s: %w", tc.ID, err)
			}
		}
	}
	for _, in := range initial.Intents {
		if in.Kind == evaluator.IntentNodeProperties {
			if _, retracted := retractedKeySet[in.RetractionKey]; retracted {
				if err := writers.assertPrimaryProvenance(intentNodeLabel(in), in.ID, true); err != nil {
					return fmt.Errorf("%s: %w", tc.ID, err)
				}
			}
		}
	}
	if got := graph.writesForLeft(tc.SiblingLeftID); len(got) == 0 {
		return fmt.Errorf("%s: sibling writes disappeared after retraction", tc.ID)
	}

	afterRetract, err := graph.digest()
	if err != nil {
		return fmt.Errorf("%s: %w", tc.ID, err)
	}
	replay, err := evaluator.Evaluate(p, factsFromFixture(tc.RemainingFacts))
	if err != nil {
		return fmt.Errorf("%s: idempotent Evaluate() = %w", tc.ID, err)
	}
	if err := graph.apply(replay); err != nil {
		return fmt.Errorf("%s: replay apply: %w", tc.ID, err)
	}
	graph.retractMissing(liveRetractionKeys(replay))
	beforeReplayRetract := len(writers.exec.execute)
	if err := writers.retractResult(context.Background(), remaining, remaining, nil, siblingIDs); err != nil {
		return fmt.Errorf("%s: steady-state generic retract: %w", tc.ID, err)
	}
	if got := len(writers.exec.execute) - beforeReplayRetract; got != 0 {
		return fmt.Errorf("%s: steady-state replay emitted %d generic retract statement(s), want 0", tc.ID, got)
	}
	again, err := graph.digest()
	if err != nil {
		return fmt.Errorf("%s: %w", tc.ID, err)
	}
	if again != afterRetract {
		return fmt.Errorf("%s: replaying remaining state changed the graph digest", tc.ID)
	}
	return nil
}

func retractionKeysOf(writes []recordedWrite) []string {
	var keys []string
	for _, w := range writes {
		keys = appendUnique(keys, w.RetractionKey)
	}
	return keys
}

func recordedTargetIDs(writes []recordedWrite) []string {
	var ids []string
	for _, w := range writes {
		switch w.Kind {
		case evaluator.IntentEdge:
			if w.From != "" {
				ids = appendUnique(ids, w.From)
			}
		case evaluator.IntentNode, evaluator.IntentNodeProperties:
			if w.ID != "" {
				ids = appendUnique(ids, w.ID)
			}
		case evaluator.IntentFinding, evaluator.IntentAdmissionDecision:
			continue
		}
	}
	return ids
}

func intentNodeLabel(in evaluator.Intent) string {
	if strings.TrimSpace(in.Label) == "" {
		return correlationDSLDefaultLabel
	}
	return in.Label
}

func expectedRetractedKeys(tc correlationDSLRetract) []string {
	want := append([]string(nil), tc.ExpectedRetractedKeys...)
	if key := strings.TrimSpace(tc.ExpectedRetractionKey); key != "" {
		want = append(want, key)
	}
	return want
}

func assertExpectedRetractedKeys(tc correlationDSLRetract, retractWrites []recordedWrite) error {
	want := expectedRetractedKeys(tc)
	if len(want) == 0 {
		return fmt.Errorf("%s: retraction case missing expected_retraction_key or expected_retracted_keys", tc.ID)
	}
	got := map[string]struct{}{}
	for _, w := range retractWrites {
		got[w.RetractionKey] = struct{}{}
	}
	for _, key := range want {
		if _, ok := got[key]; !ok {
			return fmt.Errorf("%s: expected retracted key %s was not written by left %s", tc.ID, key, tc.RetractLeftID)
		}
	}
	return nil
}
