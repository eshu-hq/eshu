// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestIncidentFindingConvergesUnderInterleavings drives the incident-side and
// finding-side callers through deterministic scripted interleavings mirroring
// workitem/graphmodel/projector_race_test.go, proving zero lost edges, zero
// resurrected edges, and accurate stale-fence / superseded-claim rejection.
func TestIncidentFindingConvergesUnderInterleavings(t *testing.T) {
	t.Parallel()

	t.Run("finding lands right after incident candidate read", func(t *testing.T) {
		t.Parallel()
		inst, reader := newTestInstruments(t)
		p, _, findings, writer := newTestProjector()
		p.Instruments = inst
		inc := testIncident()
		f := testFinding()
		ctx := context.Background()

		// Incident-side reads an empty candidate pool, then pauses before
		// WriteIncidentFinding while finding-side lands f and runs
		// ReconcileFindings (superseding incident-side's claim).
		findings.onAfter = func() {
			findings.add(f)
			if err := p.ReconcileFindings(ctx, []FindingCandidate{f}); err != nil {
				t.Errorf("interleaved ReconcileFindings error: %v", err)
			}
		}

		if err := p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
			t.Fatalf("ReconcileIncidents error: %v", err)
		}
		got := writer.edgesFor(inc.IncidentUID)
		if len(got) != 1 || got[0].FindingUID != f.FindingUID {
			t.Fatalf("edges = %+v, want finding %s (lost edge!)", got, f.FindingUID)
		}
		counts := readBridgeCounters(t, reader)
		if counts[telemetry.GraphBridgeOutcomeExact] != 1 {
			t.Fatalf("counters = %v, want exact=1", counts)
		}
		if counts[telemetry.SupplyChainGraphOutcomeFenceRejected] != 1 {
			t.Fatalf("counters = %v, want fence_rejected=1 for superseded incident-side write", counts)
		}
		if counts[telemetry.GraphBridgeOutcomeUnlinked] != 0 {
			t.Fatalf("superseded write emitted false unlinked=%d", counts[telemetry.GraphBridgeOutcomeUnlinked])
		}
	})

	t.Run("stale incident replay holds empty read while finding merges", func(t *testing.T) {
		t.Parallel()
		p, _, findings, writer := newTestProjector()
		inc := testIncident()
		f := testFinding()
		ctx := context.Background()

		// First incident-side pass runs with no findings yet (seeds side table).
		if err := p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
			t.Fatal(err)
		}
		// Replay of incident-side reads empty pool, then finding lands and merges.
		findings.onAfter = func() {
			findings.add(f)
			if err := p.ReconcileFindings(ctx, []FindingCandidate{f}); err != nil {
				t.Errorf("interleaved ReconcileFindings error: %v", err)
			}
		}
		if err := p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
			t.Fatal(err)
		}
		got := writer.edgesFor(inc.IncidentUID)
		if len(got) != 1 || got[0].FindingUID != f.FindingUID {
			t.Fatalf("edges = %+v, want surviving edge %s", got, f.FindingUID)
		}
	})

	t.Run("finding retracted while incident replay holds stale match", func(t *testing.T) {
		t.Parallel()
		p, _, findings, writer := newTestProjector()
		inc := testIncident()
		f := testFinding()
		ctx := context.Background()

		findings.add(f)
		if err := p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
			t.Fatal(err)
		}
		// Incident replay reads f, then f is retracted and finding-side re-projects.
		findings.onAfter = func() {
			findings.clear()
			if err := p.ReconcileFindings(ctx, []FindingCandidate{f}); err != nil {
				t.Errorf("interleaved retract ReconcileFindings error: %v", err)
			}
		}
		if err := p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
			t.Fatal(err)
		}
		if got := writer.edgesFor(inc.IncidentUID); len(got) != 0 {
			t.Fatalf("edges = %+v, want retracted (0 edges)", got)
		}
	})

	t.Run("stale row fence against newer incident generation", func(t *testing.T) {
		t.Parallel()
		inst, reader := newTestInstruments(t)
		p, keys, findings, writer := newTestProjector()
		p.Instruments = inst
		incV1 := testIncident()
		f := testFinding()
		ctx := context.Background()

		// gen-1 links f.
		findings.add(f)
		if err := p.ReconcileIncidents(ctx, incV1.ScopeID, incV1.GenerationID, []IncidentEvidence{incV1}); err != nil {
			t.Fatal(err)
		}
		// gen-2 advances the node fence and removes the finding reference.
		incV2 := incV1
		incV2.GenerationID = "gen-2"
		incV2.AlertKey = "unrelated"
		incV2.Title = "unrelated"
		writer.setNodeFence(incV2.IncidentUID, incV2.ScopeID, incV2.GenerationID)
		keys.setActiveGeneration(incV2.ScopeID, incV2.GenerationID)
		if err := p.ReconcileIncidents(ctx, incV2.ScopeID, incV2.GenerationID, []IncidentEvidence{incV2}); err != nil {
			t.Fatal(err)
		}
		if got := writer.edgesFor(incV2.IncidentUID); len(got) != 0 {
			t.Fatalf("edges after gen-2 = %+v, want 0", got)
		}
		// Late replay of gen-1 must be fenced out of both KeyStore and Writer.
		if err := p.ReconcileIncidents(ctx, incV1.ScopeID, incV1.GenerationID, []IncidentEvidence{incV1}); err != nil {
			t.Fatal(err)
		}
		if got := writer.edgesFor(incV1.IncidentUID); len(got) != 0 {
			t.Fatalf("stale gen-1 resurrected edge: %+v", got)
		}
		if rem, err := keys.IncidentsForFindingKeys(ctx, FindingKeys(f)); err != nil || len(rem) != 0 {
			t.Fatalf("stale gen-1 overwrote KeyStore: %+v err=%v", rem, err)
		}
		counts := readBridgeCounters(t, reader)
		if counts[telemetry.SupplyChainGraphOutcomeFenceRejected] != 1 {
			t.Fatalf("counters = %v, want fence_rejected=1", counts)
		}
	})
}
