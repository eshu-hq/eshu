// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"context"
	"reflect"
	"testing"

	leaf "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/crossplane"
)

// goldenCrossplaneSatisfiedByEdgeUpsertCypher pins the exact pre-move (#6694)
// upsert template byte-for-byte. The leaf move must not alter a single byte:
// this test compares the root writer's emitted Cypher AND the leaf constant
// against this literal with ==, so any drift fails loudly.
const goldenCrossplaneSatisfiedByEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (claim:K8sResource {uid: row.claim_uid})
MATCH (xrd:CrossplaneXRD {uid: row.xrd_uid})
MERGE (claim)-[rel:SATISFIED_BY]->(xrd)
SET rel.resolution_mode = row.resolution_mode,
    rel.claim_group = row.claim_group,
    rel.claim_kind = row.claim_kind,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// goldenRetractCrossplaneSatisfiedByEdgesCypher pins the exact pre-move
// (#6694) retract template byte-for-byte, same contract as the upsert golden
// above.
const goldenRetractCrossplaneSatisfiedByEdgesCypher = `MATCH (:K8sResource)-[rel:IMPLEMENTS|SATISFIED_BY]->(:CrossplaneXRD)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

const goldenRetractCrossplaneCompositionImplementsEdgesCypher = `MATCH (:CrossplaneComposition)-[rel:IMPLEMENTS|SATISFIED_BY]->(:CrossplaneXRD)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

func TestCrossplaneSatisfiedByEdgeLeafParityUpsertByteIdentical(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewCrossplaneSatisfiedByEdgeWriter(executor, 2)
	rows := crossplaneSatisfiedByEdgeRows(5)
	if err := writer.WriteCrossplaneSatisfiedByEdges(
		context.Background(), rows, "scope-1", "gen-1", crossplaneSatisfiedByEvidenceSource,
	); err != nil {
		t.Fatalf("WriteCrossplaneSatisfiedByEdges returned error: %v", err)
	}

	parts, err := leaf.BuildUpsertParts(rows, "scope-1", "gen-1", crossplaneSatisfiedByEvidenceSource, 2)
	if err != nil {
		t.Fatalf("leaf.BuildUpsertParts returned error: %v", err)
	}
	if len(executor.calls) != len(parts) {
		t.Fatalf("root statements = %d, leaf parts = %d", len(executor.calls), len(parts))
	}
	for i, stmt := range executor.calls {
		if stmt.Operation != OperationCanonicalUpsert {
			t.Fatalf("statement[%d] Operation = %v, want OperationCanonicalUpsert", i, stmt.Operation)
		}
		if stmt.Drain {
			t.Fatalf("statement[%d] Drain = true, want false (upserts stay grouped)", i)
		}
		if stmt.Cypher != parts[i].Cypher {
			t.Fatalf("statement[%d] Cypher differs from leaf part:\nroot:\n%s\nleaf:\n%s", i, stmt.Cypher, parts[i].Cypher)
		}
		if !reflect.DeepEqual(stmt.Parameters, parts[i].Parameters) {
			t.Fatalf("statement[%d] parameters differ from leaf part:\nroot: %#v\nleaf: %#v", i, stmt.Parameters, parts[i].Parameters)
		}
		if stmt.Cypher != goldenCrossplaneSatisfiedByEdgeUpsertCypher {
			t.Fatalf("statement[%d] Cypher drifted from the pre-move golden template:\n%s", i, stmt.Cypher)
		}
	}
	if leaf.SatisfiedByEdgeUpsertCypher != goldenCrossplaneSatisfiedByEdgeUpsertCypher {
		t.Fatalf("leaf upsert template drifted from the pre-move golden template:\n%s", leaf.SatisfiedByEdgeUpsertCypher)
	}
}

func TestCrossplaneSatisfiedByEdgeLeafParityRetractByteIdentical(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewCrossplaneSatisfiedByEdgeWriter(executor, 0)
	if err := writer.RetractCrossplaneSatisfiedByEdges(
		context.Background(),
		[]string{"scope-1", "scope-2"},
		"gen-1",
		crossplaneSatisfiedByEvidenceSource,
	); err != nil {
		t.Fatalf("RetractCrossplaneSatisfiedByEdges returned error: %v", err)
	}
	if len(executor.calls) != 2 {
		t.Fatalf("len(calls) = %d, want 2 retract statements", len(executor.calls))
	}

	parts := leaf.BuildRetractParts([]string{"scope-1", "scope-2"}, "gen-1", crossplaneSatisfiedByEvidenceSource)
	wantGoldens := []string{
		goldenRetractCrossplaneSatisfiedByEdgesCypher,
		goldenRetractCrossplaneCompositionImplementsEdgesCypher,
	}
	for i, part := range parts {
		stmt := executor.calls[i]
		if stmt.Operation != OperationCanonicalRetract {
			t.Fatalf("retract[%d] Operation = %v, want OperationCanonicalRetract", i, stmt.Operation)
		}
		if stmt.Cypher != part.Cypher {
			t.Fatalf("retract[%d] Cypher differs from leaf part:\nroot:\n%s\nleaf:\n%s", i, stmt.Cypher, part.Cypher)
		}
		if !reflect.DeepEqual(stmt.Parameters, part.Parameters) {
			t.Fatalf("retract[%d] parameters differ from leaf part:\nroot: %#v\nleaf: %#v", i, stmt.Parameters, part.Parameters)
		}
		if stmt.Cypher != wantGoldens[i] {
			t.Fatalf("retract[%d] Cypher drifted from golden template:\n%s", i, stmt.Cypher)
		}
		if !part.IsRetract {
			t.Fatalf("leaf retract part[%d] must set IsRetract", i)
		}
	}
	if leaf.RetractSatisfiedByEdgesCypher != goldenRetractCrossplaneSatisfiedByEdgesCypher {
		t.Fatalf("leaf retract template drifted:\n%s", leaf.RetractSatisfiedByEdgesCypher)
	}
	if leaf.RetractCompositionImplementsEdgesCypher != goldenRetractCrossplaneCompositionImplementsEdgesCypher {
		t.Fatalf("leaf composition retract template drifted:\n%s", leaf.RetractCompositionImplementsEdgesCypher)
	}
}

func TestCrossplaneLeafMetadataKeysMatchParent(t *testing.T) {
	t.Parallel()

	// The leaf's unexported metadata keys must stay identical to the parent
	// cypher package's StatementMetadata*Key constants: the root adapter
	// copies Parameters through untouched, so a drift would silently fork the
	// phase/entity-label/summary dimensions. Parameters are looked up by the
	// PARENT keys — a leaf-side rename makes these lookups miss and fails.
	rows := crossplaneSatisfiedByEdgeRows(3)
	upserts, err := leaf.BuildUpsertParts(rows, "scope-1", "gen-1", crossplaneSatisfiedByEvidenceSource, 2)
	if err != nil {
		t.Fatalf("leaf.BuildUpsertParts returned error: %v", err)
	}
	if len(upserts) == 0 {
		t.Fatal("no upsert parts built")
	}
	for i, p := range upserts {
		if got := p.Parameters[StatementMetadataPhaseKey]; got != leaf.Phase {
			t.Fatalf("upsert part[%d] Parameters[%q] = %#v, want leaf phase %q", i, StatementMetadataPhaseKey, got, leaf.Phase)
		}
		if got := p.Parameters[StatementMetadataEntityLabelKey]; got != leaf.EdgeLabel {
			t.Fatalf("upsert part[%d] Parameters[%q] = %#v, want leaf edge label %q", i, StatementMetadataEntityLabelKey, got, leaf.EdgeLabel)
		}
		if _, ok := p.Parameters[StatementMetadataSummaryKey]; !ok {
			t.Fatalf("upsert part[%d] missing Parameters[%q]", i, StatementMetadataSummaryKey)
		}
	}
	retracts := leaf.BuildRetractParts([]string{"scope-1"}, "gen-1", crossplaneSatisfiedByEvidenceSource)
	wantLabels := []string{leaf.EdgeLabel, leaf.ImplementsEdgeLabel}
	for i, retract := range retracts {
		if got := retract.Parameters[StatementMetadataPhaseKey]; got != leaf.Phase {
			t.Fatalf("retract[%d] Parameters[%q] = %#v, want leaf phase %q", i, StatementMetadataPhaseKey, got, leaf.Phase)
		}
		if got := retract.Parameters[StatementMetadataEntityLabelKey]; got != wantLabels[i] {
			t.Fatalf("retract[%d] Parameters[%q] = %#v, want %q", i, StatementMetadataEntityLabelKey, got, wantLabels[i])
		}
		if _, ok := retract.Parameters[StatementMetadataSummaryKey]; !ok {
			t.Fatalf("retract[%d] missing Parameters[%q]", i, StatementMetadataSummaryKey)
		}
	}
}
