// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

func testRetiringScopeValue() scope.IngestionScope {
	return scope.IngestionScope{
		ScopeID:       "fence-scope-main",
		SourceSystem:  "git",
		ScopeKind:     scope.KindRepository,
		CollectorKind: scope.CollectorGit,
		PartitionKey:  "PARTITION:fence-repo",
		Metadata:      map[string]string{"repo_id": "PARTITION:fence-repo"},
	}
}

// testRetiringScopeGeneration is the minimal pending generation the gate
// tests commit alongside the scope.

// TestUpsertIngestionScopeGateRefusesRetiring proves the folded marker gate:
// an open non-complete tombstone writes no scope row and reports the
// repository_retiring refusal on the finalized-skip path.
func TestUpsertIngestionScopeGateRefusesRetiring(t *testing.T) {
	t.Parallel()

	tx := &fakeTx{
		queryResponses: []queueFakeRows{
			// Gate CTE returns no row: the scope write is fenced out.
			{rows: [][]any{}},
		},
	}
	scopeValue := testRetiringScopeValue()
	generation := testRetiringScopeGeneration()
	outcome, _, err := upsertIngestionScope(context.Background(), tx, scopeValue, generation)
	if err != nil {
		t.Fatalf("upsertIngestionScope: %v", err)
	}
	if outcome != scopeGateRefusedRetiring {
		t.Fatalf("outcome = %v, want scopeGateRefusedRetiring", outcome)
	}
	if len(tx.execs) != 0 {
		t.Fatalf("execs = %d, want 0 (the gate folds into the scope upsert query)", len(tx.execs))
	}
	if len(tx.queries) != 1 {
		t.Fatalf("queries = %d, want exactly the gated upsert", len(tx.queries))
	}
	gated := tx.queries[0].query
	for _, want := range []string{
		"WITH gate AS",
		"FROM repository_retirements",
		"readmitted_at IS NULL",
		"WHERE NOT EXISTS (SELECT 1 FROM gate WHERE state <> 'complete')",
		"ON CONFLICT (scope_id) DO UPDATE SET",
		"RETURNING",
	} {
		if !strings.Contains(gated, want) {
			t.Fatalf("gated upsert missing %q:\n%s", want, gated)
		}
	}
}

// TestUpsertIngestionScopeGateAdmitsWithoutTombstone proves the gate is
// admission-neutral when no tombstone exists: the scope row writes and the
// outcome admits, so every existing commit path behaves exactly as before.
func TestUpsertIngestionScopeGateAdmitsWithoutTombstone(t *testing.T) {
	t.Parallel()

	tx := &fakeTx{
		queryResponses: []queueFakeRows{
			{rows: [][]any{{sql.NullString{}, sql.NullString{}}}},
		},
	}
	outcome, _, err := upsertIngestionScope(context.Background(), tx, testRetiringScopeValue(), testRetiringScopeGeneration())
	if err != nil {
		t.Fatalf("upsertIngestionScope: %v", err)
	}
	if outcome != scopeGateAdmitted {
		t.Fatalf("outcome = %v, want scopeGateAdmitted", outcome)
	}

	// Non-complete non-null gate states also remain admitted without readmission.
	txNonComplete := &fakeTx{
		queryResponses: []queueFakeRows{
			{rows: [][]any{{sql.NullString{String: "other", Valid: true}, sql.NullString{}}}},
		},
	}
	nonCompleteOutcome, _, err := upsertIngestionScope(context.Background(), txNonComplete, testRetiringScopeValue(), testRetiringScopeGeneration())
	if err != nil {
		t.Fatalf("upsertIngestionScope(non-complete): %v", err)
	}
	if nonCompleteOutcome != scopeGateAdmitted {
		t.Fatalf("non-complete outcome = %v, want scopeGateAdmitted", nonCompleteOutcome)
	}
}

// TestUpsertIngestionScopeGateReadmitsComplete proves re-admission: a
// complete tombstone admits the commit and reports readmission, so the
// caller stamps readmitted_at and the repository returns as a fresh first
// generation.
func TestUpsertIngestionScopeGateReadmitsComplete(t *testing.T) {
	t.Parallel()

	tx := &fakeTx{
		queryResponses: []queueFakeRows{
			{rows: [][]any{{sql.NullString{String: "complete", Valid: true}, sql.NullString{String: "rr_done01", Valid: true}}}},
		},
	}
	outcome, retirementID, err := upsertIngestionScope(context.Background(), tx, testRetiringScopeValue(), testRetiringScopeGeneration())
	if err != nil {
		t.Fatalf("upsertIngestionScope: %v", err)
	}
	if outcome != scopeGateReadmitted {
		t.Fatalf("outcome = %v, want scopeGateReadmitted", outcome)
	}
	if retirementID != "rr_done01" {
		t.Fatalf("retirement id = %q, want rr_done01", retirementID)
	}
}

func testRetiringScopeGeneration() scope.ScopeGeneration {
	now := time.Date(2026, time.October, 19, 12, 0, 0, 0, time.UTC)
	return scope.ScopeGeneration{
		GenerationID: "fence-gen-1",
		ScopeID:      "fence-scope-main",
		ObservedAt:   now,
		IngestedAt:   now,
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKindSnapshot,
	}
}
