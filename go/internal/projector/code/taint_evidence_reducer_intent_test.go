// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package code

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/code"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func TestTaintEvidenceReducerIntentNoFactNoIntent(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{{FactKind: "file"}})
	if _, ok := BuildTaintEvidenceReducerIntent("scope-1", "gen-1", lookup); ok {
		t.Fatal("queued a taint intent without any code_taint_evidence fact")
	}
}

func TestTaintEvidenceReducerIntentEmptyGeneration(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup(nil)
	if _, ok := BuildTaintEvidenceReducerIntent("scope-1", "gen-1", lookup); ok {
		t.Fatal("queued a taint intent for a generation with no facts at all")
	}
}

func TestTaintEvidenceReducerIntentFromFact(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: "file"},
		{FactKind: code.TaintEvidenceFactKind, FactID: "taint-fact-1", CollectorKind: "git"},
	})
	intent, ok := BuildTaintEvidenceReducerIntent("scope-1", "gen-1", lookup)
	if !ok {
		t.Fatal("no intent queued for a code_taint_evidence fact")
	}
	if intent.Domain != reducer.DomainCodeTaintEvidence {
		t.Fatalf("intent.Domain = %q, want code_taint_evidence", intent.Domain)
	}
	if intent.EntityKey != "code_taint_evidence:scope-1" {
		t.Fatalf("intent.EntityKey = %q", intent.EntityKey)
	}
	if intent.Reason != "value-flow taint evidence observed" {
		t.Fatalf("intent.Reason = %q", intent.Reason)
	}
	if intent.FactID != "taint-fact-1" || intent.SourceSystem != "git" {
		t.Fatalf("intent fact/source not carried: %+v", intent)
	}
}

// TestTaintEvidenceReducerIntentFromMarkerOnly verifies the #2919 stale-evidence
// retraction trigger for scans with no findings.
func TestTaintEvidenceReducerIntentFromMarkerOnly(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: "file"},
		{FactKind: code.DataflowScannedFactKind, FactID: "marker-1", CollectorKind: "git"},
	})
	intent, ok := BuildTaintEvidenceReducerIntent("scope-1", "gen-1", lookup)
	if !ok {
		t.Fatal("no intent queued for a dataflow marker without findings")
	}
	if intent.Domain != reducer.DomainCodeTaintEvidence || intent.EntityKey != "code_taint_evidence:scope-1" {
		t.Fatalf("intent domain/key wrong: %+v", intent)
	}
	if intent.Reason != "value-flow gate scanned; reconcile taint evidence" {
		t.Fatalf("intent.Reason = %q", intent.Reason)
	}
	if intent.FactID != "marker-1" || intent.SourceSystem != "git" {
		t.Fatalf("marker provenance not carried: %+v", intent)
	}
}

// TestTaintEvidenceReducerIntentPrefersFindingProvenance verifies that a finding wins
// provenance regardless of cross-kind input order.
func TestTaintEvidenceReducerIntentPrefersFindingProvenance(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: code.DataflowScannedFactKind, FactID: "marker-1", CollectorKind: "git"},
		{FactKind: code.TaintEvidenceFactKind, FactID: "taint-fact-1", CollectorKind: "git"},
	})
	intent, ok := BuildTaintEvidenceReducerIntent("scope-1", "gen-1", lookup)
	if !ok {
		t.Fatal("no intent queued when both a finding and the marker are present")
	}
	if intent.FactID != "taint-fact-1" {
		t.Fatalf("intent.FactID = %q, want the finding taint-fact-1 to outrank the earlier marker", intent.FactID)
	}
	if intent.Reason != "value-flow taint evidence observed" {
		t.Fatalf("intent.Reason = %q, want the finding reason", intent.Reason)
	}
}

// TestTaintEvidenceReducerIntentTrimsCollectorKind verifies the single-tier source
// label even when the trigger also carries a SourceRef identity.
func TestTaintEvidenceReducerIntentTrimsCollectorKind(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{{
		FactKind:      code.TaintEvidenceFactKind,
		FactID:        "taint-fact-1",
		CollectorKind: "  git  ",
		SourceRef:     facts.Ref{SourceSystem: "source-ref-system"},
	}})
	intent, ok := BuildTaintEvidenceReducerIntent("scope-1", "gen-1", lookup)
	if !ok {
		t.Fatal("no intent queued for a code_taint_evidence fact")
	}
	if intent.SourceSystem != "git" {
		t.Fatalf("intent.SourceSystem = %q, want the trimmed CollectorKind, not the SourceRef identity", intent.SourceSystem)
	}
}
