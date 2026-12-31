// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

// A quarantinable stream error must roll the generation back (nothing becomes
// active, no projector work is enqueued) and must surface through the commit
// path still classified as quarantinable, so Service.Run can skip the repo.
func TestCommitScopeGenerationWithStreamErrorRollsBackRepositoryCollectionError(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 29, 9, 0, 0, 0, time.UTC)
	db := &fakeTransactionalDB{tx: &fakeTx{}}
	store := NewIngestionStore(db)
	store.Now = func() time.Time { return now }
	scopeValue := scope.IngestionScope{
		ScopeID:       "scope-quarantine",
		SourceSystem:  "git",
		ScopeKind:     scope.KindRepository,
		CollectorKind: scope.CollectorGit,
		PartitionKey:  "repo-quarantine",
	}
	generation := scope.ScopeGeneration{
		GenerationID: "generation-quarantine",
		ScopeID:      scopeValue.ScopeID,
		ObservedAt:   now,
		IngestedAt:   now,
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKindSnapshot,
	}
	streamErr := &gitsatellite.RepositoryCollectionError{
		Class: collector.QuarantineClassTerminalFailure,
		Err:   errors.New("satellite reported terminal"),
	}

	err := store.CommitScopeGenerationWithStreamError(
		context.Background(),
		scopeValue,
		generation,
		testfixtures.FactChannel([]facts.Envelope{{
			FactID:        "fact-quarantine",
			ScopeID:       scopeValue.ScopeID,
			GenerationID:  generation.GenerationID,
			FactKind:      "repository",
			StableFactKey: "repository:quarantine",
			ObservedAt:    now,
			Payload:       map[string]any{"repo_id": "repository:quarantine"},
		}}),
		func() error { return streamErr },
	)
	if !errors.Is(err, streamErr) {
		t.Fatalf("error = %v, want wrapped stream error", err)
	}
	if !collector.IsQuarantinable(fmt.Errorf("commit scope generation: %w", err)) {
		t.Fatalf("error %v lost its quarantinable classification through the commit path", err)
	}
	if db.tx.committed || !db.tx.rolledBack {
		t.Fatalf("committed=%v rolledBack=%v, want rolled back and not committed", db.tx.committed, db.tx.rolledBack)
	}
	for _, exec := range db.tx.execs {
		if strings.Contains(exec.query, "INSERT INTO fact_work_items") {
			t.Fatalf("projector work enqueued for a quarantined generation: %q", exec.query)
		}
	}
}
