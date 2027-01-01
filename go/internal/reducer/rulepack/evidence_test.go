// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestToSourcesMapsSourceConfidenceToTruthLevel(t *testing.T) {
	t.Parallel()
	want := map[string]pack.TruthLevel{
		facts.SourceConfidenceObserved: pack.TruthLevelDerived,
		facts.SourceConfidenceReported: pack.TruthLevelDerived,
		facts.SourceConfidenceDerived:  pack.TruthLevelDerived,
		facts.SourceConfidenceInferred: pack.TruthLevelPartial,
		facts.SourceConfidenceUnknown:  pack.TruthLevelFallback,
		"":                             pack.TruthLevelFallback,
		"something-new":                pack.TruthLevelFallback,
	}
	for confidence, level := range want {
		env := bucket("f", "n", "arn:n", "")
		env.SourceConfidence = confidence
		got := toSources([]facts.Envelope{env})[0].fact
		if got.TruthLevel != level {
			t.Errorf("SourceConfidence %q -> %q, want %q", confidence, got.TruthLevel, level)
		}
		if got.Stale {
			t.Errorf("SourceConfidence %q marked the fact stale; the loader only returns live generations", confidence)
		}
	}
}

func TestHandlerWeakEvidenceClampsTruth(t *testing.T) {
	t.Parallel()
	for confidence, wantClamped := range map[string]bool{
		facts.SourceConfidenceObserved: false,
		facts.SourceConfidenceInferred: true,
		facts.SourceConfidenceUnknown:  true,
	} {
		a, b := bucket("f-a", "a", "arn:a", "b"), bucket("f-b", "b", "arn:b", "")
		a.SourceConfidence, b.SourceConfidence = confidence, confidence
		w := &fakeWriters{}
		if _, err := newHandler(t, &fakeReader{envs: []facts.Envelope{a, b}}, w).Handle(context.Background(), testIntent(1)); err != nil {
			t.Fatalf("%s: Handle: %v", confidence, err)
		}
		clamped := false
		for _, d := range w.admitted {
			for _, ev := range d.Evidence {
				if ev.Detail["truth_clamped"] == true {
					clamped = true
				}
			}
		}
		if clamped != wantClamped {
			t.Errorf("SourceConfidence %q: truth_clamped = %v, want %v", confidence, clamped, wantClamped)
		}
	}
}

func TestAdmissionSourceHandlesCarryEachFactsOwnScope(t *testing.T) {
	t.Parallel()
	r := &scopedReader{envs: []facts.Envelope{
		scoped(bucket("f-a", "a", "arn:a", "b"), "scope-1", "gen-2"),
		scoped(bucket("f-b", "b", "arn:b", ""), "scope-2", "gen-9"),
	}}
	w := &fakeWriters{}
	h := newHandler(t, &fakeReader{}, w)
	h.Pack, h.Reader = crossTargetPack(t), r
	if _, err := h.Handle(context.Background(), testIntent(1)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	got := map[string]string{}
	for _, d := range w.admitted {
		for _, sh := range d.Decision.SourceHandles {
			got[sh.ID] = sh.ScopeID
		}
	}
	if got["f-a"] != "scope-1" || got["f-b"] != "scope-2" {
		t.Fatalf("source handle scopes = %v, want f-a in scope-1 and f-b in scope-2", got)
	}
}
