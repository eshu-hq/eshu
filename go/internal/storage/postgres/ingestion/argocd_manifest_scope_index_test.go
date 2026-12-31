// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

func TestPersistArgoCDManifestScopeIndexResolvesUnionBaseWhenBaselineEmpty(t *testing.T) {
	t.Parallel()

	tx := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{{"scope-delta", "gen-base-1", "active"}}},
		},
	}
	store := NewIngestionStore(tx)
	err := store.PersistArgoCDManifestScopeIndex(
		context.Background(),
		tx,
		scope.IngestionScope{ScopeID: "scope-delta"},
		scope.ScopeGeneration{
			GenerationID:            "gen-delta-2",
			ScopeID:                 "scope-delta",
			IsDelta:                 true,
			DeltaBaselineCommitSHA:  "",
			DeltaUnionBaseCommitSHA: "sha-union-base",
		},
		SuccessorPrior{},
		backfill.NewArgoCDManifestScopeObserver(),
	)
	if err != nil {
		t.Fatalf("persistArgoCDManifestScopeIndex: %v", err)
	}
	if len(tx.queries) == 0 {
		t.Fatal("expected resolveDeltaBaseAtCommit query when DeltaUnionBaseCommitSHA is set and DeltaBaselineCommitSHA is empty")
	}
	if len(tx.execs) != 1 || tx.execs[0].query != backfill.UpsertArgoCDManifestScopeIndexWithDeltaBaseQuery {
		t.Fatalf("execs = %d, want 1 UpsertArgoCDManifestScopeIndexWithDeltaBaseQuery", len(tx.execs))
	}
	if len(tx.execs[0].args) < 6 || tx.execs[0].args[5] != "gen-base-1" {
		t.Fatalf("delta base arg = %v, want gen-base-1", tx.execs[0].args)
	}
}
