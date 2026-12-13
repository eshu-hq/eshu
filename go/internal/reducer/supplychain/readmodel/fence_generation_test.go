// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

// TestFenceOfCarriesGeneration and the fenceAfter cases pin the #12769
// generation-aware rule the store applies.
func TestFenceOfCarriesGeneration(t *testing.T) {
	at := time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC)
	got := fenceOf(facts.Envelope{GenerationID: "gen-b", FencingToken: 1, ObservedAt: at})
	if got != (pgsupply.Fence{GenerationID: "gen-b", Token: 1, ObservedAt: at}) {
		t.Fatalf("fenceOf = %#v", got)
	}
}

func TestFenceAfterGenerationAware(t *testing.T) {
	at := time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC)
	older := pgsupply.Fence{GenerationID: "gen-a", Token: 2, ObservedAt: at}
	newer := pgsupply.Fence{GenerationID: "gen-b", Token: 1, ObservedAt: at.Add(time.Hour)}
	if !fenceAfter(newer, older) || fenceAfter(older, newer) {
		t.Fatal("a newer generation on its first lease must outrank an older retried generation, never the reverse")
	}
	stale := pgsupply.Fence{GenerationID: "gen-a", Token: 1, ObservedAt: at.Add(5 * time.Second)}
	if !fenceAfter(older, stale) || fenceAfter(stale, older) {
		t.Fatal("a generation's lease retry must outrank its stale lease despite a later clock")
	}
	if fenceAfter(older, older) {
		t.Fatal("a fence is not after itself")
	}
}

// TestMaxFenceRaisesToOwnDocumentComponent proves the prune bound rises only
// to a component of the same document.
func TestMaxFenceRaisesToOwnDocumentComponent(t *testing.T) {
	at := time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC)
	doc := pgsupply.Fence{GenerationID: "gen-b", Token: 2, ObservedAt: at}
	component := pgsupply.Fence{GenerationID: "gen-b", Token: 3, ObservedAt: at}
	got := maxFence(doc, []pgsupply.SBOMComponent{{Fence: component, DocumentID: "d"}, {Fence: pgsupply.Fence{GenerationID: "gen-b", Token: 9, ObservedAt: at}, DocumentID: "other"}}, "d")
	if got != component {
		t.Fatalf("maxFence = %#v, want the document's own token-3 component", got)
	}
}
