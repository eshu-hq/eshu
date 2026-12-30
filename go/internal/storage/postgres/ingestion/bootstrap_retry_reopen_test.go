// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

// #11728 bootstrap contract. bootstrap-index runs
// BackfillAllRelationshipEvidence and the Reopen* phases as separate steps,
// so the backfill's fan-in commits its memo rows before the reopen starts,
// and bootstrap writes no owed rows (backfillStore() leaves the seam nil).
// A failed bootstrap reopen still replays on the bootstrap retry: the
// standalone Reopen* phases pass a nil skip-set, which reopens every
// candidate whatever the memo says. The window between a failed bootstrap
// and the next periodic pass is accepted as bounded by that rerun (#11728
// family 1b ruling): a failed bootstrap-index run is rerun to exit 0.

import (
	"context"
	"testing"
	"time"
)

// TestBootstrapRetryReplaysAfterFailedReopen fails the first bootstrap
// deployment_mapping reopen statement after the backfill committed its memo
// rows, then reruns the bootstrap sequence. The retry must reopen every
// deployment_mapping and code_import_repo_edge item although every partition
// is now a memo hit with no new evidence.
func TestBootstrapRetryReplaysAfterFailedReopen(t *testing.T) {
	logs := captureTwoPassLogs(t)
	database := newTwoPassDB()
	store := NewIngestionStore(database)
	store.Now = func() time.Time { return twoPassNow }
	ctx := context.Background()

	database.setPass(1)
	if err := store.BackfillAllRelationshipEvidence(ctx, nil, nil); err != nil {
		t.Fatalf("bootstrap backfill error = %v\nunknown=%v", err, database.unknown)
	}
	if len(database.memo) != twoPassPartitions {
		t.Fatalf("bootstrap backfill memo rows = %d, want %d: the window under test never opened", len(database.memo), twoPassPartitions)
	}
	database.failReopenExecPass = 1
	if err := store.ReopenDeploymentMappingWorkItems(ctx, nil, nil); err == nil {
		t.Fatal("bootstrap reopen error = nil, want the injected failure")
	}
	if got := len(database.reopened[1]); got != 0 {
		t.Fatalf("failed bootstrap reopen committed %d reopens, want 0", got)
	}

	database.setPass(2)
	if err := store.BackfillAllRelationshipEvidence(ctx, nil, nil); err != nil {
		t.Fatalf("retry backfill error = %v", err)
	}
	if err := store.ReopenDeploymentMappingWorkItems(ctx, nil, nil); err != nil {
		t.Fatalf("retry deployment_mapping reopen error = %v", err)
	}
	if err := store.ReopenCodeImportRepoEdgeWorkItems(ctx, nil, nil); err != nil {
		t.Fatalf("retry code_import_repo_edge reopen error = %v", err)
	}
	if got := len(database.reopened[2]); got != 2*twoPassPartitions {
		t.Fatalf("bootstrap retry reopened %d rows, want %d\nlogs:\n%s", got, 2*twoPassPartitions, logs.String())
	}
}
